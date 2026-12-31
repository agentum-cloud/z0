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

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/explorer"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/mcp"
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
	activity     activityLog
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
	flow         *driver.Engine            // the driver of the flow runs, nil where no permission table is wired
	engineAPI    http.Handler              // the api of its handler: what starts a run
	marks        map[string]*handlerMark   // Plugin.Handler: the registrations AsHandler accepts, by name
	scopeNames   map[string]bool           // the catalogue of the automatic scope check, nil without WithAuth: what Allowed and As check a Principal against, as a request does
	tune         *tuning                   // the test seams of the app (the config's)
}

// tuning is the test seams of one app, the config's: a test gives its apps its own, so it changes no other test's app. Each is atomic (a
// test sets it while the runners of its app read it), and the zero value of each, as a nil tuning, is the default.
type tuning struct {
	driver.Tuning // the driver's
	// handlerGrace is how long a stopping App waits for the handler in flight, and for the file sweep: 30 seconds. After it the message stays
	// claimed, and its lease ends.
	handlerGrace driver.Tunable
	// purgeEvery is how often the Idempotency-Keys older than rest.KeyTTL are forgotten, retention runs and the files are swept: an hour.
	purgeEvery driver.Tunable
	// settingsPoll is how often a live setting is reread from the resource: a second.
	settingsPoll driver.Tunable
	// instanceBeat is P, how often the instance writes its heartbeat: model.InstanceBeat.
	instanceBeat driver.Tunable
	// tuneOutbox adjusts each runner (its lease and poll) before it starts.
	tuneOutbox atomic.Pointer[func(*outbox.Runner)]
	// purgeStore forgets the keys in place of rest.PurgeKeys.
	purgeStore atomic.Pointer[func(context.Context, model.Store, time.Time) (int, error)]
	// noKEKCheck lets the app start with no key encryption key where it needs one (kekNeed): a test of what a write does then.
	noKEKCheck atomic.Bool
}

// of is t, or the defaults when t is nil (a config or an App built by hand).
func (t *tuning) of() *tuning {
	if t == nil {
		return new(tuning)
	}
	return t
}

func (t *tuning) grace() time.Duration    { return t.of().handlerGrace.Get(30 * time.Second) }
func (t *tuning) purge() time.Duration    { return t.of().purgeEvery.Get(time.Hour) }
func (t *tuning) settings() time.Duration { return t.of().settingsPoll.Get(time.Second) }
func (t *tuning) beat() time.Duration     { return t.of().instanceBeat.Get(model.InstanceBeat) }

// The driver's, through of: a promoted method on a nil t would panic.
func (t *tuning) poll() time.Duration     { return t.of().Poll() }
func (t *tuning) waitPoll() time.Duration { return t.of().WaitPoll() }
func (t *tuning) sending() fl.Sending     { return t.of().Sending() }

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
// types by hand. The store is PostgreSQL: the pool [WithPool] gives, else the one DATABASE_URL names. New checks a database against the declarations, as Run does at start, and listens on nothing.
//
// A request has no actor unless a handler before the App gives its context one with [WithActor]; the actor fills created_by and
// updated_by, and owns the Idempotency-Keys of its requests. New authenticates nobody by itself:
// give it [WithAuth], or a handler in front that calls [WithActor]. What each actor may do is the permission tables. A request has 30 seconds to be answered: that is the deadline of its context, so a statement that runs
// longer is cancelled on the server. Every request must carry a Host that is an IP address, localhost or a name of Z0_ALLOWED_HOSTS (a
// comma list; the public name of a deployment behind a proxy goes there), else it is refused with 403 invalid_host.
func New(schemas []Interface, opts ...Option) (*App, error) {
	c := newConfig(opts)
	rs, err := c.resources(schemas)
	if err == nil {
		err = c.bindSQL(schemas)
	}
	if err != nil {
		return nil, err
	}
	return newApp(context.Background(), rs, os.Getenv, os.Stderr, c)
}

// publicMark is in the context of a request to a public Route while it runs through the middleware functions. Its value is the
// Authorization header the client sent, kept for the handler of a Route with Authorization and empty for every other.
type publicMark struct{}

func newApp(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (*App, error) {
	hosts, origins, err := guardEnv(getenv)
	if err != nil {
		return nil, err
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
		ac.anon, ac.scopes = c.anon, c.resScopes
		ac.pages = c.pagesAt()
		h = authenticate(h, ac, !c.noMCP)
	}
	cross, own, public := c.crossSet(), c.ownAuthSet(), c.publicSet()
	if len(public.exact) > 0 || len(public.tails) > 0 { // outside authenticate: exact path, no token, no actor, like /healthz; inside the one middleware chain
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := public.at(r.URL.Path); ok {
				var authorization []string
				if ownsAuth(own, r) {
					authorization = r.Header.Values("Authorization")
				}
				mw.ServeHTTP(w, stripped(r, model.WithActor(context.WithValue(r.Context(), publicMark{}, authorization), model.Actor{})))
				return
			}
			inner.ServeHTTP(w, r)
		})
	}
	if !c.noMCP {
		h = a.mcpHTTPHandler(h)
	}
	h = answerPreflight(h, cross) // a preflight carries no token and reaches no handler, middleware or token check: core answers it
	a.h = rest.RequestID(rest.Guard(h, hosts, c.siteSet(), origins...), c.requestID)
	return a, nil
}

// assemble builds the service the HTTP surface (newApp) and the stdio surface (mcpCommand) both serve: it checks the options, opens
// the store, builds the API with its MCP server, the public paths and the WithMiddleware chain around them, starts the outbox
// and the purge of the Idempotency-Keys. The App's handler is the chain, so a request of either surface runs the same middleware.
// Only HTTP adds what is of a listener: the Host check, the authentication of a token, the public paths outside the chain, the
// request id; stdio adds its own actor in front. The caller closes the App.
func assemble(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (*App, error) {
	if err := c.check(rs); err != nil {
		return nil, err
	}
	pins, err := c.startPins(rs, getenv) // after check: the declarations hold; before the API, whose document marks the pinned keys
	if err != nil {
		return nil, wrongSetup(err)
	}
	c.pins = pins
	rs = c.judged(c.folded(rs))
	if err := c.validateScopeDescriptions(rs); err != nil {
		return nil, wrongSetup(err)
	}
	if c.auth != nil { // the catalogue of the automatic scope check: the names the resources derive and their schemas declare (c.auth is shared with newApp and mcpCommand)
		c.auth.names = map[string]bool{}
		for _, n := range c.scopeNames(rs) {
			c.auth.names[n] = true
		}
	}
	rs = c.hideStale(withPathDepth(c.spied(rs)))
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
	ctx = startCtx(ctx) // every write below, to the end of the start, has the start's budget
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
	h := api
	own, public := c.ownAuthSet(), c.publicSet()
	if bearer := c.bearerTable(ers); len(bearer) > 0 { // the routes behind the token, after the token is checked and the middleware has run
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ms, ok := bearer[r.URL.Path]; ok {
				if model.ActorFrom(r.Context()).Anonymous { // a visitor (WithAnonymous) is asked for a token, whatever the method: it learns no path
					rest.Unauthenticated(w, r)
					return
				}
				serveRoute(w, r, ms)
				return
			}
			api.ServeHTTP(w, r)
		})
	}
	if len(public.exact) > 0 || len(public.tails) > 0 { // only a request marked by newApp reaches a public handler, whatever path a middleware sets
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if authorization, marked := r.Context().Value(publicMark{}).([]string); !marked {
				inner.ServeHTTP(w, r)
			} else if ms, ok := public.at(r.URL.Path); ok { // the mark is cleared, and the actor a middleware set, and the token it added
				pr := stripped(r, model.WithActor(context.WithValue(r.Context(), publicMark{}, nil), model.Actor{}))
				if ownsAuth(own, r) && len(authorization) > 0 { // what the client sent, never what a middleware added
					pr.Header["Authorization"] = slices.Clone(authorization)
				}
				serveRoute(w, pr, ms)
			} else {
				http.NotFound(w, r)
			}
		})
	}
	if c.pages != nil { // only a request authenticate marked reaches the pages, which run inside the middleware chain
		pages := c.pagesAt()
		ph := pages.build(pageAPI(api))
		if ph == nil {
			closeStore()
			return nil, wrongSetup(errors.New("Plugin.Pages: the function made no handler"))
		}
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, marked := r.Context().Value(pageKey{}).(pageMark); marked {
				ph.ServeHTTP(w, r)
				return
			}
			if model.ActorFrom(r.Context()).Anonymous && pages.lead(w, r) {
				return
			}
			inner.ServeHTTP(w, r)
		})
	}
	for i := len(c.mw) - 1; i >= 0; i-- {
		h = c.mw[i](h)
	}
	pctx, stop := context.WithCancel(postgres.WithHousekeeping(context.Background())) // the purges, the prunes, the erase pass and the file sweep: ten minutes of transaction each
	a := &App{timeout: requestTimeout, h: h, store: store, closeStore: closeStore, stopPurge: stop, purged: make(chan struct{}), snap: snap, peers: peersOf(ers), tune: c.tune}
	a.marks = make(map[string]*handlerMark, len(c.marks))
	for _, m := range c.marks {
		a.marks[m.Name] = m
	}
	if c.auth != nil {
		a.scopeNames = c.auth.names
	}
	owners, err := ownerSet(getenv, c)
	if err == nil {
		err = a.start(ctx, c, owners, ers, stderr) // the owners, the rows of the modules, the stamp of the settings and the Start of each plugin, before anything serves or delivers
	}
	if err != nil {
		stop()
		closeStore()
		return nil, err
	}
	a.swept = make(chan struct{})
	if rows, st := filesOf(store, c); model.HasFile(rs) {
		go func() {
			defer close(a.swept)
			sweepFiles(pctx, rows, st, model.MaxFileField(rs), c.tune.purge(), stderr)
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
		a.stopSettings = pollSettings(src, snap, c.tune.settings(), a.trimActivity)
	}
	go func() {
		defer close(a.purged)
		purgeKeys(pctx, store, rs, c.tune.purge(), c.tune, stderr, func(ctx context.Context) { a.retain(ctx, stderr); a.prune(ctx, c.prunes, stderr) })
	}()
	return a, nil
}

// folded is rs with the fold of WithSearchFold; nil leaves each resource the default of the model. It goes before judged, whose flow catalogue reads it.
func (c config) folded(rs []model.Resource) []model.Resource {
	if c.searchFold == nil {
		return rs
	}
	rs = slices.Clone(rs)
	for i := range rs {
		rs[i].Fold = c.searchFold
	}
	return rs
}

// scopeNames are the names of all scopes of the app whose resources are rs, sorted: what its resources derive and declare, and one for each route
// behind the token that overrides no action.
func (c config) scopeNames(rs []model.Resource) []string {
	names := append(dec.AppOf(rs).ScopeNames(), scopesOf(c.routeOperations(rs))...)
	slices.Sort(names)
	return slices.Compact(names)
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

// guardEnv is whose requests are taken: the names of Z0_ALLOWED_HOSTS and the origins of Z0_TRUSTED_ORIGINS.
func guardEnv(getenv func(string) string) (hosts, origins []string, err error) {
	if hosts, err = allowedHosts(getenv("Z0_ALLOWED_HOSTS")); err != nil {
		return nil, nil, wrongSetup(err)
	}
	if origins, err = trustedOrigins(getenv("Z0_TRUSTED_ORIGINS")); err != nil {
		return nil, nil, wrongSetup(err)
	}
	return hosts, origins, nil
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
	ctx, cancel := context.WithTimeout(a.carry(model.WithCode(model.Unmarked(r.Context()), "")), a.timeout) // a mark a kept context carries is not the network's, nor is its code: the app's own code runs from here
	defer cancel()
	ctx, end := engine.FromOutside(ctx)
	defer end()
	defer func() { // a public Route's handler and a middleware run outside the recover of the API: net/http would log the value of their panic, which may be a credential
		if p := recover(); p != nil {
			if e, _ := p.(error); !errors.Is(e, http.ErrAbortHandler) {
				slog.Error("panic in a public handler or a middleware", "type", fmt.Sprintf("%T", p)) // the type, never the value
			}
			panic(http.ErrAbortHandler) // net/http drops the connection and logs nothing
		}
	}()
	a.h.ServeHTTP(w, r.WithContext(ctx))
}

// Close stops what New started, the purge of old Idempotency-Keys and the delivery of a [WithPlugin] handler, and closes the
// connection pool New opened; a pool given by [WithPool] stays open. It waits for the purge to stop, for the file sweep and for the
// handler in flight (the sweep and the handler up to 30 seconds each: after it a handler's message stays claimed until its lease ends,
// and a sweep whose [Storage] ignores its context is left behind), and may be called twice. Last it stops the heartbeat of the instance and
// deletes its entry in the registry of the outbox (docs/outbox.md, "Instances"), so call it after the server that serves the App has stopped: a
// write after it leaves a row that no live instance may run.
func (a *App) Close() {
	a.closed.Do(func() {
		a.stopPurge()
		<-a.purged
		select { // a Storage whose Delete ignores its context must not hold Close for ever
		case <-a.swept:
		case <-time.After(a.tune.grace()):
			slog.Warn("z0: the file sweep is still deleting; Close does not wait for it")
		}
		a.stopSettings()
		a.activity.close()
		a.stopOutbox()
		a.closeStore()
	})
}

// RefoldSearch writes again the folded text of every record of the resource named (its Go name, "mug" for Mug), of every field that declares
// [FieldBuilder.Search], and of every field whose [FieldBuilder.GeneratedAs] is a fold: the records that hold a folded text already included.
// Run it once after a change of [WithSearchFold], or of the version of golang.org/x/text the default fold comes from, or of the field a fold
// reads while a replica of the old release still served, and once every replica runs the release that made the change: until then the
// stored texts are the old ones and a search finds by the old rule. Run it too after a write from outside z0 to a folded field. It runs in
// batches of records, never under a lock on the table, is safe to run again and while the app serves (a record written meanwhile is folded by
// its own write).
func (a *App) RefoldSearch(ctx context.Context, resource string) error {
	r, ok := a.peers[resource]
	if !ok {
		return fmt.Errorf("RefoldSearch: no resource %q", resource)
	}
	if !slices.ContainsFunc(r.Fields, func(f model.Field) bool { return f.Search || f.FoldFrom != "" }) {
		return fmt.Errorf("RefoldSearch: the resource %q declares no Search field and no fold", resource)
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

type authorityKey struct{}

// WithAuthority returns a context for the request a handler of [WithPlugin] sends through its api: the request runs as auth, exactly as a
// write of a [Do] under auth is judged, stamped and evented: [AsHandler] for the handler's own write, [AsHandlerFor] for the
// handler acting for a person, [As] for a principal's own act with no mark. With none, the request is the handler's own, [AsHandler] of
// it. Only the api of a handler reads it: the public ServeHTTP of the App ignores it, so no request from the network, and no embedding app
// that passes it, runs as auth.
func WithAuthority(ctx context.Context, auth Authority) context.Context {
	return context.WithValue(ctx, authorityKey{}, auth)
}

// handlerAPI is api as the handler named name gets it: a request through it runs as the Authority of [WithAuthority] its context carries,
// else as [AsHandler] of the handler, the one authority a [Do] takes too. Whatever actor the context carried (a Do's, a kept request's) is
// replaced. An Authority that cannot act (a Principal As refuses, a handle the app did not issue) is a 403, logged.
func handlerAPI(api http.Handler, name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		auth, ok := ctx.Value(authorityKey{}).(Authority)
		if !ok || auth.ctx == nil {
			var h Handler
			if a, _ := ctx.Value(appKey{}).(*App); a != nil {
				h.mark = a.marks[name]
			}
			auth = AsHandler(h)
		}
		actx, ok := auth.ctx(engine.ByItself(ctx))
		if !ok {
			slog.ErrorContext(ctx, "z0: a handler's api request has an authority that cannot act here", "module", name, "method", r.Method, "path", r.URL.Path)
			rest.Authentication(w, http.StatusForbidden, "the authority of this request cannot act")
			return
		}
		api.ServeHTTP(w, r.WithContext(actx))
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
		if enabled, err := mcpHTTP.Committed(r.Context()); err != nil {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "MCP status unavailable", http.StatusServiceUnavailable)
			return
		} else if !enabled {
			pausedMCP(w)
			return
		}
		w.Header().Add("Vary", "Accept")
		ctx, box := mcp.WithStepUp(mcp.WithClient(r.Context(), r)) // each call runs as the REST route would see the caller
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
	spec, err := rest.OpenAPI(rs, c.specOptions(rs)...)
	if err != nil {
		return nil, err
	}
	ropts = append(ropts, c.overrideOptions(rs)...)
	if slices.ContainsFunc(rs, func(r model.Resource) bool { return r.Name == model.ResOutboxMessage }) { //mutant:equivalent cmp-flip outboxOverrides makes none for an app without the resource
		pg, ok := store.(*postgres.Store) // its statements (Requeue, Discard) are the PostgreSQL store's
		if !ok {
			return nil, fmt.Errorf("the outbox needs the PostgreSQL store, not %T", store)
		}
		ropts = append(ropts, c.outboxOverrides(rs, pg)...)
	}
	ropts = append(ropts, rest.WithPage("service-desc", "GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(spec)
	}))
	if model.HasFile(rs) {
		pg, ok := store.(*postgres.Store) // the one store there is; newHandler takes the interface, which tests wrap
		if !ok {
			return nil, fmt.Errorf("files need the PostgreSQL store, not %T", store)
		}
		rows, st := filesOf(pg, c)
		ropts = append(ropts, rest.WithFiles(st, rows))
	}
	ops, err := operationsOf(rs, c.batchOverrides(rs)...)
	if err != nil {
		return nil, err
	}
	readyMade := c.readyMade(rs)
	cat := dec.AppOf(rs)
	if c.judge != nil {
		cat = c.judge.App()
	}
	ropts = append(ropts, rest.WithPage("", "GET /catalogue.json", rest.CataloguePage(rs, ops, func(o Operation) string { return o.Resource }, compactOperation, func(resource string) any { return readyMade.View(resource) }, dec.RuleCatalogue(cat), c.basePath)),
		rest.WithLink("catalogue", "/catalogue.json?view=compact"))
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

// purgeKeys forgets the Idempotency-Keys older than rest.KeyTTL every period, until ctx ends, by rest.PurgeKeys or by the function a test
// stores in tune.purgeStore (read at each tick), and runs retain (the pass of retention.go and the Prune of each plugin). A failure is a line on stderr; the next tick tries again.
func purgeKeys(ctx context.Context, s model.Store, rs []model.Resource, period time.Duration, tune *tuning, stderr io.Writer, retain func(context.Context)) {
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			purge := rest.PurgeKeys
			if f := tune.of().purgeStore.Load(); f != nil {
				purge = *f
			}
			before := time.Now().Add(-rest.KeyTTL)
			_, err := purge(ctx, s, before)
			if st, ok := s.(*postgres.Store); ok && st.Protected() && err == nil {
				_, err = purge(ctx, st.Control(), before)
			}
			if err != nil && ctx.Err() == nil {
				_, _ = fmt.Fprintln(stderr, "z0: purging the Idempotency-Keys:", err)
			}
			if _, err := engine.PurgePending(ctx, s, rs, time.Now()); err != nil && ctx.Err() == nil { // the pending keys whose 24 hours passed
				_, _ = fmt.Fprintln(stderr, "z0: purging the pending keys:", err)
			}
			retain(ctx)
		}
	}
}

// filesOf is the rows of the files of store and where their bytes go: the storage of c, else the one of the store.
func filesOf(store *postgres.Store, c config) (model.FileStore, model.Storage) {
	if c.storage != nil {
		return store, c.storage
	}
	return store, store.DefaultStorage()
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

// openPool returns a pool whose database answers, and what closes it. The options name it first: WithPool (the caller's pool, which stays open).
// Else DATABASE_URL does; none is an error.
func openPool(ctx context.Context, getenv func(string) string, c config) (*pgxpool.Pool, func(), error) {
	url := getenv("DATABASE_URL")
	if c.pool == nil && url == "" {
		return nil, nil, wrongSetup(errors.New("no store: set DATABASE_URL"))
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
	return pool, closePool, nil
}

// schemaEnv says whether Z0_SCHEMA_CHECK lets the app start on tables that differ from the declarations.
func schemaEnv(getenv func(string) string) (warn bool, err error) {
	mode := getenv("Z0_SCHEMA_CHECK")
	if mode != "" && mode != "warn" {
		return false, wrongSetup(fmt.Errorf("Z0_SCHEMA_CHECK=%q: only warn is known", mode))
	}
	return mode == "warn", nil
}

// checkedStore is the store on the database that the environment or the option names, once its tables are found to be those of the declarations, with the
// keys of the app. It writes nothing and starts nothing: what serves is openStore's.
func checkedStore(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (*postgres.Store, *pgxpool.Pool, func(), error) {
	warn, err := schemaEnv(getenv)
	if err != nil {
		return nil, nil, nil, err
	}
	pool, closePool, err := openPool(ctx, getenv, c)
	if err != nil {
		return nil, nil, nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ctl, closeCtl, err := databasePair(cctx, pool, getenv, c)
	if err != nil {
		closePool()
		return nil, nil, nil, err
	}
	closeBusiness := closePool
	closePool = func() { closeCtl(); closeBusiness() }
	if err := checkSchema(cctx, pool, rs, c.extra(rs), c.sql, warn, stderr, ctl != nil); err != nil {
		closePool()
		return nil, nil, nil, err
	}
	warnUnboundedTimeouts(cctx, pool, stderr)
	s, err := postgres.New(cctx, pool, rs, c.extra(rs)...)
	if err != nil {
		closePool()
		return nil, nil, nil, err
	}
	if ctl == nil {
		_, _ = fmt.Fprintln(stderr, "z0: warning: "+singleLogin)
	}
	s.Protect(ctl)
	s.Keys = c.keys
	return s, pool, closePool, nil
}

// openStore returns the store over the pool of openPool, whose tables it has checked, and what closes it.
func openStore(ctx context.Context, rs []model.Resource, getenv func(string) string, stderr io.Writer, c config) (*postgres.Store, func(), error) {
	s, pool, closePool, err := checkedStore(ctx, rs, getenv, stderr, c)
	if err != nil {
		return nil, nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// every field before the first Beat and the heartbeat goroutine, which reads them (IdleTimeout in each beat): a write after its start races it
	s.IdleTimeout = c.idleTx
	s.ListTimeout = listTimeout.Get // the context of a request carries the settings of the app
	s.PathDepth = pathDepth.Get
	closeAll := closePool
	if hs := c.outboxHandlers(); len(hs) > 0 {
		names := make([]string, len(hs))
		for i, h := range hs {
			names[i] = h.Name
		}
		// the first heartbeat, before any write that can enqueue (a first table, a module's start, a request) and before the first runner
		// Law: Instances.live_instance_keeps_row
		if err := s.Beat(cctx, names); err != nil {
			closePool()
			return nil, nil, fmt.Errorf("the instance cannot be registered in %s: %w", model.OutboxInstancesTable.Name, err)
		}
		stopBeat := beatEvery(s, names, c.tune.beat(), stderr)
		closeAll = func() { stopBeat(); leave(s, stderr); closePool() }
	}
	if err := s.BackfillFolds(ctx); err != nil { // before the first request: a search never misses a row that was there before its column
		closeAll()
		return nil, nil, fmt.Errorf("the folded text of the Search fields cannot be filled: %w", err)
	}
	if err := c.bind(pool, rs); err != nil { // here, for every command that runs code of a plugin goes through here
		closeAll()
		return nil, nil, err
	}
	return s, closeAll, nil
}

// beatEvery writes the heartbeat of the instance of s every period, until the stop it returns, which waits for the loop to end. A failed beat
// is a line on stderr, and the next tries again: B is at least 3 P, so a beat or two that fails keeps the instance live. The stop never cancels
// a beat in flight: a cancelled statement may still commit on the server, after the leave, and put the entry back.
func beatEvery(s *postgres.Store, handlers []string, period time.Duration, stderr io.Writer) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(period)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				ctx, end := context.WithTimeout(context.Background(), max(period, time.Second))
				if err := s.Beat(ctx, handlers); err != nil {
					_, _ = fmt.Fprintln(stderr, "z0: the heartbeat of the instance:", err)
				}
				end()
			}
		}
	}()
	return func() { close(quit); <-done }
}

// leave deletes the entry of the instance of s, after its runners, its server and its heartbeat have stopped, so the rows of a handler no other
// instance runs are orphans at once. One that fails is a line on stderr: the entry is then live until its last beat ages by B, as after a crash.
// Law: Instances.restart_changed_set
func leave(s *postgres.Store, stderr io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Leave(ctx); err != nil {
		_, _ = fmt.Fprintln(stderr, "z0: the instance could not leave", model.OutboxInstancesTable.Name+":", err)
	}
}

// checkSchema reads the database and compares it to the declarations and to the plugins' SQL files (sqls). What would make a request fail is an
// error, unless warn says to go on; the rest is a line on stderr.
func checkSchema(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, extra []model.Table, sqls []migrate.Raw, warn bool, stderr io.Writer, protected bool) error {
	blocking, others, err := schemaDrift(ctx, pool, rs, extra, sqls, warn)
	if err != nil {
		return err
	}
	for _, d := range others {
		if protected && d.Kind == migrate.ColumnExtra && d.Name == "control" && (d.Table == "approval_requests" || d.Table == "z0_idempotency") {
			continue
		}
		_, _ = fmt.Fprintln(stderr, "z0: warning:", d.Text)
	}
	if anyUnsealed(others) {
		_, _ = fmt.Fprintln(stderr, "z0: warning:", sealAdvice)
	}
	if len(blocking) > 0 {
		advice := ""
		if anyUnsealed(blocking) {
			advice = "\n" + sealAdvice
		}
		return fmt.Errorf("the database does not match the declarations:\n  %s\nrun `<app> migrate diff NAME` and apply the file, or `<app> ddl` for a new database (Z0_SCHEMA_CHECK=warn starts anyway, except where a unique index is missing or a table is hidden by the search_path)%s", strings.Join(textsOf(blocking), "\n  "), advice)
	}
	return nil
}

// schemaDrift says how the database of pool differs from the declarations and the plugins' SQL files: what the start refuses, and what it only warns of. With warn
// (Z0_SCHEMA_CHECK) it refuses only what cannot be waived. What it compares with is made in the temporary schema of a transaction that is rolled back. Beside an
// error it gives what it had found.
func schemaDrift(ctx context.Context, pool *pgxpool.Pool, rs []model.Resource, extra []model.Table, sqls []migrate.Raw, warn bool) (blocking, others []migrate.Difference, err error) {
	db := stdlib.OpenDBFromPool(pool) // closing db releases its connections; the pool stays open
	defer func() { _ = db.Close() }()
	ds, err := migrate.Drift(ctx, db, rs, extra...)
	if err == nil {
		var sd []migrate.Difference
		sd, err = migrate.SQLDrift(ctx, db, sqls)
		ds = append(ds, sd...)
	}
	if err != nil {
		err = fmt.Errorf("the database cannot be checked: %w", err)
	}
	for _, d := range ds {
		if d.Kind.Blocking() && (!warn || d.Kind.Unwaivable()) {
			blocking = append(blocking, d)
		} else {
			others = append(others, d)
		}
	}
	return blocking, others, err
}

// sealAdvice is said once, however many checks of sealed columns are missing.
const sealAdvice = "`<app> migrate diff NAME` writes the check of each sealed column; where PostgreSQL refuses it, see \"A field that has values becomes a Secret\" in docs/schema.md"

func anyUnsealed(ds []migrate.Difference) bool {
	return slices.ContainsFunc(ds, func(d migrate.Difference) bool { return d.Kind == migrate.SealUnchecked })
}

func textsOf(ds []migrate.Difference) []string {
	texts := make([]string, len(ds))
	for i, d := range ds {
		texts[i] = d.Text
	}
	return texts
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

// startOutbox starts a runner for each of c's handlers over s, if there are any (one claim loop, and up to the handler's Runners deliveries
// at once), and returns what stops them: it tells them to stop, waits for the deliveries in flight and their ends for the grace of c's tuning,
// and returns. A handler gets api, the API of the app without the Host check, the deadline and the middleware, and a context that carries no
// actor and is bounded by the lease.
func startOutbox(s model.Store, api http.Handler, c config, carry func(context.Context) context.Context) (stop func()) {
	if len(c.handlers) == 0 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(postgres.WithHousekeeping(context.Background())) // the claim, the end and the purge of a runner
	var wg sync.WaitGroup
	for i, h := range c.handlers {
		r := outbox.New(s, h.Name, func(ctx context.Context, m model.Message) error {
			if carry != nil { // the app's own context: its settings and its Allowed
				ctx = carry(ctx)
			}
			return callHandler(ctx, h, handlerAPI(api, h.Name), m.Event)
		})
		r.Purge = i == 0 // one runner of the app forgets the delivered rows
		r.Runners = max(h.Runners, 1)
		if h.Lease != 0 {
			r.Lease = h.Lease
		}
		if h.Attempts != 0 {
			r.Max = h.Attempts
		}
		if tune := c.tune.of().tuneOutbox.Load(); tune != nil {
			(*tune)(r)
		}
		wg.Go(func() { r.Run(ctx) })
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(c.tune.grace()):
			slog.Warn("outbox: the handler did not end in time; its message stays claimed until the lease ends")
		}
	}
}
