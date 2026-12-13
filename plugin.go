// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Plugin is what a plugin brings to an app, given to [WithPlugin] (Experimental). Fields may be added: build it with field names. A field
// left empty brings nothing. Each of the others is the argument of one option a module used to be given, with the option's rules and the texts
// of its faults.
type Plugin struct {
	// Name is the plugin's: the Name of its handler, so the rules of [Handler].Name hold, and `z0` is refused. It is also the first word of
	// every key of Settings.
	Name string
	// Schemas are the plugin's resources. They join the app's list, after the app's own and before core's, so the app lists only its own. An
	// app type of any name that embeds one of them replaces it.
	Schemas []Interface
	// Seed is the first permission tables of the plugin, as [WithSeed] takes them.
	Seed []byte
	// Handler is the plugin's handler; its Name is Name. A plugin that needs no handler leaves it empty: the plugin is then only the
	// authority of its Name. A Handler with a Func makes every successful write of Handler.Resources (of every resource when none is named)
	// leave an [Event] in the outbox, in the transaction of the write, and delivers each to it from the running App (see [New], [Run]) at
	// least once: the Handler must do each step of its effect once per [Event.ID], under its own key (Event.ID:<Name>:<step>). A name that is
	// no resource of the app is refused, by [New] and by [Run] (exit 2). With no Func nothing changes: no table, no message, no runner. With
	// one the database needs the table z0_outbox, which the output of ddl and migrate diff then hold (docs/outbox.md).
	//
	// The api of the Func is the handler of the App's own API, without the Host check, the deadline and the [WithMiddleware] functions of
	// requests from outside. The Handler writes back through it as a request like any other, as [AsHandler](h) (no actor, the kind unknown,
	// and [Request.Handler] = Name, as a [Do] of that authority) unless its context carries another with
	// [WithAuthority]; the actor the context carried is never used, and the policy decides what that may do. Give the write-back the
	// Idempotency-Key of its step, Event.ID:<Name>:<step>: then it is made once however often the event is delivered; the key is kept under
	// an owner of the handler's own, apart from every client's.
	//
	// Several plugins' handlers may react to one write. An event goes to every handler whose resources include its own, one after another in
	// the order given, with the same [Event]. It is delivered when all of them return nil. When one fails (an error, a panic) the others
	// still run, and the event is delivered again to all of them, so every handler must do each step of its effect once per event. Two
	// handlers that write back for one event would collide on the Idempotency-Key unless each keys its steps by Event.ID, its Name and the
	// step. A Name that is empty, not of the form [a-z][a-z0-9_]* with at most 40 characters, beginning with z0_ (reserved for core's own
	// handlers, such as the flow engine's z0_flow) or given to two handlers is refused, by [New] and by [Run] (exit 2); the Name is in the
	// log line of a failing delivery.
	//
	// WithPlugin returns the Handler too, with its registration: the handle of [AsHandler], which lets code that holds it act as the handler
	// with [Do] (a handler's own authority; keep it in the package that registers the handler). Such a request has no actor, the kind
	// unknown and [Request].Handler = Name, so a row on $request.handler = Name admits it and no row on a kind does;
	// a request from the network never carries the mark. A write the rows refuse fails the [Do] with [ErrForbidden] and is logged with the
	// handler, the resource and the operation. A Handler with no Func has no outbox, no table and no runner (and no Resources, Match,
	// Runners, Lease or Attempts): it is only this authority. A Need of a Handler names a resource of the app and a write operation or the
	// name of an action the resource declares.
	Handler Handler
	// Routes are the routes the plugin serves itself, each declared with its operationId, its way of authenticating and its OpenAPI entry
	// (Experimental): the one way to mount an http.Handler (see [Route]). The six fields Public, PublicPaths, PublicAuthorization,
	// CrossOrigin, Bearer and Docs below do the same for a module not yet moved to Routes, and go when the last one is.
	Routes []Route
	// Settings register the plugin's settings (Experimental); every key begins with Name and a dot. A bad declaration or a key given twice, by
	// one plugin or two, is refused by [New] and by [Run] (exit 2). Without a settings module every [Setting.Get] answers its default.
	Settings []AnySetting
	// SettingsResource says the resource named SettingsResource (its name or its plural) holds the overrides of the settings (Experimental):
	// a String `key` that is Unique, a String `value` (the JSON text of the value) and an Enum `status` with `active`. Core reads the rows
	// whose status is active, as itself with no rule, at the start and again every second, so a change of a Live setting applies on every
	// instance within a second. Core writes the resource only, when it has a Bool `redacted`, at each start to stamp it on every row (whether
	// the key is Redacted or not declared now); a module that stores the values for the API does the rest (contrib/settings).
	SettingsResource string
	// LoginMethods declare the methods of a login that the plugin writes into the amr of its tokens (Experimental): the values a
	// `$request.amr` cell of a permission table may name. A table whose cell names another (`$request.amr has "mfa "`, a typo) is refused at
	// save, as one that names a scope no operation names is, and a version in force that names one closes its resource at the next start.
	// Given by several plugins the names are the union. While no plugin declares any, the cell is an open string: an app whose tokens come
	// from an outside issuer alone (contrib/oidc) has methods of that issuer's own. A name is one word of at most 255 bytes.
	LoginMethods []string
	// Public is served at each of PublicPaths, exactly (no prefix, no cleaning: "/auth/token/" and "//auth/token" are other paths) and with
	// no token, so a plugin can offer the routes that are called before there is a token, such as a login. The request runs inside the Host
	// and Origin check and the 30 second deadline and inside the [WithMiddleware] functions, but outside [WithAuth]: the middleware and
	// Public see no Authorization header (Public of a PublicAuthorization path does) and no [Principal] (z0 removes an Authorization header
	// and an actor a middleware adds, before Public), as at /healthz. Without WithAuth it is a mounted route. A path must start with "/",
	// must not be "/", must be clean (path.Clean leaves it as it is, and no ?, # or %, so it can match) and must not begin with a
	// resource's plural or a name of z0 (openapi.json, catalogue.json, mcp, batch, healthz, _explorer) or, under /.well-known, with the
	// paths z0 serves there for RFC 9728 (/.well-known/oauth-protected-resource and what follows it); other exact paths under /.well-known,
	// such as /.well-known/jwks.json, are allowed; a path given twice, a nil Public or no path is refused by [New], [Run] and the mcp
	// command (exit 2). z0 puts no limit on the size of the body of a public request (only the 30 second deadline bounds the read): Public
	// should use [http.MaxBytesReader].
	Public      http.Handler
	PublicPaths []string
	// PublicAuthorization gives the Public handler of these exact paths the Authorization header as the client sent it, for a route that
	// checks credentials of its own, such as an OAuth token endpoint with client_secret_basic. Only that handler sees it: the
	// [WithMiddleware] functions do not, and z0 makes no [Principal] and no actor from it. A browser can send Basic credentials by itself, so
	// Public must never take them as the proof of which person asks. A path that is not in PublicPaths is refused by [New], [Run] and the
	// mcp command (exit 2).
	PublicAuthorization []string
	// CrossOrigin leaves the requests that a browser sends from another origin to these exact paths to what serves them: such a write is not
	// refused with 403 invalid_origin. z0 answers the preflight (OPTIONS with Access-Control-Request-Method) of such a path itself, before
	// the token, the [WithMiddleware] chain and the handler: 204, any origin, the method asked, the headers Authorization and Content-Type,
	// never credentials; no handler or middleware sees a preflight. The handler of the request itself sends the CORS headers of its
	// answer and decides what it takes from another origin. NEVER list a path whose handler takes a cookie, or
	// anything else a browser sends by itself, as the proof of who asks: any page could then act as its visitor. The Host check stays. A path
	// follows the rules of PublicPaths; it needs not be one of them, but it may not be a public path of another plugin.
	CrossOrigin []string
	// Bearer wraps EVERY path of the app (the API, /mcp, other plugins' routes, a Public route too), as [WithMiddleware] does, and sees
	// every Principal the request carries: on a Public route it sees no Authorization header and no Principal.
	Bearer func(http.Handler) http.Handler
	// Docs describes in /openapi.json the routes the plugin serves itself, so a client generated from the document and an AI agent see them.
	// It is OpenAPI 3.1 JSON, {"paths": {...}, "components": {"schemas": {...}}, "tags": [...]}, every member optional and no other allowed;
	// z0 merges it into the document it makes, and the document without any fragment does not change. A path is either exactly one of
	// PublicPaths, whose operations state security: [] (z0 adds it when absent, so the route does not inherit the bearer requirement of the
	// document; any other requirement is refused), or a route behind the token that Bearer serves, every operation of which states
	// security: [{"bearer": []}], with no scope name (a fragment names none: the scope of a [Route] is derived from its ID, and the fragment
	// gives the 401; with no [WithAuth] z0 states []). A plugin cannot redefine a path of z0. Only
	// the document says this: z0 does not check that the route exists or asks a token. The only $ref allowed are
	// #/components/schemas/<name>, of a schema of the fragment or one z0 generates. A path or a schema name that z0 generates or that is
	// given twice, a fragment that is not valid JSON or has another member, and a path that is neither a public path nor behind the token are
	// refused by [New], [Run] and the mcp command (exit 2), with a text that does not depend on the order of the options. The entry document
	// and /mcp are not changed: an agent follows the links of the resources.
	Docs []byte
	// Pages serves the pages of a user interface under PagesPrefix, such as "/app", as the people of [WithAuth] (Experimental). It adds one
	// way to carry an identity: under the prefix, and only there, a request with no Authorization header is read by its session cookie
	// (Session), which goes through the same admission as a bearer token (the audience of the service, the kind of the principal lowered to a
	// person at most), so the page sees the [Principal] the API would. The API, /mcp and every path outside the prefix take a bearer token
	// only and never read the cookie, and what runs there sees none; a plugin path alone gets the request as the browser sent it, for a
	// login and a logout.
	//
	// Pages is called once, with api, the handler of the API: it serves a request made in this process, without the Host check, the deadline
	// and the [WithMiddleware] functions, with the context of the page's own request as it is: the principal and its actor, the kind lowered
	// as for a bearer, and never a handler's name ([Request.Handler] is empty). The page makes the calls of the person who opened it and no
	// others. api refuses /mcp, and, for a page reached by GET or HEAD, every call that is not a read: a page reached from another site by a
	// link therefore never writes. The handler Pages returns runs inside the [WithMiddleware] chain and sees no Authorization header and no
	// session cookie.
	//
	// The cookie is read only when the request is from the same origin: Sec-Fetch-Site is same-origin or none, or the method is GET or HEAD
	// and Sec-Fetch-Mode is navigate and Sec-Fetch-Dest is document (one line each: a frame of another site never gets the session).
	// Z0_TRUSTED_ORIGINS does not widen it. Two cookies of its name, or a value that is no token, are no credential. An Authorization header
	// of any scheme under the prefix is the API's: a 401 or a 400, never a fall back to the cookie. A request with no credential, even with
	// [WithAnonymous] (a visitor never reaches a page), is answered 303 to Login?return=<path> when it is a navigating GET or HEAD, else
	// 401. A path under the prefix that is not clean ("/app/../orders") is 404. Every answer under the prefix is Cache-Control: no-store with
	// Vary: Cookie, Authorization, and refuses to be framed: z0 adds a Content-Security-Policy header with frame-ancestors 'none' (beside the
	// policy of the page, never over it) and sets X-Frame-Options: DENY.
	//
	// New and Run refuse (exit 2) a Session (any of its fields) with no Pages and no PagesPrefix, a second plugin with Pages, no [WithAuth], a nil Pages or Session.Verify, a cookie whose name does not
	// start with "__Host-", a prefix that is not a clean path starting with "/" and not ending with one, or that is equal to, under or over
	// a resource, a name of z0 or a plugin path, and a Login that is not a public path.
	Pages       func(api http.Handler) http.Handler
	PagesPrefix string
	Session     Session
	// OwnerKey and OwnerResolve give the declaration of owners (Z0_OWNER, `<app> init --owner`) the users of the plugin (Experimental).
	// OwnerKey turns each owner as written into the key the set is stored and compared by (contrib/identity: an address in its normal form),
	// before the set is written; an error refuses the start (exit 2). OwnerResolve turns a key into the actor id the decision tables name,
	// after the set is written and only when it is new, in the declaration's transaction, writing as the plugin's Handler (contrib/identity:
	// finds the user of the address, or makes it unverified with no password); an error, or no id, rolls the declaration back. Without them
	// an owner is the actor id as given (the sub of an IdP's token). Given by two plugins is refused (exit 2).
	OwnerKey     func(owner string) (string, error)
	OwnerResolve func(tx Tx, key string) (id string, err error)
	// Storage keeps the bytes of the files in it instead of the default (Experimental).
	Storage Storage
	// Start runs once after the store is open and the seeds are in force, and before the app serves or delivers a message (Experimental).
	// Its context is [App.Context]'s, so it may call [Do], and it carries the start's retry budget (a minute, not a request's 2 s): a module
	// must not keep it for work after the start, which would get the minute too. An error stops the start: New and Run return it. Given by several plugins, in
	// the order given. The start checks of the Needs of the handlers run first.
	Start func(ctx context.Context) error
}

// WithPlugin adds a plugin to the app (Experimental). It registers the plugin's Handler under its Name as [Plugin].Handler says and returns it
// too: the handle of [AsHandler], to keep in the package that writes as the plugin. A plugin is the one way for a module to give an app
// its resources, routes, settings and handler; the app writes z0.Run(schema.All, x.Plugin()). Give a Plugin to one app: its handle acts in
// every app it is given to.
func WithPlugin(p Plugin) (Handler, Option) {
	p.Handler.Name = p.Name
	h, register := registerHandler(p.Handler, false)
	return h, func(c *config) {
		register(c)
		c.pluginSchemas = append(c.pluginSchemas, p.Schemas...)
		c.pluginPaths = append(c.pluginPaths, pluginPaths{p.Name, p.PublicPaths, p.PublicAuthorization, p.CrossOrigin})
		for _, s := range p.Settings {
			if s == nil || reflect.ValueOf(s).IsNil() { // settingsFault says it
				continue
			}
			if key := s.decl().key; !strings.HasPrefix(key, p.Name+".") {
				c.pluginErrs = errors.Join(c.pluginErrs, fmt.Errorf("WithPlugin %q: the setting %q must begin with %q", p.Name, key, p.Name+"."))
			}
		}
		opts := []Option{WithSeed(p.Seed), plugSettings(p.Settings...), plugLoginMethods(p.LoginMethods...), plugPublicAuthorization(p.PublicAuthorization...), plugCrossOrigin(p.CrossOrigin...), plugRoutes(p.Name, p.Routes)}
		if p.Public != nil || len(p.PublicPaths) > 0 {
			opts = append(opts, plugPublic(p.Public, p.PublicPaths...))
		}
		if p.Bearer != nil {
			opts = append(opts, WithMiddleware(p.Bearer))
		}
		if p.Docs != nil {
			opts = append(opts, plugDocs(p.Docs))
		}
		if p.Pages != nil || p.PagesPrefix != "" {
			opts = append(opts, plugPages(p.PagesPrefix, p.Pages, p.Session))
		} else if p.Session.Verify != nil || p.Session.Cookie != "" || p.Session.Login != "" {
			c.pluginErrs = errors.Join(c.pluginErrs, fmt.Errorf("WithPlugin %q: Session is given with no Pages and no PagesPrefix: it would be ignored", p.Name))
		}
		if p.SettingsResource != "" {
			opts = append(opts, plugSettingsResource(p.SettingsResource))
		}
		if p.OwnerKey != nil || p.OwnerResolve != nil {
			if p.OwnerKey == nil || p.OwnerResolve == nil {
				c.pluginErrs = errors.Join(c.pluginErrs, fmt.Errorf("WithPlugin %q: OwnerKey and OwnerResolve are given together or not at all", p.Name))
			} else {
				opts = append(opts, plugOwnerLookup(h, p.OwnerKey, p.OwnerResolve))
			}
		}
		if p.Storage != nil {
			opts = append(opts, plugStorage(p.Storage))
		}
		if p.Start != nil {
			opts = append(opts, plugStart(p.Start))
		}
		for _, o := range opts {
			o(c)
		}
	}
}

// resources is [resources] of the app's schemas joined with those of the plugins: the app's, then the plugins' in the order given, then core's.
// A plugin's schema is left out when a type of the app embeds it (identity's User that an app extends): the app's type is the resource.
func (c config) resources(app []Interface) ([]model.Resource, error) {
	all := slices.Clone(app)
	for _, s := range c.pluginSchemas {
		if !slices.ContainsFunc(app, func(a Interface) bool { return embeds(reflect.TypeOf(a), reflect.TypeOf(s), map[reflect.Type]bool{}) }) {
			all = append(all, s)
		}
	}
	return resources(all)
}

// embeds says whether struct type a has t as an embedded field, at any depth.
func embeds(a, t reflect.Type, seen map[reflect.Type]bool) bool {
	for a != nil && a.Kind() == reflect.Pointer {
		a = a.Elem()
	}
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if a == nil || a.Kind() != reflect.Struct || seen[a] {
		return false
	}
	seen[a] = true
	for i := range a.NumField() {
		if f := a.Field(i); f.Anonymous && (f.Type == t || f.Type == reflect.PointerTo(t) || embeds(f.Type, t, seen)) {
			return true
		}
	}
	return false
}
