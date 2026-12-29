// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/duties"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Run is the program of the application: it runs the command of os.Args over schemas, the explicit list of the schema
// types such as schema.All, and exits with 0 when it went well (help, -h and --help print the usage on stdout and exit 0), 1 when it failed on
// contact (a database that does not answer, a start check that failed), a declaration error, or found something (check, migrate lint, migrate check), 2 when it was refused
// because the command line, the environment or what the program brings is wrong (an unknown command or flag, a variable with a bad value, two
// variables in conflict, a wrong option, setting or plugin, a first table that does not check, an unmet Need of z0 itself).
// check exits with 2 whenever it could not look, whatever the reason.
//
// The commands are serve (the default; it answers until SIGINT or SIGTERM), ddl, mcp (MCP on stdin and stdout against
// the same service, with the same environment), migrate platform, migrate diff NAME, migrate down NAME, migrate lint, migrate check, migrate hash, check (which tables and
// flows in force this program does not fit, before it is started: it only reads the database of DATABASE_URL), rewrap (every
// Secret value sealed again under the current key encryption key, [App.Rewrap]) and init --owner OWNER
// (the first decision tables for OWNER, an id or what [WithPlugin] turns into one, before anyone has a table in force).
//
// The environment says where the records are kept: DATABASE_URL is a PostgreSQL whose tables the team made from the
// output of ddl; without it (and without [WithPool]) the app does not start.
// PORT says the port of localhost (localhost:8080 when it is not set); Z0_LISTEN=host:port binds as given (":8080" is every interface,
// and says on stderr that nobody is authenticated; with PORT too, Z0_LISTEN wins); Z0_SCHEMA_CHECK=warn lets serve start on a database that
// differs from the declarations (but not on one that lacks a unique index); Z0_DEV_DATABASE_URL is the scratch database migrate replays the migrations on.
func Run(schemas []Interface, opts ...Option) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr, schemas, opts...)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, schemas []Interface, opts ...Option) int {
	cmd, rest := "serve", args
	if len(args) > 0 {
		cmd, rest = args[0], args[1:]
	}
	if isHelp(cmd) {
		_, _ = io.WriteString(stdout, usage())
		return 0
	}
	if cmd == "migrate" {
		return migrateCommand(ctx, rest, getenv, stdout, stderr, schemas, newConfig(opts))
	}
	if cmd == "init" {
		return initCommand(ctx, rest, getenv, stdout, stderr, schemas, newConfig(opts))
	}
	if !known(cmd) {
		_, _ = fmt.Fprintf(stderr, "z0: unknown command %q\n", cmd)
		return usageError(stderr)
	}
	flags := flagSet(cmd, stderr)
	var platformOnly bool
	if cmd == "ddl" {
		flags.BoolVar(&platformOnly, "platform", false, "print the platform tables for a test database")
	}
	if code, done := parseFlags(flags, rest, 0, stdout, stderr); done {
		return code
	}
	c := newConfig(opts)
	if cmd == "check" {
		return checkCommand(ctx, schemas, getenv, stdout, stderr, c)
	}
	rs, err := c.resources(schemas)
	if err == nil {
		err = c.bindSQL(schemas)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitCode(err) // 1, and 2 when a declaration is a wrong setup (a scope name)
	}
	if cmd == "ddl" {
		if err := c.check(rs); err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return exitCode(err)
		}
		if err := migrate.RefuseSQL(c.sql); err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 2
		}
		var ddl string
		if platformOnly || getenv("Z0_PROTECTED") == "1" {
			ddl, err = c.platformDDL(rs, platformOnly)
		} else {
			ddl, err = migrate.DDL(rs, c.extra(rs)...)
		}
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		if platformOnly {
			_, _ = io.WriteString(stdout, ddl)
			return 0
		}
		for _, s := range c.sql { // the plugins' functions and triggers, after the tables they name, each under the mark that migrate diff looks for
			ddl += "\n" + s.Mark() + "\n" + s.Text
		}
		_, _ = io.WriteString(stdout, ddl)
		return 0
	}
	if cmd == "mcp" {
		return mcpCommand(ctx, rs, getenv, stdin, stdout, stderr, c)
	}
	if cmd == "rewrap" {
		return rewrapCommand(ctx, rs, getenv, stdout, stderr, c)
	}
	if cmd != "serve" {
		return usageError(stderr)
	}
	return serve(ctx, rs, getenv, stdout, stderr, c)
}

func flagSet(name string, stderr io.Writer) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() {}
	return f
}

// setupError is an error of the command line, the environment or what the program brings, not of the work: the exit code is 2.
type setupError struct{ error }

func (e setupError) Unwrap() error { return e.error }

func wrongSetup(err error) error { return setupError{err} }

// exitCode is 2 for a setup error (a bad or conflicting variable, option or flag), else 1.
func exitCode(err error) int {
	if errors.As(err, new(setupError)) {
		return 2
	}
	return 1
}

func isHelp(w string) bool { return w == "help" || w == "-h" || w == "--help" }

// parseFlags parses args, which must leave nargs words. done says the command ends here: 0 after -h (the usage on stdout), 2 for a wrong
// command line (the usage on stderr).
func parseFlags(f *flag.FlagSet, args []string, nargs int, stdout, stderr io.Writer) (code int, done bool) {
	switch err := f.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		_, _ = io.WriteString(stdout, usage())
		return 0, true
	case err != nil || f.NArg() != nargs:
		return usageError(stderr), true
	}
	return 0, false
}

func usageError(stderr io.Writer) int {
	_, _ = io.WriteString(stderr, usage())
	return 2
}

// serve makes the App the environment names (see New), binds the address it names, and serves until ctx ends.
func serve(ctx context.Context, rs []model.Resource, getenv func(string) string, stdout, stderr io.Writer, c config) int {
	fail := func(code int, a ...any) int {
		_, _ = fmt.Fprintln(stderr, append([]any{"z0:"}, a...)...)
		return code
	}
	addr, ack, err := listenEnv(getenv)
	if err != nil {
		return fail(exitCode(err), err)
	}
	if getenv("Z0_LISTEN") != "" && getenv("PORT") != "" {
		_, _ = fmt.Fprintln(stderr, "z0: Z0_LISTEN and PORT are both set: using Z0_LISTEN")
	}
	app, err := newApp(ctx, rs, getenv, stderr, c)
	if err != nil {
		return fail(exitCode(err), err)
	}
	defer app.Close()
	// the app is open when some rule lets a request with no user in: asked before a port is bound, so a refusal binds nothing
	open, err := app.openResources(ctx, rs, c)
	if err != nil {
		return fail(1, err)
	}
	text, refuse := noSignIn(open, addr, ack)
	_, _ = io.WriteString(stderr, text)
	if refuse {
		return 2
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fail(1, err)
	}
	return listen(ctx, app, ln, readTimeout, stdout, stderr)
}

// listenEnv is where serve listens, and the value of Z0_ALLOW_NO_SIGN_IN, empty or 1.
func listenEnv(getenv func(string) string) (addr, ack string, err error) {
	if addr, err = bindAddr(getenv); err != nil {
		return "", "", err
	}
	if ack = getenv("Z0_ALLOW_NO_SIGN_IN"); ack != "" && ack != "1" {
		return "", "", wrongSetup(fmt.Errorf("%s=%q: the only value is 1", allowNoSignIn, ack))
	}
	return addr, ack, nil
}

// bindAddr is where serve listens: Z0_LISTEN as given (host:port; ":8080" is every interface), or localhost:PORT, or localhost:8080.
// Both set: Z0_LISTEN wins, because a PaaS presets PORT; serve says so on stderr.
func bindAddr(getenv func(string) string) (string, error) {
	listen, port := getenv("Z0_LISTEN"), getenv("PORT")
	switch {
	case listen != "":
		if _, _, err := net.SplitHostPort(listen); err != nil {
			return "", wrongSetup(fmt.Errorf("Z0_LISTEN=%q is not host:port: %w", listen, err))
		}
		return listen, nil
	case port != "":
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return "", wrongSetup(fmt.Errorf("PORT=%q is not a port number (0 to 65535)", port))
		}
		return "localhost:" + port, nil
	}
	return "localhost:8080", nil
}

// The limits of a server. A request has 30 s to arrive (a body that drips is cut there), 30 s to be answered from the store (the deadline of
// its context, which cancels the statement on the server: no setting of the session, which a pooler would drop), 60 s to be written, and
// a connection waits 120 s for the next one. /mcp has no write deadline.
const (
	readTimeout = 30 * time.Second
	// requestTimeout is the request deadline: a constant, no setting, the one place it is said. The context of every request has it
	// (App.timeout), and so do the stdio verifier and the start probe; shutdownGrace is longer than it.
	requestTimeout = 30 * time.Second
	writeTimeout   = 60 * time.Second
	idleTimeout    = 120 * time.Second
	shutdownGrace  = requestTimeout + 5*time.Second // longer than a request can last, so the exit is 0
)

// listen serves h on ln until ctx ends, then stops taking requests, answers the ones in flight and returns 0, or 1 when it cannot.
func listen(ctx context.Context, h http.Handler, ln net.Listener, readTimeout time.Duration, stdout, stderr io.Writer) int {
	fail := func(a ...any) int {
		_, _ = fmt.Fprintln(stderr, append([]any{"z0:"}, a...)...)
		return 1
	}
	// A /mcp request is a stream that may be open until its 30 s end. When the server stops, the ones open are cancelled at once: Shutdown would wait for them.
	streams, endStreams := context.WithCancel(context.WithoutCancel(ctx))
	defer endStreams()
	srv := &http.Server{Handler: limits(h, streams), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: readTimeout, IdleTimeout: idleTimeout}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	_, _ = fmt.Fprintf(stdout, "z0: serving on http://%s\n", ln.Addr())
	select {
	case err := <-done:
		return fail(err)
	case <-ctx.Done():
	}
	endStreams()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return fail("shutdown:", err)
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return fail(err)
	}
	return 0
}

// limits gives a request, but for /mcp, the write deadline; a request of /mcp also ends when streams does. (The deadline of the
// context is the App's.)
func limits(h http.Handler, streams context.Context) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		if r.URL.Path == mcpPath {
			defer context.AfterFunc(streams, cancel)()
		} else {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeTimeout))
		}
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// commands is the one list of the commands of Run: usage is printed from it, and a test holds the table of docs/operating.md and the doc comment
// of Run to it. use is how the command is written; does what it does.
//
// Two tests replace the table to see that a row with no dispatch is refused; run, known and usage read it on the goroutine
// that calls them, which the test waits for, and no goroutine of an app reads it.
var commands = []struct{ use, does string }{
	{"[serve]", "serve the API (the default)"},
	{"mcp", "serve MCP on stdin and stdout"},
	{"ddl", "print the DDL of the tables"},
	{"check", "say which tables and flows in force of the database this program does not fit, before you start it there; it only reads"},
	{"migrate platform", "install platform tables and database roles"},
	{"migrate diff NAME", "write the migration that reaches the declarations"},
	{"migrate down NAME", "write the SQL that goes back over the last migrations (-n N, -allow-destructive), never applied"},
	{"migrate lint", "analyze migrations (-n N: last N alone). DO blocks and function bodies are not read"},
	{"migrate check", "fail when the migrations do not reach the declarations"},
	{"migrate hash", "write atlas.sum for the migration files, after one was added by hand"},
	{"rewrap", "seal every Secret value again under the current key encryption key (after a rotation); fails while a value opens under no key given"},
	{"init --owner OWNER", "declare the owner (an email address or an id) as the start does, once per owner set: their decision tables go in force; a set already declared changes no owner"},
}

// words are the words that name the command of a table row, without its arguments (NAME) and the brackets of the default.
func words(use string) []string {
	var w []string
	for _, x := range strings.Fields(strings.Trim(use, "[]")) {
		if x != strings.ToUpper(x) {
			w = append(w, x)
		}
	}
	return w
}

// known says whether the words (a command, or migrate and its subcommand) name a row of the table: run and migrateCommand
// dispatch only what is here, so a command cannot be added to a switch alone.
func known(w ...string) bool {
	return slices.ContainsFunc(commands, func(c struct{ use, does string }) bool { return slices.Equal(words(c.use), w) })
}

// usage is the text printed for a command line that is wrong.
func usage() string {
	var b strings.Builder
	width := 0
	for _, c := range commands {
		width = max(width, len(c.use)+2)
	}
	for i, c := range commands {
		lead := "       "
		if i == 0 {
			lead = "usage: "
		}
		fmt.Fprintf(&b, "%s<app> %-*s%s\n", lead, width, c.use, c.does)
	}
	b.WriteString("migrate takes -dir (default z0/migrations) and the scratch database Z0_DEV_DATABASE_URL.\n")
	b.WriteString("help, -h and --help print this on stdout and exit 0.\n")
	return b.String()
}

// scratchURL is the database that migrate replays on.
func scratchURL(getenv func(string) string) (string, error) {
	url := getenv("Z0_DEV_DATABASE_URL")
	if url == "" {
		return "", errors.New("Z0_DEV_DATABASE_URL is not set: migrate replays the migrations on a scratch database and wipes it, so it is never DATABASE_URL")
	}
	if _, err := pgx.ParseConfig(url); err != nil {
		return "", fmt.Errorf("Z0_DEV_DATABASE_URL: %w", err)
	}
	return url, nil
}

// migrateCommand runs migrate diff NAME, down NAME, lint, check or hash over the directory of -dir and the development database of Z0_DEV_DATABASE_URL.
func migrateCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, schemas []Interface, c config) int {
	if len(args) > 0 && isHelp(args[0]) {
		_, _ = io.WriteString(stdout, usage())
		return 0
	}
	if len(args) == 0 || !known("migrate", args[0]) {
		return usageError(stderr)
	}
	sub := args[0]
	f := flagSet("migrate "+sub, stderr)
	dir := f.String("dir", "z0/migrations", "")
	want := 0
	var (
		undo  *int
		allow *bool
		last  uint64 // of lint: 0 is all
		none  bool   // of lint, for -n 0
	)
	if sub == "diff" || sub == "down" {
		want = 1
	}
	if sub == "down" {
		undo = f.Int("n", 1, "")
		allow = f.Bool("allow-destructive", false, "")
	}
	if sub == "lint" {
		f.Func("n", "", func(s string) (err error) { last, err = strconv.ParseUint(s, 10, 31); none = last == 0; return err })
	}
	if code, done := parseFlags(f, args[1:], want, stdout, stderr); done {
		return code
	}
	if sub == "hash" { // reads and writes the directory only: no declarations, no database
		return hashFiles(*dir, stdout, stderr)
	}
	rs, err := c.resources(schemas)
	if err == nil {
		err = c.bindSQL(schemas)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	if err := c.check(rs); err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	if sub == "diff" || sub == "check" { // which write that SQL into the migrations, or ask that it is there
		if err := migrate.RefuseSQL(c.sql); err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 2
		}
	}
	if sub == "platform" {
		return c.installPlatform(ctx, getenv, stdout, stderr, rs)
	}
	var platformSQL string
	if getenv("Z0_PROTECTED") == "1" {
		platformSQL, err = c.platformDDL(rs, true)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
	} else if sub == "down" && slices.ContainsFunc(rs, func(r model.Resource) bool { return r.Plural == "audits" }) {
		// A business trail may be undone without the development environment.
		platformSQL = platform.AuditSQL()
	}
	url, err := scratchURL(getenv)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 2
	}
	cfg := migrate.Config{Platform: platformSQL, Dir: *dir, DevURL: url, SQL: c.sql}
	switch sub {
	case "diff":
		name, err := migrate.Diff(ctx, cfg, rs, f.Arg(0), c.extra(rs)...)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		if name == "" {
			name = "no changes"
		} else {
			name = filepath.Join(*dir, name)
		}
		_, _ = fmt.Fprintln(stdout, name)
	case "down":
		path, found, err := migrate.Down(ctx, cfg, f.Arg(0), *undo, *allow)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			if errors.Is(err, migrate.ErrSetup) {
				return 2
			}
			return 1
		}
		for _, d := range found {
			_, _ = fmt.Fprintf(stderr, "z0: destructive, nothing written (-allow-destructive writes it, marked): %s\n", d.Text)
		}
		if len(found) > 0 {
			return 1
		}
		_, _ = fmt.Fprintln(stdout, path)
	case "lint":
		if none {
			return 0
		}
		return c.lintFiles(ctx, cfg, rs, last, stdout, stderr)
	case "check":
		if err := migrate.Check(ctx, cfg, rs, c.extra(rs)...); err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
	default: // a row of the table that this switch does not dispatch
		return usageError(stderr)
	}
	return 0
}

// maxOwner is the longest OWNER of init, in bytes.
const maxOwner = 255

// initCommand runs `init --owner OWNER`: the declaration of the start (declare) with the one owner OWNER, then it exits. OWNER is an id as
// given, or the key [WithPlugin] makes of it (an email address), resolved as the start resolves it. A set declared before changes
// no owner and says so (exit 0). Nothing is written for a wrong setup (exit 2).
func initCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, schemas []Interface, c config) int {
	if len(args) > 0 && isHelp(args[0]) {
		_, _ = io.WriteString(stdout, usage())
		return 0
	}
	if !known("init", "--owner") {
		return usageError(stderr)
	}
	f := flagSet("init", stderr)
	owner := f.String("owner", "", "")
	if code, done := parseFlags(f, args, 0, stdout, stderr); done {
		return code
	}
	fail := func(code int, a ...any) int {
		_, _ = fmt.Fprintln(stderr, append([]any{"z0: init:"}, a...)...)
		return code
	}
	who := strings.TrimSpace(*owner)
	rs, err := c.resources(schemas)
	if err == nil {
		err = c.bindSQL(schemas)
	}
	if err == nil {
		err = c.check(rs)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	rs = c.judged(rs)
	if who == "" || len(who) > maxOwner || !utf8.ValidString(who) || strings.ContainsRune(who, 0) {
		return fail(2, fmt.Sprintf("--owner is required: an email address or an id of 1 to %d bytes of text", maxOwner))
	}
	ers := rs // the resources with the handlers' outbox, as the start serves them: the declaration's events reach them
	if len(c.handlers) > 0 {
		if ers, err = model.EnableOutbox(rs, c.outboxHandlers()); err != nil {
			return fail(2, err)
		}
	}
	store, closeStore, err := openStore(ctx, rs, getenv, stderr, c)
	if err != nil {
		return fail(exitCode(err), err)
	}
	defer closeStore()
	owners, err := ownerKeys(c, []string{who})
	if err != nil {
		return fail(2, err)
	}
	a := &App{store: store, peers: peersOf(ers), marks: map[string]*handlerMark{}} // the app of the declaration alone: no API, no runner
	for _, m := range c.marks {
		a.marks[m.Name] = m
	}
	inserted, _, err := declare(startCtx(ctx), a, c, owners, stderr)
	if err != nil {
		return fail(exitCode(err), err)
	}
	said := "already declared: the owners are not changed"
	if inserted {
		said = "declared: the decision tables are in force for it"
	}
	_, _ = fmt.Fprintf(stdout, "z0: init: owner: %s %s, in %s\n", owners[0], said, databaseOf(getenv("DATABASE_URL")))
	return 0
}

// databaseOf names the database of a URL as host:port/name, so the operator sees which one was changed; never the user or the password.
func databaseOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "a database (its address is not a URL)"
	}
	return "db " + u.Host + "/" + strings.TrimPrefix(u.Path, "/")
}

// mcpCommand serves MCP on stdin and stdout against the service serve would run: the same store, the same check at start, and logs on stderr only. Whoever
// speaks to it is a program: an agent at most.
func mcpCommand(ctx context.Context, rs []model.Resource, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, c config) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	// the stdio server reaches the API in process, never through an HTTP /mcp
	c.noMCP = true
	app, err := assemble(ctx, rs, getenv, stderr, c) // the same chain of middleware and purge of keys as HTTP; no Host check, no listener
	if err != nil {
		return fail(err)
	}
	defer app.Close()
	if c.auth == nil && getenv("Z0_ACTOR") == "" { // no port, so no probe: the stdio user is the one Z0_ACTOR names
		_, _ = fmt.Fprintln(stderr, "z0: warning: Z0_ACTOR is not set: requests run with no user and an unknown kind, and records you create have no owner; set Z0_ACTOR")
	}
	var api http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // the stdio surface has no App.ServeHTTP: its requests carry the settings of the app here, and come from outside
		ctx := r.Context()
		if app.snap != nil {
			ctx = app.carry(ctx)
		}
		ctx, end := engine.FromOutside(ctx)
		defer end()
		app.h.ServeHTTP(w, r.WithContext(ctx))
	})
	if c.auth != nil { // Z0_TOKEN is read only here, and Z0_ACTOR, which would bypass the verifier, is refused
		if getenv("Z0_ACTOR") != "" {
			return fail(wrongSetup(errors.New("Z0_ACTOR is set and WithAuth is on: the actor is the one the verifier gives Z0_TOKEN")))
		}
		vctx, cancel := context.WithTimeout(app.carry(ctx), requestTimeout)
		p, err := c.auth.stdio(vctx, getenv("Z0_TOKEN"))
		cancel()
		if err != nil {
			return fail(wrongSetup(err))
		}
		inner := api
		api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inner.ServeHTTP(w, r.WithContext(c.auth.into(r.Context(), p)))
		})
	} else if id := getenv("Z0_ACTOR"); id != "" {
		if !utf8.ValidString(id) || strings.ContainsRune(id, 0) {
			return fail(wrongSetup(errors.New("Z0_ACTOR is not valid text")))
		}
		inner := api
		api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inner.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: id, Kind: KindAgent}))) // a program over stdio is no person, as Z0_TOKEN's is none
		})
	} // else no user at all: no actor and the kind unknown (no request is z0 itself)
	srv, err := newMCP(api, c)
	if err != nil {
		return fail(err)
	}
	if err := srv.Run(ctx, &sdk.IOTransport{Reader: io.NopCloser(stdin), Writer: nopWriteCloser{stdout}}); err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
		return fail(err)
	}
	return 0
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func (c config) installPlatform(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer, rs []model.Resource) int {
	full, err := c.platformDDL(rs, true)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 1
	}
	ddl := func(installed ...string) (string, error) {
		if len(installed) == 0 {
			return full, nil
		}
		return c.platformDDL(rs, true, installed...)
	}
	audit := slices.ContainsFunc(rs, func(r model.Resource) bool { return r.Plural == "audits" })
	err = duties.Install(ctx, getenv, ddl, audit, len(c.handlers) > 0)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", duties.Error(err))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "z0: protected database")
	return 0
}

func (c config) lintFiles(ctx context.Context, cfg migrate.Config, rs []model.Resource, last uint64, stdout, stderr io.Writer) int {
	cfg.Modules = map[string][]model.Column{}
	for _, s := range slices.Concat(c.fixed, c.grown) {
		r, _, _ := resourceOf(s)
		if !r.Unstored && !r.ReadOnly {
			cfg.Modules[r.Plural] = slices.DeleteFunc(r.Columns(), func(col model.Column) bool {
				return col.Name == "version" || col.Name == "updated_at" || col.Name == "updated_by"
			})
		}
	}
	if model.HasFile(rs) {
		for _, t := range []model.Table{model.FilesTable, model.FileChunksTable} {
			cfg.Modules[t.Name] = t.Columns
		}
	}
	ds, err := migrate.Lint(ctx, cfg, int(last)) // #nosec G115 -- 31 bits
	for _, d := range ds {
		_, _ = fmt.Fprintf(stdout, "%s:%d %s %s\n", d.File, d.Line, d.Code, d.Text)
	}
	_, _ = fmt.Fprintln(stdout, "z0: lint does not read a DO block or a function body.")
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 1
	}
	if len(ds) > 0 && ds[0].Code == migrate.ControlCode { // these come alone
		_, _ = fmt.Fprintln(stderr, "z0:", migrate.WayOut, "Nothing else was looked at in any file: ask again when these are gone.")
	}
	if slices.ContainsFunc(ds, func(d migrate.Diagnostic) bool { return d.Code != migrate.DataNote }) {
		return 1
	}
	return 0
}

func hashFiles(dir string, stdout, stderr io.Writer) int {
	if err := migrate.Hash(dir); err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "atlas.sum: written")
	return 0
}
