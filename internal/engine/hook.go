// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// HookRefusal is a write the hook of the resource refused: Msg is the text of the error it returned, which the API sends to the
// client as a 422.
//
// Errs says where, when the hook returned z0.FieldError values: each pointer resolves in the record the hook was given or is a member the resource declares.
type HookRefusal struct {
	Msg       string
	Errs      []model.FieldError
	Truncated bool // the hook named more fields than the reply can list
	// fault: the hook did not answer: it panicked, or its Writer refused a write (the hook's error is then the engine's). A create that asks
	// the hook the activate (activatedAtCreate) takes only an answer of the hook as "no".
	fault bool
}

func (e *HookRefusal) Error() string { return e.Msg }

// errAsTheRule is the model.ErrAsRule of the Hook of a create, an update or a patch: the rule gives the answer (see OpCreate and target).
var errAsTheRule = errors.New("z0: a hook refused as the rule")

// stepUpOf is the refusal err is when the Hook asked for a stronger login (z0.StepUp, see callHook). A write holds it as it holds errAsTheRule:
// the rule is asked first, and the answer is the 404 of a record the actor cannot get, the rule's own refusal, or this one, in that order.
// Law: StepUp.challenge_iff_lift
func stepUpOf(err error) *model.Refusal {
	if ref, ok := errors.AsType[*model.Refusal](err); ok && ref.Why != nil && ref.Why.StepUp {
		return ref
	}
	return nil
}

// runHook gives the hook of r the new record rec (stamped or merged; a copy, so a refusal leaves rec alone) and returns the
// record it leaves, or an error: a *HookRefusal when the hook refused (or panicked: logged, never shown, as a rule that panics is),
// a *model.Refusal when it asked for scopes (see callHook), an *Invalid when the record fails its Check after the hook. The system fields are the engine's: the hook's change to any of
// them is undone, so a hook cannot move a write to another id or version. A resource with no hook returns rec as it is. hidden is the
// provenance of a client's write (reader.named, nil for none): a field it holds as false came from the store, and the Check after the hook
// skips it, as a Secret, when the hook leaves it as it was (MaskWrite.fromStore), never by comparing it with a value the caller sent.
func runHook(ctx context.Context, tx model.Tx, r model.Resource, req model.Request, rec model.Record, hidden map[string]bool) (model.Record, error) {
	if r.Hook == nil {
		return rec, nil
	}
	// Deep copies, so that the hook cannot change the stored record, a JSON value inside it, or keep a map that becomes it.
	next := model.CloneRecord(rec)
	req.Old = model.CloneRecord(req.Old)
	if err := callHook(ctx, tx, r, req, next); err != nil {
		return nil, err
	}
	for _, f := range model.SystemFields {
		if v, ok := rec[f.Name]; ok {
			next[f.Name] = v
		} else {
			delete(next, f.Name)
		}
	}
	for _, f := range r.Fields { // a Generated field is the database's: the hook's change to it is undone, as a system field's is
		if !f.Generated {
			continue
		}
		if v, ok := rec[f.Name]; ok {
			next[f.Name] = v
		} else {
			delete(next, f.Name)
		}
	}
	for k, v := range next { // a null removes the member, as in a patch
		if v == nil {
			delete(next, k)
		}
	}
	normalize(r, next)
	user := maps.Clone(next)
	model.StripSystem(user)
	unchanged := func(f model.Field) bool { // checked before the hook, or held by provenance
		named, isHidden := hidden[f.Name]
		return (f.Secret || isHidden && !named) && model.SameValue(f, rec[f.Name], next[f.Name])
	}
	if err := check(r, user, unchanged); err != nil {
		return nil, err
	}
	return model.CloneRecord(next), nil // the hook may still hold next: the record the engine stores is another map
}

// hookReader is the Reader a hook reads through: the transaction of the write, raw, with no memo (a record the write or an earlier
// item of a /batch changed is read as changed). It is valid until the hook returns.
type hookReader struct {
	rd   *reader
	done atomic.Bool
	mu   sync.Mutex // the reads of the hook and its questions (z0.Allowed) go one at a time over the one connection of the transaction
}

// errReaderClosed is what a Reader a hook kept answers once the hook has returned.
var errReaderClosed = errors.New("the Reader of a hook is valid only inside the hook call")

func (h *hookReader) Get(resource, id string) (map[string]any, bool, error) {
	if h.done.Load() {
		return nil, false, errReaderClosed
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rd.Get(resource, id)
}

// Now is the database's clock in the transaction of the write (model.NowFrom). Its error is the database's, as a read's is (callHook).
func (h *hookReader) Now() (time.Time, error) {
	c, ok := h.rd.tx.(interface{ Now() (time.Time, error) })
	if h.done.Load() || !ok {
		return time.Time{}, errReaderClosed
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now, err := c.Now()
	if err != nil {
		h.rd.fail(err)
	}
	return now, err
}

func (h *hookReader) List(resource string, limit int, conds ...model.Cond) ([]map[string]any, error) {
	if h.done.Load() {
		return nil, errReaderClosed
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rd.List(resource, limit, conds...)
}

// refuseHook gives the hook of r the stored record old of a delete or a restore. The hook may only refuse: an error it returns is a
// *HookRefusal (a *model.Refusal for z0.InsufficientScope, as callHook), and a change it makes to its copy of the record is refused too (a fixed text, one log line at error level, never a
// 500), so its author learns at once that a change is not kept. A resource with no hook refuses nothing. The Writer of a delete's hook queues
// writes, which run after the delete is stored, as a create's do (judged with the delete as Outer); a restore's answers ErrNoWriter.
func refuseHook(ctx context.Context, tx model.Tx, r model.Resource, req model.Request, old model.Record) error {
	if r.Hook == nil {
		return nil
	}
	if req.Op != model.OpDelete {
		ctx = context.WithValue(ctx, queueKey{}, (*queue)(nil)) // a restore writes nothing: its Writer answers ErrNoWriter
	}
	req.Old = old
	old = model.CloneRecord(old) // without the writers, which the hook sees as req.Writers
	delete(old, model.WritersField)
	rec := model.CloneRecord(old)
	if err := callHook(ctx, tx, r, req, rec); err != nil {
		return err
	}
	if !reflect.DeepEqual(rec, old) { // both are deep copies, so a change inside a JSON value shows
		slog.ErrorContext(ctx, "z0: the hook changed the record of a "+string(req.Op)+": it may only refuse", "resource", r.Name, "op", req.Op)
		return &HookRefusal{Msg: "the hook may only refuse a " + string(req.Op)}
	}
	return nil
}

// callHook calls the hook of r with rec. An error of the Reader the hook read through is the database's: it is returned as it is
// (the Store may run the transaction again), whatever the hook did with it. An error the hook returns is a *HookRefusal (a 422), but
// z0.InsufficientScope is a *model.Refusal that names the scopes, as a rule's scope refusal is (a 403, or a 404 where the actor may not know the record).
func callHook(ctx context.Context, tx model.Tx, r model.Resource, req model.Request, rec model.Record) (err error) {
	req = asked(req)
	code := "" // the Hook's code mark: its resource's owner (none for the app's own resource), set again whatever mark the write's context carried
	if len(r.Owners) > 0 {
		code = r.Owners[0]
	}
	ctx = model.WithCode(ctx, code)
	for o := req.Outer; o != nil; o = o.Outer { // the writes this one is made for (asked copied them): a Secret of a resource the Hook's code does not own is not its to see
		or := r.Peers[o.Resource]
		if !or.OpenedBy(r.Owners) {
			o.Old, o.New = model.Unopened(or, o.Old), model.Unopened(or, o.New)
		}
	}
	// the Hook is its resource's code: its raw reads open the Secrets of the resources that code owns, and of no other (model.Resource.OpenedBy)
	hr := &hookReader{rd: &reader{tx: tx, peers: r.Peers, code: true, by: r.Owners}}
	defer hr.done.Store(true)
	hooked := &model.Hooked{Reader: hr}
	hctx := model.WithAsker(ctx, func(c context.Context, q model.Request) error { // reads through the transaction of the write, as the hook's Reader does
		if hr.done.Load() {
			return errReaderClosed
		}
		hr.mu.Lock() // a hook may ask from several goroutines: the transaction has one connection
		defer hr.mu.Unlock()
		rd := &reader{tx: hr.rd.tx, peers: hr.rd.peers} // the rules' own reader: a rule reads every value, whoever asks
		err := allowed(c, rd, r.Peers, q)
		if rd.dbErr != nil {
			hr.rd.fail(rd.dbErr) // the write fails with the database's error, whatever the Hook does with this one
		}
		return err
	})
	hooked.Get = func(c context.Context, resource, id string) (map[string]any, bool, error) { // a client's get, in the same transaction
		if hr.done.Load() {
			return nil, false, errReaderClosed
		}
		hr.mu.Lock()
		defer hr.mu.Unlock()
		return getAs(c, hr.rd, resource, id)
	}
	hooked.GetDeleted = func(c context.Context, resource, id string) (map[string]any, bool, error) { // the same, for a record deleted too, as stored
		if hr.done.Load() {
			return nil, false, errReaderClosed
		}
		hr.mu.Lock()
		defer hr.mu.Unlock()
		return getDeletedAs(c, hr.rd, resource, id)
	}
	var hw *Handle
	if q, _ := ctx.Value(queueKey{}).(*queue); q != nil {
		hw = newHookHandle(ctx, q, r.Peers)
		id, _ := rec["id"].(string)
		q.chain.seen[[2]string{r.Name, model.CanonicalID(id)}] = true
		if r.Name == model.ResFlowRun {
			hooked.FlowAnswer = hw.flowAnswer
		}
		hooked.Writer, hooked.Step, hooked.StepCreate = &hookWriter{hw}, hw.step, hw.stepCreate // only a Hook that may write has them: WriterFrom answers noWriter for the rest
	}
	hctx = model.WithHooked(hctx, hooked)
	defer func() {
		if hw != nil {
			hw.close()
		}
		if p := recover(); p != nil && hr.rd.dbErr == nil { // a panic after a failed read is the database's error, retried below: no line
			slog.ErrorContext(ctx, "z0: the hook panicked", "resource", r.Name, "op", req.Op, "panic_type", fmt.Sprintf("%T", p)) // the type, never the value, which may hold the app's data
			err = &HookRefusal{Msg: "the hook failed", fault: true}
		}
		if hr.rd.dbErr != nil {
			err = hr.rd.dbErr
		} else if hw != nil && hw.fault != nil { // the hook may swallow the error of its Writer: the write fails all the same
			err = hw.fault
		}
	}()
	if err := r.Hook(ByItself(hctx), req, rec); err != nil {
		if su, ok := errors.AsType[*model.StepUpError](err); ok { // z0.StepUp: a login that is recent enough, once the rows allow (stepUpOf)
			return &model.Refusal{Resource: r.Name, Why: &model.Why{StepUp: true, AcrValues: "", MaxAge: su.MaxAge}}
		}
		if _, ok := errors.AsType[*model.ScopeError](err); ok { // z0.InsufficientScope: refused as the rule's scope refusal is
			return &model.Refusal{Cause: err, Resource: r.Name, Scopes: model.ScopesOf(err)}
		}
		if (req.Op == model.OpCreate || req.Op == model.OpUpdate || req.Op == model.OpPatch) && errors.Is(err, model.ErrAsRule) {
			return errAsTheRule
		}
		if fes := model.FieldErrors(err); len(fes) > 0 {
			return fieldRefusal(ctx, r, req, rec, fes)
		}
		return &HookRefusal{Msg: model.CapText(err.Error(), model.MaxFieldDetail)}
	}
	return nil
}

// declaredMember says ptr is "/" and the name of a field r declares: a member of the record even when the body left it out.
func declaredMember(r model.Resource, ptr string) bool {
	name, ok := strings.CutPrefix(ptr, "/")
	if !ok || name == "" {
		return false
	}
	return slices.ContainsFunc(r.Fields, func(f model.Field) bool { return f.Name == name })
}

// fieldRefusal is the refusal of a hook that returned z0.FieldError values: a *HookRefusal that lists them (at most MaxFaults). A
// pointer that is empty, or names neither a member of rec nor a member the resource declares (an optional member the body left out is a
// member: "/kind" of a create with no kind), is the hook's bug, never a client's: it is logged and the answer is a plain error (a 500), so
// no answer names no member.
func fieldRefusal(ctx context.Context, r model.Resource, req model.Request, rec model.Record, fes []model.FieldError) error {
	for _, fe := range fes {
		if !model.ResolvePointer(rec, fe.Field) && !declaredMember(r, fe.Field) {
			slog.ErrorContext(ctx, "z0: the hook returned a FieldError whose pointer does not resolve in the record", "resource", r.Name, "op", req.Op, "pointer", fe.Field)
			return errors.New("z0: a hook refused with a field error that names no member of the record")
		}
	}
	shown := make([]model.FieldError, 0, MaxFaults) // what the client sees: at most MaxFaults, each cut to a bound the hook does not set
	for _, fe := range fes[:min(len(fes), MaxFaults)] {
		shown = append(shown, model.FieldError{Field: fe.Field, Code: model.CapText(fe.Code, model.MaxFieldCode), Detail: model.CapText(fe.Detail, model.MaxFieldDetail)})
	}
	msg := shown[0].Detail
	if len(fes) > 1 {
		msg = fmt.Sprintf("%d fields are refused; see errors", len(fes))
	}
	return &HookRefusal{Msg: msg, Errs: shown, Truncated: len(fes) > len(shown)}
}

func (h *hookReader) Count(resource string, conds ...model.Cond) (int, error) {
	if h.done.Load() {
		return 0, errReaderClosed
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rd.Count(resource, conds...)
}

func (h *hookReader) Sum(resource, field string, conds ...model.Cond) (string, error) {
	if h.done.Load() {
		return "", errReaderClosed
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rd.Sum(resource, field, conds...)
}
