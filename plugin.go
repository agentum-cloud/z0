// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	dec "github.com/agentum-cloud/z0/internal/decision"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Plugin is what a plugin brings to an app, given to [WithPlugin]. Fields may be added: build it with field names. A field
// left empty brings nothing.
type Plugin struct {
	// Name is the plugin's, and the Name of its handler, whatever Handler.Name says. A Name that is empty, not of the form [a-z][a-z0-9_]* with
	// at most 40 characters, `z0`, beginning with z0_ (reserved for core's own handlers, such as the flow engine's z0_flow) or given to two
	// plugins is refused, by [New] and by [Run] (exit 2). It is also the first word of every key of Settings.
	Name string
	// Schemas are the plugin's resources. They join the app's list, after the app's own and before core's, so the app lists only its own. An
	// app type that embeds one of them replaces it, and so does the same type in the app's list. A type of one of z0's own modules is not
	// replaced (exit 2, naming both types), but for the User of contrib/identity, which an app may extend: the module's Hook then runs before the app's. The replacement keeps the plugin's name (the
	// type's name, so its resource's): the plugin's code finds the resource by that name and stays its owner. An app type of another name that
	// embeds one is refused at the start, exit 2, naming the app's type and the plugin's. The plugin that declares a
	// resource here is the owner of its sealed Secrets: no other plugin is, whatever its
	// Handler's Needs. A plugin lists its own types only: one that depends on another plugin's type does not list it, and a resource that two
	// different plugins list (one plugin that lists a type twice is one owner) is refused at the start, exit 2, naming the resource and both.
	Schemas []Interface
	// Rules is for z0's own modules, and no package outside z0 can name its type: leave it out. It holds the first tables of the module's
	// Schemas, and flows that reach these alone; anything else in it is refused at the start, exit 2, naming the entry.
	Rules platform.Rules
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
	// step. The Name is in the log line of a failing delivery.
	//
	// WithPlugin returns the Handler too, with its registration: the handle of [AsHandler], which lets code that holds it act as the handler
	// with [Do] (a handler's own authority; keep it in the package that registers the handler). Such a request has no actor, the kind
	// unknown and [Request].Handler = Name, so a row on $request.handler = Name admits it and no row on a kind does;
	// a request from the network never carries the mark. A write the rows refuse fails the [Do] with [ErrForbidden] and is logged with the
	// handler, the resource and the operation. A Handler with no Func has no outbox, no table and no runner (and no Resources, Match,
	// Runners, Lease or Attempts): it is only this authority. A Need of a Handler names a resource of the app and a write operation or the
	// name of an action the resource declares.
	Handler Handler
	// Routes are the routes the plugin serves itself, each declared with its operationId, its way of authenticating and its OpenAPI entry:
	// the one way to mount an http.Handler (see [Route]).
	Routes []Route
	// Settings register the plugin's settings; every key begins with Name and a dot. A bad declaration or a key given twice, by
	// one plugin or two, is refused by [New] and by [Run] (exit 2). Without a settings module every [Setting.Get] answers its default.
	Settings []AnySetting
	// SettingsResource says the resource named SettingsResource (its name or its plural) holds the overrides of the settings: a String
	// `key` that is Unique, a String `value` (the JSON text of the value) and an Enum `status` with `active`. Core reads the rows whose status is
	// `active` or `out_of_bounds`, as itself with no rule, at the start and again every second, so a change of a Live setting applies on every
	// instance within a second. Core writes the resource at each start alone, to stamp a Bool `redacted` it has (whether the key is Redacted or
	// not declared now) and the status `out_of_bounds` it has (an active row whose value the declaration of now refuses, `active` again when it
	// takes it); a module that stores the values for the API does the rest (contrib/settings).
	SettingsResource string
	// LoginMethods declare the methods of a login that the plugin writes into the amr of its tokens: the values a
	// `$request.amr` cell of a permission table may name. A table whose cell names another (`$request.amr has "mfa "`, a typo) is refused at
	// save, as one that names a scope no operation names is, and a version in force that names one closes its resource at the next start.
	// Given by several plugins the names are the union. While no plugin declares any, the cell is an open string: an app whose tokens come
	// from an outside issuer alone (contrib/oidc) has methods of that issuer's own. A name is one word of at most 255 bytes.
	LoginMethods []string
	// Pages serves the pages of a user interface under PagesPrefix, such as "/app", as the people of [WithAuth]. It adds one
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
	// policy of the page, never over it) and sets X-Frame-Options: DENY. A browser that opens "/" with no Authorization header is sent to PagesPrefix
	// (303); any other request there is the API's, and with [WithAnonymous] a middleware that serves "/" comes first.
	//
	// New and Run refuse (exit 2) a Session (any of its fields) with no Pages and no PagesPrefix, a second plugin with Pages, no [WithAuth], a nil Pages or Session.Verify, a cookie whose name does not
	// start with "__Host-", a prefix that is not a clean path starting with "/" and not ending with one, or that is equal to, under or over
	// a resource, a name of z0 or a plugin path, and a Login that is not a public path.
	Pages       func(api http.Handler) http.Handler
	PagesPrefix string
	Session     Session
	// OwnerKey and OwnerResolve give the declaration of owners (Z0_OWNER, `<app> init --owner`) the users of the plugin.
	// OwnerKey turns each owner as written into the key the set is stored and compared by (contrib/identity: an address in its normal form),
	// before the set is written; an error refuses the start (exit 2). OwnerResolve turns a key into the actor id the decision tables name,
	// after the set is written and only when it is new, in the declaration's transaction, writing as the plugin's Handler (contrib/identity:
	// finds the user of the address, or makes it unverified with no password); an error, or no id, rolls the declaration back. Without them
	// an owner is the actor id as given (the sub of an IdP's token). Given by two plugins is refused (exit 2).
	OwnerKey     func(owner string) (string, error)
	OwnerResolve func(tx Tx, key string) (id string, err error)
	OwnerCheck   platform.OwnerCheck
	// Storage keeps the bytes of the files in it instead of the default.
	Storage Storage
	// Bind is called once, with the app's own [Host], when the app has opened its database and checked its tables, and before
	// the owners are declared, the first tables go in force and any Start runs. A plugin that needs the pool, or the names of
	// all scopes, takes them here, so whoever lists it hands it neither. It is called by every command that opens the database (serve, mcp
	// and init, and [New]) but by check and rewrap, which run nothing of a plugin, and never by one that reads the declarations alone (ddl, migrate). An error refuses the start and names the
	// plugin. Given by several plugins, in the order given.
	Bind func(Host) error
	// Start runs once after the store is open and the first tables are in force, and before the app serves or delivers a message.
	// Its context is [App.Context]'s, so it may call [Do], and it carries the start's retry budget (a minute, not a request's 2 s): a module
	// must not keep it for work after the start, which would get the minute too. Each transaction under it is the app's background work: at most
	// ten minutes long (transaction_timeout, docs/schema.md "Operations: the timeouts of the role"), so a backfill longer than that is done in
	// several transactions. An error stops the start: New and Run return it, with the plugin's name. It writes no rule and no flow (see [As]): the start
	// of a plugin that asks for one is refused. Given by several plugins, in
	// the order given. The start checks of the Needs of the handlers run first.
	Start func(ctx context.Context) error
	// SQL is the plugin's one SQL file: the functions and triggers its rules need where a Hook cannot hold them (a rule that its
	// own raw SQL, or a cascade, must obey too), made of the app's schemas (its own and every plugin's, the list the app serves). Each
	// function is CREATE OR REPLACE FUNCTION name(...) ... AS $$body$$, one name each (no overload); each trigger is CREATE OR REPLACE TRIGGER
	// name ... ON table ... EXECUTE FUNCTION f(). `<app> migrate diff` writes it into the app's next migration, after the tables, whenever the
	// directory lacks it as it is now (each migration that holds it carries the mark of its digest), `migrate check` fails while one does,
	// `<app> ddl` prints it after the tables, and the start refuses a database where a function it makes is missing, made twice or has
	// another body (pg_proc.prosrc), or a trigger it makes is missing, disabled or calls another function, naming it; Z0_SCHEMA_CHECK=warn
	// does not waive it. A RAISE of it names an SQLSTATE of the class Z0 of its own (USING ERRCODE = 'Z0xyy'): core answers it as a refusal
	// of the database, 422 database_refused with its message, and a module reads the code on its own SQL's error. One code is core's: Z0O01, a
	// write that would leave the owner set in force with no live member, answered as [ErrLastOwner] (409 last_owner).
	SQL func(schemas []Interface) (string, error)
	// Prune is the plugin's hourly job: the loop that purges the Idempotency-Keys calls it every hour, on every instance of the
	// app, after that purge and the pass of retention, with the context of [App.Context] (so it may call [Do]) and no deadline. It deletes what a
	// window has made useless, the windows being the plugin's own settings; it must be safe to run on every instance at once and again, and
	// to stop when ctx ends. An error is one line on stderr naming the plugin, and the next hour runs it again. Nothing calls it from a cron:
	// there is no other caller.
	Prune func(ctx context.Context) error
}

// Host is what the app gives a plugin when it opens ([Plugin].Bind). Fields may be added.
type Host struct {
	pool        *pgxpool.Pool
	definitions map[string]platform.ScopeDefinition
	// Resource and AuthorizationServers are the public audience and issuers from WithAuth.
	// MCPDisabled records WithoutMCP. A mounted route does not imply network reachability.
	Resource             string
	AuthorizationServers []string
	MCPDisabled          bool
	// Scopes are the names of all scopes of the app, sorted: those [Scopes] gives for its schemas and its options, so the resources and the routes of
	// every plugin are in it, whatever the order the plugins are listed in.
	Scopes []string
	// Schemas are the resources of the app and those of its plugins, as [Plugin].SQL is given them; core's own are not among them.
	Schemas []Interface
}

// WithPlugin adds a plugin to the app. It registers the plugin's Handler under its Name as [Plugin].Handler says and returns it
// too: the handle of [AsHandler], to keep in the package that writes as the plugin. A plugin is the one way for a module to give an app
// its resources, routes, settings and handler; the app writes z0.Run(schema.All, x.Plugin()). Give a Plugin to one app: its handle acts in
// every app it is given to.
func WithPlugin(p Plugin) (Handler, Option) {
	if p.Rules.IsFixture() {
		return Handler{}, plugSeed("", p.Rules.Doc(), false)
	}
	p.Handler.Name = p.Name
	h, register := registerHandler(p.Handler, false, p.Rules.Given())
	return h, func(c *config) {
		register(c)
		c.pluginSchemas = append(c.pluginSchemas, p.Schemas...)
		for _, s := range p.Settings {
			if s == nil || reflect.ValueOf(s).IsNil() { // settingsFault says it
				continue
			}
			if key := s.decl().key; !strings.HasPrefix(key, p.Name+".") {
				c.pluginErrs = errors.Join(c.pluginErrs, fmt.Errorf("WithPlugin %q: the setting %q must begin with %q", p.Name, key, p.Name+"."))
			}
		}
		opts := []Option{plugSeed(p.Name, p.Rules.Doc(), true), plugSettings(p.Settings...), plugLoginMethods(p.LoginMethods...), plugRoutes(p.Name, p.Routes)}
		if p.Pages != nil || p.PagesPrefix != "" {
			opts = append(opts, plugPages(p.PagesPrefix, pagesIn(p.Name, p.Pages), p.Session), func(c *config) { c.pages.code = p.Name })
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
				if p.Rules.Given() {
					opts = append(opts, func(c *config) { c.ownerLookup.check = p.OwnerCheck })
				}
			}
		}
		if p.Storage != nil {
			opts = append(opts, plugStorage(codeStorage{p.Storage, p.Name}))
		}
		if p.Bind != nil {
			c.binds = append(c.binds, pluginBind{p.Name, p.Bind})
		}
		if p.Start != nil {
			opts = append(opts, plugStart(func(ctx context.Context) error {
				if err := p.Start(model.WithCode(ctx, p.Name)); err != nil {
					return fmt.Errorf("the plugin %s: %w", p.Name, err)
				}
				return nil
			}))
		}
		if p.Prune != nil {
			opts = append(opts, plugPrune(p.Name, p.Prune))
		}
		if p.SQL != nil {
			c.sqlOf = append(c.sqlOf, pluginSQL{p.Name, p.SQL})
		}
		own := []string{}
		for _, s := range p.Schemas {
			if r, _, _ := resourceOf(s); r.Name != "" {
				own = append(own, r.Name)
				if !p.Rules.Grows(r.Name) {
					c.fixed = append(c.fixed, s)
				} else if p.Rules.Given() {
					c.grown = append(c.grown, s)
				}
				if c.declarers == nil {
					c.declarers = map[string][]Handler{}
				}
				if !slices.ContainsFunc(c.declarers[r.Name], func(m Handler) bool { return m.Name == h.Name }) { // plugins compare by name: one that lists a type twice is one owner
					c.declarers[r.Name] = append(c.declarers[r.Name], h)
				}
			}
		}
		if p.Rules.Given() {
			c.given = append(c.given, givenRules{p.Name, p.Rules.Doc(), own})
		}
		for _, o := range opts {
			o(c)
		}
	}
}

// givenRules are the rules that a module of z0 gives (Plugin.Rules): the module, the document and the resources it declares.
type givenRules struct {
	module string
	doc    []byte
	own    []string
}

// rulesFault is what the modules of z0 give beside whole tables of their own resources and flows that reach these alone.
func (c config) rulesFault(rs []model.Resource) error {
	ops := fl.NewOps(rs)
	var errs []error
	for _, g := range c.given {
		errs = append(errs, dec.CheckRules(g.module, g.doc, g.own, func(definition any) ([]string, error) {
			calls, others, err := ops.Names(definition)
			return append(calls, others...), err
		}))
	}
	return errors.Join(errs...)
}

// resources is [resources] of the app's schemas joined with those of the plugins (schemaList), then core's.
func (c config) resources(app []Interface) ([]model.Resource, error) {
	if err := errors.Join(c.ownerFault(), c.renameFault(app)); err != nil {
		return nil, wrongSetup(err)
	}
	all := c.schemaList(app)
	if len(all) > 0 && len(c.handlers) > 0 { // the outbox, and the view of it, exist only with a handler (config.extra); no schema at all is still refused by resources
		all = append(all, outboxMessage{})
	}
	rs, err := resources(all)
	for _, s := range c.grown { // the type of the application that took its place may have a Hook of its own, that calls the module's or not
		m, _, _ := resourceOf(s)
		i := slices.IndexFunc(rs, func(r model.Resource) bool { return r.Name == m.Name })
		if i >= 0 && m.Hook != nil && replaces(app, s) {
			rs[i].Hook = inTurn(m.Hook, rs[i].Hook)
		}
	}
	return rs, err
}

// inTurn is the Hook that asks first, and then where that refuses nothing. An own Hook of a type that embeds another often calls the one it hides, and with none of
// its own the two are one: first runs twice then, so the Hook of a type that may grow gives the same record again.
func inTurn(first, then Hook) Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if err := first(ctx, req, rec); err != nil {
			return err
		}
		if then == nil {
			return nil
		}
		return then(ctx, req, rec)
	}
}

// replaces says that a type of app embeds that of s, and so takes its place.
func replaces(app []Interface, s Interface) bool {
	return slices.ContainsFunc(app, func(a Interface) bool { return embeds(reflect.TypeOf(a), reflect.TypeOf(s), map[reflect.Type]bool{}) })
}

// ownerFault is the fault of a resource that two different plugins list in their Schemas, whether or not it has a Secret field: a resource has
// one owner, the code that opens its sealed Secrets. It names each such resource and its plugins, in the order
// the plugins were given. Plugins are compared by name (declarers keeps one entry for a plugin that lists a type twice).
// Law: Sealed.one_owner
func (c config) ownerFault() error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.declarers)) {
		if hs := c.declarers[name]; len(hs) > 1 {
			names := make([]string, len(hs))
			for i, h := range hs {
				names[i] = strconv.Quote(h.Name)
			}
			errs = append(errs, fmt.Errorf("the resource %q is listed in Schemas by %d plugins, %s: a resource has one owner, the plugin that declares it (a plugin lists its own types only)", name, len(hs), strings.Join(names, " and ")))
		}
	}
	return errors.Join(errs...)
}

// renameFault is the fault of an app type that embeds a plugin's type (so replaces it, schemaList) under another resource name: a replacement
// keeps the plugin type's name, so the plugin's code finds its resource by that name and the owners, kept by name (declarers), stay its plugin.
// It names the app's type, the plugin's type (each without the * of a pointer), their resources and the plugin, once each. A type that gives no
// resource is [resources]' to refuse. It is the fault too of an app type that embeds one of a module of z0's, under any name: that type is the module's own
// (Plugin.Rules), for the tables of the module are written for it.
// Law: Sealed.one_owner
func (c config) renameFault(app []Interface) error {
	var msgs []string
	for _, a := range app {
		ar, _, _ := resourceOf(a)
		at := elem(reflect.TypeOf(a))
		for _, s := range c.fixed {
			if !replaces([]Interface{a}, s) {
				continue
			}
			pr, _, _ := resourceOf(s)
			msgs = append(msgs, fmt.Sprintf("the app's type %v embeds the type %v of the plugin %q, a module of z0: that type is the module's own, and no type of the application takes its place; if you added fields, first release a resource of your own linked to %s on your current version and copy the values to it. Only then remove the embedding type and upgrade. Run migrate lint -n 1 before applying the file, which can drop those columns",
				at, elem(reflect.TypeOf(s)), c.declarers[pr.Name][0].Name, pr.Name))
		}
		for _, s := range c.pluginSchemas {
			pr, _, _ := resourceOf(s)
			pt := elem(reflect.TypeOf(s))
			if pr.Name == "" || ar.Name == "" || ar.Name == pr.Name || !replaces([]Interface{a}, s) || slices.ContainsFunc(c.fixed, func(f Interface) bool { return elem(reflect.TypeOf(f)) == pt }) {
				continue
			}
			msg := fmt.Sprintf("the app's type %v (resource %q) embeds the type %v (resource %q) of the plugin %q under another name: a type that replaces a plugin's keeps its name, so the plugin's code still finds the resource and owns it; name it %s",
				at, ar.Name, pt, pr.Name, c.declarers[pr.Name][0].Name, pt.Name())
			if !slices.Contains(msgs, msg) { // a plugin that lists the type twice
				msgs = append(msgs, msg)
			}
		}
	}
	errs := make([]error, len(msgs))
	for i, m := range msgs {
		errs[i] = errors.New(m)
	}
	return errors.Join(errs...)
}

// schemaList is the app's schemas joined with those of the plugins: the app's, then the plugins' in the order given. A plugin's schema is left
// out when the app lists the same type, or a type of the app embeds it (identity's User that an app extends): the app's type is the resource,
// under the plugin type's name (renameFault).
func (c config) schemaList(app []Interface) []Interface {
	all := slices.Clone(app)
	for _, s := range c.pluginSchemas {
		if !replaces(app, s) && !slices.ContainsFunc(app, func(a Interface) bool { return reflect.TypeOf(a) == reflect.TypeOf(s) }) {
			all = append(all, s)
		}
	}
	return all
}

// pluginBind is the Plugin.Bind of the plugin named name.
type pluginBind struct {
	name string
	f    func(Host) error
}

func init() {
	platform.ScopeDefinitions = func(host any) map[string]platform.ScopeDefinition { return host.(Host).definitions }
	platform.Trail = func(plugin Option, check func(Host, []Interface) ([]string, error)) Option {
		return func(c *config) { plugin(c); c.trail = check }
	}
}

// Only the trail inspects the database at check. No plugin is bound.
func (c config) checkTrail(pool *pgxpool.Pool) ([]string, error) {
	if c.trail == nil {
		return nil, nil
	}
	return c.trail(Host{pool: pool, Schemas: slices.Clone(c.served)}, slices.Concat(c.fixed, c.grown))
}

// bind calls the Bind of each plugin, in the order given, with the pool, the scope names and the schemas of the app, whose resources are rs.
func (c config) bind(pool *pgxpool.Pool, rs []model.Resource) error {
	notes, err := c.checkTrail(pool)
	if err != nil {
		return fmt.Errorf("the plugin audit: %w", err)
	}
	for _, n := range notes {
		slog.Warn(n)
	}
	definitions, err := c.scopeDefinitions(rs)
	if err != nil {
		return err
	}
	for _, b := range c.binds {
		host := Host{pool: pool, definitions: definitions, Scopes: c.scopeNames(rs), Schemas: slices.Clone(c.served), MCPDisabled: c.noMCP}
		if c.auth != nil {
			host.Resource, host.AuthorizationServers = c.auth.resource, slices.Clone(c.auth.issuers)
		}
		if err := b.f(host); err != nil {
			return fmt.Errorf("the plugin %s: %w", b.name, err)
		}
	}
	return nil
}

// pluginSQL is the Plugin.SQL of the plugin named name.
type pluginSQL struct {
	name string
	of   func([]Interface) (string, error)
}

// bindSQL makes the SQL file of each plugin of the app (Plugin.SQL) of its schema list and keeps it in c.sql, for migrate, ddl and the start: a
// file that fails, or that ParseSQL refuses, is the plugin's fault and refuses the app. The list it keeps too, in c.served, for the Host of a Bind.
func (c *config) bindSQL(app []Interface) error {
	c.served = c.schemaList(app)
	c.sql = nil
	for _, p := range c.sqlOf {
		text, err := p.of(slices.Clone(c.served))
		if err == nil {
			_, err = migrate.ParseSQL(text)
		}
		if err != nil {
			return fmt.Errorf("the SQL of the plugin %s: %w", p.name, err)
		}
		c.sql = append(c.sql, migrate.Raw{Name: p.name, Text: text})
	}
	return nil
}

// embeds says whether struct type a has t as an embedded field, at any depth.
func embeds(a, t reflect.Type, seen map[reflect.Type]bool) bool {
	a, t = elem(a), elem(t)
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

// A catalogue requested without any authored text needs no ownership check.
func (c config) validateScopeDescriptions(rs []model.Resource) error {
	for _, r := range rs {
		if len(r.ScopeDescriptions) > 0 || slices.ContainsFunc(r.Actions, func(a model.Action) bool { return a.ScopeDescription != "" }) {
			_, err := c.scopeDefinitions(rs)
			return err
		}
	}
	return nil
}

// scopeDefinitions counts all owners before the scope list is compacted. A shared
// code without explicit text remains usable, with the code alone as its label.
func (c config) scopeDefinitions(rs []model.Resource) (map[string]platform.ScopeDefinition, error) {
	defs := map[string]platform.ScopeDefinition{}
	owners := map[string][]string{}
	described := map[string]bool{}
	add := func(code, owner string, d platform.ScopeDefinition) {
		owners[code] = append(owners[code], owner)
		if d.Description != "" {
			described[code] = true
		}
		if len(owners[code]) == 1 && d.Resource != "" {
			defs[code] = d
		} else {
			delete(defs, code)
		}
	}
	for _, r := range rs {
		for _, o := range model.Catalogue(r) {
			d := platform.ScopeDefinition{Resource: r.Name, Plural: r.Plural, Operation: o.Name}
			if o.Action != nil {
				d.Description = o.Action.ScopeDescription
			}
			add(o.Scope, o.Key(r), d)
		}
		for _, code := range r.Scopes {
			add(code, r.Name+".Scopes", platform.ScopeDefinition{Resource: r.Name, Description: r.ScopeDescriptions[code]})
		}
	}
	for _, o := range c.routeOperations(rs) {
		add(o.Scope, "route "+o.ID, platform.ScopeDefinition{})
	}
	for _, code := range slices.Sorted(maps.Keys(described)) {
		if names := owners[code]; len(names) > 1 {
			slices.Sort(names)
			return nil, fmt.Errorf("scope %q has an ambiguous description, declared by %s", code, strings.Join(names, ", "))
		}
	}
	return defs, nil
}
