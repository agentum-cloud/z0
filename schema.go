// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/agentum-cloud/z0/internal/platform"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/go-openapi/inflect"
)

// Schema is embedded in the struct that declares one resource; the struct's name is the resource's name. It declares fields with a
// method Fields() []Field, may name its plural with Plural() string, and may declare references to other resources with
// Edges() []Edge and unique constraints over several fields with Indexes() []Index. What a resource lets an actor do is its permission table, never a method. A method
// Writers() bool that returns true makes the table keep the set of actors that wrote each record (Request.Writers), a method
// Unstored() bool that returns true declares a resource with no table, no route, no OpenAPI path and no /mcp reach, asked only through
// [Allowed] and judged by its permission table (none in force: closed), a method Immutable() bool that returns true declares a
// resource whose records never change once created: they may be deleted, never updated, patched or restored (no such route, OpenAPI
// path or /mcp reach: a request answers 405), a method Actor() bool that returns true declares a resource whose record id becomes an
// actor (a Principal's Actor or Via): z0 draws every id of it, and a create that names one answers 400 invalid_id (only a [Do]'s own write may
// name it), so no record of another resource can borrow an actor's id, a method Scopes() []string declares scope names no operation of it names (one word of
// at most 255 bytes each, of printable ASCII with no `"` or `\`), which a `$request.scopes` cell may test and the scope check knows,
// an optional ScopeDescriptions() map[string]string describes those extra names,
// a method NoRestore() bool that returns true declares a resource whose deleted record never comes back (a revoked credential): it has no
// restore operation, route, scope or /mcp reach, and no row of a permission table can give one, and
// a method Actions() []Action names the steps of its Enum fields (see [Action]).
//
//	type Order struct{ z0.Schema }
//
//	func (Order) Fields() []z0.Field {
//		return []z0.Field{z0.String("number").MaxLen(100).Unique(), z0.Int("total").Optional()}
//	}
type Schema struct{}

// Interface is what a list of schemas holds: a type that embeds [Schema] and has a Fields method. It cannot be implemented
// without embedding Schema, so a type that does not is refused when the program is compiled.
type Interface interface {
	Fields() []Field
	schema()
}

func (Schema) schema() {}

// where holds the places of a resource's declaration: its Fields method, and each field by name (the last, when a name is repeated).
type where struct {
	fields pos
	field  map[string]pos
}

// declError is a fault of a declaration and the place it is at, which is empty when it has none.
type declError struct {
	at  pos
	msg string
}

func (e *declError) Error() string {
	if e.at.file == "" {
		return "z0: " + e.msg
	}
	return e.at.String() + ": " + e.msg
}

// at is the error for text msg of the resource and field it is about, led by the place of the field, or of the Fields method.
func (w where) at(field, msg string) error {
	p, ok := w.field[field]
	if !ok {
		p = w.fields
	}
	return &declError{p, msg}
}

// resources makes the resources of the declared schema types. It returns all the errors at once, one per problem, each led by the
// file and line where its field is declared, in the order of the files and lines (an error with no place is last).
func resources(schemas []Interface) ([]model.Resource, error) {
	if len(schemas) == 0 {
		return nil, errors.New("z0: no schema: pass the generated list, z0.New(schema.All)")
	}
	given := len(schemas)
	schemas = append(slices.Clone(schemas), coreSchemas...)
	var rs []model.Resource
	var own [][]error // the errors of each schema, so the output follows the order of the declarations
	wheres := map[string]where{}
	index := map[string]int{} // the schema of each resource name, the last when it is declared twice
	for i, s := range schemas {
		r, w, err := resourceOf(s)
		if _, outbox := s.(outboxMessage); i >= given || outbox { // core's own: no plugin's code and no app's opens a Secret of it (model.Resource.OpenedBy)
			r.Owners = []string{model.CoreOwner}
		}
		own = append(own, flat(err))
		if r.Name != "" {
			rs = append(rs, r)
			wheres[r.Name], index[r.Name] = w, i
		}
	}
	for _, p := range model.Problems(model.ValidateAll(rs)) {
		i := index[p.Resource]
		own[i] = append(own[i], wheres[p.Resource].at(p.Field, p.Msg))
	}
	var errs []error
	for _, e := range own {
		errs = append(errs, e...)
	}
	rs = model.Link(rs)
	if len(errs) == 0 { // a field the declaration refused is not compiled: its fault says enough
		errs = exprs(rs, wheres)
	}
	slices.SortStableFunc(errs, func(a, b error) int { return cmp.Compare(rank(a), rank(b)) })
	return rs, errors.Join(errs...)
}

// flat is the errors inside err, which resourceOf returns as an errors.Join.
func flat(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	if err == nil {
		return nil
	}
	return []error{err}
}

// rank is the key that orders errors: the file, then the line; an error that has no place goes last.
func rank(err error) string {
	if e, ok := errors.AsType[*declError](err); ok && e.at.file != "" {
		return fmt.Sprintf("0%s:%09d", e.at.file, e.at.line)
	}
	return "1"
}

// copyOf is a new value of the type t that holds a copy of s (a module hands a schema that carries what its Hook needs), so a method of
// either receiver is found.
func copyOf(s Interface, t reflect.Type) Interface {
	pv := reflect.New(t)
	if rs := reflect.ValueOf(s); rs.Kind() != reflect.Pointer {
		pv.Elem().Set(rs)
	} else if !rs.IsNil() {
		pv.Elem().Set(rs.Elem())
	}
	return pv.Interface().(Interface)
}

// elem is the type t with its pointers taken off, nil for nil.
func elem(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

// nilEmbed is the type of an embedded pointer or interface of v, at any depth, that is nil and has methods (one v has through it
// panics), nil for none.
func nilEmbed(v reflect.Value, seen map[reflect.Type]bool) reflect.Type {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			if v.Type().NumMethod() == 0 {
				return nil
			}
			return v.Type()
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct || seen[v.Type()] {
		return nil
	}
	seen[v.Type()] = true
	for i := range v.NumField() {
		if v.Type().Field(i).Anonymous {
			if t := nilEmbed(v.Field(i), seen); t != nil {
				return t
			}
		}
	}
	return nil
}

// resourceOf makes the resource of one schema type; its errors are those of the type and of its builders, not yet those of validation.
// A resource with no name is one the type could not give.
func resourceOf(s Interface) (model.Resource, where, error) {
	t := elem(reflect.TypeOf(s))
	if t == nil || t.Name() == "" {
		return model.Resource{}, where{}, fmt.Errorf("z0: schema %T: want a named type that embeds z0.Schema", s)
	}
	name := t.Name()
	v := copyOf(s, t)
	if e := nilEmbed(reflect.ValueOf(v), map[reflect.Type]bool{}); e != nil {
		return model.Resource{}, where{}, fmt.Errorf("z0: schema %v: the embedded %v is nil: list the type with a value in it, or embed %v itself", t, e, elem(e))
	}
	r := model.Resource{Name: snake(name), Plural: rules.Pluralize(snake(name))}
	w := where{fields: fieldsPos(t), field: map[string]pos{}}
	var errs []error
	if fix := nameFix(name); fix != name {
		errs = append(errs, w.at("", fmt.Sprintf("resource %q: the type name %s cannot be turned into a table name without a guess; write %s (%s)", r.Name, name, fix, snake(fix))))
	}
	if p, ok := v.(interface{ Plural() string }); ok {
		r.Plural = p.Plural()
	}
	for _, m := range optionalMethods {
		if !m.has(v) {
			if msg := methodFault(v, r.Name, m.name, m.sig); msg != "" {
				errs = append(errs, w.at("", msg))
			}
		}
	}
	fields := v.Fields()
	for i, f := range fields {
		if f == nil {
			errs = append(errs, w.at("", fmt.Sprintf("resource %q: field %d is nil", r.Name, i)))
			continue
		}
		mf, p, err := f.build()
		if p.file != "" {
			w.field[mf.Name] = p
		}
		if err != nil {
			errs = append(errs, w.at(mf.Name, fmt.Sprintf("resource %q: field %q: %v", r.Name, mf.Name, err)))
			continue
		}
		r.Fields = append(r.Fields, mf)
	}
	if h, ok := v.(interface{ HighImpact() []Op }); ok {
		r.HighImpact = slices.Clone(h.HighImpact())
		if len(r.HighImpact) == 0 {
			errs = append(errs, w.at("", fmt.Sprintf("resource %q: HighImpact() names no operation: drop the method, or name OpDelete", r.Name)))
		}
		for _, op := range r.HighImpact {
			if op != OpDelete {
				errs = append(errs, w.at("", fmt.Sprintf("resource %q: HighImpact() names %v: only OpDelete may be declared high impact (an action declares its own with HighImpact())", r.Name, op)))
			}
		}
	}
	if c, ok := v.(interface{ Comment() string }); ok {
		r.Comment = c.Comment()
		if msg := commentProblem(r.Comment); msg != "" {
			errs = append(errs, w.at("", fmt.Sprintf("resource %q: Comment(): %s", r.Name, msg)))
		}
	}
	if s, ok := v.(interface{ Scopes() []string }); ok {
		for _, sc := range s.Scopes() {
			if !ValidScope(sc) {
				errs = append(errs, wrongSetup(w.at("", fmt.Sprintf("resource %q: Scopes(): %q is not a scope name (one word of at most 255 bytes, printable ASCII with no quote or backslash)", r.Name, sc)))) // exit 2, as the option it replaces
			} else if slices.Contains([]string{"openid", "profile", "email", "offline_access"}, sc) { // an IdP's own: a token holding it is checked against it, and refused everywhere
				errs = append(errs, wrongSetup(w.at("", fmt.Sprintf("resource %q: Scopes(): %q is an OpenID Connect scope, an identity provider's own: name a scope of the resource", r.Name, sc))))
			}
			r.Scopes = append(r.Scopes, sc)
		}
	}
	if d, ok := v.(interface{ ScopeDescriptions() map[string]string }); ok {
		r.ScopeDescriptions = maps.Clone(d.ScopeDescriptions())
		for _, code := range slices.Sorted(maps.Keys(r.ScopeDescriptions)) {
			switch {
			case !slices.Contains(r.Scopes, code):
				errs = append(errs, w.at("", fmt.Sprintf("resource %q: ScopeDescriptions(): %q must be an extra name declared by Scopes()", r.Name, code)))
			case !validScopeDescription(r.ScopeDescriptions[code]):
				errs = append(errs, w.at("", fmt.Sprintf("resource %q: scope %q: %s", r.Name, code, scopeDescriptionProblem)))
			}
		}
	}
	marks(v, &r)
	ms, merrs := actions(v, r.Name, w)
	r.Actions, errs = ms, append(errs, merrs...)
	if h, ok := v.(interface{ Hook() Hook }); ok {
		r.Hook = h.Hook()
		if r.Hook == nil {
			errs = append(errs, w.at("", fmt.Sprintf("resource %q: Hook() returned no hook", r.Name)))
		}
	}
	if es, ok := v.(interface{ Edges() []Edge }); ok {
		for i, e := range es.Edges() {
			if e == nil {
				errs = append(errs, w.at("", fmt.Sprintf("resource %q: edge %d is nil", r.Name, i)))
				continue
			}
			mf, p, err := e.build()
			if p.file != "" {
				w.field[mf.Name] = p
			}
			if err != nil {
				errs = append(errs, w.at(mf.Name, fmt.Sprintf("resource %q: edge %q: %v", r.Name, mf.Name, err)))
				continue
			}
			r.Fields = append(r.Fields, mf)
		}
	}
	if len(fields) == 0 && len(r.Fields) == 0 { // an edge is a field, so a join resource of edges has no Fields
		errs = append(errs, w.at("", fmt.Sprintf("resource %q: Fields() returned no field and Edges() no edge", r.Name)))
	}
	if ix, ok := v.(interface{ Indexes() []Index }); ok {
		var faults []string
		r.Uniques, r.Plain, faults = splitIndexes(ix.Indexes())
		for _, f := range faults {
			errs = append(errs, w.at("", fmt.Sprintf("resource %q: %s", r.Name, f)))
		}
	}
	if p, ok := v.(interface{ partials() []model.Index }); ok { // unexported: only a core schema has them
		r.Partials = p.partials()
	}
	if c, ok := v.(interface{ contains() []string }); ok { // unexported as well
		r.Contains = c.contains()
	}
	return r, w, errors.Join(errs...)
}

// marks reads the optional bool methods of a schema (v, a pointer to it) into r: Writers, Unstored, Immutable, Actor, NoRestore and Private.
func marks(v any, r *model.Resource) {
	if k, ok := v.(interface{ Writers() bool }); ok {
		r.Writers = k.Writers()
	}
	if u, ok := v.(interface{ Unstored() bool }); ok {
		r.Unstored = u.Unstored()
	}
	if a, ok := v.(interface{ Immutable() bool }); ok {
		r.Immutable = a.Immutable()
	}
	if a, ok := v.(interface{ Actor() bool }); ok {
		r.Actor = a.Actor()
	}
	if p, ok := v.(interface{ NoRestore() bool }); ok {
		r.NoRestore = p.NoRestore()
	}
	if p, ok := v.(interface{ Private() platform.Private }); ok && bool(p.Private()) {
		r.Private, r.NoRestore = true, true // a private record is deleted by its parent's cascade alone, and never comes back
	}
	if a, ok := v.(interface{ readOnly() bool }); ok { // unexported: only a core schema is a view
		r.ReadOnly = a.readOnly()
	}
}

// splitIndexes is the unique tuples and the names of the plain ones of xs, and the faults of how they were built: a limit or a
// deferral on a plain index, two limits on one tuple, a WhereIn with no value.
func splitIndexes(xs []Index) (uniques []model.Unique, plain [][]string, faults []string) {
	for _, x := range xs {
		what := "Unique(" + strings.Join(x.names, ", ") + ")"
		switch {
		case x.plain && (len(x.calls) > 0 || x.deferred):
			faults = append(faults, "Fields("+strings.Join(x.names, ", ")+") is a plain index: WhereNull, WhereIn and Deferred are for Unique")
		case len(x.calls) > 1:
			faults = append(faults, what+": at most one of WhereNull and WhereIn")
		case slices.Contains(x.calls, "WhereIn") && len(x.in) == 0:
			faults = append(faults, what+": WhereIn needs at least one value")
		}
		if x.plain {
			plain = append(plain, x.names)
		} else {
			uniques = append(uniques, model.Unique{Names: x.names, Field: x.field, In: x.in, Deferred: x.deferred})
		}
	}
	return uniques, plain, faults
}

// optionalMethods lists the optional methods of a schema with the signature each must have: one with another signature,
// or hidden by embedding, is a fault. A new optional method is one more row.
var optionalMethods = []struct {
	name, sig string
	has       func(any) bool
}{
	{"Plural", "Plural() string", hasMethod[interface{ Plural() string }]},
	{"Edges", "Edges() []z0.Edge", hasMethod[interface{ Edges() []Edge }]},
	{"HighImpact", "HighImpact() []z0.Op", hasMethod[interface{ HighImpact() []Op }]},
	{"Writers", "Writers() bool", hasMethod[interface{ Writers() bool }]},
	{"Unstored", "Unstored() bool", hasMethod[interface{ Unstored() bool }]},
	{"Immutable", "Immutable() bool", hasMethod[interface{ Immutable() bool }]},
	{"Actor", "Actor() bool", hasMethod[interface{ Actor() bool }]},
	{"NoRestore", "NoRestore() bool", hasMethod[interface{ NoRestore() bool }]},
	{"Private", "Private is internal to z0, remove Private() and migrate to an ordinary resource", hasMethod[interface{ Private() platform.Private }]},
	{"Comment", "Comment() string", hasMethod[interface{ Comment() string }]},
	{"ScopeDescriptions", "ScopeDescriptions() map[string]string", hasMethod[interface{ ScopeDescriptions() map[string]string }]},
	{"Scopes", "Scopes() []string", hasMethod[interface{ Scopes() []string }]},
	{"Actions", "Actions() []z0.Action", hasMethod[interface{ Actions() []Action }]},
	{"Hook", "Hook() z0.Hook", hasMethod[interface{ Hook() Hook }]},
	{"Indexes", "Indexes() []z0.Index", hasMethod[interface{ Indexes() []Index }]},
}

func hasMethod[T any](v any) bool { _, ok := v.(T); return ok }

// Index is a unique constraint over several fields, made by [Unique], or a plain index, made by [Fields]. A schema declares its
// indexes with a method Indexes() []Index.
type Index struct {
	names    []string
	plain    bool
	calls    []string // WhereNull and WhereIn, as called
	field    string
	in       []string
	deferred bool
}

// WhereNull limits the constraint to the records whose field is null: while it is not, the record holds no value and never clashes
// (a grant is unique per person and client while it is not revoked: Unique("actor", "client_id").WhereNull("revoked_at")). The field
// must be Optional. A deleted record holds none either; the limit is added to that. At most one of WhereNull and WhereIn.
func (x Index) WhereNull(field string) Index {
	x.calls, x.field, x.in = append(slices.Clone(x.calls), "WhereNull"), field, nil
	return x
}

// WhereIn limits the constraint to the records whose field is one of values, all of them values of its Enum: a record with another
// value holds none (one active and one next key for each algorithm: Unique("alg", "status").WhereIn("status", "active", "next")). A
// deleted record holds none either; the limit is added to that. At most one of WhereNull and WhereIn.
func (x Index) WhereIn(field string, values ...string) Index {
	x.calls, x.field, x.in = append(slices.Clone(x.calls), "WhereIn"), field, slices.Clone(values)
	return x
}

// Deferred has the database check the constraint when the transaction commits, not at each write, so one transaction may pass through
// a clash (retire the active key, then activate the next) and end clean; a clash left at the commit is 409, as any other. It is a
// PostgreSQL exclusion constraint, not an index, which `z0 migrate diff` adds with ALTER TABLE (it cannot be built CONCURRENTLY, so
// the table is locked while it is: for a small table of a module).
func (x Index) Deferred() Index { x.deferred = true; return x }

// Unique is a constraint: at most one live record of the resource holds a given value of all the named fields and edges together.
// A name is a field's, an edge's (the edge "tag" is the field tag_id), or the system column created_by (one record per author: an
// approval once per actor, Unique("setting", "record_version", "created_by")). A record that leaves one of them null holds no value
// and never clashes. A deleted record holds none. A resource that declares Unique("order", "tag") over two edges is a many-to-many
// join: the same pair twice is 409.
//
//	func (OrderTag) Indexes() []z0.Index { return []z0.Index{z0.Unique("order", "tag")} }
//
// Law: Unique.unique_tuple_invariant
func Unique(names ...string) Index { return Index{names: names} }

// Fields is a plain index over the named fields or edges, in that order (the edge "tag" is the field tag_id), over live records: it
// makes a read by the first name cheap, the one a policy asks of another resource (`where: {field: "owner", eq: $record.owner}`).
// It constrains nothing, opens no filter or sort of the API (a `?owner=` stays 400), and makes the field indexed for the check of a
// policy. `z0 migrate diff` builds it and the start check warns when it is missing. Fields that already lead an index (an edge, a
// Unique, a Filter or a Sort field) need none.
//
//	func (Order) Indexes() []z0.Index { return []z0.Index{z0.Fields("owner", "status")} }
func Fields(names ...string) Index { return Index{names: names, plain: true} }

// methodFault says why the optional method of a schema type (v, a pointer to it) is not the one z0 wants: it has the
// name with another signature, or two embedded types give it at the same depth so that Go selects none, and the resource
// would silently go without it (no policy, no edges). It is "" when v has no such method at all.
func methodFault(v any, resource, method, want string) string {
	t := reflect.TypeOf(v)
	if m, found := t.MethodByName(method); found {
		return fmt.Sprintf("resource %q: %s is %s (receiver first), want func (%s) %s", resource, method, m.Type, t.Elem().Name(), want)
	}
	if embs := embeddedWith(t.Elem(), method, map[reflect.Type]bool{}); len(embs) > 0 {
		embs = slices.Compact(embs) // one type reached by two paths is named once
		return fmt.Sprintf("resource %q: %s is hidden or ambiguous, embedded %s have it and Go selects none: define func (%s) %s on the resource itself", resource, method, strings.Join(embs, " and "), t.Elem().Name(), want)
	}
	return ""
}

// embeddedWith lists the embedded types below t (not through one that has the method) that have the method.
func embeddedWith(t reflect.Type, method string, seen map[reflect.Type]bool) []string {
	var out []string
	if t.Kind() != reflect.Struct || seen[t] {
		return nil
	}
	seen[t] = true
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.Anonymous {
			continue
		}
		ft := f.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		_, a := ft.MethodByName(method)
		_, b := reflect.PointerTo(ft).MethodByName(method)
		if a || b {
			out = append(out, ft.String())
		} else {
			out = append(out, embeddedWith(ft, method, seen)...)
		}
	}
	return out
}

// fieldsPos is where the Fields method of t is declared.
func fieldsPos(t reflect.Type) pos {
	m, ok := t.MethodByName("Fields")
	if !ok {
		m, ok = reflect.PointerTo(t).MethodByName("Fields")
	}
	if !ok {
		return pos{}
	}
	pc := m.Func.Pointer()
	file, line := runtime.FuncForPC(pc).FileLine(pc)
	return pos{file, line}
}

// snake is ent's rule (entc/gen/func.go), copied so a name does not change with a library: APIKey is api_key, UserID is user_id.
func snake(s string) string {
	var (
		j int
		b strings.Builder
	)
	for i := 0; i < len(s); i++ {
		r := rune(s[i])
		// A '_' goes before an upper-case letter that is not at the start or the end when the one before it is lower-case
		// ("UserInfo"), or when the next is lower-case and the previous is a letter ("HTTPServer").
		if i > 0 && i < len(s)-1 && unicode.IsUpper(r) {
			if unicode.IsLower(rune(s[i-1])) ||
				j != i-1 && unicode.IsLower(rune(s[i+1])) && unicode.IsLetter(rune(s[i-1])) {
				j = i
				b.WriteString("_")
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// nameFix is the spelling of a type name that snake reads without a guess: name itself when it already is one. The one guess is a
// run of three capitals or more followed by a single lower-case letter (PDFs: pd_fs, or pdfs?), where the last capital goes to the
// word after it. The fix writes the acronym with one capital (Pdfs). APIKey, HTTPServer, S3Bucket and OAuth2Token are not guesses.
func nameFix(name string) string {
	up := func(i int) bool { return i < len(name) && 'A' <= name[i] && name[i] <= 'Z' }
	low := func(i int) bool { return i < len(name) && 'a' <= name[i] && name[i] <= 'z' }
	fix := []byte(name)
	for i := 0; i < len(name); {
		if !up(i) {
			i++
			continue
		}
		j := i
		for up(j) {
			j++
		}
		if j-i >= 3 && low(j) && !low(j+1) {
			for k := i + 1; k < j; k++ {
				fix[k] = name[k] + 'a' - 'A' // an ASCII capital: up(k) held
			}
		}
		i = j
	}
	return string(fix)
}

// rules is ent's ruleset (person is people, child is children). Its rules match lower case only, so it pluralizes the snake name.
var rules = inflect.NewDefaultRuleset()
