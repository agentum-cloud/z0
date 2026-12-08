// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/explorer"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/mcp"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// App is the service of a set of schemas: the API, /openapi.json, the explorer and /mcp (unless [WithoutMCP]) behind one
// [http.Handler]. [Run] makes one and listens; an application that has its own server, router or authentication makes one with
// [New] and mounts it. Call [App.Close] when done.
type App struct {
	h            http.Handler
	store        model.Store // what serve asks the rules through at start
	closeStore   func()
	stopPurge    context.CancelFunc
	stopOutbox   func()
	stopSettings func() // stops the poll of the settings resource
	purged       chan struct{}
	swept        chan struct{} // closed when the file sweep has stopped
	closed       sync.Once
	timeout      time.Duration             // the deadline of the context of a request
	snap         *settingSnap              // the settings of the app, nil when it registers none
	peers        map[string]model.Resource // the resources as the engine serves them, for Allowed
	flow         *flowEngine               // the driver of the flow runs, nil where no permission table is wired
	engineAPI    http.Handler              // the api of its handler: what starts a run
	modules      map[string]*moduleMark    // WithModule: the handles AsModule accepts, by name
}

// carry is ctx with the settings of the app: every path that runs code of the app (the token verifier, the middleware, a public handler,
// the API and what it calls, the explorer, MCP over HTTP) starts from a context made here, from App.ServeHTTP or the stdio server.
func (a *App) carry(ctx context.Context) context.Context {
	ctx = context.WithValue(model.WithAsker(ctx, a.ask), appKey{}, a)
	if a.snap == nil {
		return ctx
	}
	return withSettings(ctx, a.snap)
}

// New validates the schemas, opens the store and returns the service. The schemas are the generated list (schema.All), or the
// types by hand. The store is the one [WithPool] or [InMemory] names, else the one the environment names: DATABASE_URL, or
// Z0_STORE=memory. New checks a database against the declarations, as Run does at start, and listens on nothing.
//
// A request has no actor unless a handler before the App gives its context one with [WithActor]; the actor fills created_by and
// updated_by, and owns the Idempotency-Keys of its requests. There is no authentication in z0 itself, so whoever reaches the App can
// read and delete every record. A request has 30 seconds to be answered: that is the deadline of its context, so a statement that runs
// longer is cancelled on the server. Every request must carry a Host that is an IP address, localhost or a name of Z0_ALLOWED_HOSTS (a
// comma list; the public name of a deployment behind a proxy goes there), else it is refused with 403 invalid_host.
func New(schemas []Interface, opts ...Option) (*App, error) {
	rs, err := resources(schemas)
	if err != nil {
		return nil, err
	}
	return newApp(context.Background(), rs, os.Getenv, os.Stderr, newConfig(opts))
}

// publicMark is in the context of a request to a WithPublic path while it runs through the middleware functions. Its value is the
// Authorization header the client sent, kept for the handler of a WithPublicAuthorization path and empty for every other.
type publicMark struct{}

func newApp(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (*App, error) {
	hosts, err := allowedHosts(getenv("Z0_ALLOWED_HOSTS"))
	if err != nil {
		return nil, wrongSetup(err)
	}
	origins, err := trustedOrigins(getenv("Z0_TRUSTED_ORIGINS"))
	if err != nil {
		return nil, wrongSetup(err)
	}
	a, err := assemble(ctx, rs, getenv, stderr, c)
	if err != nil {
		return nil, err
	}
	h := a.h
	mw := h
	var ac authConfig
	if c.auth != nil {
		ac = *c.auth
		ac.anon, ac.scopes, ac.pages = c.anon, c.resScopes, c.pages
		h = authenticate(h, ac, !c.noMCP)
	}
	if c.auth != nil && len(c.cross) > 0 { // a preflight carries no token: it passes, with no principal, to what serves the path
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c.cross[r.URL.Path] && r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				mw.ServeHTTP(w, ac.pass(r, noPrincipal(r.Context()), false))
				return
			}
			inner.ServeHTTP(w, r)
		})
	}
	if len(c.public) > 0 { // outside authenticate: exact path, no token, no actor, like /healthz; inside the one middleware chain
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := c.public[r.URL.Path]; ok {
				var authorization []string
				if c.ownAuth[r.URL.Path] {
					authorization = r.Header.Values("Authorization")
				}
				mw.ServeHTTP(w, stripped(r, noPrincipal(context.WithValue(r.Context(), publicMark{}, authorization))))
				return
			}
			inner.ServeHTTP(w, r)
		})
	}
	a.h = rest.RequestID(rest.Guard(h, hosts, c.cross, origins...), c.requestID)
	return a, nil
}

// assemble builds the service the HTTP surface (newApp) and the stdio surface (mcpCommand) both serve: it checks the options, opens
// the store, builds the API with its MCP server, the public paths and the WithMiddleware chain around them, starts the outbox
// and the purge of the Idempotency-Keys. The App's handler is the chain, so a request of either surface runs the same middleware.
// Only HTTP adds what is of a listener: the Host check, the authentication of a token, the public paths outside the chain, the
// request id; stdio adds its own actor in front. The caller closes the App.
func assemble(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (*App, error) {
	rs, err := c.check(rs)
	if err != nil {
		return nil, err
	}
	for _, w := range model.PartitionWarnings(rs, c.partitionEntitlement()) {
		_, _ = io.WriteString(stderr, "z0: warning: "+w+"\n")
	}
	if !c.decisions.Tables { // no tables wired: every resource is closed
		closedNote(plurals(rs), stderr)
	}
	rs = c.judged(rs)
	rs = c.hideStale(withPathDepth(c.spied(rs)))
	if c.searchFold != nil { // nil leaves each resource the default of the model
		rs = slices.Clone(rs)
		for i := range rs {
			rs[i].Fold = c.searchFold
		}
	}
	ers := rs // the resources with the tables of the handlers, which only the API serves
	if len(c.handlers) > 0 {
		var err error
		if ers, err = model.EnableOutbox(rs, c.outboxHandlers()); err != nil {
			return nil, wrongSetup(err)
		}
	}
	store, closeStore, err := openStore(ctx, rs, getenv, stderr, c)
	if err != nil {
		return nil, err
	}
	if c.decisions.Tables { // the seed, then every resource no table in force rules is closed, whatever its Go Policy
		var names []string
		sctx := model.WithRequestID(model.WithAt(ctx), model.NewID())
		if err := store.Do(sctx, func(tx model.Tx) (err error) { names, err = c.judge.Start(sctx, tx); return err }); err != nil {
			closeStore()
			return nil, err
		}
		var closed []string
		for _, r := range rs {
			if slices.Contains(names, r.Name) {
				closed = append(closed, r.Plural)
			}
		}
		closedNote(strings.Join(closed, ", "), stderr)
	}
	api, err := newHandler(ers, store, c)
	if err != nil {
		closeStore()
		return nil, err
	}
	snap, src, err := settingsOf(ctx, c, store, rs)
	if err != nil {
		closeStore()
		return nil, wrongSetup(err)
	}
	if err := stampRedacted(ctx, c, store, ers, snap); err != nil {
		closeStore()
		return nil, err
	}
	h := api
	if len(c.public) > 0 { // only a request marked by newApp reaches a public handler, whatever path a middleware sets
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if authorization, marked := r.Context().Value(publicMark{}).([]string); !marked {
				api.ServeHTTP(w, r)
			} else if ph, ok := c.public[r.URL.Path]; ok { // the mark is cleared, and the actor a middleware set, and the token it added
				pr := stripped(r, model.WithActor(noPrincipal(context.WithValue(r.Context(), publicMark{}, nil)), model.Actor{}))
				if c.ownAuth[r.URL.Path] && len(authorization) > 0 { // what the client sent, never what a middleware added
					pr.Header["Authorization"] = slices.Clone(authorization)
				}
				ph.ServeHTTP(w, pr)
			} else {
				http.NotFound(w, r)
			}
		})
	}
	if c.pages != nil { // only a request authenticate marked reaches the pages, which run inside the middleware chain
		ph := c.pages.build(pageAPI(api))
		if ph == nil {
			closeStore()
			return nil, wrongSetup(errors.New("WithPages: the function made no handler"))
		}
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, marked := r.Context().Value(pageKey{}).(pageMark); marked {
				ph.ServeHTTP(w, r)
				return
			}
			inner.ServeHTTP(w, r)
		})
	}
	for i := len(c.mw) - 1; i >= 0; i-- {
		h = c.mw[i](h)
	}
	pctx, stop := context.WithCancel(context.Background())
	a := &App{timeout: requestTimeout, h: h, store: store, closeStore: closeStore, stopPurge: stop, purged: make(chan struct{}), snap: snap, peers: peersOf(ers)}
	a.modules = make(map[string]*moduleMark, len(c.modules))
	for _, m := range c.modules {
		a.modules[m.name] = m
	}
	if err := a.start(ctx, c); err != nil { // the rows of the modules and the WithStart functions, before anything serves or delivers
		stop()
		closeStore()
		return nil, err
	}
	a.swept = make(chan struct{})
	if rows, st, ok := filesOf(store, c); ok && model.HasFile(rs) {
		go func() {
			defer close(a.swept)
			sweepFiles(pctx, rows, st, model.MaxFileField(rs), purgeEvery.Get(), stderr)
		}()
	} else {
		close(a.swept)
	}
	if c.flow != nil {
		a.flow, a.engineAPI = c.flow, handlerAPI(api, fl.HandlerName)
	}
	a.stopOutbox = startOutbox(store, api, c, a.carry)
	a.stopSettings = func() {}
	if c.settingsRes != "" && snap != nil {
		a.stopSettings = pollSettings(src, snap)
	}
	go func() { defer close(a.purged); purgeKeys(pctx, store, rs, purgeEvery.Get(), stderr) }()
	return a, nil
}

// peersOf is the resources of an app by name, as the engine serves them (the Peers of each is every resource).
func peersOf(rs []model.Resource) map[string]model.Resource {
	if len(rs) == 0 {
		return nil
	}
	return model.Link(rs)[0].Peers
}

// plainHost says h is made of ASCII letters, digits, - _ and . only (_ because a Docker or Compose service name has one): a host name as the Host header spells it (an IP address is allowed
// without being listed).
func plainHost(h string) bool {
	return strings.Trim(h, "abcdefghijklmnopqrstuvwxyz0123456789-_.") == ""
}

// allowedHosts splits the comma list of Z0_ALLOWED_HOSTS: trimmed, lower case, empty entries dropped. A name is exact, not a pattern: an
// entry that is not made of letters, digits, - _ and . (a wildcard, a port, a URL) is refused, so a list that looked like a pattern never silently allows less.
func allowedHosts(list string) ([]string, error) {
	var hosts []string
	for _, h := range strings.Split(list, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h == "" {
			continue
		} else if !plainHost(h) {
			return nil, fmt.Errorf("Z0_ALLOWED_HOSTS entry %q: a name is exact, only letters, digits, - _ and . (list api.example.com, not *.example.com, api.example.com:8443 or a URL)", h)
		}
		hosts = append(hosts, h)
	}
	return hosts, nil
}

// trustedOrigins splits the comma list of Z0_TRUSTED_ORIGINS, the exact origins (scheme, host and port, nothing else) from which a
// browser may write: the page of a front end on another site. An entry that is not an http or https origin is refused.
func trustedOrigins(list string) ([]string, error) {
	var out []string
	for _, o := range strings.Split(list, ",") {
		if o = strings.TrimSpace(o); o == "" {
			continue
		}
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || o != u.Scheme+"://"+u.Host || !originHost(u) {
			return nil, fmt.Errorf("Z0_TRUSTED_ORIGINS entry %q: an origin is a lower-case scheme, host and optional port (1 to 65535), such as https://app.example.com: no wildcard, path, query or fragment", o)
		}
		out = append(out, o)
	}
	return out, nil
}

// originHost says the host of u is one a browser can send in an Origin: a lower-case name (or an IP in brackets) and, when there is a
// port, a number from 1 to 65535.
func originHost(u *url.URL) bool {
	if u.Host != strings.ToLower(u.Host) || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return u.Hostname() != "" && (strings.Contains(u.Hostname(), ":") || plainHost(u.Hostname()))
}

// ServeHTTP serves every path of the service. A request whose Host is not an IP address, localhost or a name of Z0_ALLOWED_HOSTS (the
// public name of a deployment behind a proxy) is refused with 403 invalid_host (a page of another site can make a browser reach this
// address under its own name), and so is a cross-origin write of a browser (403 invalid_origin).
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if model.IsQuestion(r.Context()) { // before the middleware, which reads the principal of a context: a rule that kept its context cannot act as p
		rest.Authentication(w, http.StatusForbidden, "this context was made to ask a question and cannot act")
		return
	}
	ctx, cancel := context.WithTimeout(a.carry(model.WithInternal(r.Context(), "")), a.timeout) // a mark a kept context carries is not the network's
	defer cancel()
	defer func() { // a WithPublic handler and a middleware run outside the recover of the API: net/http would log the value of their panic, which may be a credential
		if p := recover(); p != nil {
			if e, _ := p.(error); !errors.Is(e, http.ErrAbortHandler) {
				slog.Error("panic in a public handler or a middleware", "type", fmt.Sprintf("%T", p)) // the type, never the value
			}
			panic(http.ErrAbortHandler) // net/http drops the connection and logs nothing
		}
	}()
	a.h.ServeHTTP(w, r.WithContext(ctx))
}

// Close stops what New started, the purge of old Idempotency-Keys and the delivery of a [WithHandler] handler, and closes the
// connection pool New opened; a pool given by [WithPool] stays open. It waits for the purge to stop and for the handler in flight (up
// to 30 seconds, then the message stays claimed until its lease ends), and may be called twice.
func (a *App) Close() {
	a.closed.Do(func() {
		a.stopPurge()
		<-a.purged
		<-a.swept
		a.stopSettings()
		a.stopOutbox()
		a.closeStore()
	})
}

// RefoldSearch writes again the folded text of every record of the resource named (its Go name, "mug" for Mug), of every field that declares
// [FieldBuilder.Search]: the records that hold a folded text already included. Run it once after a change of [WithSearchFold], or of the
// version of golang.org/x/text the default fold comes from, and once every replica runs the release that made the change: until then the
// stored texts are the old ones and a prefix search finds by the old rule. It runs in batches of records, never under a lock on the table, is
// safe to run again and while the app serves (a record written meanwhile is folded by its own write), and does nothing for the in-memory
// store, which keeps no folded text. Experimental.
func (a *App) RefoldSearch(ctx context.Context, resource string) error {
	r, ok := a.peers[resource]
	if !ok {
		return fmt.Errorf("RefoldSearch: no resource %q", resource)
	}
	if !slices.ContainsFunc(r.Fields, func(f model.Field) bool { return f.Search }) {
		return fmt.Errorf("RefoldSearch: the resource %q declares no Search field", resource)
	}
	s, ok := a.store.(interface {
		RefoldFolds(ctx context.Context, resource string) error
	})
	if !ok {
		return nil
	}
	return s.RefoldFolds(ctx, resource)
}

// WithActor returns a context that names who is acting. A handler in front of the [App] that has authenticated the request calls
// it, and passes the request on with the new context. An id that is not valid text (a NUL byte, invalid UTF-8) is refused with
// 400 invalid_header before any rule runs; the id is never changed.
func WithActor(ctx context.Context, id string) context.Context {
	return model.WithActor(ctx, model.Actor{ID: id})
}

type handlerPrincipalKey struct{}

// WithPrincipal returns a context for the request a handler of [WithHandler] sends through its api: the request runs as p (its Actor, Via,
// Scopes and CheckScopes), not as the plain write-back, a service with no actor (Experimental). Its kind is narrowed to [KindService] at most: a handler acting later for
// someone is a service, never a person, so it cannot approve. Its audience is not checked, since the request never left the process. Only
// the api of a handler reads it: the public ServeHTTP of the App ignores it, so no request from the network, and no embedding app that
// passes it, runs as p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, handlerPrincipalKey{}, p)
}

type withoutInternalKey struct{}

// WithoutInternal returns a context for a request through the api of a handler that is NOT the engine's own bookkeeping: its Request has
// neither Internal nor Handler, so a rule judges it as the principal of [WithPrincipal] alone (Experimental). A module sends the effect of a
// step that acts for someone (a flow's call) this way, so that no rule that opens a resource to Internal requests opens it to that step. It can
// only take the mark away: the public ServeHTTP ignores it, and nothing can add the mark.
func WithoutInternal(ctx context.Context) context.Context {
	return context.WithValue(ctx, withoutInternalKey{}, true)
}

// handlerAPI is api as the handler named name gets it: a request through it runs as the Principal of WithPrincipal, kind narrowed to a service,
// when its context carries one, else as the actor of [WithActor], with its kind narrowed to a service too and no token of its own, else as a
// service with no actor, which a row tells by $request.handler (no request is z0 itself). Nothing outside the process can set it. Every request
// through it has Request.Internal set and Request.Handler = name unless [WithoutInternal] was applied, and no other path sets them.
func handlerAPI(api http.Handler, name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if plain, _ := ctx.Value(withoutInternalKey{}).(bool); plain {
			ctx = model.WithInternal(ctx, "") // a mark a kept context may carry
		} else {
			ctx = model.WithInternal(ctx, name) // the one place that sets Request.Internal
		}
		if p, ok := ctx.Value(handlerPrincipalKey{}).(Principal); ok {
			p.Kind = model.NarrowKind(p.Kind, KindService)
			ctx = authConfig{}.into(ctx, p)
		} else if a := model.ActorFrom(ctx); a.ID == "" { // no WithPrincipal and no WithActor: the handler's own write-back
			ctx = model.WithActor(noPrincipal(ctx), model.Actor{Kind: KindService})
		} else { // WithActor, or the context of an authenticated request: a service at most, and no token of that request
			a.Kind, a.Anonymous = model.NarrowKind(a.Kind, KindService), false
			ctx = model.WithActor(noPrincipal(ctx), a)
		}
		api.ServeHTTP(w, r.WithContext(ctx))
	})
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
	mcpHandler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true, JSONResponse: true})
	mux.Handle(mcpPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept")
		ctx, box := mcp.WithStepUp(r.Context())
		mcpHandler.ServeHTTP(&stepUpWriter{ResponseWriter: w, box: box}, r.WithContext(ctx))
	}))
	mux.Handle("/", api)
	return mux, nil
}

// stepUpWriter answers 403 with the challenge of box in place of the 200 of the SDK, whose JSON answer is written only after the tool
// call ended, so the header is still open. Only a single response is lifted: an answer that holds a batch ("[") keeps its 200, since a
// client that stepped up would send again the calls that already wrote.
type stepUpWriter struct {
	http.ResponseWriter
	box  *mcp.StepUp
	sent bool
}

func (w *stepUpWriter) WriteHeader(code int) {
	w.sent = w.sent || code >= 200
	w.ResponseWriter.WriteHeader(code)
}

func (w *stepUpWriter) Write(b []byte) (int, error) {
	if c := w.box.Challenge(); !w.sent && c != "" && len(b) > 0 && b[0] == '{' {
		w.Header().Set("WWW-Authenticate", c)
		w.WriteHeader(http.StatusForbidden)
	}
	w.sent = true
	return w.ResponseWriter.Write(b)
}

// Unwrap lets [http.ResponseController] reach the writer below.
func (w *stepUpWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// mcpPath is where the MCP endpoint is served, and the suffix of its audience and of its metadata document.
const mcpPath = "/mcp"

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
	if model.HasFile(rs) {
		rows, st, ok := filesOf(store, c)
		if !ok {
			return nil, fmt.Errorf("z0: the store cannot keep file rows, and a resource has a File field")
		}
		ropts = append(ropts, rest.WithFiles(st, rows))
	}
	ops, err := operationsOf(rs)
	if err != nil {
		return nil, err
	}
	ropts = append(ropts, rest.WithPage("", "GET /catalogue.json", rest.CataloguePage(rs, ops, func(o Operation) string { return o.Resource })))
	h, err := rest.Handler(rs, store, ropts...)
	if err != nil {
		return nil, err
	}
	return refuseQuestion(h), nil
}

// refuseQuestion stops a request whose context is one z0.Allowed made for a rule: a rule that kept it must not act as the principal of the
// question, through ServeHTTP, a handler's api or the mcp command.
func refuseQuestion(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if model.IsQuestion(r.Context()) {
			rest.Authentication(w, http.StatusForbidden, "this context was made to ask a question and cannot act")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Idempotency-Keys older than rest.KeyTTL are forgotten every purgeEvery by rest.PurgeKeys, or by the function a test stores in purgeStore.
// Both are atomic: the purge of an app another test started goes on reading them.
var (
	purgeEvery = tunable{def: time.Hour}
	purgeStore atomic.Pointer[func(context.Context, model.Store, time.Time) (int, error)]
)

// purgeKeys forgets the Idempotency-Keys older than rest.KeyTTL every period, until ctx ends. A failure is a line on stderr; the next tick tries again.
func purgeKeys(ctx context.Context, s model.Store, rs []model.Resource, period time.Duration, stderr io.Writer) {
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			purge := rest.PurgeKeys
			if f := purgeStore.Load(); f != nil {
				purge = *f
			}
			if _, err := purge(ctx, s, time.Now().Add(-rest.KeyTTL)); err != nil && ctx.Err() == nil {
				_, _ = fmt.Fprintln(stderr, "z0: purging the Idempotency-Keys:", err)
			}
			if _, err := engine.PurgePending(ctx, s, rs, time.Now()); err != nil && ctx.Err() == nil { // the pending keys whose 24 hours passed
				_, _ = fmt.Fprintln(stderr, "z0: purging the pending keys:", err)
			}
		}
	}
}

// filesOf is the rows of the files of store and where their bytes go: the storage of c, else the one of the store.
func filesOf(store model.Store, c config) (model.FileStore, model.Storage, bool) {
	rows, ok := store.(model.FileStore)
	if !ok {
		return nil, nil, false
	}
	if c.storage != nil {
		return rows, c.storage, true
	}
	return rows, rows.DefaultStorage(), true
}

// sweepFiles removes the files nobody holds every period, until ctx ends (every instance runs it: a row is doomed once). A failure is a
// line on stderr; the next tick tries again, and the doomed rows left are tried again with it.
func sweepFiles(ctx context.Context, rows model.FileStore, st model.Storage, maxSize int64, period time.Duration, stderr io.Writer) {
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := model.SweepFiles(ctx, rows, st, time.Now(), maxSize); err != nil && ctx.Err() == nil {
				_, _ = fmt.Fprintln(stderr, "z0: sweeping the files:", err)
			}
		}
	}
}

// openStore returns the store and what closes it. The options name it first: WithPool (the caller's pool, which stays open) or InMemory.
// Else the environment does: DATABASE_URL and Z0_STORE=memory are two answers to one question, and both set, or none, is an error.
// A pool of the options with Z0_STORE set, or both options, is the same error.
func openStore(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (model.Store, func(), error) {
	url, kind := getenv("DATABASE_URL"), getenv("Z0_STORE")
	mode := getenv("Z0_SCHEMA_CHECK")
	switch {
	case mode != "" && mode != "warn":
		return nil, nil, wrongSetup(fmt.Errorf("Z0_SCHEMA_CHECK=%q: only warn is known", mode))
	case c.pool != nil && kind != "":
		return nil, nil, wrongSetup(errors.New("WithPool is given and Z0_STORE is set: choose one"))
	case c.memory:
		return memory(rs), func() {}, nil
	case c.pool != nil:
	case url != "" && kind != "":
		return nil, nil, wrongSetup(errors.New("DATABASE_URL and Z0_STORE are both set: choose one"))
	case kind == "memory":
		return memory(rs), func() {}, nil
	case kind != "":
		return nil, nil, wrongSetup(fmt.Errorf("Z0_STORE=%q: only memory is known", kind))
	case url == "":
		return nil, nil, wrongSetup(errors.New("no store: set DATABASE_URL, or Z0_STORE=memory to keep the records in memory"))
	}
	pool, closePool := c.pool, func() {}
	if pool == nil {
		cfg, err := postgres.Config(url)
		if err != nil {
			return nil, nil, wrongSetup(err)
		}
		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			return nil, nil, err
		}
		closePool = pool.Close
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := pool.Ping(cctx); err != nil {
		closePool()
		return nil, nil, fmt.Errorf("the database does not answer: %w", err)
	}
	if err := checkSchema(cctx, pool, rs, c.extra(rs), mode == "warn", stderr); err != nil {
		closePool()
		return nil, nil, err
	}
	warnUnboundedTimeouts(cctx, pool, stderr)
	s, err := postgres.New(ctx, pool, rs, c.extra(rs)...)
	if err != nil {
		closePool()
		return nil, nil, err
	}
	s.ListTimeout = listTimeout.Get // the context of a request carries the settings of the app
	s.PathDepth = pathDepth.Get
	if err := s.BackfillFolds(ctx); err != nil { // before the first request: a prefix search never misses a row that was there before its column
		closePool()
		return nil, nil, fmt.Errorf("the folded text of the Search fields cannot be filled: %w", err)
	}
	return s, closePool, nil
}

// checkSchema reads the database and compares it to the declarations. What would make a request fail is an error, unless warn says to go on; the rest is a line on stderr.
func checkSchema(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, extra []model.Table, warn bool, stderr io.Writer) error {
	db := stdlib.OpenDBFromPool(pool) // closing db releases its connections; the pool stays open
	defer func() { _ = db.Close() }()
	ds, err := migrate.Drift(ctx, db, rs, extra...)
	if err != nil {
		return fmt.Errorf("the database cannot be checked: %w", err)
	}
	var blocking []string
	for _, d := range ds {
		if d.Kind.Blocking() && (!warn || d.Kind.Unwaivable()) {
			blocking = append(blocking, "  "+d.Text)
			continue
		}
		_, _ = fmt.Fprintln(stderr, "z0: warning:", d.Text)
	}
	if len(blocking) > 0 {
		return fmt.Errorf("the database does not match the declarations:\n%s\nrun `<app> ddl` and apply it, or `<app> migrate diff NAME` and apply the file (Z0_SCHEMA_CHECK=warn starts anyway, except where a unique index is missing or a table is hidden by the search_path)", strings.Join(blocking, "\n"))
	}
	return nil
}

// warnUnboundedTimeouts prints one line on stderr for each of statement_timeout, idle_in_transaction_session_timeout and lock_timeout that
// is 0 (unbounded) for the role and database of a fresh connection, with the statement that bounds it. It never refuses: PostgreSQL's
// default is 0, and a failed read is silent (the start check has just talked to the same database).
func warnUnboundedTimeouts(ctx context.Context, pool *pgxpool.Pool, stderr io.Writer) {
	var role, db string
	var values [3]string
	names := [3]string{"statement_timeout", "idle_in_transaction_session_timeout", "lock_timeout"}
	err := pool.QueryRow(ctx, `SELECT current_user, current_database(), current_setting('statement_timeout'),
		current_setting('idle_in_transaction_session_timeout'), current_setting('lock_timeout')`).Scan(&role, &db, &values[0], &values[1], &values[2])
	if err != nil {
		return
	}
	for i, v := range values {
		if v == "0" {
			_, _ = fmt.Fprintf(stderr, "z0: warning: %s is 0 (unbounded): ALTER ROLE %s IN DATABASE %s SET %s = '30s'\n",
				names[i], pgx.Identifier{role}.Sanitize(), pgx.Identifier{db}.Sanitize(), names[i])
		}
	}
}

// startOutbox starts a runner for each of c's handlers over s, if there are any, and returns what stops them: it tells them to stop,
// waits for the handlers in flight for handlerGrace, and returns. A handler gets api, the API of the app without the Host check,
// the deadline and the middleware, and a context that carries no actor and is bounded by the lease.
func startOutbox(s model.Store, api http.Handler, c config, carry func(context.Context) context.Context) (stop func()) {
	if len(c.handlers) == 0 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i, h := range c.handlers {
		for k := range max(h.Runners, 1) {
			r := outbox.New(s, h.Name, func(ctx context.Context, m model.Message) error {
				if carry != nil { // the app's own context: its settings and its Allowed
					ctx = carry(ctx)
				}
				return callHandler(ctx, h, handlerAPI(api, h.Name), m.Event)
			})
			r.Purge = i == 0 && k == 0 // one runner of the app forgets the delivered rows
			if h.Lease != 0 {
				r.Lease = h.Lease
			}
			if h.Attempts != 0 {
				r.Max = h.Attempts
			}
			if tune := tuneOutbox.Load(); tune != nil {
				(*tune)(r)
			}
			wg.Add(1)
			go func() { defer wg.Done(); r.Run(ctx) }()
		}
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(handlerGrace.Get()):
			slog.Warn("outbox: the handler did not end in time; its message stays claimed until the lease ends")
		}
	}
}

// memory is a store in memory that reads K of a path as the PostgreSQL store does.
func memory(rs []model.Resource) model.Store {
	s := memstore.New(rs...)
	memstore.PathDepth(s, pathDepth.Get)
	return s
}
