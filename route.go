// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// Route is one route a plugin serves itself: the one way to mount an http.Handler, declared with its operationId, its way of
// authenticating and its OpenAPI entry. The start refuses (exit 2) a Route with no ID or an ill-formed one (a lower case word of letters,
// digits and _), an ID or a (Method, Path) given twice, a path that is not clean or that z0 or a resource has, a Calls entry that names no
// operation, a bad Body or Answer and a Handler that is nil.
//
// A Route is public (Public: no token, no actor, outside WithAuth) or behind the token (the handler sees the [Principal]). A Path is exact
// (no prefix, no cleaning), with two exceptions: a public GET route whose last segment is {name...} serves every clean path below its prefix
// (the bundle of a user interface), and an override.
//
// An override is a Route whose ID, Method and Path are those of an action of a resource, which the plugin owns through Handler.Only: the
// handler is then that action's single server. Core authenticates, refuses a token that lacks the action's scope (403 insufficient_scope)
// and an Idempotency-Key (400), and then calls the handler, which does its work with [Do] so that the rows of the permission table judge it.
// Both paths reach the handler through those same checks: the route, and MCP's run, which runs the route in process (the document offers the
// action's control to a token that holds its scope, never to a visitor, and with AsksRows only where the rows allow it) with the caller's address. /batch refuses the action (400): the handler
// may commit a refusal of its own (a count of failures), which a batch would roll back. A citation of an approval_request (the header
// Approval-Request, MCP's approval_request) binds the first write of the handler's first Do, which must be the action itself on its record
// ([Tx.Action]). A citation the request does not allow fails that Do with an error that matches [ErrForbidden] (z0 has no public name for
// approval_refused): the handler answers it as it answers any refusal, where core's own routes answer 409 approval_refused. The request holds
// the Action's body, so an action whose body the handler computes (a stamp, a digest) never matches a request made before and is never
// approved. The OpenAPI entry of the action is the Route's own: its Summary, Body, Answer and Status. Its control and its row of the catalogue have
// the Body of the Route too (a handler that reads a body the Route does not declare is offered with none), and say that it takes no Idempotency-Key
// ("idempotent": false), so a client that lost the answer does not send it again as a safe try. No flow calls it for the same reason. The control
// carries the If-Match of the record, and the OpenAPI operation asks for it: the handler compares it with the version it reads in its Do, after the
// rows have answered (428 for none or *, 412 for another version). A route with NoControl is told no version, and its row says so.
type Route struct {
	Method, Path string
	// ID is the operationId: the name a client generated from the OpenAPI document gives the route.
	ID      string
	Summary string
	// Public serves the route with no token. Authorization gives its handler the Authorization header as the client sent it (a route that
	// checks credentials of its own, such as an OAuth token endpoint), and needs Public. CrossOrigin leaves the requests a browser sends from
	// another origin to the handler, which sends the CORS headers of its answer; core answers the OPTIONS preflight itself (204, any origin, the
	// method asked, the request headers z0 reads, no credentials) and no handler ever sees one. NEVER set it on a route whose
	// handler takes a cookie as the proof of who asks. Every answer of core itself at the route (a 401 or a 403 before the handler, a refusal of
	// Body.Read) carries Access-Control-Allow-Origin: * and Access-Control-Expose-Headers: WWW-Authenticate, Retry-After, so that the script
	// reads why it was refused; once the handler runs, the CORS headers are the ones it sets.
	// CrossSite is for a form another site posts as a top-level navigation (an authorization request, an RP-initiated logout): it exempts the
	// route from the Origin check of the Guard and from that only. Core answers no preflight for it and sends no CORS header, so a script of another
	// origin reads nothing (RFC 9700 section 2.6: no CORS at the authorization endpoint); its handler reads no cookie as the proof of who
	// asks. A route is not both CrossSite and CrossOrigin. Form says the body is application/x-www-form-urlencoded, in the document.
	Public, Authorization, CrossOrigin, CrossSite, Form bool
	// Body is the request body and Answer the answer, as the document states them; Status is the status of the answer (200 when 0).
	Body, Answer Body
	Status       int
	// NoControl leaves the control of an override out of every document: for an action that is one step of a page or a program (a code that was
	// mailed, the answer of an authenticator) and that nobody runs from the record. The route, its scope and its rows stay as they are; a client
	// that knows the action sends it by its path, and one that runs controls alone (z0 UI, MCP) does not have it.
	NoControl bool
	// AsksRows says that the handler of an override asks the rows this very action, on the record of the path, as the caller: [Allowed] with
	// [PrincipalFrom] of the request, in its own [Do], before it writes. Core then asks them too. A document offers the control where they say yes, or
	// a no that a stronger login would lift, as it offers core's own actions, and not by the scope alone; and the route is refused before the handler
	// is called: 404 for a record that is not there or that the caller may not read, else the 403, or the 401 that asks for the stronger login. So the
	// mark cannot be false. The handler still asks in its Do: that answer is the one its writes stand on. A citation of an approval_request is read by
	// both questions as a get reads it, and is used by the first write alone. Not for a route with a Body, which the question would need, nor with
	// NoControl. Without it the control stands on the scope: a handler whose rows name it ($request.handler) works where the caller's own question is
	// refused.
	AsksRows bool
	// Calls are the operationIds of the operations the handler calls inside: of resources, or of other routes.
	Calls   []string
	Handler http.Handler
}

// routeDecl is a Route as a plugin gave it.
type routeDecl struct {
	Route
	plugin string
}

// plugRoutes: see Plugin.Routes.
func plugRoutes(plugin string, routes []Route) Option {
	return func(c *config) {
		for _, r := range routes {
			c.routes = append(c.routes, routeDecl{r, plugin})
		}
	}
}

// served is the handler a request reaches: for a Form route the declared one, with the request marked as a form (Body.Read reads it). The
// declared Route is never changed.
func (d routeDecl) served() http.Handler {
	h := d.Handler
	if h == nil {
		return nil
	}
	h = codeHandler(d.plugin, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.Handler.ServeHTTP(w, r.WithContext(engine.ByItself(r.Context())))
	}))
	if d.Form {
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { inner.ServeHTTP(w, rest.AsForm(req)) })
	}
	if d.CrossOrigin { // the any-origin headers [answerPreflight] set are for core's own refusals: the handler's answer carries the CORS headers it sets
		inner := h
		h = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			rest.OwnOrigin(w)
			inner.ServeHTTP(w, rest.AsCross(req)) // Body.Read's refusals are core's: they carry the any-origin headers again
		})
	}
	return h
}

var routeID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,99}$`)

// tailOf says p ends with a segment {name...} and gives the path before it, with its slash ("/app-assets/").
func tailOf(p string) (prefix string, ok bool) {
	i := strings.LastIndex(p, "/{")
	name := ""
	if i >= 0 {
		name = strings.TrimSuffix(p[i+2:], "...}")
	}
	if i < 0 || !strings.HasSuffix(p, "...}") || name == "" || strings.ContainsAny(name, "{}./") {
		return "", false
	}
	return p[:i+1], true
}

// openAPIPath is p as OpenAPI writes it: {name...} is {name}.
func openAPIPath(p string) string { return strings.Replace(p, "...}", "}", 1) }

// catalogueRow is a row of a resource's catalogue and the resource.
type catalogueRow struct {
	res model.Resource
	op  model.Operation
}

// catalogueIDs is every operationId of the resources' catalogues.
func catalogueIDs(rs []model.Resource) map[string]catalogueRow {
	rows := map[string]catalogueRow{}
	for _, r := range rs {
		if !r.Routed() {
			continue
		}
		for _, o := range model.Catalogue(r) {
			rows[o.ID] = catalogueRow{r, o}
		}
	}
	return rows
}

// overrides are the routes that serve an action's row: those with the ID of one (the check says whether they are right).
func (c config) overrides(rs []model.Resource) []routeDecl {
	rows := catalogueIDs(rs)
	return slices.DeleteFunc(slices.Clone(c.routes), func(d routeDecl) bool { _, ok := rows[d.ID]; return !ok })
}

// mounted is rs with each action that a Route serves marked by what the route reads (model.Served). Every reader of the catalogue's row (the
// control, /catalogue.json, the OpenAPI document, the flow engine) finds there that the route takes no Idempotency-Key and what its body is. The
// faults of a Route are the start's (routeFault).
func (c config) mounted(rs []model.Resource) []model.Resource {
	rs = slices.Clone(rs)
	for _, d := range c.overrides(rs) {
		served := &model.Served{NoControl: d.NoControl, AsksRows: d.AsksRows}
		served.Body, _ = d.Body.fields()
		for i, r := range rs {
			if j := slices.IndexFunc(r.Actions, func(m model.Action) bool { return m.ID(r) == d.ID }); j >= 0 && d.Handler != nil {
				rs[i].Actions = slices.Clone(r.Actions)
				rs[i].Actions[j].Served = served
			}
		}
	}
	return rs
}

// overrideOptions make the rest layer serve each override by its handler and describe it by the Route.
func (c config) overrideOptions(rs []model.Resource) []rest.Option {
	var o []rest.Option
	for _, d := range c.overrides(rs) {
		if d.Handler != nil {
			o = append(o, rest.WithOverride(d.ID, d.served(), d.operation(true)))
		}
	}
	return o
}

// publicSet is the public routes of the service: exact paths with a handler for each method, and the tails (the prefix of a {name...}
// route, with its slash).
type publicSet struct {
	exact map[string]map[string]http.Handler
	tails map[string]http.Handler
}

func (c config) publicSet() publicSet {
	s := publicSet{exact: map[string]map[string]http.Handler{}, tails: map[string]http.Handler{}}
	for _, d := range c.routes {
		if !d.Public || d.Handler == nil {
			continue
		}
		if prefix, ok := tailOf(d.Path); ok {
			s.tails[prefix] = d.served()
			continue
		}
		if s.exact[d.Path] == nil {
			s.exact[d.Path] = map[string]http.Handler{}
		}
		s.exact[d.Path][d.Method] = d.served()
	}
	return s
}

// at is the handlers of the public path p, with the method each serves, and whether p is one: an exact path, or a clean one below a tail.
func (s publicSet) at(p string) (map[string]http.Handler, bool) {
	if ms, ok := s.exact[p]; ok {
		return ms, true
	}
	for prefix, h := range s.tails {
		if tail, ok := strings.CutPrefix(p, prefix); ok && tail != "" && path.Clean("/"+tail) == "/"+tail && !strings.ContainsAny(tail, "?#%") {
			return map[string]http.Handler{http.MethodGet: h}, true
		}
	}
	return nil, false
}

// row is the row of [Operations] for a route behind the token that overrides no action. Its Scope, "routes:<ID>", is the shape of a
// resource's "<plural>:<name>" (policy.md "Scopes"), derived and never declared, and the one place the scope of a route is written: [Scopes], the
// automatic scope check, the OpenAPI document and needScope all read it here.
func (d Route) row() Operation {
	effect, result := EffectWrite, ResultNone
	if d.Method == http.MethodGet {
		effect = EffectRead
	}
	if len(d.Answer) > 0 {
		result = ResultRecord
	}
	return Operation{Name: d.ID, ID: d.ID, Method: d.Method, Path: openAPIPath(d.Path), Effect: effect, Result: result, Scope: "routes:" + d.ID,
		Errors: []string{}, Label: d.Summary, Outputs: []string{"ok", "error"}, Route: true}
}

// routeOperations are the rows of the routes behind the token that no action's row serves, in the order of the routes: what [Operations] adds
// to the resources' rows.
func (c config) routeOperations(rs []model.Resource) (out []Operation) {
	for _, d := range c.bearerRoutes(rs) {
		out = append(out, d.row())
	}
	return out
}

// scopesOf are the Scope column of ops, in their order.
func scopesOf(ops []Operation) (out []string) {
	for _, o := range ops {
		out = append(out, o.Scope)
	}
	return out
}

// needScope runs h for a request whose token holds scope; else it refuses as a row's missing scope is refused (403 insufficient_scope naming
// it, with the challenge), before h. Every token needs it, one that z0 does not check against the names of the schema too (a token of
// "openid profile"): a route has no permission table behind it, so its scope is its only gate. A request with no token at all (an app with
// no [WithAuth], whose middleware judged who asks) is the middleware's.
func needScope(scope string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok := model.ActorFrom(r.Context()).Token; tok != nil && !slices.Contains(tok.Scopes, scope) {
			rest.InsufficientScope(w, r, []string{scope})
			return
		}
		h.ServeHTTP(w, r)
	})
}

// bearerRoutes is the routes behind the token that no action's row serves.
func (c config) bearerRoutes(rs []model.Resource) (out []routeDecl) {
	rows := catalogueIDs(rs)
	for _, d := range c.routes {
		if _, override := rows[d.ID]; !d.Public && !override && d.Handler != nil {
			out = append(out, d)
		}
	}
	return out
}

// bearerTable is the routes behind the token that no action's row serves, each behind its scope: path to method to handler.
func (c config) bearerTable(rs []model.Resource) map[string]map[string]http.Handler {
	t := map[string]map[string]http.Handler{}
	for _, d := range c.bearerRoutes(rs) {
		if t[d.Path] == nil {
			t[d.Path] = map[string]http.Handler{}
		}
		t[d.Path][d.Method] = needScope(d.row().Scope, d.served())
	}
	return t
}

// crossSet is the operations that answer CORS, by [rest.CrossKey]: the routes' with CrossOrigin by their method and path, never by the
// path alone.
func (c config) crossSet() map[string]bool {
	m := map[string]bool{}
	for _, d := range c.routes {
		if d.CrossOrigin {
			m[rest.CrossKey(d.Method, d.Path)] = true
		}
	}
	return m
}

// siteSet is the operations a browser may write from another origin, by [rest.CrossKey]: crossSet and the routes' with CrossSite. It is
// what the Guard exempts from its Origin check; only crossSet gets a preflight answer and any CORS header.
func (c config) siteSet() map[string]bool {
	m := c.crossSet()
	for _, d := range c.routes {
		if d.CrossSite {
			m[rest.CrossKey(d.Method, d.Path)] = true
		}
	}
	return m
}

// ownAuthSet is the public operations whose handler sees the Authorization header, by [rest.CrossKey]: a route's by its method and path,
// never by the path alone (the other method of the path gets none).
func (c config) ownAuthSet() map[string]bool {
	m := map[string]bool{}
	for _, d := range c.routes {
		if d.Authorization {
			m[rest.CrossKey(d.Method, d.Path)] = true
		}
	}
	return m
}

// ownsAuth says the handler of r sees the Authorization header of r (HEAD is the GET handler's).
func ownsAuth(own map[string]bool, r *http.Request) bool {
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	return own[rest.CrossKey(method, r.URL.Path)]
}

// overlaps is the routes behind the token whose path a public route serves too (an exact public path, a clean path under a public tail):
// a path is public or behind the token, never both.
// Two tails may not share a prefix or nest either: one owner for a path.
func (c config) overlaps(rows map[string]catalogueRow) (out []string) {
	pub := c.publicSet()
	label := func(d routeDecl) string {
		return fmt.Sprintf("Plugin %q: route %s %s (ID %q): ", d.plugin, d.Method, d.Path, d.ID)
	}
	var tails []routeDecl
	for _, d := range c.routes {
		if _, override := rows[d.ID]; override {
			continue
		}
		if _, tail := tailOf(d.Path); tail && d.Public {
			tails = append(tails, d)
		}
		if _, public := pub.at(d.Path); public && !d.Public {
			out = append(out, label(d)+"the path is also served by a public route: a path is public or behind the token, never both")
		}
	}
	for _, d := range tails {
		p, _ := tailOf(d.Path)
		for _, o := range tails {
			if q, _ := tailOf(o.Path); o.Path != d.Path && (strings.HasPrefix(p, q) || strings.HasPrefix(q, p)) {
				out = append(out, label(d)+"the tail is under or over the tail "+o.Path+": a path has one owner")
			}
		}
	}
	return out
}

// routePaths are the paths of the routes, a tail by its prefix: what a page prefix may not be equal to, under or over.
func (c config) routePaths() []string {
	var ps []string
	for _, d := range c.routes {
		if prefix, ok := tailOf(d.Path); ok {
			ps = append(ps, strings.TrimSuffix(prefix, "/"))
		} else {
			ps = append(ps, d.Path)
		}
	}
	return ps
}

// pick is the handler of method among ms, nil when none serves it: HEAD is served by the GET handler.
func pick(ms map[string]http.Handler, method string) http.Handler {
	if h, ok := ms[method]; ok {
		return h
	}
	if h, ok := ms[http.MethodGet]; ok && method == http.MethodHead {
		return h
	}
	return nil
}

// allowOf is the Allow header of the 405 on ms.
func allowOf(ms map[string]http.Handler) string {
	methods := slices.Sorted(maps.Keys(ms))
	if _, ok := ms[http.MethodGet]; ok {
		methods = append(methods, http.MethodHead)
	}
	return strings.Join(methods, ", ")
}

// isPreflight says r is a CORS preflight: an OPTIONS with an Access-Control-Request-Method.
func isPreflight(r *http.Request) bool {
	return r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
}

// answerPreflight answers the preflight of every operation in cross (by method and path) itself, before anything else of z0 or of a plugin
// sees it: a preflight carries no credentials (Fetch), so no handler, middleware or token check is its to run, and none can be tricked into
// running a route's handler for it. The answer is 204 with the CORS headers of a bearer client: any origin, the method asked, the request headers z0 reads
// (rest.RequestHeaders, never the ones the preflight asks for), and never Access-Control-Allow-Credentials (a bearer token is no ambient credential).
// Every other answer core itself gives at an operation in cross (a 401 or a 403 before the handler) carries [rest.AnyOrigin]: Access-Control-Allow-Origin: *
// and Access-Control-Expose-Headers: WWW-Authenticate, Retry-After, set here in the one place that serves a cross-origin route, so that a
// browser client can read why it was refused; once the handler runs (see [routeDecl.served]) the CORS headers of the answer are the ones it
// sets, which may be none (a client's own origins only).
func answerPreflight(h http.Handler, cross map[string]bool) http.Handler {
	if len(cross) == 0 {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest.Crossed(cross, r) {
			rest.AnyOrigin(w)
			if isPreflight(r) {
				w.Header().Set("Access-Control-Allow-Methods", r.Header.Get("Access-Control-Request-Method"))
				w.Header().Set("Access-Control-Allow-Headers", rest.RequestHeaders)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

// serveRoute serves r by the handler of ms for its method, or answers 405 with Allow. A preflight is never served by a handler: core
// answered the ones of an opened method (answerPreflight), and any other is a 405, whatever the path serves.
func serveRoute(w http.ResponseWriter, r *http.Request, ms map[string]http.Handler) {
	h := pick(ms, r.Method)
	if isPreflight(r) {
		h = nil
	}
	if h == nil {
		allow := allowOf(ms)
		w.Header().Set("Allow", allow)
		rest.Authentication(w, http.StatusMethodNotAllowed, "this path is served for "+allow+" only")
		return
	}
	h.ServeHTTP(w, r)
}

// routeFault is the declaration error of the routes against the resources rs and the handlers: every fault at once, each with its plugin,
// method, path and ID, in the order of their text, so that the text does not depend on the order of the options. nil when none.
func (c config) routeFault(rs []model.Resource) error {
	if len(c.routes) == 0 {
		return nil
	}
	rows := catalogueIDs(rs)
	known := map[string]bool{}
	for id := range rows {
		known[id] = true
	}
	ids, spots := map[string][]string{}, map[string][]string{}
	for _, d := range c.routes {
		known[d.ID] = true
		ids[d.ID] = append(ids[d.ID], d.plugin)
		key := d.Method + " " + d.Path
		spots[key] = append(spots[key], d.plugin)
	}
	taken := takenNames(rs)
	var faults []string
	for _, d := range c.routes {
		for _, f := range c.oneRoute(d, rows, known, taken) {
			faults = append(faults, fmt.Sprintf("Plugin %q: route %s %s (ID %q): %s", d.plugin, d.Method, d.Path, d.ID, f))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		if ps := ids[id]; len(ps) > 1 {
			faults = append(faults, fmt.Sprintf("route ID %q is given twice (by %s)", id, strings.Join(slices.Sorted(slices.Values(ps)), ", ")))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(spots)) {
		if ps := spots[key]; len(ps) > 1 {
			faults = append(faults, fmt.Sprintf("route %s is given twice (by %s)", key, strings.Join(slices.Sorted(slices.Values(ps)), ", ")))
		}
	}
	faults = append(faults, c.overlaps(rows)...)
	mine := map[string]bool{}
	for _, r := range rs {
		for _, n := range r.ScopeNames() {
			mine[n] = true
		}
	}
	for _, d := range c.bearerRoutes(rs) { // one operation, one scope: a resource of the plural "routes" may not take a route's
		if scope := d.row().Scope; mine[scope] {
			faults = append(faults, fmt.Sprintf("Plugin %q: route %s %s (ID %q): the scope %q is also the scope of an operation of a resource", d.plugin, d.Method, d.Path, d.ID, scope))
		}
	}
	extra := map[string]string{}
	for _, d := range c.routes {
		if _, override := rows[d.ID]; !override {
			extra[d.ID] = fmt.Sprintf("Plugin %q: route %s %s", d.plugin, d.Method, d.Path)
		}
	}
	for _, p := range model.OperationIDProblems(rs, extra) {
		if p.Resource == "" {
			faults = append(faults, p.Msg)
		}
	}
	slices.Sort(faults)
	faults = slices.Compact(faults)
	errs := make([]error, len(faults))
	for i, f := range faults {
		errs[i] = errors.New(f)
	}
	return errors.Join(errs...)
}

// oneRoute is what is wrong with d alone: its form, its path, its Calls, its bodies, and, when its ID is an action's row, whether it may
// serve it.
func (c config) oneRoute(d routeDecl, rows map[string]catalogueRow, known, taken map[string]bool) (out []string) {
	fault := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	row, override := rows[d.ID]
	switch {
	case !routeID.MatchString(d.ID):
		fault("the ID must be a lower case word of letters, digits and _, at most 100 characters")
	case !slices.Contains([]string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}, d.Method):
		fault("the Method must be GET, POST, PUT, PATCH or DELETE")
	case d.Handler == nil:
		fault("the Handler is nil")
	}
	if d.Status != 0 && (d.Status < 200 || d.Status > 299) {
		fault("the Status %d is no success", d.Status)
	}
	if d.Authorization && !d.Public {
		fault("Authorization needs Public: a route behind the token is given no Authorization header")
	}
	if d.CrossSite && d.CrossOrigin {
		fault("CrossSite and CrossOrigin are two ways to leave the Origin check: CrossOrigin answers CORS, CrossSite never does; give one")
	}
	if d.Form && len(d.Body) == 0 {
		fault("Form needs a Body")
	}
	for _, f := range d.Body.faults() {
		fault("Body: %s", f)
	}
	for _, f := range d.Body.listFaults() {
		fault("Body: %s", f)
	}
	if d.Form {
		for _, f := range d.Body.formFaults() {
			fault("Body: %s", f)
		}
	}
	for _, f := range d.Answer.faults() {
		fault("Answer: %s", f)
	}
	for _, id := range d.Calls {
		if !known[id] {
			fault("Calls names %q, which is no operation", id)
		}
	}
	if override {
		return append(out, c.overrideFault(d, row)...)
	}
	if d.NoControl {
		fault("NoControl is for the route of an action: any other has no control")
	}
	if d.AsksRows {
		fault("AsksRows is for the route of an action: the rows are asked of nothing else")
	}
	if len(d.Calls) > 0 && !d.Public {
		fault("a route behind the token that overrides no action makes no Calls: it only reads")
	}
	prefix := d.Path
	if p, ok := tailOf(d.Path); ok {
		if !d.Public || d.Method != http.MethodGet {
			fault("a path that ends in {name...} is a public GET route")
		}
		prefix = strings.TrimSuffix(p, "/")
	}
	if strings.ContainsAny(prefix, "{}") { // a tail's prefix too: /a/{b}/{c...} would be mounted as the literal /a/{b}/
		fault("the path has a { or }: only an override of an action and a public GET tail {name...} do")
	}
	if pathFault(taken, prefix) {
		fault("the path is not one a module may take: it must start with /, be a clean path with no ?, # or %%, and not be / or begin with a resource or a name of z0")
	}
	return out
}

// overrideFault is what makes d wrong as the server of the action row.
func (c config) overrideFault(d routeDecl, row catalogueRow) (out []string) {
	fault := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if want := "/" + row.res.Plural + row.op.Path; d.Method != row.op.Method || d.Path != want {
		fault("the ID is the operationId of %s %s: an override has the method and the path of its row", row.op.Method, want)
	}
	switch {
	case row.op.Action == nil:
		fault("the ID is the operationId of the %s of %s, which is no action: only an action of the plugin's Only may be served by a route", row.op.Name, row.res.Name)
	case !slices.ContainsFunc(c.marks, func(m *handlerMark) bool {
		return m.Name == d.plugin && slices.Contains(m.Only, Need{row.res.Name, Op(row.op.Action.Name)})
	}):
		fault("the action %s of %s is not in the Only of the plugin's Handler: only its owner may serve it", row.op.Action.Name, row.res.Name)
	}
	if d.Public || d.Authorization || d.CrossOrigin || d.CrossSite {
		fault("an override is behind the token: it is neither Public nor Authorization nor CrossOrigin nor CrossSite")
	}
	if d.Form {
		fault("an override reads JSON, as the control of every action does: it is no Form")
	}
	if d.AsksRows && (d.NoControl || len(d.Body) > 0) {
		fault("AsksRows is for a route with a control and no Body: core asks the rows before it reads a body, and offers the control as they answer")
	}
	return out
}

// takenNames are the first path segments a module may not take: z0's own and each resource's plural, a Private resource's aside (it has no
// path: identity's table token beside its route /token).
func takenNames(rs []model.Resource) map[string]bool {
	taken := map[string]bool{"openapi.json": true, "mcp": true, "batch": true, "healthz": true, "_explorer": true, "catalogue.json": true}
	for _, r := range rs {
		if !r.Private {
			taken[r.Plural] = true
		}
	}
	return taken
}

// pathFault says p is no path a module may take: it must start with /, not be /, be clean with no ?, # or %, not begin with a resource or
// a name of z0 (taken) and, under /.well-known, not be a path z0 serves there.
func pathFault(taken map[string]bool, p string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	core := p == "/.well-known" || p == wellKnown || strings.HasPrefix(p, wellKnown+"/")
	return !strings.HasPrefix(p, "/") || p == "/" || taken[first] || core || path.Clean(p) != p || strings.ContainsAny(p, "?#%")
}

// routeDocs is the OpenAPI entry of every route that no action's row serves, a path item for each path, to merge into the document.
func (c config) routeDocs(rs []model.Resource) (rest.Docs, bool) {
	rows := catalogueIDs(rs)
	paths := map[string]map[string]any{}
	for _, d := range c.routes {
		if _, override := rows[d.ID]; override {
			continue
		}
		p := openAPIPath(d.Path)
		item := paths[p]
		if item == nil {
			item = map[string]any{}
			if ps := pathParams(p); len(ps) > 0 {
				item["parameters"] = ps
			}
			paths[p] = item
		}
		item[strings.ToLower(d.Method)] = d.operation(false)
	}
	return rest.Docs{Paths: paths}, len(paths) > 0
}

// pathParams is the parameters of the {names} in an OpenAPI path.
func pathParams(p string) (ps []any) {
	for _, seg := range strings.Split(p, "/") {
		if name, ok := strings.CutSuffix(strings.TrimPrefix(seg, "{"), "}"); ok && strings.HasPrefix(seg, "{") {
			ps = append(ps, map[string]any{"name": name, "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
		}
	}
	return ps
}

// operation is the OpenAPI operation object of the route: its summary, body, answer and status, and unless it is the replacement of an
// action's operation (override), its security: the bearer token when it is not Public.
func (d Route) operation(override bool) map[string]any {
	status := cmp.Or(d.Status, http.StatusOK)
	ok := map[string]any{"description": cmp.Or(d.Summary, "ok")}
	if len(d.Answer) > 0 && status != http.StatusNoContent {
		ok["content"] = map[string]any{"application/json": map[string]any{"schema": d.Answer.Schema()}}
	}
	op := map[string]any{"operationId": d.ID, "summary": d.Summary, "responses": map[string]any{
		strconv.Itoa(status): ok,
		"default":            map[string]any{"description": "an error", "content": map[string]any{"application/problem+json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/problem"}}}},
	}}
	if len(d.Body) > 0 {
		media := "application/json"
		if d.Form {
			media = "application/x-www-form-urlencoded"
		}
		op["requestBody"] = map[string]any{"required": true, "content": map[string]any{media: map[string]any{"schema": d.Body.Schema()}}}
	}
	if len(d.Calls) > 0 {
		op["x-z0-calls"] = slices.Sorted(slices.Values(d.Calls))
	}
	if !override && !d.Public {
		op["security"] = []any{map[string]any{"bearer": []any{d.row().Scope}}}
	}
	return op
}
