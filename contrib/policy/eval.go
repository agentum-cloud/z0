// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// tri is a three-valued answer, as SQL's: a condition on a NULL is unknown. An allow row matches when it is true; a deny row fires
// when it is not false, so a deny row that cannot be judged denies (closed by default). The one judge is the binder and the
// evaluator of core: a row is its [z0.Condition].
type tri int8

const (
	triFalse tri = iota
	triUnknown
	triTrue
)

// A Credential is what a request carries of its token, which a [z0.Request] does not: its kind and its scopes. Held is false for a request
// with no token (a visitor, a request with no sign-in): then the token kind and the scopes are NULL. With a token the scopes are KNOWN, so a
// token with none (Scopes nil or empty alike) has the empty set. Kind is the token's kind as the issuer set it, "" when it set none.
// AMR is how the login was proven (RFC 8176), nil when the token says nothing of it (NULL; an empty list is the known empty set), and
// AuthTime is the instant of that login, zero when the token has none.
type Credential struct {
	Held     bool
	Kind     string
	Scopes   []string
	AMR      []string
	AuthTime time.Time
}

// CredentialFrom reads the credential of the request from the [z0.Principal] of ctx: none without a Principal, else its scopes and the claims
// token_kind, amr (a []string) and auth_time (an int64, Unix seconds). Those are the Go types contrib/identity sets: the claims of an outside
// token, decoded from JSON, have other types ([]any, float64) and read as NULL.
func CredentialFrom(ctx context.Context) Credential {
	p, ok := z0.PrincipalFrom(ctx)
	if !ok {
		return Credential{}
	}
	return credentialOf(p)
}

func credentialOf(p z0.Principal) Credential {
	cr := Credential{Held: true, Scopes: p.Scopes}
	cr.Kind, _ = p.Claims["token_kind"].(string)
	cr.AMR, _ = p.Claims["amr"].([]string)
	if t, ok := p.Claims["auth_time"].(int64); ok {
		cr.AuthTime = time.Unix(t, 0)
	}
	return cr
}

// facts are what a row may test of a request, read once: the action (the move, else the operation), the kind (never NULL: "" is unknown) and
// the actor id ("" is NULL), whether there is an actor, the ids of the requester and of every writer of the record (the actor and the agent
// behind each), the chain of agents behind the actor, the kind and the scopes of the token, how and when its login was proven, and the fields a patch changes.
type facts struct {
	action, kind, actor string
	anonymous, present  bool
	internal            bool   // the request is the engine's own bookkeeping: Request.Internal
	handler             string // the handler whose api made it: Request.Handler, "" for none
	at                  time.Time
	ids, writers        []string
	via                 []string // the chain of a present actor: known, empty when direct; NULL (unknown) when there is no actor
	token               string   // "" is NULL: no token, or a kind outside TokenKinds
	scopes              []string // known when held
	held                bool
	amr                 []string  // nil is NULL: the token says nothing of how its login was proven
	authTime            time.Time // zero is NULL
	changed             []string
	old, new            map[string]any // $old and $new: the record before and after the write
}

func factsOf(req z0.Request, res Resource, cr Credential) facts {
	f := facts{action: cmp.Or(req.Move, string(req.Op)), kind: cmp.Or(string(req.Kind), "unknown"), actor: req.Actor, anonymous: req.Anonymous, internal: req.Internal, handler: req.Handler, at: req.At,
		present: req.Actor != "", held: cr.Held, scopes: cr.Scopes, amr: cr.AMR, authTime: cr.AuthTime, old: req.Old, new: req.New}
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
var stamps = []string{"id", "version", "created_at", "updated_at", "created_by", "updated_by", "created_kind", "created_via", "deleted_at", "deleted_by"}

func (f *facts) addChanged(res Resource, name string, req z0.Request) {
	if fl, known := res.Fields[name]; (known && fl.System) || slices.Contains(stamps, name) {
		return
	}
	if !reflect.DeepEqual(req.Old[name], req.New[name]) {
		f.changed = append(f.changed, name)
	}
}

// env is what the binder reads of the request: the fields of the record asked, and the slots actor and request. A key that is absent is
// NULL. $old and $new are the record before and after the write; $actor.writer and
// $actor.writer_via are the actor and the agent behind them, as $request.writers is asked for each.
func (f facts) env(res Resource) z0.Env {
	actor := map[string]any{"present": f.present}
	request := map[string]any{"action": f.action, "kind": f.kind, "anonymous": f.anonymous, "internal": f.internal, "handler": f.handler} // the handler is "" for a request through none, as the kind is "unknown": a value, so a deny row on one handler leaves a person alone
	if f.handler != "" {                                                                                                                  // the reference is NULL for none
		request[handlerRef] = f.handler
	}
	set := func(m map[string]any, name, v string) {
		if v != "" {
			m[name] = v
		}
	}
	set(actor, "id", f.actor)
	if f.present { // the chain of a present actor is known, empty when direct
		actor["direct"], actor["via"] = len(f.via) == 0, f.via
	}
	if len(f.ids) > 0 { // the requester and the agent behind them
		actor["writer"], actor["writer_via"] = f.ids[0], f.ids[len(f.ids)-1]
	}
	set(request, "token", f.token)
	if f.held {
		request["scopes"] = f.scopes
	}
	if f.amr != nil {
		request["amr"] = f.amr
	}
	if len(f.writers) > 0 { // no recorded writer is NULL, not the empty set
		request["writers"] = f.writers
	}
	at := f.at
	if at.IsZero() { // the binder needs an instant; request.at stays NULL, and so does a now for resolved
		at = time.Unix(0, 0)
	} else {
		request["at"] = at.UTC().Format(time.RFC3339Nano)
		if !f.authTime.IsZero() { // whole seconds from the login to the request
			request["auth_age"] = int64(at.Sub(f.authTime) / time.Second)
		}
	}
	field := func(name, kind string) z0.FieldInfo { return z0.FieldInfo{Name: name, Kind: kind} }
	return z0.Env{At: at, Slots: map[string]z0.Slot{
		z0.SubjectSlot: {Fields: fieldInfos(res)},
		"old":          {Fields: fieldInfos(res), Rec: f.old},
		"new":          {Fields: fieldInfos(res), Rec: f.new},
		"actor": {Rec: actor, Fields: []z0.FieldInfo{field("id", "string"), field("present", "bool"), field("direct", "bool"), field("via", "[]string"),
			field("writer", "string"), field("writer_via", "string")}},
		"request": {Rec: request, Fields: []z0.FieldInfo{field("action", "string"), field("kind", "string"), field("anonymous", "bool"), field("internal", "bool"),
			field("handler", "string"), field(handlerRef, "string"), field("token", "string"), field("at", "time"), field("scopes", "[]string"),
			field("writers", "[]string"), field("amr", "[]string"), field("auth_age", "int")}},
	}}
}

// withRelated adds the declared fields of every resource the inputs aggregate.
func withRelated(env z0.Env, cat Catalogue, inputs json.RawMessage) z0.Env {
	for _, rel := range aggregated(decoded(inputs)) {
		env.Slots[z0.ExistsSlot(rel)] = z0.Slot{Fields: fieldInfos(cat[rel])}
	}
	return env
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
// fired), and Closed, the reason the resource is closed (the catalogue lacks a name a row uses).
type Answer struct {
	Allow  bool
	Rows   []string
	Closed string
}

// Eval is the reference of the engine, the meaning the compiled [z0.Rule] must have: some allow row of a table of the resource matches
// the request and the record, no deny row fires, and a patch changes only fields the matching allow rows give (all of them when one gives
// no list). A condition on NULL is unknown: it fails an allow row and fires a deny row. rec is in the Record form, as a store gives it.
// A row that reads an aggregate is judged on the stored record, which rd lists (rd may be nil when no row does).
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
	var allows, denies []string
	given, free := map[string]bool{}, false
	for _, t := range tables {
		env := withRelated(f.env(res), cat, t.Inputs)
		env.Slots["record"] = z0.Slot{Fields: fieldInfos(res), Rec: rec} // the record in hand: its fields are constants
		if t.Inputs != nil {
			in, err := z0.ParseInputs(boundRefs(t.Inputs))
			if err != nil {
				return Answer{}, err
			}
			env.Inputs = in
		}
		for _, r := range t.Rows {
			v, err := rowTri(env, r.When, res.Name, rec, rd)
			if err != nil {
				return Answer{}, err
			}
			switch {
			case r.Then.Effect == deny && v != triFalse:
				denies = append(denies, r.Key)
			case r.Then.Effect == allow && v == triTrue:
				allows = append(allows, r.Key)
				free = free || !r.Then.HasFields
				for _, name := range r.Then.Fields {
					given[name] = true
				}
			}
		}
	}
	slices.Sort(allows)
	slices.Sort(denies)
	switch {
	case len(denies) > 0:
		a.Rows = denies
	case len(allows) > 0 && (free || !slices.ContainsFunc(f.changed, func(c string) bool { return !given[c] })):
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

// rowTri judges the condition of a row on the record in hand: a field of the record is read as "$record.f", so the bind folds to a
// constant, but for an aggregate, which asks rd whether the stored record meets the condition, and whether it meets its negation.
func rowTri(env z0.Env, when json.RawMessage, resource string, rec map[string]any, rd z0.Reader) (tri, error) {
	if when == nil {
		return triTrue, nil
	}
	tree := decoded(when)
	atoms(tree, func(a map[string]any) {
		if field, _ := a["field"].(string); !strings.HasPrefix(field, "$") {
			a["field"] = "$record." + field
		}
	})
	b, err := json.Marshal(tree)
	if err != nil {
		return triUnknown, err
	}
	cond, err := z0.ParseCondition(boundRefs(b))
	if err != nil {
		return triUnknown, err
	}
	filter, err := cond.Bind(env)
	if err != nil {
		return triUnknown, err
	}
	if v, ok := constant(filter); ok {
		return v, nil
	}
	id, _ := rec["id"].(string)
	if rd == nil || id == "" {
		return triUnknown, errors.New("policy: an aggregate is judged on a stored record, with a reader")
	}
	return storedTri(rd, resource, id, filter)
}

// storedTri judges a bound condition on the stored record id.
func storedTri(rd z0.Reader, resource, id string, filter z0.Filter) (tri, error) {
	return triOn(onStored(rd, resource, id), filter)
}

// onStored says whether the stored record id meets a condition.
func onStored(rd z0.Reader, resource, id string) func(z0.Filter) (bool, error) {
	return func(f z0.Filter) (bool, error) {
		rows, err := rd.List(resource, 1, f, z0.Eq("id", id))
		return len(rows) > 0, err
	}
}

// triOn judges a bound condition on one record: true when it meets it, false when it meets its negation, else unknown.
func triOn(holds func(z0.Filter) (bool, error), filter z0.Filter) (tri, error) {
	if in, err := holds(filter); err != nil || in {
		return triTrue, err
	}
	if in, err := holds(z0.Unless(z0.All(), filter)); err != nil || in {
		return triFalse, err
	}
	return triUnknown, nil
}
