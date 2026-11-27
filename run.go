package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/agentum-cloud/z0/internal/explorer"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// Option changes what [Run] serves.
type Option func(*config)

type config struct {
	basePath   string
	noExplorer bool
}

// WithBasePath says the service is reached under path, such as "/api", when a reverse proxy removes it before the request arrives.
func WithBasePath(path string) Option { return func(c *config) { c.basePath = path } }

// WithoutExplorer leaves out the page at /_explorer, which draws the links, fields and controls of what it opens.
func WithoutExplorer() Option { return func(c *config) { c.noExplorer = true } }

// Run serves the API of schemas and exits the program: 0 after a clean shutdown (SIGINT or SIGTERM), 1 when it cannot start,
// 2 for a command it does not know. schemas is the explicit list of the schema types, such as schema.All. The environment says
// where the records are kept: Z0_STORE=memory keeps them in memory, and PORT says the port (localhost:8080 when it is not set).
func Run(schemas []any, opts ...Option) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr, schemas, opts...)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, schemas []any, opts ...Option) int {
	if len(args) > 1 || len(args) == 1 && args[0] != "serve" {
		_, _ = fmt.Fprintf(stderr, "z0: unknown command %q\nusage: serve (the default)\n", args[0])
		return 2
	}
	rs, err := resources(schemas)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	if getenv("Z0_STORE") != "memory" {
		_, _ = fmt.Fprintln(stderr, "z0: no store: set Z0_STORE=memory to keep the records in memory")
		return 1
	}
	h, err := newHandler(rs, memstore.New(rs...), newConfig(opts))
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 1
	}
	addr := "localhost:8080"
	if p := getenv("PORT"); p != "" {
		addr = ":" + p
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 1
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	_, _ = fmt.Fprintf(stdout, "z0: serving on http://%s\n", ln.Addr())
	select {
	case err = <-done:
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 1
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_, _ = fmt.Fprintln(stderr, "z0: shutdown:", err)
		return 1
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		_, _ = fmt.Fprintln(stderr, "z0:", err)
		return 1
	}
	return 0
}

func newConfig(opts []Option) config {
	var c config
	for _, o := range opts {
		o(&c)
	}
	return c
}

// newHandler serves the resources over store, and their OpenAPI document at /openapi.json.
func newHandler(rs []model.Resource, store model.Store, c config) (http.Handler, error) {
	ropts := []rest.Option{rest.WithBasePath(c.basePath)}
	if !c.noExplorer {
		ropts = append(ropts, rest.WithPage("GET /_explorer", explorer.Page))
	}
	api, err := rest.Handler(rs, store, ropts...)
	if err != nil {
		return nil, err
	}
	spec, err := rest.OpenAPI(rs, rest.WithBasePath(c.basePath))
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/", api)
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(spec)
	})
	return mux, nil
}
