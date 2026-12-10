// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Option changes what [Run] serves.
type Option func(*config)

type config struct {
	basePath       string
	noExplorer     bool
	requestID      bool // WithRequestIDHeader
	noMCP          bool
	pool           *pgxpool.Pool
	mw             []func(http.Handler) http.Handler // WithMiddleware, first given first; a nil one is refused by openStore
	handlers       []Handler                         // WithHandler, in the order given; checked by openStore
	auth           *authConfig                       // WithAuth; checked by openStore
	auths          int                               // how many WithAuth options were given: more than one is refused
	resScopes      []string                          // WithResourceScopes; checked by config.check
	resScopesGiven int
	public         map[string]http.Handler // WithPublic: exact path to handler
	ownAuth        map[string]bool         // WithPublicAuthorization: the public paths whose handler sees the Authorization header
	cross          map[string]bool         // WithCrossOrigin: exact paths
	publicErr      error                   // a WithPublic handler or path that is refused, reported by newApp
	docs           []rest.Docs             // WithDocs: fragments of the OpenAPI document
	docsErrs       []error                 // a WithDocs fragment that is refused
	anon           bool                    // WithAnonymous
	pages          *pagesConfig            // WithPages; checked by config.check
	pagesGiven     int
	settings       []AnySetting                  // WithSettings; checked by config.check
	settingSrc     settingSource                 // where the stored values come from: none until a module gives one
	settingsRes    string                        // WithSettingsResource: the resource that holds the overrides
	pins           pinSet                        // Z0_SETTINGS, read and checked by assemble
	storage        Storage                       // WithStorage; nil for the default of the store
	decisions      dec.Options                   // WithDecisionTables, WithSeed
	judge          *dec.Judge                    // core's judge, set at assembly
	flow           *flowEngine                   // the driver of the runs, set where decision tables are wired; its catalogue is set at assembly
	decisionsErr   error                         // a scope name WithDecisionTables refuses
	marks          []*handlerMark                // WithHandler, in the order given: the name and the needs of each; checked by config.check
	starts         []func(context.Context) error // WithStart, in the order given

	// ownerLookup is what WithOwnerLookup gives the declaration (nil: an owner is an actor id as given), and ownerLookups how many were
	// given (a second is refused)
	ownerLookup  *ownerLookup
	ownerLookups int

	searchFold func(string) string // WithSearchFold; nil is Unicode's

	// spy is told of each request a rule is asked, before it answers: set only by the tests (withSpy, export_test.go)
	spy func(context.Context, model.Request)
}

// plurals lists the URL names of the resources that have no Policy (and so no rule from a source), in the order given.
func plurals(rs []model.Resource) string {
	var names []string
	for _, r := range rs {
		if r.Policy == nil {
			names = append(names, r.Plural)
		}
	}
	return strings.Join(names, ", ")
}

// closedNote is the line of assemble, which ddl, migrate and generate do not run because they serve nothing: a resource with no table
// in force answers every request with a refusal, and the line names these resources (their URL names) and how to give them a table.
func closedNote(names string, stderr io.Writer) {
	if names != "" {
		_, _ = fmt.Fprintf(stderr, "z0: closed, no rule: %s\n  every request to them is refused; to open them write a permission table for each "+
			"(docs/policy.md, \"Closed by default\"; `<app> init --owner OWNER` puts the first tables in force)\n", names)
	}
}

// extra is the tables beyond the resources': the outbox, when a handler is registered, the owner declarations, when the app wires decision
// tables, and the two tables of the files, when a resource has a File field.
func (c config) extra(rs []model.Resource) []model.Table {
	var ts []model.Table
	if len(c.handlers) > 0 {
		ts = append(ts, model.OutboxTable)
	}
	if c.decisions.Tables {
		ts = append(ts, model.OwnerTable)
	}
	if model.HasFile(rs) {
		ts = append(ts, model.FilesTable, model.FileChunksTable)
	}
	return ts
}

// WithBasePath says the service is reached under path, such as "/api", when a reverse proxy removes it before the request arrives.
func WithBasePath(path string) Option { return func(c *config) { c.basePath = path } }

// WithSearchFold replaces the fold of text search: the one function applied to the value of every field that declares [FieldBuilder.Search]
// when the field is written, and to the text of every ?name_prefix= of a request. The default is no language's: Unicode's compatibility
// decomposition, full case folding, the combining marks removed and the composed form, so "NGUYỄN" and "nguyen" are one text. An app whose
// language needs another rule (a letter that is no base letter and a mark, such as đ; accents that must count) gives its own, with its own
// table as data; z0 ships none. The function must depend on its text alone, give the same text on every call, be its own fold, give valid UTF-8
// with no NUL, and never panic: New runs it on a few fixed texts and refuses one that does not. The folded text is stored: after a change of
// the fold the stored texts of a field are the old ones, so a search finds by the old rule, until [App.RefoldSearch] writes them again (once
// every replica runs the new release). A nil fold keeps the default. Experimental.
func WithSearchFold(fold func(string) string) Option { return func(c *config) { c.searchFold = fold } }

// maxFoldGrowth is how much longer than its text a fold's answer may be: the widest growth of the default (one letter of Unicode
// compatibility decomposition, U+FDFA, is 11 times as long) with a margin.
const maxFoldGrowth = 32

// searchFoldFault runs the fold of WithSearchFold on a few fixed texts and says what it does that a stored fold cannot be: a panic, a text
// that differs between two calls, one that is not valid UTF-8 or holds a NUL (PostgreSQL refuses it), one that is not its own fold again,
// nothing for a text of ASCII letters, or more than maxFoldGrowth times the text and as many bytes. nil when the app gave none.
func (c config) searchFoldFault() (err error) {
	if c.searchFold == nil {
		return nil
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("WithSearchFold: the fold panics (%T): it must give a text for every text", p)
		}
	}()
	for _, s := range []string{"", "Abc", "ABC xyz 123", "Nguyễn Văn", "Đức", "ﬁle Straße", "日本語", "a%b_c\\d", "́"} {
		a, b := c.searchFold(s), c.searchFold(s)
		switch {
		case a != b:
			return fmt.Errorf("WithSearchFold: the fold gives %q and then %q for %q: it must give the same text on every call", a, b, s)
		case !utf8.ValidString(a) || strings.ContainsRune(a, 0):
			return fmt.Errorf("WithSearchFold: the fold of %q is not valid text (invalid UTF-8 or a NUL byte)", s)
		case c.searchFold(a) != a:
			return fmt.Errorf("WithSearchFold: the fold of the fold of %q is %q, not %q: it must be its own fold", s, c.searchFold(a), a)
		case a == "" && strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"):
			return fmt.Errorf("WithSearchFold: the fold of %q is empty: a text of letters must keep something to search by", s)
		case len(a) > maxFoldGrowth*len(s)+maxFoldGrowth:
			return fmt.Errorf("WithSearchFold: the fold of %q is %d bytes, more than %d times its text and %d bytes: a fold of a text is a text of about its size", s, len(a), maxFoldGrowth, maxFoldGrowth)
		}
	}
	return nil
}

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
// outside. h writes back through it as a request like any other, as [AsHandler](h) (no actor, the kind unknown, [Request.Internal] set and
// [Request.Handler] = h.Name, as a [Do] of that authority) unless its context carries another with [WithAuthority]; the actor the context
// carried is never used, and the policy decides what that may do. Give the write-back the Idempotency-Key of its step, Event.ID:<h.Name>:<step>: then it is made once however often the
// event is delivered; the key is kept under an owner of the handler's own, apart from every client's.
//
// WithHandler may be given several times, so that several modules each react to a write. An event goes to every handler whose resources
// include its own, one after another in the order given, with the same [Event]. It is delivered when all of them return nil. When
// one fails (an error, a panic) the others still run, and the event is delivered again to all of them, so every handler must do each step of its
// effect once per event. A handler keys each step it writes back or sends by [Event.ID], the Name of its [Handler] and the step ("<Event.ID>:<Name>:<step>"), or
// two handlers that write back for one event would collide on the Idempotency-Key. A Name that is empty, not of the form [a-z][a-z0-9_]* with at most 40 characters, beginning with z0_ (reserved for core's handlers, such as the flow engine's z0_flow, and those of z0's contrib modules, such as z0_identity) or given to two handlers is refused, by [New] and by [Run] (exit 2); the Name is in the log line of a failing delivery.
//
// It returns the Handler too, with its registration: the handle of [AsHandler], which lets code that holds it act as the handler with [Do]
// (a handler's own authority; keep it in the package that registers the handler). Such a request has no actor, the kind unknown, [Request].Internal set and
// [Request].Handler = Name, so a row on $request.handler = Name admits it and no row on a kind does; a request from the network never
// carries the mark. A write the rows refuse fails the [Do] with [ErrForbidden] and is logged with the handler, the resource and the operation.
// A Handler with no Func has no outbox, no table and no runner (and no Resources, Match, Runners, Lease or Attempts): it is only this
// authority. A Need of a Handler names a resource of the app and a write operation or the name of an action the resource declares.
func WithHandler(h Handler) (Handler, Option) { return registerHandler(h, false) }

func init() { // the way in for core and the contrib modules (internal/model.Reserved): an app cannot import it
	model.WithReserved = func(h any) (any, any) { return registerHandler(h.(Handler), true) }
}

// registerHandler is WithHandler; ours says that z0's own code (core, a contrib module) registers it, so it may take a z0_ name.
func registerHandler(h Handler, ours bool) (Handler, Option) {
	m := &handlerMark{Handler: h, ours: ours}
	m.Needs, m.Only = slices.Clone(h.Needs), slices.Clone(h.Only) // the mark's own: a later write to the returned handle's lists changes nothing
	h.mark = m
	return h, func(c *config) {
		c.marks = append(c.marks, m)
		if h.Func != nil {
			c.handlers = append(c.handlers, h)
		}
	}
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
// see no Authorization header (h of a [WithPublicAuthorization] path does) and no [Principal] (z0 removes an Authorization header and an actor a middleware adds, before h), as at /healthz. Without WithAuth it is a mounted route. A path must start with "/", must not be "/", must be clean (path.Clean leaves it as it is, and no ?, # or %,
// so it can match) and must not begin with a resource's plural or a name of z0 (openapi.json, catalogue.json, mcp, batch, healthz,
// _explorer) or, under /.well-known, with the paths z0 serves there for RFC 9728 (/.well-known/oauth-protected-resource and what follows it); other exact paths under /.well-known, such as /.well-known/jwks.json, are allowed; a path given twice, a nil h or no path is refused by [New], [Run] and the mcp command (exit 2). z0 puts no limit on the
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

// WithPublicAuthorization gives the [WithPublic] handler of these exact paths the Authorization header as the client sent it, for a
// route that checks credentials of its own, such as an OAuth token endpoint with client_secret_basic. Only that handler sees it: the
// [WithMiddleware] functions do not, and z0 makes no [Principal] and no actor from it. A browser can send Basic credentials by itself,
// so h must never take them as the proof of which person asks. A path that is not given to WithPublic is refused by [New], [Run] and
// the mcp command (exit 2).
func WithPublicAuthorization(paths ...string) Option {
	return func(c *config) {
		if c.ownAuth == nil {
			c.ownAuth = map[string]bool{}
		}
		for _, p := range paths {
			c.ownAuth[p] = true
		}
	}
}

// WithCrossOrigin leaves the requests that a browser sends from another origin to these exact paths to what serves them: such a write is
// not refused with 403 invalid_origin, and with [WithAuth] a preflight (OPTIONS with Access-Control-Request-Method) reaches the
// [WithMiddleware] chain with no token and no principal (a [WithPublic] path gets it anyway). z0 adds no CORS header: the handler or
// the middleware of the path sends them and decides what it takes from another origin. NEVER list a path whose handler takes a cookie,
// or anything else a browser sends by itself, as the proof of who asks: any page could then act as its visitor. The Host check stays.
// A path follows the rules of WithPublic; it needs not be one of its paths.
func WithCrossOrigin(paths ...string) Option {
	return func(c *config) {
		if c.cross == nil {
			c.cross = map[string]bool{}
		}
		for _, p := range paths {
			c.cross[p] = true
		}
	}
}

// WithDocs describes in /openapi.json the routes a module serves itself, so a client generated from the document and an AI
// agent see them. fragment is OpenAPI 3.1 JSON, {"paths": {...}, "components": {"schemas": {...}}, "tags": [...]}, every member
// optional and no other allowed; z0 merges it into the document it makes, and the document without any fragment does not change. A path is
// either exactly a path given to [WithPublic], whose operations state security: [] (z0 adds it when absent, so the route does not inherit
// the bearer requirement of the document; any other requirement is refused), or a route behind the token that a [WithMiddleware] function
// serves, every operation of which states security: [{"bearer": []}] (the fragment gives its 401; with no [WithAuth] z0 states []). A module cannot
// redefine a path of z0. Only the document says this: z0 does not check that the route exists or asks a token. The only $ref allowed are #/components/schemas/<name>, of a schema of the fragment or one
// z0 generates. A path or a schema name that z0 generates or that is given twice, a fragment that is not valid JSON or has another
// member, and a path that is neither a WithPublic path nor behind the token are refused by [New], [Run] and the mcp command (exit 2), with a text that does not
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
		errs = append(errs, d.PathFaults(func(p string) bool { _, ok := c.public[p]; return ok })...)
	}
	if len(errs) == 0 {
		var err error
		if len(c.handlers) > 0 {
			if rs, err = model.EnableOutbox(rs, c.outboxHandlers()); err != nil {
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
	if d, ok := c.settingsDocs(); ok {
		o = append(o, rest.WithDocs(d))
	}
	return o
}

// publicFault is the declaration error of the WithPublic paths against the resources rs, nil when there is none.
func (c config) publicFault(rs []model.Resource) error {
	taken := map[string]bool{"openapi.json": true, "mcp": true, "batch": true, "healthz": true, "_explorer": true, "catalogue.json": true}
	for _, r := range rs {
		taken[r.Plural] = true
	}
	err := c.publicErr
	check := func(option, p string) {
		first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		// Under /.well-known z0 serves the RFC 9728 documents (wellKnown and what follows it: the path of the resource, /mcp): those are
		// refused, and so is the directory itself; any other exact path there (an authorization server's jwks.json, its RFC 8414 document)
		// is a module's to take.
		core := p == "/.well-known" || p == wellKnown || strings.HasPrefix(p, wellKnown+"/")
		if !strings.HasPrefix(p, "/") || p == "/" || taken[first] || core || path.Clean(p) != p || strings.ContainsAny(p, "?#%") {
			err = errors.Join(err, fmt.Errorf("%s: %q is not a path a module may take: it must start with /, be a clean path with no ?, # or %%, and not be / or begin with a resource or a name of z0", option, p))
		}
	}
	for _, p := range slices.Sorted(maps.Keys(c.public)) {
		check("WithPublic", p)
	}
	for _, p := range slices.Sorted(maps.Keys(c.cross)) {
		check("WithCrossOrigin", p)
	}
	for _, p := range slices.Sorted(maps.Keys(c.ownAuth)) {
		if _, ok := c.public[p]; !ok {
			err = errors.Join(err, fmt.Errorf("WithPublicAuthorization: %q is not a path given to WithPublic", p))
		}
	}
	return err
}

func newConfig(opts []Option) config {
	var c config
	for _, o := range opts {
		o(&c)
	}
	c.settings = append(slices.Clone(c.settings), coreSettings...) // core's, whether or not the app registers its own
	if c.decisions.Tables {                                        // a flow exists only where a permission table is in force: the driver of the runs is a handler of the app, the last one
		c.flow = &flowEngine{}
		_, register := registerHandler(c.flow.handler(), true)
		register(&c)
	}
	return c
}

// WithAuth makes z0 an OAuth resource server: every path but the public ones needs "Authorization: Bearer <token>", which verify
// decides on. It has no login, no user store and no token issuing: an authorization server (an IdP) issues the tokens, issuers are
// the ones that do, and verify checks them.
//
// resource is the public address of the service, such as https://api.example.com: no trailing slash, https (http only on a loopback
// host, for local development). A token must name it in Principal.Audience, or <resource>/mcp for the path /mcp exactly (RFC 8707:
// a token for the API is refused on /mcp and the reverse; the compare is equality, once a trailing slash is cut from each side).
// New and Run refuse (exit 2) an empty resource, one that is not in canonical form (as an IdP writes it in an audience: lower-case
// scheme and host, no :443), an issuer that is not, a nil verify, no issuer and a second WithAuth.
//
// The pipeline runs inside the Host and Origin check and the 30 second deadline, before every [WithMiddleware] function (which
// sees the [Principal], and may call [WithActor] again: then its actor wins). The public paths, compared to the path of the request
// exactly (no prefix, no case folding, no cleaning), are /healthz, /_explorer (the page: what it fetches is not public) and the two
// metadata documents of RFC 9728 at /.well-known/oauth-protected-resource and /.well-known/oauth-protected-resource/mcp, which
// answer from resource and issuers, never from the Host. A public path runs with no verifier call and no Authorization header
// (a token sent to it is ignored). /openapi.json is not public.
//
// The header is read as RFC 6750 says: one Authorization line, the scheme Bearer in any case, one or more spaces, a token of at
// most 8192 bytes made of the characters of a b64token; the URL and cookies are never read. No header, or another scheme, answers
// 401 with WWW-Authenticate: Bearer resource_metadata="...". A header that is not one Bearer token answers 400 invalid_header. A
// token verify refuses, or whose Audience lacks the address of the path, answers 401 invalid_token. A verifier that fails, or is
// not done at the deadline, answers 503 with Retry-After; one that panics, or accepts a token with an empty or invalid actor,
// answers 500, and the log (error level) never holds the token. Every answer is a problem with Cache-Control: no-store; the 401
// ones have the code unauthorized.
//
// On success the handlers see the actor of the principal ([WithActor]), the principal ([PrincipalFrom]) and no Authorization
// header. /mcp keeps no session, so the hop of its tools to the API carries the same actor and principal.
//
// A resource with no permission table in force is closed, whoever holds a token: Run says so on stderr (docs/policy.md).
func WithAuth(resource string, verify Verifier, issuers ...string) Option {
	return func(c *config) {
		c.auth, c.auths = &authConfig{resource: resource, verify: verify, issuers: issuers}, c.auths+1
	}
}

// WithAnonymous lets a request with no Authorization header reach what the permission table of a resource allows a visitor: a row
// that reads $request.anonymous (a row that does not admits a signed-in user, never a visitor). The table decides which records,
// and sees anonymous true, no actor and no [Principal]. It needs [WithAuth]. Everything else answers 401 with the
// challenge of WithAuth: /mcp, a request of a resource whose table has no row for a visitor, include_deleted (400) and Idempotency-Key
// (400). A request WITH an Authorization header is never a visitor: a refused token is 401, a verifier that cannot judge is 503.
// An answer to a request with a header is Cache-Control private, no-cache and Vary: Authorization. Experimental.
func WithAnonymous() Option { return func(c *config) { c.anon = true } }

// WithResourceScopes names the scopes a client needs to use this resource: every 401 challenge of [WithAuth] then carries them as
// scope="a b", and both metadata documents (RFC 9728) list them in scopes_supported, so a client knows what to ask its
// authorization server for. They are that server's names, which z0 cannot derive. Without the option neither says anything about
// scopes. It needs [WithAuth]. New and Run refuse (exit 2) no scope, a value that is not a scope-token of RFC 6749 section 3.3,
// offline_access and openid (neither is a requirement of a resource), a scope named twice, more than 32 scopes and a second
// WithResourceScopes. Experimental.
func WithResourceScopes(scopes ...string) Option {
	return func(c *config) {
		c.resScopes, c.resScopesGiven = slices.Clone(scopes), c.resScopesGiven+1
	}
}

// WithPool makes the App use pool, which the caller opened and closes; [App.Close] leaves it open. A pool you build lacks the
// cancel-request watcher z0 sets on its own pool, so a cancelled request closes its connection instead of keeping it.
func WithPool(pool *pgxpool.Pool) Option { return func(c *config) { c.pool = pool } }

// check is every fault of the options that needs no environment and no store, in the order they are told: the one place that
// refuses a wrong option, for every command that takes them (serve, mcp, ddl, migrate) and for [New]. A fault is a setup error (exit 2).
func (c config) check(rs []model.Resource) error {
	faults := []func() error{
		c.authErr,
		c.scopesErr,
		func() error { return c.decisionsErr },
		func() error { return dec.CheckSeeds(c.decisions.Seed) },
		func() error {
			if c.ownerLookups > 1 {
				return errors.New("WithOwnerLookup is given more than once: one module turns the owner of init into an id")
			}
			return nil
		},
		c.anonErr,
		func() error { return c.publicFault(rs) },
		func() error { return c.pagesFault(rs) },
		func() error { return c.docsFault(rs) },
		func() error { return c.handlerFault(rs) },
		c.searchFoldFault,
		c.settingsFault,
		func() error { return c.settingsResFault(rs) },
		func() error { // a handler names a resource of the app: the tables of the outbox are built from them
			if len(c.handlers) == 0 {
				return nil
			}
			_, err := model.EnableOutbox(rs, c.outboxHandlers())
			return err
		},
		func() error {
			if slices.ContainsFunc(c.mw, func(mw func(http.Handler) http.Handler) bool { return mw == nil }) {
				return errors.New("WithMiddleware is given a nil function")
			}
			return nil
		},
	}
	for _, f := range faults {
		if err := f(); err != nil {
			return wrongSetup(err)
		}
	}
	return nil
}
