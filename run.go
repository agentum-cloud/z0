// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/agentum-cloud/z0/internal/explorer"
	"github.com/agentum-cloud/z0/internal/mcp"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/jackc/pgx/v5/pgxpool"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Option changes what [Run] serves.
type Option func(*config)

type config struct {
	basePath   string
	noExplorer bool
	requestID  bool // WithRequestIDHeader
	noMCP      bool
	pool       *pgxpool.Pool
	memory     bool
	mw         []func(http.Handler) http.Handler // WithMiddleware, first given first; a nil one is refused by openStore
	handlers   []Handler                         // WithHandler, in the order given; checked by openStore
	tune       func(*outbox.Runner)              // a test sets the lease and the clock of the runner
	auth       *authConfig                       // WithAuth; checked by openStore
	auths      int                               // how many WithAuth options were given: more than one is refused
	public     map[string]http.Handler           // WithPublic: exact path to handler
	publicErr  error                             // a WithPublic handler or path that is refused, reported by newApp
	docs       []rest.Docs                       // WithDocs: fragments of the OpenAPI document
	docsErrs   []error                           // a WithDocs fragment that is refused
	anon       bool                              // WithAnonymous
}

// extra is the tables beyond the resources': the outbox, when a handler is registered.
func (c config) extra() []model.Table {
	if len(c.handlers) == 0 {
		return nil
	}
	return []model.Table{model.OutboxTable}
}

// Handler is one reaction to the writes of an app, given to [WithHandler] (Experimental). Fields may be added: build it with field names.
type Handler struct {
	// Name identifies the handler: required, unique among the handlers of the app, and of the form [a-z][a-z0-9_]* with at most 40
	// characters. It is in the log line of a failing delivery, and it is the <Name> of a step key, Event.ID:<Name>:<step>.
	Name string
	// Func is called once per [Event] of Resources, at least once: see [WithHandler]. A nil Func is refused.
	Func func(ctx context.Context, api http.Handler, e Event) error
	// Resources are the resources whose writes this handler is for; every resource when empty.
	Resources []string
}

var handlerName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// handlerFault is why the handlers are refused, nil when none is: a nil Func, a Name that is not allowed or is used twice.
func (c config) handlerFault() error {
	seen := map[string]bool{}
	for i, h := range c.handlers {
		switch {
		case h.Func == nil:
			who := fmt.Sprintf("handler %d", i+1)
			if h.Name != "" {
				who = fmt.Sprintf("handler %q", h.Name)
			}
			return fmt.Errorf("WithHandler is given a nil Func (%s)", who)
		case h.Name == "":
			return fmt.Errorf("WithHandler: the Name of handler %d is required", i+1)
		case !handlerName.MatchString(h.Name):
			return fmt.Errorf("WithHandler: the Name %q of handler %d must match [a-z][a-z0-9_]* and have at most 40 characters", h.Name, i+1)
		case seen[h.Name]:
			return fmt.Errorf("WithHandler: the Name %q is given to two handlers", h.Name)
		}
		seen[h.Name] = true
	}
	return nil
}

// handlerFor is the resources whose writes leave an event: every one when a handler is for every one, else the names of all.
func (c config) handlerFor() []string {
	var all []string
	for _, h := range c.handlers {
		if len(h.Resources) == 0 {
			return nil
		}
		all = append(all, h.Resources...)
	}
	return all
}

// WithBasePath says the service is reached under path, such as "/api", when a reverse proxy removes it before the request arrives.
func WithBasePath(path string) Option { return func(c *config) { c.basePath = path } }

// WithRequestIDHeader makes the API take the id of a request from its X-Request-Id header when that is a UUID version 4 in lower
// case, for a service behind a proxy that sets it; any other value is dropped, never logged, and replaced. Without it every request
// gets an id of the API's own. Either way the id is [Request].ID, [Event].RequestID of what the request wrote and the X-Request-Id
// header of the answer (of an Idempotency-Key replay: the id of the request that made the answer).
func WithRequestIDHeader() Option { return func(c *config) { c.requestID = true } }

// WithoutExplorer leaves out the page at /_explorer, which draws the links, fields and controls of what it opens.
func WithoutExplorer() Option { return func(c *config) { c.noExplorer = true } }

// WithoutMCP leaves out /mcp, the MCP server that lets an AI agent open and run what the API offers; it is on by default.
// There is no authentication yet, so /mcp has the same exposure as the API.
func WithoutMCP() Option { return func(c *config) { c.noMCP = true } }

// WithHandler makes every successful write of h.Resources (of every resource when none is named) leave an [Event] in the
// outbox, in the transaction of the write, and delivers each to h from the running App (see [New], [Run]) at least once: h must do
// each step of its effect once per [Event.ID], under its own key (Event.ID:<h.Name>:<step>). A name that is no resource of the app is refused, by [New] and by [Run] (exit 2). Without it nothing
// changes: no table, no message, no runner. With it the database needs the table z0_outbox, which the output of ddl and migrate diff
// then hold (docs/outbox.md).
//
// api is the handler of the App's own API, without the Host check, the deadline and the [WithMiddleware] functions of requests from
// outside. h writes back through it as a request like any other, as an actor it picks with [WithActor] (the anonymous actor else),
// and the policy decides what that actor may do; h has no standing of its own. Give the write-back the Idempotency-Key of its step,
// Event.ID:<h.Name>:<step>: then it is made once however often the event is delivered.
//
// WithHandler may be given several times, so that several modules each react to a write. An event goes to every handler whose resources
// include its own, one after another in the order given, with the same [Event]. It is delivered when all of them return nil. When
// one fails (an error, a panic) the others still run, and the event is delivered again to all of them, so every handler must do each step of its
// effect once per event. A handler keys each step it writes back or sends by [Event.ID], the Name of its [Handler] and the step ("<Event.ID>:<Name>:<step>"), or
// two handlers that write back for one event would collide on the Idempotency-Key. A nil Func, a Name that is empty, not of the form [a-z][a-z0-9_]* with at most 40 characters, or given to two handlers is refused, by [New] and by [Run] (exit 2); the Name is in the log line of a failing delivery.
func WithHandler(h Handler) Option {
	return func(c *config) { c.handlers = append(c.handlers, h) }
}

// WithMiddleware wraps every path of the service (the API, /openapi.json, the explorer, /mcp and /healthz) in mw, after the 30 second
// deadline and the Host and Origin check, so a request of a foreign Host never reaches it. Given several, the first given is the
// outermost. The routes of [WithPublic] are wrapped too, by the same functions, and a middleware there sees no Authorization header
// and no [Principal] (an actor a handler in front of the App set is still there). The in-process hop of /mcp to the API does
// not run it again; the actor it set with [WithActor] still arrives.
// A Cache-Control it sets before the answer of a record is kept: z0 sets its own ("private, no-cache") only when there is none.
func WithMiddleware(mw func(http.Handler) http.Handler) Option {
	return func(c *config) { c.mw = append(c.mw, mw) }
}

// WithPublic serves h at each of paths, exactly (no prefix, no cleaning: "/auth/token/" and "//auth/token" are other paths) and with no
// token, so a module can offer the routes that are called before there is a token, such as a login. The request runs inside the Host
// and Origin check and the 30 second deadline and inside the [WithMiddleware] functions, but outside [WithAuth]: the middleware and h
// see no Authorization header and no [Principal] (z0 removes an Authorization header and an actor a middleware adds, before h), as at /healthz. Without WithAuth it is a mounted route. A path must start with "/", must not be "/", must be clean (path.Clean leaves it as it is, and no ?, # or %,
// so it can match) and must not begin with a resource's plural or a name of z0 (openapi.json, mcp, batch, healthz, _explorer,
// .well-known); a path given twice, a nil h or no path is refused by [New], [Run] and the mcp command (exit 2). z0 puts no limit on the
// size of the body of a public request (only the 30 second deadline bounds the read): h should use [http.MaxBytesReader].
func WithPublic(h http.Handler, paths ...string) Option {
	return func(c *config) {
		if c.public == nil {
			c.public = map[string]http.Handler{}
		}
		if h == nil || len(paths) == 0 {
			c.publicErr = errors.Join(c.publicErr, errors.New("WithPublic needs a handler and at least one path"))
		}
		for _, p := range paths {
			if _, twice := c.public[p]; twice {
				c.publicErr = errors.Join(c.publicErr, fmt.Errorf("WithPublic: %q is given twice", p))
			}
			c.public[p] = h
		}
	}
}

// WithDocs describes in /openapi.json the routes a module serves with [WithPublic], so a client generated from the document and an AI
// agent see them. fragment is OpenAPI 3.1 JSON, {"paths": {...}, "components": {"schemas": {...}}, "tags": [...]}, every member
// optional and no other allowed; z0 merges it into the document it makes, and the document without any fragment does not change. Only
// public routes are described: every path must be exactly a path given to WithPublic, so a module cannot redefine a resource or invent a
// protected route. An operation states security: [] (z0 adds it when absent, so the route does not inherit the bearer requirement of the
// document; any other requirement is refused). The only $ref allowed are #/components/schemas/<name>, of a schema of the fragment or one
// z0 generates. A path or a schema name that z0 generates or that is given twice, a fragment that is not valid JSON or has another
// member, and a path that is no WithPublic path are refused by [New], [Run] and the mcp command (exit 2), with a text that does not
// depend on the order of the options. The entry document and /mcp are not changed: an agent follows the links of the resources.
func WithDocs(fragment []byte) Option {
	return func(c *config) {
		d, err := rest.ParseDocs(fragment)
		if err != nil {
			c.docsErrs = append(c.docsErrs, err)
			return
		}
		c.docs = append(c.docs, d)
	}
}

// docsFault is the declaration error of the WithDocs fragments against the WithPublic paths and the document of rs, nil when none.
func (c config) docsFault(rs []model.Resource) error {
	if len(c.docs) == 0 && len(c.docsErrs) == 0 {
		return nil
	}
	errs := slices.Clone(c.docsErrs)
	for _, d := range c.docs {
		for p := range d.Paths {
			if _, ok := c.public[p]; !ok {
				errs = append(errs, fmt.Errorf("WithDocs: path %q is not a path given to WithPublic: only public routes are described", p))
			}
		}
	}
	if len(errs) == 0 {
		var err error
		if len(c.handlers) > 0 {
			if rs, err = model.EnableOutbox(rs, c.handlerFor()); err != nil {
				return err
			}
		}
		_, err = rest.OpenAPI(rs, c.specOptions()...)
		return err
	}
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return errors.Join(errs...)
}

// specOptions are the options of the OpenAPI document of the service.
func (c config) specOptions() []rest.Option {
	o := []rest.Option{rest.WithBasePath(c.basePath)}
	if c.auth != nil {
		o = append(o, rest.WithBearer())
	}
	for _, d := range c.docs {
		o = append(o, rest.WithDocs(d))
	}
	return o
}

// publicFault is the declaration error of the WithPublic paths against the resources rs, nil when there is none.
func (c config) publicFault(rs []model.Resource) error {
	taken := map[string]bool{"openapi.json": true, "mcp": true, "batch": true, "healthz": true, "_explorer": true, ".well-known": true}
	for _, r := range rs {
		taken[r.Plural] = true
	}
	err := c.publicErr
	for _, p := range slices.Sorted(maps.Keys(c.public)) {
		first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		if !strings.HasPrefix(p, "/") || p == "/" || taken[first] || path.Clean(p) != p || strings.ContainsAny(p, "?#%") {
			err = errors.Join(err, fmt.Errorf("WithPublic: %q is not a path a module may take: it must start with /, be a clean path with no ?, # or %%, and not be / or begin with a resource or a name of z0", p))
		}
	}
	return err
}

// Run is the program of the application: it runs the command of os.Args over schemas, the explicit list of the schema
// types such as schema.All, and exits with 0 when it went well (help, -h and --help print the usage on stdout and exit 0), 1 when it failed on
// contact (a database that does not answer, a start check that failed), a declaration error, or found something (migrate lint or check), 2 when it was refused
// before any contact because the command line or the environment is wrong (an unknown command or flag, a variable with a bad value,
// two variables in conflict).
//
// The commands are serve (the default; it answers until SIGINT or SIGTERM), ddl, mcp (MCP on stdin and stdout against
// the same service, with the same environment), migrate diff NAME, migrate lint, migrate check and migrate hash.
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
		ddl, err := migrate.DDL(rs, newConfig(opts).extra()...)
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

func newConfig(opts []Option) config {
	var c config
	for _, o := range opts {
		o(&c)
	}
	return c
}

// newHandler serves the API (see newAPI) and, unless WithoutMCP says not, the MCP server at /mcp. The MCP server reaches the API
// itself, in this process, never through /mcp, and /mcp is no resource of the API. /mcp keeps no session (the two tools need no stream),
// so a GET of it answers 405. The SDK's own Host check of /mcp is off: newApp puts rest.Guard in front of every path, with the same
// rule and the names of Z0_ALLOWED_HOSTS, which the SDK would refuse.
func newHandler(rs []model.Resource, store model.Store, c config) (http.Handler, error) {
	api, err := newAPI(rs, store, c)
	if err != nil || c.noMCP {
		return api, err
	}
	srv, err := newMCP(api, c)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	// Vary: the SDK answers 400 unless Accept lists both application/json and text/event-stream, so the answer of /mcp depends on Accept.
	// The other answers outside the router do not: the refusals of the Host and Origin check (rest.Guard) and of the authentication
	// pipeline, and the metadata documents, are the same whatever Accept says, so they carry no Vary (RFC 9110 12.5.5).
	mcpHandler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept")
		mcpHandler.ServeHTTP(w, r)
	}))
	mux.Handle("/", api)
	return mux, nil
}

// newMCP makes the MCP server over api, the handler a reverse proxy at the base path would call.
func newMCP(api http.Handler, c config) (*sdk.Server, error) {
	return mcp.New(mcp.InProcessURL+strings.TrimRight(c.basePath, "/")+"/", mcp.InProcess(api))
}

// newAPI serves the resources over store, and their OpenAPI document at /openapi.json.
func newAPI(rs []model.Resource, store model.Store, c config) (http.Handler, error) {
	ropts := []rest.Option{rest.WithBasePath(c.basePath)}
	if c.requestID {
		ropts = append(ropts, rest.WithRequestIDHeader())
	}
	if len(c.handlers) > 0 {
		var err error
		if rs, err = model.EnableOutbox(rs, c.handlerFor()); err != nil {
			return nil, err
		}
	}
	if !c.noExplorer {
		page := explorer.Page
		if c.auth != nil {
			page = explorer.AuthPage
		}
		ropts = append(ropts, rest.WithPage("service-doc", "GET /_explorer", page))
	}
	spec, err := rest.OpenAPI(rs, c.specOptions()...)
	if err != nil {
		return nil, err
	}
	ropts = append(ropts, rest.WithPage("service-desc", "GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(spec)
	}))
	return rest.Handler(rs, store, ropts...)
}
