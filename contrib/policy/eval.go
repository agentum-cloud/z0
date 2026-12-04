// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// tri is a three-valued answer, as SQL's: a cell on a NULL is unknown. An allow row matches when every cell is true; a deny row fires
// when no cell is false, so a deny row whose cell cannot be judged denies (closed by default). The one judge is the binder and the
// evaluator of core: a cell is the conditions of [desugar].
type tri int8

const (
	triFalse tri = iota
	triUnknown
	triTrue
)

// A Credential is what a request carries of its token, which a [z0.Request] does not: its kind and its scopes. Held is false for a request
// with no token (a visitor, a request with no sign-in): then the token kind and the scopes are NULL. With a token the scopes are KNOWN, so a
// token with none (Scopes nil or empty alike) has the empty set. Kind is the token's kind as the issuer set it, "" when it set none.
type Credential struct {
	Held   bool
	Kind   string
	Scopes []string
}

// CredentialFrom reads the credential of the request from the [z0.Principal] of ctx: none without a Principal, else its scopes and the claim
// token_kind.
func CredentialFrom(ctx context.Context) Credential {
	p, ok := z0.PrincipalFrom(ctx)
	if !ok {
		return Credential{}
	}
	k, _ := p.Claims["token_kind"].(string)
	return Credential{Held: true, Kind: k, Scopes: p.Scopes}
}

// facts are what a row may test of a request, read once: the action (the move, else the operation), the kind (never NULL: "" is unknown) and
// the actor id ("" is NULL), whether there is an actor, the ids of the requester and of every writer of the record (the actor and the agent
// behind each), the chain of agents behind the actor, the kind and the scopes of the token, and the fields a patch changes.
type facts struct {
	action, kind, actor string
	anonymous, present  bool
	internal            bool   // the request is the engine's own bookkeeping: Request.Internal
	handler             string // the handler whose api made it: Request.Handler, "" is NULL
	at                  time.Time
	ids, writers        []string
	via                 []string // the chain of a present actor: known, empty when direct; NULL (unknown) when there is no actor
	token               string   // "" is NULL: no token, or a kind outside TokenKinds
	scopes              []string // known when held
	held                bool
	changed             []string
}

func factsOf(req z0.Request, res Resource, cr Credential) facts {
	f := facts{action: cmp.Or(req.Move, string(req.Op)), kind: cmp.Or(string(req.Kind), "unknown"), actor: req.Actor, anonymous: req.Anonymous, internal: req.Internal, handler: req.Handler, at: req.At,
		present: req.Actor != "", held: cr.Held, scopes: cr.Scopes}
	if f.present && req.Via != "" {
		f.via = []string{req.Via}
	}
	if cr.Held && slices.Contains(TokenKinds, cr.Kind) {
		f.token = cr.Kind
	}
	for _, id := range []string{req.Actor, req.Via} {
		if id != "" {
			f.ids = append(f.ids, id)
		}
	}
	for _, a := range req.Writers {
		for _, id := range []string{a.Actor, a.Via} {
			if id != "" {
				f.writers = append(f.writers, id)
			}
		}
	}
	if req.Move == "" && req.Old != nil && req.New != nil { // a move row never reads fields: the move is asked as itself, then as a patch
		// every key of either record, not only the catalogue's: a key the catalogue lacks (added since it was read, a hook's, a
		// differently cased one) that changes is a field no row names, so a row that lists fields does not match (closed)
		for name := range req.Old {
			f.addChanged(res, name, req)
		}
		for name := range req.New {
			if _, both := req.Old[name]; !both {
				f.addChanged(res, name, req)
			}
		}
		slices.Sort(f.changed)
	}
	return f
}

// stamps are what z0 sets itself on a record: a write never changes them by choosing, and no row names them.
var stamps = []string{"id", "version", "created_at", "updated_at", "created_by", "updated_by", "deleted_at", "deleted_by"}

func (f *facts) addChanged(res Resource, name string, req z0.Request) {
	if fl, known := res.Fields[name]; (known && fl.System) || slices.Contains(stamps, name) {
		return
	}
	if !reflect.DeepEqual(req.Old[name], req.New[name]) {
		f.changed = append(f.changed, name)
	}
}

// fieldsOK is true when the row names no fields, or every field the request changes.
func (f facts) fieldsOK(r Row) bool {
	if !r.HasFields {
		return true
	}
	for _, c := range f.changed {
		if !slices.Contains(r.Fields, c) {
			return false
		}
	}
	return true
}

// env is what the binder reads of the request: the fields of the record asked, and the slots actor and request. A key that is absent is
// NULL. The columns of a row read the slots, and so do the references of its values; the names no reference of a document may say
// (actor.writer, request.handler_value, request.token, the sets) are read by [desugar] alone.
func (f facts) env(res Resource) z0.Env {
	actor := map[string]any{"present": f.present}
	request := map[string]any{"action": f.action, "kind": f.kind, "anonymous": f.anonymous, "internal": f.internal, "handler_value": f.handler}
	set := func(m map[string]any, name, v string) {
		if v != "" {
			m[name] = v
		}
	}
	set(actor, "id", f.actor)
	if f.present { // the chain of a present actor is known, empty when direct
		actor["direct"], actor["via"] = len(f.via) == 0, f.via
	}
	if len(f.ids) > 0 { // the requester and the agent behind them, as the writers cell asks each
		actor["writer"], actor["writer_via"] = f.ids[0], f.ids[len(f.ids)-1]
	}
	set(request, "handler", f.handler)
	set(request, "token", f.token)
	if f.held {
		request["scopes"] = f.scopes
	}
	if len(f.writers) > 0 { // no recorded writer is NULL, not the empty set
		request["writers"] = f.writers
	}
	at := f.at
	if at.IsZero() { // the binder needs an instant; request.at stays NULL, and so does a now for resolved
		at = time.Unix(0, 0)
	} else {
		request["at"] = at.UTC().Format(time.RFC3339Nano)
	}
	field := func(name, kind string) z0.FieldInfo { return z0.FieldInfo{Name: name, Kind: kind} }
	return z0.Env{At: at, Mode: z0.ModeScope, Slots: map[string]z0.Slot{
		z0.SubjectSlot: {Fields: fieldInfos(res)},
		"actor": {Rec: actor, Fields: []z0.FieldInfo{field("id", "string"), field("present", "bool"), field("direct", "bool"), field("via", "[]string"),
			field("writer", "string"), field("writer_via", "string")}},
		"request": {Rec: request, Fields: []z0.FieldInfo{field("action", "string"), field("kind", "string"), field("anonymous", "bool"), field("internal", "bool"),
			field("handler", "string"), field("handler_value", "string"), field("token", "string"), field("at", "time"), field("scopes", "[]string"),
			field("writers", "[]string")}},
	}}
}

// resolved says whether every value of the cell is not NULL for the request of env.
func (f facts) resolved(env z0.Env, c Cell) bool {
	return !slices.ContainsFunc(c.Vals, func(v Value) bool {
		slot, field, _ := strings.Cut(strings.TrimPrefix(v.Ref, "$"), ".")
		return v.Ref != "" && env.Slots[slot].Rec[field] == nil || v.Now != "" && f.at.IsZero()
	})
}

// desugar is the cell of the table format as the nodes of a [z0.Condition] on field, all of which it asks: between is a gte and a lte, the
// action "read" is get and list, includes_actor is that the writers have either id of the requester.
func desugar(cc col, c Cell, field string) []any {
	one := func(op string, v any) any { return map[string]any{"field": field, op: v} }
	val := func(v Value) json.RawMessage { return v.json() }
	switch c.Op {
	case OpExists:
		rel, ref, _ := strings.Cut(cc.Field, ".")
		return []any{existsNode(rel, ref, c.Where)}
	case OpIncludesActor:
		writers := func(ref string) any { return one(OpHas, map[string]string{"ref": ref}) }
		return []any{map[string]any{"any": []any{writers("$actor.writer"), writers("$actor.writer_via")}}}
	case OpBetween:
		return []any{one(OpGte, val(c.Vals[0])), one(OpLte, val(c.Vals[1]))}
	}
	vals, read := []json.RawMessage{}, false
	for _, v := range c.Vals {
		if isAction(cc) && v.Lit == "read" {
			vals, read = append(vals, val(Value{Lit: "get"}), val(Value{Lit: "list"})), true
		} else {
			vals = append(vals, val(v))
		}
	}
	switch {
	case c.Op == OpIn || c.Op == OpNotIn:
		return []any{one(c.Op, vals)}
	case read && c.Op == OpEq:
		return []any{one(OpIn, vals)}
	case read && c.Op == OpNe:
		return []any{one(OpNotIn, vals)}
	}
	return []any{one(c.Op, vals[0])}
}

// parseCell is the cell as the shared conditions it stands for, all of which must hold. A column of the request or the actor is the left
// side $request.f or $actor.f, a record column is the field named by prefix and its name.
func parseCell(cc col, c Cell, prefix string) ([]z0.Condition, error) {
	field := prefix + cc.Field
	switch {
	case cc.Source == srcRequest && cc.Field == "handler": // the column reads "" for a request through no handler, a value; the reference is NULL
		field = "$request.handler_value"
	case cc.Source == srcRequest || cc.Source == srcActor:
		field = cc.Source + "." + cc.Field
	}
	var out []z0.Condition
	for _, n := range desugar(cc, c, field) {
		b, err := json.Marshal(n)
		if err != nil {
			return nil, err
		}
		cond, err := z0.ParseCondition(b)
		if err != nil {
			return nil, err
		}
		out = append(out, cond)
	}
	return out, nil
}

// null is the constant NULL of a bound condition, which no constructor of a [z0.Filter] writes: it is asked of the binder.
var null = func() z0.Filter {
	c, err := z0.ParseCondition([]byte(`{"field":"$actor.id","eq":""}`))
	if err != nil {
		panic(err)
	}
	f, err := c.Bind(facts{}.env(Resource{}))
	if err != nil {
		panic(err)
	}
	return f
}()

// constant reads a bound condition that is TRUE, FALSE or NULL; ok is false for one a record decides.
func constant(f z0.Filter) (v tri, ok bool) {
	switch {
	case reflect.DeepEqual(f, z0.All()):
		return triTrue, true
	case reflect.DeepEqual(f, z0.Any()):
		return triFalse, true
	case reflect.DeepEqual(f, null):
		return triUnknown, true
	}
	return triUnknown, false
}

// An Answer is the verdict of [Document.Eval]: Allow, the keys of the rows that decided (the allow rows that matched, or the deny rows that
// fired), the audit rows that would have denied, and Closed, the reason the resource is closed (the catalogue lacks a name a row uses).
type Answer struct {
	Allow       bool
	Rows, Audit []string
	Closed      string
}

// Eval is the reference of the engine, the meaning the compiled [z0.Rule] must have: some enabled allow row of an enabled table of the
// resource matches the request and the record, and no enforced deny row fires. A cell on NULL is unknown: it fails an allow row and fires a
// deny row. rd answers the exists cells (nil when there are none). Rows and tables are sets: the order changes nothing.
// rec is in the Record form, as a store gives it: a value of another shape under a record cell is an error.
func (d Document) Eval(cat Catalogue, rd z0.Reader, req z0.Request, rec map[string]any) (Answer, error) {
	return d.EvalWith(cat, rd, req, Credential{}, rec)
}

// EvalWith is [Document.Eval] for a request whose token is cr (Eval is the request with no token).
func (d Document) EvalWith(cat Catalogue, rd z0.Reader, req z0.Request, cr Credential, rec map[string]any) (Answer, error) {
	var a Answer
	res := cat[req.Resource]
	var tables []Table
	for _, t := range d.Tables {
		if t.Resource == req.Resource {
			tables = append(tables, t)
		}
	}
	if err := (Document{Schema: 1, Tables: tables}).Validate(cat); err != nil || res.Name == "" {
		a.Closed = closedReason(err, req.Resource)
		return a, nil
	}
	if req.At.IsZero() { // as the compiled rule does
		req.At = time.Now()
	}
	f := factsOf(req, res, cr)
	env := f.env(res)
	env.Slots["record"] = z0.Slot{Fields: fieldInfos(res), Rec: rec} // the record in hand: its columns and $record.f are constants
	var allows, denies []string
	for _, t := range tables {
		if t.Disabled {
			continue
		}
		cols := columns(res, t)
		for _, r := range t.Rows {
			if r.Disabled {
				continue
			}
			deny := r.Effect == "deny"
			fires := f.fieldsOK(r) || deny
			for _, c := range r.When {
				if !fires {
					break
				}
				v, err := cellTri(env, cols[c.Column], c, rec, rd, cat)
				if err != nil {
					return Answer{}, err
				}
				fires = v == triTrue || deny && v == triUnknown
			}
			switch {
			case !fires:
			case !deny:
				allows = append(allows, r.Key)
			case t.Mode == audit || r.Mode == audit:
				a.Audit = append(a.Audit, r.Key)
			default:
				denies = append(denies, r.Key)
			}
		}
	}
	slices.Sort(allows)
	slices.Sort(denies)
	slices.Sort(a.Audit)
	switch {
	case len(denies) > 0:
		a.Rows = denies
	case len(allows) > 0:
		a.Allow, a.Rows = true, allows
	}
	return a, nil
}

func closedReason(err error, resource string) string {
	if e, ok := err.(*Error); ok && len(e.Faults) > 0 {
		return fmt.Sprintf("%s: %s at %s", resource, e.Faults[0].Detail, e.Faults[0].Pointer)
	}
	return fmt.Sprintf("%s: the app has no such resource", resource)
}

// columns resolves the columns of a table (a column the catalogue lacks is left out: Validate has closed the resource).
func columns(res Resource, t Table) map[string]col {
	cols := map[string]col{}
	for _, c := range t.Columns {
		if cc, bad := resolve(res, c); bad == "" {
			cols[c.Key] = cc
		}
	}
	return cols
}

// cellTri judges one cell of a row on the record in hand: the bind of its conditions folds to a constant, but for an exists, which asks the
// reader.
func cellTri(env z0.Env, cc col, c Cell, rec map[string]any, rd z0.Reader, cat Catalogue) (tri, error) {
	if cc.Source != srcExists {
		conds, err := parseCell(cc, c, "$record.")
		if err != nil {
			return triUnknown, err
		}
		out := triTrue
		for _, cond := range conds {
			filter, err := cond.Bind(env)
			if err != nil {
				return triUnknown, err
			}
			v, _ := constant(filter)
			out = min(out, v)
		}
		return out, nil
	}
	if rd == nil {
		return triUnknown, fmt.Errorf("policy: an exists cell needs a reader")
	}
	rel, ref, _ := strings.Cut(cc.Field, ".")
	node, _ := json.Marshal(map[string]any{"all": c.Where})
	cond, err := z0.ParseCondition(node)
	if err != nil {
		return triUnknown, err
	}
	id, _ := rec["id"].(string)
	// the record in hand is a slot of the bind: {"ref": "$record.f"} is its value, a NULL one a condition no record meets
	env.Slots = maps.Clone(env.Slots)
	env.Slots[z0.SubjectSlot] = z0.Slot{Fields: fieldInfos(cat[rel])}
	filter, err := cond.Bind(env)
	if err != nil {
		return triUnknown, err
	}
	conds := []z0.Filter{filter}
	if ref != "" {
		conds = append(conds, z0.Eq(ref, id))
	}
	rows, err := rd.List(rel, 1, conds...)
	if err != nil {
		return triUnknown, err
	}
	if len(rows) > 0 {
		return triTrue, nil
	}
	return triFalse, nil
}
