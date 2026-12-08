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
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Run is the program of the application: it runs the command of os.Args over schemas, the explicit list of the schema
// types such as schema.All, and exits with 0 when it went well (help, -h and --help print the usage on stdout and exit 0), 1 when it failed on
// contact (a database that does not answer, a start check that failed), a declaration error, or found something (migrate lint or check), 2 when it was refused
// before any contact because the command line or the environment is wrong (an unknown command or flag, a variable with a bad value,
// two variables in conflict).
//
// The commands are serve (the default; it answers until SIGINT or SIGTERM), ddl, mcp (MCP on stdin and stdout against
// the same service, with the same environment), migrate diff NAME, migrate down NAME, migrate lint, migrate check, migrate hash, settings force KEY VALUE, policy force-activate VERSION and init --owner OWNER
// (the first decision tables for OWNER, an id or what [WithOwnerLookup] turns into one, before anyone has a table in force).
//
// The environment says where the records are kept: DATABASE_URL is a PostgreSQL whose tables the team made from the
// output of ddl, Z0_STORE=memory keeps them in memory (never because DATABASE_URL is missing; both set is refused).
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
	if cmd == "settings" {
		return settingsCommand(ctx, rest, getenv, stdin, stdout, stderr, schemas, newConfig(opts))
	}
	if cmd == "policy" {
		return policyCommand(ctx, rest, getenv, stdout, stderr, schemas, newConfig(opts))
	}
	if cmd == "init" {
		return initCommand(ctx, rest, getenv, stdout, stderr, schemas, newConfig(opts))
	}
	if !known(cmd) {
		_, _ = fmt.Fprintf(stderr, "z0: unknown command %q\n", cmd)
		return usageError(stderr)
	}
	if code, done := parseFlags(flagSet(cmd, stderr), rest, 0, stdout, stderr); done {
		return code
	}
	rs, err := resources(schemas)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	if cmd == "ddl" {
		c := newConfig(opts)
		rs, err := c.check(rs)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return exitCode(err)
		}
		ddl, err := migrate.DDL(rs, c.extra(rs)...)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		_, _ = io.WriteString(stdout, ddl)
		return 0
	}
	if cmd == "mcp" {
		return mcpCommand(ctx, rs, getenv, stdin, stdout, stderr, newConfig(opts))
	}
	if cmd != "serve" {
		return usageError(stderr)
	}
	return serve(ctx, rs, getenv, stdout, stderr, newConfig(opts))
}

func flagSet(name string, stderr io.Writer) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() {}
	return f
}

// setupError is an error of the command line or the environment, not of the work: the exit code is 2.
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
	addr, err := bindAddr(getenv)
	if err != nil {
		return fail(exitCode(err), err)
	}
	if getenv("Z0_LISTEN") != "" && getenv("PORT") != "" {
		_, _ = fmt.Fprintln(stderr, "z0: Z0_LISTEN and PORT are both set: using Z0_LISTEN")
	}
	ack := getenv("Z0_ALLOW_NO_SIGN_IN")
	if ack != "" && ack != "1" {
		return fail(2, fmt.Sprintf("%s=%q: the only value is 1", allowNoSignIn, ack))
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
	readTimeout    = 30 * time.Second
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

// commands is the one list of the commands of Run: usage is printed from it, and a test holds the README table and the doc comment
// of Run to it. use is how the command is written; does what it does.
//
// testglobal:serial two tests replace the table to see that a row with no dispatch is refused; run, known and usage read it on the goroutine
// that calls them, which the test waits for, and no goroutine of an app reads it.
var commands = []struct{ use, does string }{
	{"[serve]", "serve the API (the default)"},
	{"mcp", "serve MCP on stdin and stdout"},
	{"ddl", "print the DDL of the tables"},
	{"migrate diff NAME", "write the migration that reaches the declarations"},
	{"migrate down NAME", "write the SQL that goes back over the last migrations (-n N, -allow-destructive), never applied"},
	{"migrate lint", "analyze the migrations"},
	{"migrate check", "fail when the migrations do not reach the declarations"},
	{"migrate hash", "write atlas.sum for the migration files, after one was added by hand"},
	{"settings force KEY VALUE", "set one setting as the operator, audited (-reason TEXT is required; VALUE - reads stdin)"},
	{"policy force-activate VERSION", "put a checked or retired policy version in force as the operator, audited (-reason TEXT is required)"},
	{"init --owner OWNER", "put the first decision tables in force for the owner, an email address or an id, audited; refused when one is in force"},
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
	)
	if sub == "diff" || sub == "down" {
		want = 1
	}
	if sub == "down" {
		undo = f.Int("n", 1, "")
		allow = f.Bool("allow-destructive", false, "")
	}
	if code, done := parseFlags(f, args[1:], want, stdout, stderr); done {
		return code
	}
	if sub == "hash" { // reads and writes the directory only: no declarations, no database
		if err := migrate.Hash(*dir); err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, "atlas.sum: written")
		return 0
	}
	rs, err := resources(schemas)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	rs, err = c.check(rs)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	url := getenv("Z0_DEV_DATABASE_URL")
	if url == "" {
		_, _ = fmt.Fprintln(stderr, "z0: Z0_DEV_DATABASE_URL is not set: migrate replays the migrations on a scratch database and wipes it, so it is never DATABASE_URL")
		return 2
	}
	if _, err := pgx.ParseConfig(url); err != nil {
		_, _ = fmt.Fprintln(stderr, "z0: Z0_DEV_DATABASE_URL:", err)
		return 2
	}
	cfg := migrate.Config{Dir: *dir, DevURL: url}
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
		ds, err := migrate.Lint(ctx, cfg, 0)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "z0:", err)
			return 1
		}
		for _, d := range ds {
			_, _ = fmt.Fprintf(stdout, "%s:%d %s %s\n", d.File, d.Line, d.Code, d.Text)
		}
		if len(ds) > 0 {
			return 1
		}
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

// initCommand runs `init --owner OWNER`: the first decision tables for the owner, put in force as the operator, outside the API (no token,
// rule or hook applies; whoever runs the binary with the database credentials is the operator), through the seed path of the start
// (the judge's Init), with one row of z0_operator_log. OWNER is an id as given, or what [WithOwnerLookup] makes of it (an email address:
// the verified user, made when there is none). The refusal comes first: a table of the three decision resources in force exits 1 before the
// lookup runs, so no user is made for a refused command. Nothing is written for a wrong setup (exit 2).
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
	rs, err := resources(schemas)
	if err == nil {
		rs, err = c.check(rs)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return exitCode(err)
	}
	rs = c.judged(rs)
	switch {
	case who == "" || len(who) > maxOwner || !utf8.ValidString(who) || strings.ContainsRune(who, 0):
		return fail(2, fmt.Sprintf("--owner is required: an email address or an id of 1 to %d bytes of text", maxOwner))
	case !c.decisions.Tables:
		return fail(2, "the app wires no decision tables (z0.WithDecisionTables)")
	case c.memory || getenv("Z0_STORE") != "":
		return fail(2, "a memory store ends with its process: set DATABASE_URL")
	}
	store, closeStore, err := openStore(ctx, rs, getenv, stderr, c)
	if err != nil {
		return fail(exitCode(err), err)
	}
	defer closeStore()
	wctx := model.WithRequestID(model.WithAt(ctx), model.NewID())
	if err := store.Do(wctx, c.judge.CanInit); err != nil {
		return fail(1, err)
	}
	id, created := who, false
	if c.ownerLookup != nil {
		lctx, cancel := context.WithTimeout(ctx, requestTimeout)
		id, created, err = c.ownerLookup(lctx, who)
		cancel()
		if err == nil && id == "" {
			err = errors.New("the lookup of the owner answered no id")
		}
		if err != nil {
			return fail(1, err)
		}
	}
	var digest string
	if err := store.Do(wctx, func(tx model.Tx) (err error) { digest, err = c.judge.Init(wctx, tx, id); return err }); err != nil {
		return fail(1, err)
	}
	made := ""
	if created {
		made = " (created)"
	}
	_, _ = fmt.Fprintf(stdout, "z0: init: owner: %s%s, the first decision tables are in force (now %s), logged in %s\n", id, made, short(digest), databaseOf(getenv("DATABASE_URL")))
	return 0
}

// mcpCommand serves MCP on stdin and stdout against the service serve would run: the same store, the same check at start, and logs on stderr only.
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
	api := app.h
	if app.snap != nil { // the stdio surface has no App.ServeHTTP: its requests carry the settings of the app here
		inner := api
		api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inner.ServeHTTP(w, r.WithContext(app.carry(r.Context())))
		})
	}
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
			inner.ServeHTTP(w, r.WithContext(WithActor(r.Context(), id)))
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
