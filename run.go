// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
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
	noMCP      bool
	pool       *pgxpool.Pool
	memory     bool
	handler    func(context.Context, Event) error
	tune       func(*outbox.Runner) // a test sets the lease and the clock of the runner
}

// extra is the tables beyond the resources': the outbox, when a handler is registered.
func (c config) extra() []model.Table {
	if c.handler == nil {
		return nil
	}
	return []model.Table{model.OutboxTable}
}

// WithBasePath says the service is reached under path, such as "/api", when a reverse proxy removes it before the request arrives.
func WithBasePath(path string) Option { return func(c *config) { c.basePath = path } }

// WithoutExplorer leaves out the page at /_explorer, which draws the links, fields and controls of what it opens.
func WithoutExplorer() Option { return func(c *config) { c.noExplorer = true } }

// WithoutMCP leaves out /mcp, the MCP server that lets an AI agent open and run what the API offers; it is on by default.
// There is no authentication yet, so /mcp has the same exposure as the API.
func WithoutMCP() Option { return func(c *config) { c.noMCP = true } }

// WithHandler makes every successful write leave an [Event] in the outbox, in the transaction of the write, and delivers each
// to h from the running App (see [New], [Run]) at least once: h must do its effect once per [Event.ID]. Without it nothing changes:
// no table, no message, no runner. With it the database needs the table z0_outbox, which the output of ddl and migrate diff then
// hold (docs/outbox.md).
func WithHandler(h func(ctx context.Context, e Event) error) Option {
	return func(c *config) { c.handler = h }
}

// Run is the program of the application: it runs the command of os.Args over schemas, the explicit list of the schema
// types such as schema.All, and exits with 0 when it went well, 1 when it could not do the work (a database that does not
// answer, a start check that failed; also when migrate lint or check found something), 2 when the command line or the
// environment is wrong (an unknown command or flag, a variable with a bad value, two variables in conflict).
//
// The commands are serve (the default; it answers until SIGINT or SIGTERM), ddl, mcp (MCP on stdin and stdout against
// the same service, with the same environment) and migrate diff|lint|check.
//
// The environment says where the records are kept: DATABASE_URL is a PostgreSQL whose tables the team made from the
// output of ddl, Z0_STORE=memory keeps them in memory (never because DATABASE_URL is missing; both set is refused).
// PORT says the port of localhost (localhost:8080 when it is not set); Z0_LISTEN=host:port binds as given (":8080" is every interface,
// and says on stderr that nobody is authenticated; PORT with it is exit 2); Z0_SCHEMA_CHECK=warn lets serve start on a database that
// differs from the declarations (but not on one that lacks a unique index); Z0_DEV_DATABASE_URL is the scratch database migrate replays the migrations on.
func Run(schemas []Interface, opts ...Option) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr, schemas, opts...)
	stop()
	os.Exit(code)
}

const usage = `usage: <app> [serve]                 serve the API (the default)
       <app> mcp                     serve MCP on stdin and stdout
       <app> ddl                     print the DDL of the tables
       <app> migrate diff NAME       write the migration that reaches the declarations
       <app> migrate lint            analyze the migrations
       <app> migrate check           fail when the migrations do not reach the declarations
migrate takes -dir (default z0/migrations) and the scratch database Z0_DEV_DATABASE_URL.
`

func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, schemas []Interface, opts ...Option) int {
	cmd, rest := "serve", args
	if len(args) > 0 {
		cmd, rest = args[0], args[1:]
	}
	switch cmd {
	case "serve", "ddl", "mcp":
		f := flagSet(cmd, stderr)
		if f.Parse(rest) != nil || f.NArg() != 0 {
			return usageError(stderr)
		}
	case "migrate":
		return migrateCommand(ctx, rest, getenv, stdout, stderr, schemas, newConfig(opts))
	default:
		_, _ = fmt.Fprintf(stderr, "z0: unknown command %q\n", cmd)
		return usageError(stderr)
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

func usageError(stderr io.Writer) int {
	_, _ = io.WriteString(stderr, usage)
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
	mux.Handle("/mcp", sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true}))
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
	if c.handler != nil {
		ropts = append(ropts, rest.WithOutbox())
	}
	if !c.noExplorer {
		ropts = append(ropts, rest.WithPage("service-doc", "GET /_explorer", explorer.Page))
	}
	spec, err := rest.OpenAPI(rs, rest.WithBasePath(c.basePath))
	if err != nil {
		return nil, err
	}
	ropts = append(ropts, rest.WithPage("service-desc", "GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(spec)
	}))
	return rest.Handler(rs, store, ropts...)
}
