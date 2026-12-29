// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	appr "github.com/agentum-cloud/z0/internal/approval"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

var (
	// ErrNotFound is what a write of a [Tx] answers for a record that is not there (or the actor may not get): errors.Is(err, z0.ErrNotFound).
	ErrNotFound = model.ErrNotFound
	// ErrInvalid is what a write of a [Tx] answers for a body that is not a valid record of the resource; the fields at fault are in the text
	// of the error.
	ErrInvalid = errors.New("z0: invalid record")
)

// Code is the stable code an invalid body carries, the one the API's problem shows for it (such as "unknown_reference", for an edge that names a
// record that is not there, or that the actor may not get): err matches [ErrInvalid] and carries a code. It is "" for any other error, and for
// the usual invalid body, which has no code of its own beyond the faults of its fields.
func Code(err error) string {
	if inv, ok := errors.AsType[*engine.Invalid](err); ok {
		return inv.Code
	}
	return ""
}

// An Authority is who a [Do] acts as: the request every write of it is judged as. [As] makes one.
type Authority struct {
	// ctx is the context of the writes: the one given, with the actor, the kind, the scopes and the token of the authority.
	ctx func(context.Context) (context.Context, bool)
}

// As is the authority of p: every write of the Do is judged as the API judges a request of p (its Actor, Via, Kind, Scopes and token, and
// the check of scopes when p has CheckScopes), with no narrowing: it is p's own act, through the code of a module. The claims token_kind,
// auth_time and amr of p are dropped: only a verifier of a request says a login happened, so no module's code acts as a login (a row on
// $request.token does not match, $request.amr and $request.auth_age are NULL). The request has no Handler. The zero Principal acts as a visitor. The authority is p's and the
// code that runs it keeps its own: a Do of As reads the sealed Secrets (raw, [Tx.Get], [Tx.List]) of the resources that code owns, whoever p is. That code is the plugin's
// whose Hook, Match, handler, route, Start, Prune, page, Session.Verify, Storage or OwnerResolve the context came from, and no other's; the app's own
// code, with no plugin behind its context, reads the Secrets of the app's own resources. In the
// handler of an override route, a Do as the request's own actor and Via (PrincipalFrom of its context) is the row's own operation: its writes ask no scope of the
// token, which the rows judge (the scope names stay in $request.scopes); any other actor or Via stays checked. The mark keys on the actor and the Via
// alone: a Principal the module builds with that actor and Via runs unchecked too, whatever its Scopes and CheckScopes. That widens nothing: the
// module's code already chooses the Principal it acts as (a checked one could carry any scopes it invents), it is the request's own identity, and
// the rows still judge every write. A Hook's Allowed(ctx, ..., PrincipalFrom(ctx)) inside such a Do stays checked (it fails closed).
//
// No Do writes a rule or a flow, whoever it acts as: a write of decision, decision_version, flow or flow_version, a request of approval about one, its
// cancel and its delete, and a vote on such a request match [ErrForbidden] before any row is asked. Only a request of a person, or of an agent they let in,
// makes them (docs/policy-reference.md, "Who writes a rule"); a Do of [AsHandler] and [AsHandlerFor], the api of a handler and a Hook's [Writer] make none either.
//
// In the audit trail what the code writes so does not count as sent by p (docs/audit.md): the row has the values that p may read, and no other.
func As(p Principal) Authority {
	return Authority{func(ctx context.Context) (context.Context, bool) {
		ctx, ok := asPrincipal(model.Unmarked(ctx), withoutLogin(p))
		if !ok {
			return nil, false
		}
		return context.WithValue(model.ByCode(engine.UnderOverride(ctx)), recordedKey{}, (*Principal)(nil)), true // Law: Replay.override_do_is_inner
	}}
}

// At is the instant of the request ctx belongs to: the one every rule, Hook and write of that request saw, else now. The context of a [Tx]
// carries one instant for every write of its Do, kept when the Do runs again.
func At(ctx context.Context) time.Time { return model.AtFrom(ctx) }

type doKey struct{}

// doState is what one run of the function of a Do shares with the calls made in it: the first fault of a write, a read or a nested Do. The Do
// fails with it, whatever the function does with the error it was told.
type doState struct {
	mu    sync.Mutex
	fault error
	bind  *model.Pending // the citation the first write of this run binds, nil once a write was made (or for none)
}

// first is the citation the write being made binds, nil for none: the first write of the run takes it, and no write after it has one.
func (s *doState) first() *model.Pending {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.bind
	s.bind = nil
	return p
}

func (s *doState) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault == nil {
		s.fault = err
	}
}

func (s *doState) failed() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fault
}

// Do runs fn in one transaction of the app, in which the module writes the records of the app's resources together
// (PostgreSQL only). The transaction is SERIALIZABLE, as core runs a write that decides by reading across rows (the judge reads
// the table in force, the record and what its rules count), and is run again after 40001 and 40P01 while
// [RetryFor] lasts, once after 23505 and 23P01, so fn can run many times: it must not hash, sleep, send a message or keep a result outside
// itself. Every write of fn goes through the engine as a request of auth would: the same scope, rule, Hook (and the writes the Hook asks
// for, as auth, with [Request].Outer), Strict check of the actions, outbox rows and writers, judged in this transaction, so the policy in force
// in it decides. It writes no rule and no flow (see [As]). The outbox rows are written in the transaction: a run again leaves the rows of
// its last run only, and a Do that fails leaves none. Every write is stamped [At]([Tx.Context]), one instant for all of them and for every run.
//
// One failure ends the Do: a refused, absent or invalid write, an error of the database, and a Do inside a Do (which is refused), whatever
// fn returns after it, even nil; nothing is committed, including an earlier write in fn. A Do is refused inside a
// Hook, a Match, a question and another Do, and its context must be one of an app (as the writes of a [Tx] require). The caps of a Hook's [Writer] hold
// for all of a Do's writes: a record once, at most 1000 writes, its Hooks' included; a write over a set ([Tx.DeleteWhere], [Tx.PatchWhere]) and
// the children of a cascade write each record once and count against no cap. A Do is judged by the latest error PostgreSQL gave that is not 25P02, as seen through Exec, Query and QueryRow, whatever fn did with it.
func Do(ctx context.Context, auth Authority, fn func(tx Tx) error, opts ...TxOption) error {
	a, _ := ctx.Value(appKey{}).(*App)
	if outer, _ := ctx.Value(doKey{}).(*doState); outer != nil {
		err := errors.New("z0.Do: a Do inside a Do (or inside a Hook it made writes through) is refused")
		outer.fail(err)
		return err
	}
	switch {
	case a == nil:
		return errors.New("z0.Do: the context is not one of an app (a module's own write needs the context its handler was given)")
	case model.IsQuestion(ctx), model.InHook(ctx):
		return errors.New("z0.Do: a Do inside a Hook, a Match or a question is refused")
	case auth.ctx == nil:
		return errors.New("z0.Do: the Authority is the zero value: make one with z0.As")
	}
	st := a.store.(*postgres.Store) // the store openStore made: no other one runs an app (a test may wrap it, and then calls no Do)
	var o postgres.RunOptions
	for _, opt := range opts {
		if opt.apply != nil {
			opt.apply(&o)
		}
	}
	if o.ReadOnly || o.ReadCommitted { // the judge reads the table in force, a rule's Exists and counts: SERIALIZABLE, never lower
		return errors.New("z0.Do: judged writes need a serializable transaction")
	}
	actx, ok := auth.ctx(engine.ByItself(ctx))
	if !ok {
		return errors.New("z0.Do: the Authority cannot act here (a Principal that is not valid: an actor or via that is not text, or no actor with a kind or scopes; or a Module handle this app did not issue)")
	}
	actx = model.WithRequestID(model.WithAt(actx), model.NewID()) // one instant and one request id for every run
	// the citation of an override (model.Pending) is taken by its first Do: one as the request's own actor and Via binds it to its first write,
	// one as another principal is refused with nothing run; every later Do cites nothing
	var bind *model.Pending
	if p := model.PendingFrom(ctx); p.Take() {
		if id, via, ok := model.Covered(actx); !ok || model.ActorFrom(actx).ID != id || model.ActorFrom(actx).Via != via {
			return errCiteRefused
		}
		bind = p
	}
	return st.DoRaw(actx, o, func(raw pgx.Tx, mtx model.Tx) error { return inTx(actx, a.peers, raw, mtx, bind, fn) })
}

// errCiteRefused is the refusal of a write of an override's Do that its citation does not allow: the first Do is as another principal than the
// request's, or its first write is not the row's own, or the request does not hold this run. It matches ErrForbidden (a module's handler answers
// it as a refusal) and model.ErrApprovalRefused (core answers 409 approval_refused).
var errCiteRefused = fmt.Errorf("%w: %w", model.ErrApprovalRefused, model.ErrForbidden)

// inTx runs fn as a Do's function on a transaction that is open already (a Do's, or the declaration's of the start): actx is the
// context of the authority, with the instant and the request id; bind is the citation its first write binds, nil for none.
func inTx(actx context.Context, peers map[string]model.Resource, raw pgx.Tx, mtx model.Tx, bind *model.Pending, fn func(tx Tx) error) error {
	state := &doState{bind: bind}
	c := context.WithValue(actx, doKey{}, state)
	d := engine.NewHandle(c, mtx, peers, model.StampOf(c))
	c = model.WithAsker(c, d.Allowed) // z0.Allowed(tx.Context(), ...) reads this transaction
	if bind != nil {                  // a question of the handler's reads the citation; its writes, made with d's context, bind it once or not at all
		c = appr.Reading(c, mtx, peers)
	}
	err := fn(Tx{state: state, ctx: c, d: d, raw: raw, mtx: mtx, peers: peers})
	if f := state.failed(); f != nil {
		return f
	}
	return err
}

// A Tx is the transaction of one run of a [Do]'s function: valid inside it only. Its writes run at once, through the
// engine, and answer the record as a client's answer shows it (the fields the actor may read, no Secret; a Digest field answers its once-shown value to a person who acts for no one, see Create) or the error. It is a [Reader].
// A Tx is not safe for concurrent use: call it only from the goroutine fn runs on. The engine's chain and the pgx transaction have no lock of
// their own; the Do guards only the first fault, which a Hook's goroutines may set.
type Tx struct {
	state *doState
	ctx   context.Context
	d     *engine.Handle
	raw   pgx.Tx
	mtx   model.Tx
	peers map[string]model.Resource
}

// cited makes the write of op (a write operation, or the name of an action) on the record id of resource with body: when it is the first write of
// an override's Do that cites an approval_request (doState.first), it must be the row's own (its action, on its record, of its resource), else the
// Do is refused with nothing written; the request is checked against it (approval.Check: open, this principal's, this operation, record,
// version and body as the engine prepares it), the write runs with the citation verified (so the rows count its votes), and the request is
// marked used in the same transaction. Every other write runs as it is, citing nothing.
// Law: OverridePaths.override_used_once
func (t Tx) cited(resource, id, op string, body map[string]any, write func() (map[string]any, error)) (map[string]any, error) {
	p := t.state.first()
	if p == nil {
		return write()
	}
	r, ok := t.peers[resource]
	id = model.CanonicalID(id)
	if !ok || resource != p.Resource || id != p.Record || p.Op.Action == nil || op != p.Op.Action.Name {
		return nil, t.fail(errCiteRefused)
	}
	in := model.CloneRecord(body)
	if in == nil {
		in = model.Record{}
	}
	if p.Op.Body != model.BodyNone { // the body as the row's run prepares it, which the request holds
		if _, err := engine.PrepareBody(r, p.Op.Body, in); err != nil {
			return write() // the engine answers the invalid body
		}
	}
	by := model.StampOf(t.ctx)
	req, err := appr.Check(t.ctx, t.mtx, p.Op, r, id, in, by, p.ID, nil)
	if err != nil {
		if errors.Is(err, model.ErrApprovalRefused) {
			err = errCiteRefused
		}
		return nil, t.fail(err)
	}
	off := t.d.Cite(model.CitationFor(t.ctx, p.ID, resource, id))
	out, err := write()
	off()
	if err != nil {
		return nil, err
	}
	if err := appr.Use(t.ctx, t.mtx, r.Peers[model.ResApprovalRequest], req, by, ""); err != nil {
		return nil, t.fail(err)
	}
	return out, nil
}

// fail fails the Do with err and answers it.
func (t Tx) fail(err error) error {
	t.state.fail(err)
	return err
}

// Context is the context of the Do: the one given to it with the authority, the one instant [At] gives, the request id and the app. Give it
// to [Allowed] to ask the rules in this transaction (the question reads the writes the Do made so far; a yes promises nothing: the Hook,
// Strict and the writes of Hooks refuse after it), and to a function that needs a context.
func (t Tx) Context() context.Context { return t.ctx }

// seal is the stored form of value at the address of a value: the Secret String field of the record id of resource, a Private resource the
// Do's code owns, for that code's own SQL to write. It is the store's own seal of the value, the one a write of the engine
// stores: AES-256-GCM under the current key of [WithKeyEncryptionKey], a fresh nonce, the resource, the field and the id as its additional
// data, so the value opens at that address alone and [App.Rewrap] seals it again as any Secret. Only a Do as the handler ([AsHandler],
// [AsHandlerFor]) of the plugin that declares resource in its Schemas seals: any other Do, a resource that is not Private and a field that is
// not a Secret are an error, and so is an app with no key.
// Law: Sealed.dump_opens_nothing
func (t Tx) seal(resource, field, id, value string) (string, error) {
	keys, err := t.sealer(resource, field)
	if err != nil {
		return "", err
	}
	return keys.SealValue(resource, field, model.CanonicalID(id), value)
}

// open is the value of stored, a seal read by the Do's own SQL at the address of the Secret String field of the record id of resource, under
// the rules of tx.seal: a value moved from another record or field, or sealed under a key the app was not given, does not
// open and is an error that names the address, never the value. Opening never fails the Do.
// Law: Sealed.moved_row_refused
func (t Tx) open(resource, field, id, stored string) (string, error) {
	keys, err := t.sealer(resource, field)
	if err != nil {
		return "", err
	}
	v, err := keys.OpenValue(resource, field, model.CanonicalID(id), stored)
	if err != nil {
		return "", err
	}
	s, ok := v.(string)
	if !ok {
		return "", &model.SealError{Resource: resource, Field: field, ID: id}
	}
	return s, nil
}

// sealer is the keys of the app for a seal or an open of field of resource by this Do, or why it may not: the field is a sealed Secret of a
// Private resource and the Do is the handler of a plugin that declares it (model.Resource.Owners).
func (t Tx) sealer(resource, field string) (*model.Keys, error) {
	r, ok := t.peers[resource]
	h := model.InternalFrom(t.ctx)
	switch f, has := r.Field(field); {
	case !ok || !r.Private:
		return nil, fmt.Errorf("z0: Tx.Seal and Tx.Open are for a Private resource, and %q is none of the app", resource)
	case !has || !f.Sealed() || f.Type != model.String:
		return nil, fmt.Errorf("z0: %q has no Secret String field %q", resource, field)
	case h == "" || !slices.Contains(r.Owners, h):
		return nil, fmt.Errorf("z0: only a Do as the handler of the plugin that declares %q seals or opens its Secrets", resource)
	}
	a, _ := t.ctx.Value(appKey{}).(*App)
	if a == nil {
		return nil, errors.New("z0: Tx.Seal and Tx.Open need the context of an app")
	}
	keys := a.store.(*postgres.Store).Keys
	if keys == nil {
		return nil, model.ErrNoKEK
	}
	return keys, nil
}

// Get reads a live record of any resource, raw, as [ReaderFrom] does in a Hook. An error of the read fails the Do. A Secret field holds its
// value only when the Do is the code that owns the resource: a Do as the handler ([AsHandler], [AsHandlerFor]) of the plugin that declares it
// in its Schemas, a Do of [As] started from that plugin's code, or a Do of [As] started from the app's own code for a resource of the app's own.
// For any other the field is left out, as a get leaves it out.
func (t Tx) Get(resource, id string) (map[string]any, bool, error) {
	rec, ok, err := t.d.Reader().Get(resource, id)
	if err != nil {
		t.state.fail(err)
	}
	return rec, ok, err
}

// List reads up to limit (1 to 200) live records of resource that satisfy every filter, oldest first, raw, its Secret fields as [Tx.Get]
// gives them. An error fails the Do.
func (t Tx) List(resource string, limit int, conds ...Filter) ([]map[string]any, error) {
	recs, err := t.d.Reader().List(resource, limit, conds...)
	if err != nil {
		t.state.fail(err)
	}
	return recs, err
}

// answer ends a write of op on resource: its error fails the Do (and is the public one), its record is the answer. A handler's write that
// the rules refuse is logged.
func (t Tx) answer(resource, op string, rec model.Record, err error) (map[string]any, error) {
	if err != nil {
		if _, invalid := errors.AsType[*engine.Invalid](err); invalid {
			err = fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		logRefused(t.ctx, resource, op, err)
		t.state.fail(err)
		return nil, err
	}
	return rec, nil
}

// Create makes the record rec of resource as a client's create does (its id when rec has one, else a new one). A refusal matches
// [ErrForbidden], an invalid body [ErrInvalid]. On a resource with a Digest field the answer holds the value z0 drew, under the digest field's
// name (and its hint), when the authority is a person with no Via (a Principal of KindPerson with an empty Via): shown here once, as the API's
// create shows it, and never kept. Any other principal gets the pending record with no value, and no principal is refused. A Do that runs again
// draws a new value each run: keep the answer of the last run only, as fn keeps every result.
func (t Tx) Create(resource string, rec map[string]any) (map[string]any, error) {
	return t.cited(resource, "", "create", rec, func() (map[string]any, error) {
		out, err := t.d.Create(resource, rec)
		return t.answer(resource, "create", out, err)
	})
}

// CreateIfAbsent makes the record rec of resource as [Tx.Create] does, unless a live record already holds its unique key: then it makes
// nothing and answers the id of that record, and made is false. The key is the one the resource declares: a resource that
// declares none, or several (the call names none), a tuple checked at the commit, a Part edge or a File field is refused at the first call. The
// insert and the look for the holder of the key are one statement, and a taken key leaves the store as it was (no new version, no update
// trigger, no row, no outbox row), but it issues the statements a free key issues: the same judge, Hook, checks and outbox statement, so a
// module whose caller must not tell a taken key from a free one (a sign-up) answers the same for both, and only the module learns made. The
// rows are asked as for a create, of the record to make and never of the one that holds the key, whose id the module is told whatever the rows
// would let it read: write no row of the module that reads a record of such a resource. The Hook may not ask for a write: the record may not be made. Under
// SERIALIZABLE a concurrent uncommitted insert of the same key ends the run in 40001 and the Do runs again.
func (t Tx) CreateIfAbsent(resource string, rec map[string]any) (id string, made bool, err error) {
	return t.CreateIfAbsentOn(resource, "", rec)
}

// CreateIfAbsentOn is [Tx.CreateIfAbsent] for a resource that declares several unique keys: key names the one the call goes by, by the names of
// its columns, comma separated, in any order. A field with Unique is its own name ("email"), a tuple its fields' ("a,b"); a
// name that is none of the resource's keys is refused at the first call, with the keys it has, and key "" is CreateIfAbsent. The other keys are
// not looked at by the call: a record whose other key is taken ends the Do with the database's unique violation, as a [Tx.Create] does.
func (t Tx) CreateIfAbsentOn(resource, key string, rec map[string]any) (id string, made bool, err error) {
	_, err = t.cited(resource, "", "create", rec, func() (map[string]any, error) {
		var err error
		id, made, err = t.d.CreateIfAbsent(resource, key, rec)
		return t.answer(resource, "create", nil, err)
	})
	return id, made, err
}

// Update replaces the user fields of the record id with rec, as a client's PUT does. An absent record is [ErrNotFound].
func (t Tx) Update(resource, id string, rec map[string]any) (map[string]any, error) {
	return t.cited(resource, id, "update", rec, func() (map[string]any, error) {
		out, err := t.d.Update(resource, id, rec)
		return t.answer(resource, "update", out, err)
	})
}

// Patch merges patch into the record id, as a client's PATCH does.
func (t Tx) Patch(resource, id string, patch map[string]any) (map[string]any, error) {
	return t.cited(resource, id, "patch", patch, func() (map[string]any, error) {
		out, err := t.d.Patch(resource, id, patch)
		return t.answer(resource, "patch", out, err)
	})
}

// Delete hides the record id, as a client's DELETE does.
func (t Tx) Delete(resource, id string) (map[string]any, error) {
	return t.cited(resource, id, "delete", nil, func() (map[string]any, error) {
		out, err := t.d.Delete(resource, id)
		return t.answer(resource, "delete", out, err)
	})
}

// DeleteWhere deletes every live record of resource that satisfies every filter, as one write of the Do, and answers how many.
// The records are the ones a list of the authority reads with those filters: what its rows let it list, a filter on a field its mask hides
// reading that field as empty. A handler's ([AsHandler], [AsHandlerFor]) are the records as stored, and one its rows hide refuses the whole. Each
// is judged as [Tx.Delete] judges it, all of them before any is written, so a refusal of one refuses the whole and nothing is written (the error
// is the per-record delete's: [ErrForbidden], [ErrNotFound], the 409 referenced). Then each is deleted with its event and its cascade, a record two
// of them reach once; a live record outside the set that names one of them refuses the whole, while records of the set that name each other go.
// There is no cap of writes: 5,000 records are one call, and the children of a cascade do not count against the Do's thousand. The answer
// counts the records the filters picked, never a child of their cascade.
func (t Tx) DeleteWhere(resource string, conds ...Filter) (int, error) {
	n, err := t.d.WriteWhere(resource, model.OpDelete, nil, conds)
	if _, err = t.answer(resource, "delete", nil, err); err != nil {
		return 0, err
	}
	return n, nil
}

// PatchWhere merges patch into every live record of resource that satisfies every filter, the records and the judgement as [Tx.DeleteWhere]
// has them (each judged as [Tx.Patch] judges it, all before any is written), and answers how many.
func (t Tx) PatchWhere(resource string, patch map[string]any, conds ...Filter) (int, error) {
	if patch == nil {
		patch = map[string]any{}
	}
	n, err := t.d.WriteWhere(resource, model.OpPatch, patch, conds)
	if _, err = t.answer(resource, "patch", nil, err); err != nil {
		return 0, err
	}
	return n, nil
}

// Restore brings the deleted record id back, as a client's restore does.
func (t Tx) Restore(resource, id string) (map[string]any, error) {
	return t.cited(resource, id, "restore", nil, func() (map[string]any, error) {
		out, err := t.d.Restore(resource, id)
		return t.answer(resource, "restore", out, err)
	})
}

// Action makes the declared action of resource on the record id, with body for its inputs, as a client's POST of the action does (the Hook, the
// rule and the Strict check see that action by name). On a resource with a Digest field the action named activate is core's activate, declared or
// not: by a person with no Via it answers the value under the digest field's name, as [Tx.Create] does; by any other principal it is refused.
//
// In the handler of an override that cites an approval_request (the header Approval-Request of its route, the approval_request of an MCP run),
// the first write of its first Do is the one the request allows: it must be this Action of the row's own action on
// the row's record, made as the request's own actor and Via, with the body the request holds. That write binds the request, which is used in
// the same transaction (a Do refused leaves it open); every other write, and every later Do, cites nothing. Any other first write, and a first Do
// as another principal, is refused with nothing written: the error matches [ErrForbidden], and so does a citation the request does not allow
// (not open, another principal's, another record, version or body). There is no public name for approval_refused: the handler answers the
// error as any refusal (core's own routes answer it 409 approval_refused). body is compared as the request holds it, so a body the handler
// computes (a stamp, a digest) never matches, and such an override cannot be approved.
func (t Tx) Action(resource, id, action string, body map[string]any) (map[string]any, error) {
	return t.cited(resource, id, action, body, func() (map[string]any, error) {
		out, err := t.d.Action(resource, id, action, body)
		return t.answer(resource, "action "+action, out, err)
	})
}

// Count counts all live matches, raw as List. Never return it as a caller's visible count.
func (t Tx) Count(resource string, conds ...Filter) (int, error) {
	n, err := t.d.Reader().Count(resource, conds...)
	if err != nil {
		t.state.fail(err)
	}
	return n, err
}

// Sum totals one non-secret numeric field over all live matches, raw as List.
// It returns exact text at the field's scale, zero for no records, and an error for a missing value.
func (t Tx) Sum(resource, field string, conds ...Filter) (string, error) {
	v, err := t.d.Reader().Sum(resource, field, conds...)
	if err != nil {
		t.state.fail(err)
	}
	return v, err
}
