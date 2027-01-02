// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package engine holds the rules of the API, written once against model.Tx: what a create, an update, a delete, a restore and
// a patch do to a record and to its system fields, how a record is checked, and how the edges between records hold. Every
// Store runs them unchanged, inside its own transaction.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/agentum-cloud/z0/internal/model"
)

// GetLive returns the record when it exists and is not deleted.
func GetLive(tx model.Tx, resource, id string) (model.Record, bool, error) {
	rec, ok, err := tx.Get(resource, id)
	if err != nil || !ok || !model.IsLive(rec) {
		return nil, false, err
	}
	return rec, true, nil
}

// checkVersion is the If-Match test: ifMatch 0 means no condition.
func checkVersion(old model.Record, ifMatch int64) error {
	if ifMatch != 0 && model.Version(old) != ifMatch {
		return model.ErrPreconditionFailed
	}
	return nil
}

// update is tx.Update after a read of the same record in the same transaction. Under SERIALIZABLE the record cannot have gone
// between the two, so an ErrNotFound is a broken invariant: it is returned as a plain error (the cause is kept as text, not
// wrapped), which the API answers with a logged 500, not a 404.
func update(tx model.Tx, resource string, rec model.Record) error {
	return gone(resource, tx.Update(resource, rec))
}

// gone is err of an update of records read in this transaction (update, a set's UpdateAll), an ErrNotFound turned into update's plain error.
func gone(resource string, err error) error {
	if errors.Is(err, model.ErrNotFound) {
		return fmt.Errorf("engine: the %s record read in this transaction is gone on update: %v", resource, err) //nolint:errorlint // %v on purpose: wrapped, the 404 would answer a broken invariant
	}
	return err
}

// Emit enqueues the rows of a write that succeeded, in the transaction of the write: it is the one place the outbox is
// written, so every Op below ends with it and a refused write (which returns before) leaves nothing; the seeds of the owner
// declaration, written outside the Ops, call it for each of their writes. The message holds
// ids and metadata, never the record's data. It does nothing when no handler holds the resource (the resource says so). A handler
// with a Match gets a row only when its Match, called here with the write's own request, answers a tag; a Match that panics
// fails the write, so a committed write never lacks a row its handler was promised.
// Law: OutboxRows.rows_of_commit
func Emit(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, move string, old, rec model.Record, by model.Stamp) error {
	if len(r.Outbox) == 0 {
		return nil
	}
	ms, err := messages(ctx, tx, r, op, move, old, rec, by, request(ctx, r, op))
	if err != nil {
		return err
	}
	if c, _ := ctx.Value(rowsKey{}).(*setRows); c != nil && c.tx == tx { // a set write's: enqueued with the others after its last member
		c.ms = append(c.ms, ms...)
		return nil
	}
	return tx.EnqueueAll(ms)
}

type rowsKey struct{}

// setRows are the outbox rows of the writes of a set write in tx: Emit keeps them here in place of enqueuing them one write at a time, and the
// set enqueues every row of its members and of what they cascade to in one statement after its last write, in the same transaction. A write of
// another transaction (none is made with this ctx in core) enqueues its own.
type setRows struct {
	tx model.Tx
	ms []model.Message
}

// messages are the rows of a write: one per handler of r that selects it, all of the one event, a handler's fate being its own. req is the
// request of the write (Action, Old and New are set here); a Match that panics is a *MatchFailed. emit and commitAbsent enqueue them at once.
func messages(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, move string, old, rec model.Record, by model.Stamp, req model.Request) ([]model.Message, error) {
	id, _ := rec["id"].(string)
	e := model.Event{ID: model.NewID(), Resource: r.Name, RecordID: id, Op: op, Action: move, RequestID: model.RequestIDFrom(ctx), InternalBy: model.WrittenBy(ctx), Kind: by.Kind, Via: by.Via, Version: model.Version(rec), Actor: by.By, At: by.At}
	req.Action, req.Old, req.New = move, old, rec
	if op == model.OpDelete || op == model.OpErase {
		req.New = nil
	}
	var out []model.Message
	for _, h := range r.Outbox {
		m := model.Message{Event: e, Handler: h.Name}
		if h.Match != nil {
			tags, err := match(ctx, tx, r, h, req)
			if err != nil {
				return nil, err
			}
			if len(tags) == 0 {
				continue
			}
			m.Tags = tags
		}
		out = append(out, m)
	}
	return out, nil
}

// MatchFailed is the failure of a handler's Match: it panicked or answered a tag the store cannot keep. match has logged it once, with
// the handler's name and no value of the app, so the layer that answers 500 does not log it again.
type MatchFailed struct{ Handler string }

func (e *MatchFailed) Error() string {
	return fmt.Sprintf("engine: the Match of the handler %q failed", e.Handler)
}

// match is the tags h.Match says of req: the request as a rule gets it (copies, with the writers cut out), its Old and New without
// their Secret fields, so no handler sees what another changed and no tag is made of a Secret. A panic, or a tag that cannot be
// kept, is a *MatchFailed, logged here once: the type of the panic and never its value, never a tag. The context h.Match gets carries
// the Reader of the write's transaction, as a hook's does (raw, read-only, valid until it returns; a sealed Secret opens in it only for a
// resource of the handler's own plugin); an error of that Reader is the database's and is returned as it is, so that the Store may run the
// write again.
func match(ctx context.Context, tx model.Tx, r model.Resource, h model.OutboxHandler, req model.Request) (tags []string, err error) {
	hr := &hookReader{rd: codeOf(tx, r.Peers, h.Name)}
	hr.rd.match = !h.Engine // a handler cannot use the control reader for business data
	defer hr.done.Store(true)
	defer func() {
		if p := recover(); p != nil && hr.rd.dbErr == nil { // a panic after a failed read is the database's error, retried below: no line
			slog.ErrorContext(ctx, "z0: the Match of a handler panicked", "handler", h.Name, "resource", r.Name, "op", req.Op, "panic_type", fmt.Sprintf("%T", p))
			tags, err = nil, &MatchFailed{h.Name}
		}
		if hr.rd.dbErr != nil {
			tags, err = nil, hr.rd.dbErr
		}
	}()
	req = asked(req)
	req.Old, req.New = model.Hide(r, req.Old), model.Hide(r, req.New)
	for o := req.Outer; o != nil; o = o.Outer { // the writes this one is made for: their records hold Secrets as well (asked copied them)
		or := r.Peers[o.Resource]
		o.Old, o.New = model.Hide(or, o.Old), model.Hide(or, o.New)
	}
	tags = h.Match(model.WithHooked(model.WithCode(ByItself(ctx), h.Name), &model.Hooked{Reader: hr}), req) // the handler's plugin's code
	if model.CheckTags(tags) != nil {
		slog.ErrorContext(ctx, "z0: the Match of a handler answered a tag that cannot be stored (UTF-8 text without a NUL byte)", "handler", h.Name, "resource", r.Name, "op", req.Op)
		return nil, &MatchFailed{h.Name}
	}
	return tags, nil
}

// bump is the write of a Part child on one record it is part of: one version more, updated_* set, the writer among the writers
// when the parent keeps them. It is a write of the parent in the transaction of the child, and nothing else: no hook, no rule
// and no outbox message (the message of the child says what was written), and it does not look at deleted_at. It returns the
// parent as stored.
func bump(tx model.Tx, parent model.Resource, id string, w model.Author, by model.Stamp) (model.Record, error) {
	old, ok, err := tx.Get(parent.Name, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("engine: the %s record that a part of it names is gone", parent.Name)
	}
	rec := model.StampBump(old, by)
	if parent.Writers {
		model.WithWriter(rec, old, w)
	}
	return rec, update(tx, parent.Name, rec)
}

// bumpParents bumps the records that the Part edges of r name in old or in rec (a write that moves the edge bumps the record it
// leaves and the record it joins), and then, the same way, the records that those are a part of, and so on up: an order, its lines and
// the options of a line are one chain, and a write of an option reaches the order. seen holds the records bumped by this write,
// the written one first, so each is bumped once (a /batch of three lines of one order bumps the order three times: one write, one
// version) and a chain that comes back to a record, through other resources or by two edges, ends there.
func bumpParents(tx model.Tx, peers map[string]model.Resource, r model.Resource, old, rec model.Record, w model.Author, by model.Stamp, seen map[[2]string]bool) error {
	for _, f := range r.Fields {
		if !f.Part {
			continue
		}
		for _, side := range []model.Record{old, rec} {
			id, _ := side[f.Name].(string)
			if id == "" || seen[[2]string{f.Target, id}] {
				continue
			}
			seen[[2]string{f.Target, id}] = true
			parent, err := bump(tx, peers[f.Target], id, w, by)
			if err != nil {
				return err
			}
			if err := bumpParents(tx, peers, peers[f.Target], parent, parent, w, by, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

// changedSecrets are the Secret fields of r whose value the write of old (nil for a create) to rec changes, compared as opened values: the
// audit trigger marks each {"changed":true}, which it cannot tell itself, a sealed column holding a fresh seal on every write. A write core
// does not announce (a rewrap) names none.
// Law: Audit.audit_row_of_commit
func changedSecrets(r model.Resource, old, rec model.Record) []string {
	var out []string
	for _, f := range r.Fields {
		if f.Secret && !model.SameValue(f, old[f.Name], rec[f.Name]) {
			out = append(out, f.Name)
		}
	}
	return out
}

// commit is the one end of every write: the new record rec names only records the actor can see (not for a delete), and
// is then stored (inserted for a create, else updated), the records it is a part of are bumped and its message enqueued. old is
// the record as stored, nil for a create. The scope has been tested by then: by OpCreate for a create, by target for the others.
// rd is the reader the rule asked: it holds the field mask of the decision that allowed the write (the answer shows what a get of the record
// would) and what the table leaves out of the reads (the audit row keeps no value of it).
func commit(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, old, rec model.Record, by model.Stamp, rd *reader) (model.Record, error) {
	s, err := stage(ctx, tx, r, op, old, rec, by, rd)
	if err != nil {
		return nil, err
	}
	id, _ := rec["id"].(string)
	tx.Announce(r.Name, id, op, s.move, s.noted) // goes with the write below, commitAbsent's too: one statement for the audit trigger
	if a, _ := ctx.Value(absentKey{}).(*absentRun); a != nil && !a.used && op == model.OpCreate {
		return nil, commitAbsent(ctx, tx, r, rec, by, a)
	}
	if op == model.OpCreate {
		err = tx.Insert(r.Name, rec)
	} else {
		err = update(tx, r.Name, rec)
	}
	if err != nil {
		return nil, err
	}
	return s.written(ctx, tx, r, op, old, rec, by, rd.mask)
}

// staged is what commit knows of a write before it stores it: its action, what its announcement says of the fields, and its writer.
type staged struct {
	move  string
	noted model.Noted
	w     model.Author
}

// stage is commit up to the store: the checks of the new record's targets and depth (not for a delete), the writer among the writers, the files
// claimed, the action and what the announcement says of the fields.
func stage(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, old, rec model.Record, by model.Stamp, rd *reader) (staged, error) {
	if op != model.OpDelete {
		if err := checkTargets(ctx, tx, r, old, rec, rd.named); err != nil {
			return staged{}, err
		}
		if err := checkDepth(ctx, tx, r, old, rec, rd.named); err != nil {
			return staged{}, err
		}
	}
	w := model.Author{Actor: by.By, Via: model.ActorFrom(ctx).Via}
	if r.Writers {
		model.WithWriter(rec, old, w)
	}
	if op != model.OpDelete {
		if err := claimFiles(ctx, tx, r, old, rec, by); err != nil { // before the insert: its foreign key is then met
			return staged{}, err
		}
	}
	noted, err := notedOf(ctx, rd, r, old, rec)
	if err != nil {
		return staged{}, err
	}
	return staged{move: derived(ctx, r, old, rec), noted: noted, w: w}, nil
}

// written is commit after the store of rec: the records it is a part of bumped, the answer masked as a get would (shown), its rows enqueued and
// the writes its Hook queued run.
func (s staged) written(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, old, rec model.Record, by model.Stamp, shown map[string]model.Cond) (model.Record, error) {
	id, _ := rec["id"].(string)
	if err := bumpParents(tx, r.Peers, r, old, rec, s.w, by, map[[2]string]bool{{r.Name, id}: true}); err != nil {
		return nil, err
	}
	out, err := masked(tx, r, rec, shown) // the answer holds no Secret (the hook, the rule and the store had it) and no field a get hides
	if err != nil {
		return nil, err
	}
	if err := Emit(ctx, tx, r, op, s.move, old, rec, by); err != nil {
		return out, err
	}
	if ran, err := runQueue(ctx, tx, r, op, old, rec); err != nil {
		return nil, err
	} else if ran { // an inner write of a Part child bumps this record: the answer is what a GET right after returns
		cur, ok, err := tx.Get(r.Name, id)
		if err != nil { // as it is: a 40001 or 40P01 of the read is retried, never taken for a missing record
			return nil, err
		}
		if !ok {
			return nil, model.ErrNotFound
		}
		rec = cur
		if out, err = masked(tx, r, rec, shown); err != nil {
			return nil, err
		}
	}
	if op == model.OpCreate {
		return WithWarnings(ctx, tx, r, out, rec, shown)
	}
	return out, nil
}

// WithWarnings adds warnings about other rules to this answer alone.
// On replay discard any from the first answer, even if the definition is now hidden.
// Law: Mask.mask_noninterference
func WithWarnings(ctx context.Context, tx model.Tx, r model.Resource, rec, stored model.Record, shown map[string]model.Cond) (model.Record, error) {
	if r.SourceWarnings == nil || rec == nil {
		return rec, nil
	}
	ws, _ := rec["warnings"].([]any)
	if slices.ContainsFunc(ws, sourceWarning) {
		rec = maps.Clone(rec)
		ws = slices.DeleteFunc(slices.Clone(ws), sourceWarning)
		if len(ws) == 0 {
			delete(rec, "warnings")
		} else {
			rec["warnings"] = ws
		}
	}
	if rec["definition"] == nil || rec["flow_id"] == nil || !model.IsLive(rec) {
		return rec, nil
	}
	// A NULL warnings column is absent even when its mask allows the reader.
	if cond, conditional := shown["warnings"]; conditional {
		hidden, err := failing(tx, r, map[string]model.Cond{"warnings": cond}, stored)
		if err != nil || hidden["warnings"] {
			return rec, err
		}
	}
	rd := &reader{tx: tx, peers: r.Peers}
	extra := r.SourceWarnings(ctx, rd, request(ctx, r, model.OpGet), questions(ctx, tx, r), rec)
	if len(extra) == 0 {
		return rec, nil
	}
	rec = maps.Clone(rec)
	rec["warnings"] = append(append([]any{}, ws...), extra...)
	return rec, nil
}

func sourceWarning(x any) bool {
	w, _ := x.(map[string]any)
	return w["code"] == model.WarnHiddenSource
}

// done is the answer of an operation on a record that exists: what its commit returned, and true when it returned the record
// (it does so also with the error of emit, as the operations always did).
func done(rec model.Record, err error) (model.Record, bool, error) {
	return rec, rec != nil, err
}

// notChanged is the refusal of a write the resource does not take (Resource.Changes): an Immutable resource is created and deleted, a ReadOnly one never written.
func notChanged(r model.Resource) error {
	if r.ReadOnly {
		return &HookRefusal{Msg: "the " + r.Name + " resource is ReadOnly: no write reaches it", fault: true}
	}
	if !r.Immutable { // NoRestore alone refuses the restore only
		return &HookRefusal{Msg: "the " + r.Name + " resource is NoRestore: a deleted record of it stays deleted", fault: true}
	}
	return &HookRefusal{Msg: "the " + r.Name + " resource is Immutable: a record of it is created and deleted, never changed", fault: true}
}

// OpCreate stamps rec as new, runs the hook on it, asks the rule with the result (there is no old record) and commits it.
func OpCreate(ctx context.Context, tx model.Tx, r model.Resource, rec model.Record, by model.Stamp) (model.Record, error) {
	if !r.Changes(model.OpCreate) { // a ReadOnly view
		return nil, notChanged(r)
	}
	holder := model.HolderFrom(ctx)                                   // the value of a Digest field goes to the holder of the REST row, and to nothing the engine calls
	ctx = withBody(model.WithoutHolder(begin(ctx, by)), NamesOf(rec)) // the client's names, before the Hook
	if holder != nil {
		holder.Reset() // each attempt of a retried write starts with no value
	}
	req := request(ctx, r, model.OpCreate)
	if err := refusedOrigin(ctx, tx, r, req); err != nil { // a rule or a flow, by the request alone and before core's Hook; ruleScope asks of the rest
		return nil, err
	}
	given := givenOf(r, rec, nil) // before the Hook
	stamped := model.StampCreate(rec, by)
	rec, err := runHook(ctx, tx, r, req, stamped, nil)
	stepUp := stepUpOf(err)                               // z0.StepUp: held like the next, and answered 401 only where the rule allows
	held := errors.Is(err, errAsTheRule) || stepUp != nil // the rule is asked of the record as the hook got it, and the write is refused whatever it says
	if held {
		rec = stamped
	} else if err != nil {
		return nil, err
	}
	d, digest := r.DigestField()
	made := false // a person's create: it is judged as the activate once the create is allowed
	if digest {   // after the hook: it never sees the value, and cannot change the digest
		if rec, made, err = mint(r, d, rec, model.ActorFrom(ctx), holder); err != nil {
			return nil, err
		}
	}
	req.New = rec
	rd := &reader{tx: tx, peers: r.Peers, given: given}
	sc, err := scopeWith(ctx, rd, r, req)
	if err != nil {
		return nil, waiting(ctx, rd, r, err, nil, rec, req)
	}
	if in, err := model.Matches(tx, sc, rec); err != nil || !in {
		if err != nil {
			return nil, err
		}
		return nil, waiting(ctx, rd, r, leftOut(ctx, rd, r, rec, req), nil, rec, req)
	}
	if held {
		return nil, cmp.Or(stepUp, &model.Refusal{Resource: r.Name})
	}
	if err := checkActions(ctx, r, nil, rec, nil); err != nil { // after the hook and the rule, like an update's
		return nil, err
	}
	var pending model.Record // the record before the activate a person's create is, when the table allowed it
	if made {
		active, ok, err := activatedAtCreate(ctx, tx, r, d, rec, holder)
		if err != nil {
			return nil, err
		}
		if ok {
			pending, rec = rec, active
		}
	}
	out, err := commit(ctx, tx, r, model.OpCreate, nil, rec, by, rd)
	if err != nil || pending == nil {
		return out, err
	}
	return out, Emit(ctx, tx, r, model.OpPatch, model.ActionActivate, pending, rec, by) // the activate's event and rows, beside the create's
}

// target is the record id of r the operation op works on, read raw, and the record mk makes of it (nil mk: none, for a delete
// and a restore) and the hook of r leaves (a delete and a restore give the hook the stored record, to refuse only). The rule is asked once, with both, and then the new record must be within its scope (else a refusal) and
// the old one too (else not found). ok is false when there is no live record (for a restore, any) or the old record is outside
// the scope. A refusal, and a failure of mk or of the hook, on a record the actor cannot get are not found as well: the answer does not
// tell a record the actor may not see from an absent id. "Can get" is what a GET of the record answers: a live record is
// asked of the get scope, a deleted one of the get scope with IncludeDeleted. The rule is not asked about an absent id.
// The rule is asked through rd, which keeps the field mask of its decision.
func target(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, id string, mk func(model.Record) (model.Record, error), rd *reader) (old, rec model.Record, ok bool, err error) {
	req := request(ctx, r, op)
	if err := refusedOrigin(ctx, tx, r, req); err != nil { // a rule or a flow, by the request alone: the same whether the record is there or not
		return nil, nil, false, err
	}
	if op == model.OpRestore || op == model.OpErase {
		old, ok, err = tx.Get(r.Name, id)
	} else {
		old, ok, err = GetLive(tx, r.Name, id)
	}
	if err != nil || !ok || op == model.OpErase && model.IsLive(old) { // a live record is not erased: it is not there for an erase
		return nil, nil, false, err
	}
	req.Old = old
	hide := func(err error) error { // the answer to a refusal of this record: the error of target, nil for a record that is not found
		write := req
		if write.Action == "" {
			write.Action = named(ctx, r, old) // the route's action, before the hook derived one
		}
		_, can, gerr := get(readUnder(ctx, r, asksOf(r, write, old, rec)...), tx, r, id, !model.IsLive(old)) // what a GET of this record would return
		if _, refused := errors.AsType[*model.Refusal](gerr); refused {
			gerr = nil
		}
		if gerr != nil || !can {
			if ref, ok := errors.AsType[*model.Refusal](err); ok && ref.Cause != nil && gerr == nil { // the 404 hides it: it is logged here, not by the API
				cause := ref.Cause
				if _, typed := errors.AsType[*model.ScopeError](cause); typed { // a rule may build its scopes from the hidden record: log none
					cause = errors.New("a rule or a hook asked for scopes for a record the actor cannot get")
				}
				slog.ErrorContext(ctx, "z0: policy error", "resource", ref.Resource, "op", op, "error", cause)
			}
			return gerr
		}
		return err
	}
	// fault is hide for what the record or the hook caused (a refusal, a hook's scope refusal, an invalid record) and nothing else: any other error is the
	// database's (a 40001 the Reader of the hook met), and the transaction it aborted could not answer hide's get, which would put
	// 25P02 in its place and hide the cause from the answer and the log (the retry itself is decided by postgres.Run).
	fault := func(err error) error {
		_, refused := errors.AsType[*HookRefusal](err)
		_, denied := errors.AsType[*model.Refusal](err) // a hook that asks for scopes with z0.InsufficientScope
		if _, invalid := errors.AsType[*Invalid](err); !refused && !denied && !invalid {
			return err
		}
		return hide(err)
	}
	var stepUp *model.Refusal                                                              // a Hook's z0.StepUp, held until the rows allow: 404 where the actor cannot get the record, then 403, then this 401
	if mk == nil && op != model.OpErase && (op != model.OpRestore || !model.IsLive(old)) { // a delete, and a restore that changes something: the hook may refuse (an erase asks none)
		if err := refuseHook(ctx, tx, r, req, old); err != nil {
			if stepUp = stepUpOf(err); stepUp == nil {
				return nil, nil, false, fault(err)
			}
		}
	}
	held := stepUp != nil
	if mk != nil {
		if rec, err = mk(old); err != nil {
			return nil, nil, false, fault(err)
		}
		req.Action = derived(ctx, r, old, rec) // the hook sees the action the write makes, the route's or the edge a raw patch makes
		made := rec
		rec, err = runHook(ctx, tx, r, req, made, rd.named)
		switch stepUp = stepUpOf(err); {
		case errors.Is(err, errAsTheRule) || stepUp != nil: // the rule is asked of the record as the hook got it, and the write is refused whatever it says (as OpCreate's)
			held, rec = true, made
		case err != nil:
			return nil, nil, false, fault(err)
		}
		if !held && activating(ctx, r, old) { // the Hook of the activate leaves the record the action makes, or it is refused
			if err := checkActivated(r, old, rec, named(ctx, r, old)); err != nil {
				return nil, nil, false, fault(err)
			}
		}
		keepDigest(r, old, rec)         // the engine alone makes the digest and the hint: whatever the hook left in them goes
		for name, n := range rd.named { // a hidden field the Hook changed is changed by the write: the Hook is the module's own
			if f, _ := r.Field(name); !n && !model.SameValue(f, made[name], rec[name]) {
				rd.named[name] = true
			}
		}
		req = asMade(ctx, r, req, rec, rd) // after the hook, so the rule sees the action of the record the hook left
	}
	in, err := admits(ctx, rd, r, req, old, rec)
	if _, refused := errors.AsType[*model.Refusal](err); refused {
		if err = hide(err); err != nil {
			err = waiting(ctx, rd, r, err, old, rec, asksOf(r, req, old, rec)...)
		}
		return nil, nil, false, err
	}
	if err != nil || !in {
		return nil, nil, false, err
	}
	if held { // the rule allows what the hook refused as the rule does: a plain refusal (or the hook's step-up), the 404 where the actor cannot get the record
		return nil, nil, false, hide(cmp.Or(stepUp, &model.Refusal{Resource: r.Name}))
	}
	return old, rec, true, nil
}

// asMade is req, a write of the record req.Old that leaves rec, as the rule is asked of it: by the action that the two make, and with the provenance of the
// fields that the client cannot see.
func asMade(ctx context.Context, r model.Resource, req model.Request, rec model.Record, rd *reader) model.Request {
	req.Action = derived(ctx, r, req.Old, rec)
	return model.Named(req, rd.named)
}

// finish is the one body of an update, a patch, a delete and a restore: the record, the hook and the rule (target), the If-Match test,
// then the guards that compare a value with the stored one (checkActions, with the client's body, nil for none), then end, what each does
// with the record it found and what target left of it (nil for a delete and a restore), and the field mask of the decision (end gets the
// reader the rule asked, which keeps it). mk makes the new record through clientWrite, which refuses first a body that names a field outside
// the caller's write and gives mk the caller's mask; the guards come after the rule and the version (defence in depth).
func finish(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, id string, ifMatch int64, body model.Record, mk maker, end func(old, rec model.Record, rd *reader) (model.Record, bool, error)) (model.Record, bool, error) {
	return finishIn(ctx, &reader{tx: tx, peers: r.Peers}, r, op, id, ifMatch, body, mk, end)
}

// finishIn is finish whose rule reads through rd (a member of a set reads through the memo of the set: WriteWhere).
func finishIn(ctx context.Context, rd *reader, r model.Resource, op model.Op, id string, ifMatch int64, body model.Record, mk maker, end func(old, rec model.Record, rd *reader) (model.Record, bool, error)) (model.Record, bool, error) {
	if !r.Changes(op) { // the catalogue has no such row, so no route reaches here (Resource.Changes): z0.Do and a Hook's Writer do
		return nil, false, notChanged(r)
	}
	tx := rd.tx
	if body != nil {
		names, _ := ctx.Value(bodyKey{}).(Names)
		rd.given = givenOf(r, body, names)
	}
	var made func(model.Record) (model.Record, error)
	if mk != nil {
		made = func(old model.Record) (model.Record, error) { return clientWrite(ctx, tx, r, op, old, body, rd, mk) }
	}
	old, rec, ok, err := target(ctx, tx, r, op, id, made, rd)
	if err != nil || !ok {
		return nil, false, err
	}
	if err := checkVersion(old, ifMatch); err != nil {
		return nil, false, err
	}
	if rec != nil {
		if err := checkActions(ctx, r, old, rec, body); err != nil {
			return nil, false, err
		}
	}
	return end(old, rec, rd)
}

// stored is the end of an update and a patch: the record target left is committed.
func stored(ctx context.Context, tx model.Tx, r model.Resource, op model.Op, by model.Stamp) func(old, rec model.Record, rd *reader) (model.Record, bool, error) {
	return func(old, rec model.Record, rd *reader) (model.Record, bool, error) {
		return done(commit(ctx, tx, r, op, old, rec, by, rd))
	}
}

// OpUpdate makes rec (the new user fields, PrepareReplace's, with their Defaults) the record id; ok is false when there is no live record the
// actor can see. named is the set of the fields the client's body names (PrepareReplace's), the set check A asks the token for. The guarded
// fields PrepareReplace left are given here, where the caller's mask is known: one outside the caller's write keeps its stored value (a body
// that names it is refused before), any other takes the body's value or its Default (none for a field the module or the database gives) and
// is held to Check. A nil named is the names rec holds, Defaults included: a caller that forgets the set asks the token more, never less.
// Law: MaskWrite.put_of_get_keeps
func OpUpdate(ctx context.Context, tx model.Tx, r model.Resource, id string, rec model.Record, named Names, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	if named == nil {
		named = NamesOf(rec)
	}
	// Law: RefScope.token_read_through_body_edges
	ctx = withBody(begin(ctx, by), named)
	return finish(ctx, tx, r, model.OpUpdate, id, ifMatch, rec, replacing(r, rec, by), stored(ctx, tx, r, model.OpUpdate, by))
}

// maker makes the record that a client's body leaves of old, of which hidden are the fields that their mask hides ([clientWrite]).
type maker func(old model.Record, hidden map[string]bool) (model.Record, error)

// replacing is the maker of a replace by rec ([OpUpdate]).
func replacing(r model.Resource, rec model.Record, by model.Stamp) maker {
	return func(old model.Record, hidden map[string]bool) (model.Record, error) {
		out := outsideOf(r, hidden)
		full := maps.Clone(rec) // a copy: rec stays the client's body, which finish judges
		for _, f := range r.Fields {
			if LateDefault(r, f) && !out[f.Name] && full[f.Name] == nil {
				full[f.Name] = model.DefaultValue(f)
			}
		}
		errs := madeFaults(r, rec) // with any value: no stored value is read
		if err := check(r, full, func(f model.Field) bool {
			_, sent := rec[f.Name]
			return !guarded(r, f) || out[f.Name] || f.HookSet && !sent || f.ServerSet() // PrepareReplace held the others; an unsent HookSet field is kept
		}); err != nil {
			inv, _ := errors.AsType[*Invalid](err)
			errs = append(errs, inv.Errs...)
		}
		if errs != nil {
			return nil, newInvalid(errs)
		}
		return keepSecrets(r, old, model.StampUpdate(old, full, by), out), nil
	}
}

// LateDefault says a replace's body that leaves f empty gets its Default from OpUpdate, by the caller's mask, and not from PrepareReplace: f is
// guarded, not Given, and has a Default. The input of an approval request for a replace names each such field, so it seals what the write makes.
func LateDefault(r model.Resource, f model.Field) bool {
	return guarded(r, f) && !f.Given() && f.Default != nil
}

// OpPatch applies a merge patch to the live record id. The merged record
// is tested by Check, the way a whole record is; its error is an *Invalid.
func OpPatch(ctx context.Context, tx model.Tx, r model.Resource, id string, patch model.Record, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	ctx = withBody(begin(ctx, by), NamesOf(patch))
	return finish(ctx, tx, r, model.OpPatch, id, ifMatch, patch, patching(r, patch, by), stored(ctx, tx, r, model.OpPatch, by))
}

// patching is the maker of a merge patch ([OpPatch]).
func patching(r model.Resource, patch model.Record, by model.Stamp) maker {
	return func(old model.Record, hidden map[string]bool) (model.Record, error) {
		if errs := madeFaults(r, patch); errs != nil { // with any value: no stored value is read
			return nil, newInvalid(errs)
		}
		return mergeChecked(r, old, patch, by, hidden)
	}
}

// mergeChecked is old with patch merged in, tested by Check the way a whole record is, and stamped: the one body of a patch and of the
// activate of a Digest resource, so the members of either are held to the field rules. Check skips, by provenance, a field whose value comes
// from the store: a Secret and a field the caller's mask hides (hidden, nil for none) that the patch leaves out, so a stored value that breaks a
// limit raised since is no answer to a caller who cannot read it; never by comparing a new value with the stored one. A field outside the
// caller's write is never in patch (clientWrite refused it) and keeps its stored value.
// Law: MaskWrite.write_noninterference
func mergeChecked(r model.Resource, old, patch model.Record, by model.Stamp, hidden map[string]bool) (model.Record, error) {
	skip := func(f model.Field) bool { _, sent := patch[f.Name]; return !sent && (f.Secret || hidden[f.Name]) }
	return merged(old, patch, by, func(m model.Record) error { return check(r, m, skip) })
}

// merged is the record a merge patch makes of old, stamped by by: the one definition of it, for the write (mergeChecked, which tests the
// merge with ok before nulls are swept) and for z0.Allowed (allowed, which tests none).
func merged(old, patch model.Record, by model.Stamp, ok func(model.Record) error) (model.Record, error) {
	m := model.Record(MergePatch(old, patch, true)) // a copy: a stored record is never changed in place
	model.StripSystem(m)                            // the stamp sets them again
	if ok != nil {
		if err := ok(m); err != nil {
			return nil, err
		}
	}
	for k, v := range m {
		if v == nil { // a null that survived the check removes the member
			delete(m, k)
		}
	}
	return model.StampUpdate(old, m, by), nil
}

// OpDelete hides the live record id. Check B runs after the commit, which runs the writes the Hook asked for: it reads the state
// they leave, and an error anywhere undoes the whole Do.
// Law: Reference.delete_chain_preserves
func OpDelete(ctx context.Context, tx model.Tx, r model.Resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	ctx = begin(ctx, by)
	return finish(ctx, tx, r, model.OpDelete, id, ifMatch, nil, nil, func(old, _ model.Record, rd *reader) (model.Record, bool, error) {
		if err := queueCascade(ctx, tx, r, id); err != nil {
			return nil, false, err
		}
		out, err := commit(ctx, tx, r, model.OpDelete, old, model.StampDelete(old, by), by, rd)
		if err != nil {
			return done(out, err)
		}
		if err := checkNotNamed(ctx, tx, r, id); err != nil {
			return nil, false, err
		}
		return done(out, nil)
	})
}

// OpRestore brings a deleted record back. A record that is not deleted is
// returned as it is: asking again for what is already so is not an error. The record it makes live
// is not tested against the scope: the actor has to see the deleted one.
func OpRestore(ctx context.Context, tx model.Tx, r model.Resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	ctx = begin(ctx, by)
	return finish(ctx, tx, r, model.OpRestore, id, ifMatch, nil, nil, func(old, _ model.Record, rd *reader) (model.Record, bool, error) {
		if model.IsLive(old) {
			out, err := masked(tx, r, old, rd.mask)
			return out, err == nil, err
		}
		return done(commit(ctx, tx, r, model.OpRestore, old, model.StampRestore(old, by), by, rd))
	})
}

// OpErase removes the deleted record id for good, in one transaction: the rows judge it as they judge a restore (the record stays out of the
// scope of a live one; a live record is not found), no Hook is asked, and then, in order, a flow run still going refuses it (InUse), each File
// field is released, the row is deleted (a record that still names it is model.ErrStillNamed: the
// foreign key of every edge) and the event, with no values, is enqueued. The answer holds the id alone.
// Law: Reference.erase_preserves
func OpErase(ctx context.Context, tx model.Tx, r model.Resource, id string, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
	ctx = begin(ctx, by)
	return finish(ctx, tx, r, model.OpErase, id, ifMatch, nil, nil, func(old, _ model.Record, _ *reader) (model.Record, bool, error) {
		if err := checkNotInUse(tx, r, id); err != nil {
			return nil, false, err
		}
		if err := releaseFiles(tx, r, id, old, by); err != nil {
			return nil, false, err
		}
		if err := tx.Erase(r.Name, id); err != nil { // (the audit trigger scrubs the trail of the record on this DELETE: Audit.erase_scrubs)
			return nil, false, err
		}
		if err := Emit(ctx, tx, r, model.OpErase, "", old, old, by); err != nil {
			return nil, false, err
		}
		return model.Record{"id": id}, true, nil
	})
}

// releaseFiles lets go of every File field of the record id of r that an erase removes: the sweep may then delete the bytes.
// Law: Files.erase_releases
func releaseFiles(tx model.Tx, r model.Resource, id string, old model.Record, by model.Stamp) error {
	for _, f := range r.FileFields() {
		if file, _ := old[f.Name].(string); file != "" {
			if err := tx.ReleaseFile(file, r.Name, id, f.Name, by.At); err != nil {
				return err
			}
		}
	}
	return nil
}

// MergePatch applies the JSON Merge Patch of RFC 7396 to target and returns the
// result, leaving target alone: an object member is merged into the member of
// target, any other value replaces it, and null removes it. At the top level null
// stays as a nil value, so the check can say a required field cannot be removed.
func MergePatch(target, patch map[string]any, top bool) map[string]any {
	out := make(map[string]any, len(target))
	maps.Copy(out, target)
	for k, v := range patch {
		switch pv := v.(type) {
		case nil:
			if top {
				out[k] = nil
			} else {
				delete(out, k)
			}
		case map[string]any:
			base, _ := out[k].(map[string]any)
			out[k] = MergePatch(base, pv, false)
		default:
			out[k] = v
		}
	}
	return out
}
