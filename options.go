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
	storage        Storage                       // Plugin.Storage; nil for the default of the store
	storages       int                           // how many plugins gave one (a second is refused)
	decisions      dec.Options                   // WithSeed, WithLoginMethods
	judge          *dec.Judge                    // core's judge, set at assembly
	flow           *flowEngine                   // the driver of the runs, set by newConfig; its catalogue is set at assembly
	decisionsErr   error                         // a login method WithLoginMethods refuses
	marks          []*handlerMark                // WithHandler, in the order given: the name and the needs of each; checked by config.check
	starts         []func(context.Context) error // WithStart, in the order given

	// ownerLookup is what WithOwnerLookup gives the declaration (nil: an owner is an actor id as given), and ownerLookups how many were
	// given (a second is refused)
	ownerLookup  *ownerLookup
	ownerLookups int

	pluginSchemas []Interface   // WithPlugin: the schemas of the plugins, in the order given; joined to the app's by config.resources
	pluginErrs    error         // WithPlugin: a setting key that is not under the plugin's name
	pluginPaths   []pluginPaths // WithPlugin: whose public path is whose; checked by publicFault

	searchFold func(string) string // WithSearchFold; nil is Unicode's

	// spy is told of each request a rule is asked, before it answers: set only by the tests (withSpy, export_test.go)
	spy func(context.Context, model.Request)
}

// closedNote is the line of assemble, which ddl, migrate and generate do not run because they serve nothing: a resource with no table
// in force answers every request with a refusal, and the line names these resources (their URL names) and how to give them a table.
func closedNote(names string, stderr io.Writer) {
	if names != "" {
		_, _ = fmt.Fprintf(stderr, "z0: closed, no rule: %s\n  every request to them is refused; to open them write a permission table for each "+
			"(docs/policy.md, \"Closed by default\"; `<app> init --owner OWNER` puts the first tables in force)\n", names)
	}
}

// extra is the tables beyond the resources': the outbox, when a handler is registered, the owner declarations, and the two tables of the
// files, when a resource has a File field.
func (c config) extra(rs []model.Resource) []model.Table {
	var ts []model.Table
	if len(c.handlers) > 0 {
		ts = append(ts, model.OutboxTable)
	}
	ts = append(ts, model.OwnerTable)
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

// registerHandler registers the Handler of a plugin (Plugin.Handler); ours says that core itself registers it (newConfig, the flow engine's z0_flow), so it may take a z0_ name.
func registerHandler(h Handler, ours bool) (Handler, Option) {
	m := &handlerMark{Handler: h, ours: ours}
	m.Needs, m.Only, m.Confirms = slices.Clone(h.Needs), slices.Clone(h.Only), slices.Clone(h.Confirms) // the mark's own: a later write to the returned handle's lists changes nothing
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
// outermost. The routes of [plugPublic] are wrapped too, by the same functions, and a middleware there sees no Authorization header
// and no [Principal] (an actor a handler in front of the App set is still there). The in-process hop of /mcp to the API does
// not run it again; the actor it set with [WithActor] still arrives.
// A Cache-Control it sets before the answer of a record is kept: z0 sets its own ("private, no-cache") only when there is none.
func WithMiddleware(mw func(http.Handler) http.Handler) Option {
	return func(c *config) { c.mw = append(c.mw, mw) }
}

// plugPublic: see Plugin.Public.
func plugPublic(h http.Handler, paths ...string) Option {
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

// plugPublicAuthorization: see Plugin.PublicAuthorization.
func plugPublicAuthorization(paths ...string) Option {
	return func(c *config) {
		if c.ownAuth == nil {
			c.ownAuth = map[string]bool{}
		}
		for _, p := range paths {
			c.ownAuth[p] = true
		}
	}
}

// plugCrossOrigin: see Plugin.CrossOrigin.
func plugCrossOrigin(paths ...string) Option {
	return func(c *config) {
		if c.cross == nil {
			c.cross = map[string]bool{}
		}
		for _, p := range paths {
			c.cross[p] = true
		}
	}
}

// plugDocs: see Plugin.Docs.
func plugDocs(fragment []byte) Option {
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
	return errors.Join(err, c.pathOwnerFault())
}

// pluginPaths is what one plugin names of the exact paths: the paths it serves and the two lists that tie to them.
type pluginPaths struct {
	name                string
	public, auth, cross []string
}

// pathOwnerFault is the plugin that names, in PublicAuthorization or CrossOrigin, the public path of another plugin: the other's handler
// would see the Authorization header, or take the requests of another origin, on the strength of a declaration it did not make.
func (c config) pathOwnerFault() (err error) {
	owner := map[string]string{}
	for _, pp := range c.pluginPaths {
		for _, p := range pp.public {
			owner[p] = pp.name
		}
	}
	for _, pp := range c.pluginPaths {
		for _, p := range pp.auth {
			if o, ok := owner[p]; ok && o != pp.name {
				err = errors.Join(err, fmt.Errorf("WithPlugin %q: the PublicAuthorization %q is a PublicPaths of %q, not of its own", pp.name, p, o))
			}
		}
		for _, p := range pp.cross {
			if o, ok := owner[p]; ok && o != pp.name {
				err = errors.Join(err, fmt.Errorf("WithPlugin %q: the CrossOrigin %q is a PublicPaths of %q: only its plugin leaves its requests of another origin", pp.name, p, o))
			}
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
	c.flow = &flowEngine{}                                         // the driver of the runs is a handler of the app, the last one
	_, register := registerHandler(c.flow.handler(), true)
	register(&c)
	_, retain := registerHandler(Handler{Name: retentionHandler}, true) // the pass of retention.go: an authority only, no outbox
	retain(&c)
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
// marked "anonymous": true (a row that is not admits a signed-in user, never a visitor). The table decides which records,
// and sees anonymous true, no actor and no [Principal]. It needs [WithAuth]. Everything else answers 401 with the
// challenge of WithAuth: /mcp, a request of a resource whose table has no row for a visitor, include_deleted (400) and Idempotency-Key
// (400). A request WITH an Authorization header is never a visitor: a refused token is 401, a verifier that cannot judge is 503.
// An answer to a request with a header is Cache-Control private, no-cache and Vary: Authorization. Experimental.
// Law: Anonymous.bad_token_is_never_a_visitor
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
		func() error { return c.pluginErrs },
		func() error { return dec.CheckSeeds(c.decisions.Seed) },
		func() error {
			if c.ownerLookups > 1 {
				return errors.New("WithOwnerLookup is given more than once: one module turns the owner of init into an id")
			}
			return nil
		},
		func() error {
			if c.storages > 1 {
				return errors.New("Plugin.Storage is given by more than one plugin: the bytes of the files have one place")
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
