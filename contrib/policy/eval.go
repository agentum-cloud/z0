// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// tri is a three-valued answer, as SQL's: a cell on a NULL is unknown. An allow row matches when every cell is true; a deny row fires
// when no cell is false, so a deny row whose cell cannot be judged denies (closed by default).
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

// ref reads a reference: the actor id or a field of the request. ok is false for a NULL (no actor, no kind).
func (f facts) ref(name string) (any, bool) {
	switch name {
	case "$actor.id":
		return f.actor, f.actor != ""
	case "$request.action":
		return f.action, f.action != ""
	case "$request.kind":
		return f.kind, true
	case "$request.anonymous":
		return f.anonymous, true
	case "$request.internal":
		return f.internal, true
	case "$request.handler":
		return f.handler, f.handler != ""
	case "$request.at":
		return f.at, !f.at.IsZero()
	}
	return nil, false
}

// val resolves a value of a cell: a literal, a reference or an offset of the instant of the request; ok is false when it is NULL.
func (f facts) val(v Value) (any, bool) {
	switch {
	case v.Ref != "":
		return f.ref(v.Ref)
	case v.Now != "":
		d, err := time.ParseDuration(v.Now)
		return f.at.Add(d), err == nil && !f.at.IsZero()
	}
	return v.Lit, v.Lit != nil
}

// rcell is a cell with its values resolved against a request and its sugar expanded: ne and not_in are an in over the closed domain of the
// RUNNING catalogue (never a list kept at save), the action "read" is get and list, and unknown says a value was NULL (no actor).
type rcell struct {
	col     col
	op      string
	vals    []any
	unknown bool
}

func (f facts) resolve(cc col, c Cell) rcell {
	rc := rcell{col: cc, op: c.Op}
	for _, v := range c.Vals {
		x, ok := f.val(v)
		if !ok {
			rc.unknown = true
			return rc
		}
		rc.vals = append(rc.vals, x)
	}
	domain := cc.domain
	if cc.Source == srcRequest && cc.Field == "action" { // "read" is the name of a get and a list together
		var vals []any
		for _, x := range rc.vals {
			if x == "read" {
				vals = append(vals, "get", "list")
			} else {
				vals = append(vals, x)
			}
		}
		if rc.op == OpEq && len(vals) != 1 {
			rc.op = OpIn
		}
		rc.vals = vals
		domain = slices.DeleteFunc(slices.Clone(domain), func(s string) bool { return s == "read" })
	}
	if c.Op == OpNe || c.Op == OpNotIn {
		out := map[string]bool{}
		for _, x := range rc.vals {
			out[fmt.Sprint(x)] = true
		}
		rc.op, rc.vals = OpIn, nil
		for _, dv := range domain {
			if !out[dv] {
				rc.vals = append(rc.vals, typed(cc.kind, dv))
			}
		}
	}
	return rc
}

// typed is a value of a closed domain as the column's kind writes it: a boolean column's domain is "true" and "false".
func typed(kind, s string) any {
	if kind == "bool" {
		return s == "true"
	}
	return s
}

// h3 is the value of the cell on x, a NULL being nil: an in of no value is false whatever x is, a NULL x or a NULL reference is unknown.
func (rc rcell) h3(x any) tri {
	switch {
	case rc.unknown:
		return triUnknown
	case rc.op == OpIn && len(rc.vals) == 0:
		return triFalse
	case x == nil:
		return triUnknown
	}
	k := rc.col.kind
	has := func(f func(int) bool) tri { // a pair that cannot be compared is unknown: it fires a deny row, and fails an allow row
		out := triFalse
		for _, v := range rc.vals {
			c, ok := order(k, x, v)
			switch {
			case !ok:
				out = max(out, triUnknown)
			case f(c):
				return triTrue
			}
		}
		return out
	}
	switch rc.op {
	case OpEq, OpIn:
		return has(func(c int) bool { return c == 0 })
	case OpLt:
		return has(func(c int) bool { return c < 0 })
	case OpLte:
		return has(func(c int) bool { return c <= 0 })
	case OpGt:
		return has(func(c int) bool { return c > 0 })
	case OpGte:
		return has(func(c int) bool { return c >= 0 })
	case OpBetween:
		lo, ok1 := order(k, x, rc.vals[0])
		hi, ok2 := order(k, x, rc.vals[1])
		switch {
		case ok1 && ok2 && lo >= 0 && hi <= 0:
			return triTrue
		case ok1 && lo < 0, ok2 && hi > 0:
			return triFalse
		case !ok1 || !ok2:
			return triUnknown
		}
		return triFalse
	}
	return triFalse
}

// order compares a value of a record or a request with a value of a cell as the column's kind orders them; ok is false when they are not
// comparable (the cell is then false). Numbers and decimals compare as exact fractions, instants as instants, the rest as the text.
func order(kind string, x, v any) (int, bool) {
	switch kind {
	case "int", "decimal":
		a, b := rat(x), rat(v)
		if a == nil || b == nil {
			return 0, false
		}
		return a.Cmp(b), true
	case "time":
		a, b := instant(x), instant(v)
		if a.IsZero() || b.IsZero() {
			return 0, false
		}
		return a.Compare(b), true
	case "bool":
		a, ok1 := x.(bool)
		b, ok2 := v.(bool)
		if !ok1 || !ok2 {
			return 0, false
		}
		if a == b {
			return 0, true
		}
		return 1, true
	}
	a, ok1 := x.(string)
	b, ok2 := v.(string)
	if !ok1 || !ok2 {
		return 0, false
	}
	return cmp.Compare(a, b), true
}

// rat reads a number as an exact fraction: a json.Number or a decimal string as the stores give them, and every Go integer and float a
// hand-built record may hold. Anything else (a NaN, a list, a struct) is not a number: nil.
func rat(x any) *big.Rat {
	r := new(big.Rat)
	switch n := x.(type) {
	case json.Number:
		return ratOf(r, n.String())
	case string:
		return ratOf(r, n)
	case int:
		return r.SetInt64(int64(n))
	case int8:
		return r.SetInt64(int64(n))
	case int16:
		return r.SetInt64(int64(n))
	case int32:
		return r.SetInt64(int64(n))
	case int64:
		return r.SetInt64(n)
	case uint:
		return r.SetUint64(uint64(n))
	case uint8:
		return r.SetUint64(uint64(n))
	case uint16:
		return r.SetUint64(uint64(n))
	case uint32:
		return r.SetUint64(uint64(n))
	case uint64:
		return r.SetUint64(n)
	case float32:
		return r.SetFloat64(float64(n)) // nil for a NaN or an infinity
	case float64:
		return r.SetFloat64(n)
	}
	return nil
}

func ratOf(r *big.Rat, s string) *big.Rat {
	if _, ok := r.SetString(s); !ok {
		return nil
	}
	return r
}

func instant(x any) time.Time {
	switch t := x.(type) {
	case time.Time:
		return t
	case string:
		if v, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return v
		}
	}
	return time.Time{}
}

// meets is true when the two lists of ids have one in common.
func meets(a, b []string) bool {
	return slices.ContainsFunc(a, func(x string) bool { return slices.Contains(b, x) })
}

// requestTri judges a cell of a $request or $actor column, once, in Go. The writers cell cannot be judged (it is unknown) with no
// requester ids or no recorded writers: a deny row then fires, and an allow row does not match.
func (f facts) requestTri(cc col, c Cell) tri {
	if cc.kind == "writers" {
		switch {
		case len(f.ids) == 0 || len(f.writers) == 0:
			return triUnknown
		case meets(f.ids, f.writers):
			return triTrue
		}
		return triFalse
	}
	if cc.kind == kindSet {
		return f.setTri(cc, c)
	}
	var x any
	switch {
	case cc.Source == srcActor && cc.Field == "present":
		x = f.present
	case cc.Source == srcActor && cc.Field == "direct": // known for a present actor (the empty chain is direct), NULL with no actor
		if f.present {
			x = len(f.via) == 0
		}
	case cc.Source == srcActor:
		if f.actor != "" {
			x = f.actor
		}
	case cc.Field == "action":
		x = f.action
	case cc.Field == "kind":
		x = f.kind
	case cc.Field == "token":
		if f.token != "" {
			x = f.token
		}
	case cc.Field == "anonymous":
		x = f.anonymous
	case cc.Field == "internal":
		x = f.internal
	case cc.Field == "handler":
		x = f.handler // "" for a request through no handler: a value, as internal is, never NULL
	case cc.Field == "at":
		if !f.at.IsZero() {
			x = f.at
		}
	}
	return f.resolve(cc, c).h3(x)
}

// setTri judges has and lacks of a constant on a set source. The set is NULL (unknown) when it is absent: the scopes of a request with no token,
// the chain of a request with no actor; a known set answers, the empty one included (has is false, lacks is true).
func (f facts) setTri(cc col, c Cell) tri {
	known, set := f.held, f.scopes
	if cc.Source == srcActor {
		known, set = f.present, f.via
	}
	x, _ := f.val(c.Vals[0])
	if s, _ := x.(string); !known || s == "" {
		return triUnknown
	}
	in := slices.Contains(set, x.(string))
	if in == (c.Op == OpHas) {
		return triTrue
	}
	return triFalse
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
	f := factsOf(req, res, cr)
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
				v, err := cellTri(f, cols[c.Column], c, rec, rd, cat, res)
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

// cell judges one cell of a row on the record: the request cells from the request's facts, a record cell on the record's value, an exists
// cell through the reader.
func cellTri(f facts, cc col, c Cell, rec map[string]any, rd z0.Reader, cat Catalogue, res Resource) (tri, error) {
	switch cc.Source {
	case srcRequest, srcActor:
		return f.requestTri(cc, c), nil
	case srcRecord:
		return f.resolve(cc, c).h3(rec[cc.Field]), nil
	}
	if rd == nil {
		return triUnknown, fmt.Errorf("policy: an exists cell needs a reader")
	}
	rel, ref, _ := strings.Cut(cc.Field, ".")
	where := make([]json.RawMessage, len(c.Where))
	copy(where, c.Where)
	node, _ := json.Marshal(map[string]any{"all": where})
	cond, err := z0.ParseCondition(node)
	if err != nil {
		return triUnknown, err
	}
	id, _ := rec["id"].(string)
	// the record in hand is a slot of the bind: {"ref": "$record.f"} is its value, a NULL one a condition no record meets
	filter, err := cond.Bind(z0.Env{At: f.at, Mode: z0.ModeScope, Slots: map[string]z0.Slot{
		z0.SubjectSlot: {Fields: fieldInfos(cat[rel])}, "actor": {Fields: []z0.FieldInfo{{Name: "id", Kind: "string"}}, Rec: map[string]any{"id": nilIfEmpty(f.actor)}},
		"record": {Fields: fieldInfos(res), Rec: rec},
	}})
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

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
