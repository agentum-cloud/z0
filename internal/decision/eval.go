// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// A row is judged three-valued, as SQL's (model.Tri): a condition on a NULL is unknown. An allow row matches when it is true; a deny row
// fires when it is not false, so a deny row that cannot be judged denies (closed by default). The one judge is the binder and the
// evaluator of core: a row is its [condition.Node].

// A Credential is what a request carries of its token, which a [z0.Request] does not: its kind and its scopes. Held is false for a request
// with no token (a visitor, a request with no sign-in): then the token kind and the scopes are NULL. With a token the scopes are KNOWN, so a
// token with none (Scopes nil or empty alike) has the empty set. Kind is the token's kind as the issuer set it, "" when it set none.
// AMR is how the login was proven (RFC 8176), nil when the token says nothing of it (NULL; an empty list is the known empty set), and
// AuthTime is the instant of that login, zero when the token has none. Owner is the one fact beside it that no token carries: whether the actor
// is an owner now ([credentialFor]), nil when the table does not read it or the set cannot be read (NULL).
type Credential struct {
	Held     bool
	Kind     string
	Scopes   []string
	AMR      []string
	AuthTime time.Time
	Owner    *bool
}

// ownerSource is the one source of a row that is no part of the request: the owners in force say it, in the database.
const ownerSource = "$actor.owner"

// readsOwner says a row or an input of the checked table t reads [ownerSource].
// Law: Sources.owner_unread_changes_nothing
func readsOwner(t Table) (found bool) {
	see := func(name string, _ bool) { found = found || name == ownerSource }
	if t.Inputs != nil {
		inputs, _ := condition.ParseInputs(t.Inputs) // checked
		for _, in := range inputs {
			eachValueName(in.Value, see)
		}
	}
	for _, r := range t.Rows {
		if r.When != nil {
			n, _ := condition.ParseNode(r.When) // checked
			eachName(n, see)
		}
	}
	return found
}

// credentialFor is the credential of the token of ctx, with whether actor is an owner now for a table that reads it: its id, as the text
// $actor.id compares, is one of the ids of the newest declaration, which rd reads in the judge's own snapshot. The actor is asked and never its
// chain, so an agent of an owner is one and a flow's run is not. It is asked at each judgement and kept in no plan (a plan is kept by the text of
// its table) and in no token. A failed read is the transaction's error; a set that is no list, and a reader that has none, say nothing (NULL).
// Law: Sources.owner_exact
func credentialFor(ctx context.Context, rd model.Reader, actor string, reads bool) (Credential, error) {
	cr := credentialFrom(ctx)
	set, ok := rd.(interface{ OwnerIDs() (string, error) })
	if !reads || !ok || actor == "" { // no actor: no owner, with no read ([Facts.env])
		return cr, nil
	}
	text, err := set.OwnerIDs()
	if err != nil {
		return cr, err
	}
	ids := []string{}
	if text != "" && json.Unmarshal([]byte(text), &ids) != nil || ids == nil {
		return cr, nil
	}
	in := slices.Contains(ids, actor)
	cr.Owner = &in
	return cr, nil
}

// CredentialOf is the credential of a token of scopes and claims: the claims token_kind, amr (a []string) and auth_time (Unix seconds: an
// int64 as contrib/identity sets it, or a float64 or a json.Number as an outside issuer's claim decodes from JSON, a fraction dropped). An amr
// of another Go type ([]any) reads as NULL, and so does an auth_time that is no instant.
func CredentialOf(scopes []string, claims map[string]any) Credential {
	cr := Credential{Held: true, Scopes: scopes}
	cr.Kind, _ = claims["token_kind"].(string)
	cr.AMR, _ = claims["amr"].([]string)
	cr.AuthTime = unixOf(claims["auth_time"])
	return cr
}

// unixOf is the instant of Unix seconds v, zero when v is none: NaN, an infinity and a value past ±2^62 seconds are none.
func unixOf(v any) time.Time {
	switch t := v.(type) {
	case int64:
		return time.Unix(t, 0)
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return time.Time{}
		}
		return unixOf(f)
	case float64:
		if math.Abs(t) < 1<<62 {
			return time.Unix(int64(t), 0)
		}
	}
	return time.Time{}
}

// Facts are what a row may test of a request, read once: the action (the declared one, else the operation), the kind (never NULL: "" is unknown) and
// the actor id ("" is NULL), whether there is an actor, the ids of every writer of the record (the actor and the agent
// behind each), the chain of agents behind the actor, the kind and the scopes of the token, how and when its login was proven, and the fields a patch changes.
type Facts struct {
	action, kind, actor string
	approval            string // the approval_request the request cites ($request.approval_request): "" is NULL
	anonymous, present  bool
	owner               *bool  // whether the actor is an owner now: nil is NULL (with no actor it is FALSE)
	handler             string // the handler whose api made it: Request.Handler, "" for none
	at                  time.Time
	writers             []string
	via                 []string // the chain of a present actor: known, empty when direct; NULL (unknown) when there is no actor
	token               string   // "" is NULL: no token, or a kind outside TokenKinds
	scopes              []string // known when held
	held                bool
	amr                 []string  // nil is NULL: the token says nothing of how its login was proven
	authTime            time.Time // zero is NULL
	changed             []string
	old, new            map[string]any // $old and $new: the record before and after the write
	unasked             []string       // the names a question about many requests leaves open: UNKNOWN there, never empty ([Facts.asked])
}

// FactsOf is the facts of a request: the sources $actor.*, $request.* and $old, $new that a row reads.
// Law: Sources.sources_exact
func FactsOf(res model.Resource, req model.Request, cr Credential) Facts {
	f := Facts{action: cmp.Or(req.Action, string(req.Op)), kind: cmp.Or(string(req.Kind), kindUnknown), actor: req.Actor, anonymous: req.Anonymous, handler: req.Handler, at: req.At, approval: req.Approval,
		present: req.Actor != "", owner: cr.Owner, held: cr.Held, scopes: cr.Scopes, amr: cr.AMR, authTime: cr.AuthTime, old: req.Old, new: req.New}
	if f.present && req.Via != "" {
		f.via = model.ViaIDs(req.Via)
	}
	if cr.Held && slices.Contains(TokenKinds, cr.Kind) {
		f.token = cr.Kind
	}
	for _, a := range req.Writers {
		for _, id := range append([]string{a.Actor}, model.ViaIDs(a.Via)...) { // a run's Via is a chain: every id of it wrote
			if id != "" {
				f.writers = append(f.writers, id)
			}
		}
	}
	if req.Action == "" && req.Old != nil && req.New != nil { // an action's row never reads fields: the action is asked as itself, then as a patch
		// the edits of the write past the action it is the plain ask of: the engine's own changed set, so a HookSet
		// field and the action's field and Input are no edit; a changed key res does not declare is kept (closed)
		m, _ := res.ActionByName(model.PlainOf(req))
		f.changed = res.Edits(m, req.Old, req.New, model.NamedOf(req))
	}
	return f
}

// isSystem says name is a system field (model.SystemFields): z0 sets it itself, a write never changes it by choosing, and no row names it.
// Not the set of writers: a body that names it is not a field of the resource, as before (Evaluator.known).
func isSystem(name string) bool { return model.IsSystem(name) && name != model.WritersField }

// env is what the binder reads of the request: the fields of the record asked, and the slots actor and request. $old and $new are the record before and
// after the write.
func (f Facts) env(res model.Resource) condition.Env {
	env := f.asking()
	env.Fold = res.FoldOf()
	fields := FieldsOf(res)
	env.Slots[condition.Subject] = condition.Slot{Fields: fields}
	env.Slots["old"], env.Slots["new"] = condition.Slot{Fields: fields, Rec: f.old}, condition.Slot{Fields: fields, Rec: f.new}
	return env
}

// asking is the slots actor and request alone. A key that is absent is NULL.
func (f Facts) asking() condition.Env {
	actor := map[string]any{"present": f.present}
	request := map[string]any{"action": f.action, "kind": f.kind, "anonymous": f.anonymous, "handler": f.handler} // the handler is "" for a request through none, as the kind is "unknown": a value, so a deny row on one handler leaves a person alone
	if f.handler != "" {                                                                                          // the reference is NULL for none
		request[handlerRef] = f.handler
	}
	set := func(m map[string]any, name, v string) {
		if v != "" {
			m[name] = v
		}
	}
	set(actor, "id", f.actor)
	if f.present { // the chain of a present actor is known (empty when direct)
		actor["via"] = f.via
	}
	switch {
	case !f.present: // nobody is no owner
		actor["owner"] = false
	case f.owner != nil:
		actor["owner"] = *f.owner
	}
	set(request, "token", f.token)
	set(request, "approval_request", f.approval) // NULL for a request that cites none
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
	field := func(name, kind string) condition.Field { return condition.Field{Name: name, Kind: kind} }
	return condition.Env{At: at, Slots: map[string]condition.Slot{
		"actor": {Rec: actor, Fields: []condition.Field{field("id", "string"), field("present", "bool"), field("owner", "bool"), field("via", "[]string")}},
		"request": {Rec: request, Fields: []condition.Field{field("action", "string"), field("kind", "string"), field("anonymous", "bool"),
			field("handler", "string"), field(handlerRef, "string"), field("token", "string"), field("at", "time"), field("scopes", "[]string"),
			field("writers", "[]string"), field("amr", "[]string"), field("auth_age", "int"), field("approval_request", "ref")}}, // the id of a record: a vote's approval_request_id is compared with it
	}}
}

// inHand gives env the record rec of res in hand, the subject of the rows and the slot record: the bind reads its fields as constants.
func inHand(env condition.Env, res model.Resource, rec map[string]any) {
	env.Slots[condition.Subject] = condition.Slot{Fields: FieldsOf(res), Rec: rec}
	env.Slots[condition.RecordSlot] = condition.Slot{Fields: FieldsOf(res), Rec: rec}
}

// withRelated adds the declared fields of every resource the inputs aggregate.
func withRelated(env condition.Env, cat App, inputs []condition.Input) condition.Env {
	for _, rel := range related(inputs) {
		env.Slots[condition.ResourceSlot(rel)] = condition.Slot{Fields: FieldsOf(cat.Resources[rel])}
	}
	return env
}

// ErrNoInstant is the answer to a request with no instant: it reaches the engine with the instant its handler took once (model.AtFrom),
// so a zero At is a fault of the caller, and the engine does not read the wall clock in its place.
var ErrNoInstant = errors.New("decision: the request has no instant (At)")

// RowJudge is what the reference evaluator of the tests ([apptest.Eval]) judges a row of the checked table t with: each row's condition on the
// record rec in the Record form, as the request req by the token cr asks, with the fields a patch changes. A row that reads an aggregate is
// judged on the stored record, which rd lists (nil when no row does). It is the plan's meaning written once more, by value, for the
// differential tests: nothing in production calls it.
func RowJudge(cat App, t Table, rd model.Reader, req model.Request, cr Credential, rec map[string]any) (judge func(Row) (model.Tri, error), changed []string, err error) {
	res := cat.Resources[t.Resource]
	if req.At.IsZero() { // as the compiled rule does
		return nil, nil, ErrNoInstant
	}
	f := FactsOf(res, req, cr)
	var in []condition.Input
	if t.Inputs != nil {
		if in, err = ParseInputs(t.Inputs); err != nil {
			return nil, nil, err
		}
	}
	env := withRelated(f.env(res), cat, in)
	env.Inputs = in
	inHand(env, res, rec)
	return func(r Row) (model.Tri, error) { return rowTri(env, r.When, res.Name, rec, rd) }, f.changed, nil
}

// fromVisitor says req is a visitor's, a read or a write: only an allow row marked "anonymous": true may admit it, so the opt-in is a
// member of the row and a row written for any signed-in caller never opens anything to everyone.
func fromVisitor(req model.Request) bool { return req.Anonymous }

// rowTri judges the condition of a row on the record in hand, which env declares as the slot record: the bind reads a field of the record
// from it, so the condition folds to a constant, but for an aggregate, which asks rd whether the stored record meets the condition, and
// whether it meets its negation.
func rowTri(env condition.Env, when json.RawMessage, resource string, rec map[string]any, rd model.Reader) (model.Tri, error) {
	if when == nil {
		return model.TriTrue, nil
	}
	cond, err := parseWhen(when)
	if err != nil {
		return model.TriUnknown, err
	}
	filter, err := cond.Bind(env)
	if err != nil {
		return model.TriUnknown, err
	}
	if v, ok := model.ConstOf(filter); ok {
		return v, nil
	}
	id, _ := rec["id"].(string)
	if rd == nil || id == "" {
		return model.TriUnknown, errors.New("policy: an aggregate is judged on a stored record, with a reader")
	}
	return storedTri(rd, resource, id, filter)
}

// storedTri judges a bound condition on the stored record id.
func storedTri(rd model.Reader, resource, id string, filter model.Cond) (model.Tri, error) {
	return triOn(onStored(rd, resource, id), filter)
}

// onStored says whether the stored record id meets a condition.
func onStored(rd model.Reader, resource, id string) func(model.Cond) (bool, error) {
	return func(f model.Cond) (bool, error) {
		rows, err := rd.List(resource, 1, f, model.CondEq("id", id))
		return len(rows) > 0, err
	}
}

// triOn judges a bound condition on one record: true when it meets it, false when it meets its negation, else unknown.
func triOn(holds func(model.Cond) (bool, error), filter model.Cond) (model.Tri, error) {
	if in, err := holds(filter); err != nil || in {
		return model.TriTrue, err
	}
	if in, err := holds(model.CondUnless(model.CondAll(), filter)); err != nil || in {
		return model.TriFalse, err
	}
	return model.TriUnknown, nil
}
