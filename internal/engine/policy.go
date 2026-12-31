// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"

	"github.com/agentum-cloud/z0/internal/model"
)

// This file is the one place a policy is evaluated. Every Get, List and Op* asks scope for the filters of its operation
// and uses them: a list ANDs them into its query, anything else tests the record in hand with model.Matches. REST,
// /batch, /mcp and the explorer reach the engine and nothing else, so none of them can skip it.

// scopeMask returns the filters op of r allows, nil when it allows every record, and the field mask of the decision
// (model.MaskOf), which says what the answer of the request shows. The answer is a *model.Refusal when no rule allows the
// operation: none declared while another resource has one (closed by default), a denial, an error of the rule or a scope that
// does not fit the resource. An error of the Reader (the database's, which may be retryable) is returned as it is: it is not a
// refusal.
func scopeMask(ctx context.Context, tx model.Tx, r model.Resource, req model.Request) ([]model.Where, map[string]model.Cond, error) {
	rd := &reader{tx: tx, peers: r.Peers}
	fs, err := scopeWith(ctx, rd, r, req)
	return fs, rd.mask, err
}

// request is the model.Request of op on r for the actor and the instant of ctx: the one place a Request is made. A write sets
// Old on it once, gives it to its hook, then sets New and gives it to the rule.
func request(ctx context.Context, r model.Resource, op model.Op) model.Request {
	a := model.ActorFrom(ctx)
	req := model.Request{Resource: r.Name, Actor: a.ID, Anonymous: a.Anonymous, Op: op, At: model.AtFrom(ctx), ID: model.RequestIDFrom(ctx), Outer: outerFrom(ctx), Via: a.Via, Kind: a.Kind, Handler: model.InternalFrom(ctx)}
	req = model.VerifiedFrom(ctx).Bind(req) // only a citation that internal/approval verified for this resource and principal binds
	return model.MarkStep(ctx, req)
}

// outerFrom is the request of the write a hook is making this one for, nil for a client's write.
func outerFrom(ctx context.Context) *model.Request {
	o, _ := ctx.Value(outerKey{}).(*model.Request)
	return o
}

// copyOuter is o with its Old and New (and those of the requests above it) copied, as asked copies its own: a rule may change them.
func copyOuter(o *model.Request) *model.Request {
	if o == nil {
		return nil
	}
	c := *o
	c.Old, c.New, c.Writers = maps.Clone(o.Old), maps.Clone(o.New), slices.Clone(o.Writers)
	c.Outer = copyOuter(o.Outer)
	return &c
}

// asked is req as a rule or a hook gets it: copies of Old and New, which they may keep or change, with the set of writers cut out
// of Old (and of New) and given as Writers.
func asked(req model.Request) model.Request {
	req = model.OfRecord(req) // a rule meets the citation only for the record it was verified for
	req.Old, req.New = maps.Clone(req.Old), maps.Clone(req.New)
	req.Writers = slices.Clone(model.WritersOf(req.Old))
	delete(req.Old, model.WritersField)
	delete(req.New, model.WritersField)
	req.Outer = copyOuter(req.Outer)
	return req
}

// scopeWith is scope with the reader the rule reads through (the probe gives one that memoizes), for one request or for the several
// asks of one write; the filters of all of them are ANDed. Every rule is asked before any check of the token (a denial stays a
// denial), and then one refusal names every scope: the rules' in ask order, then the built-in ones the token lacks, so that one
// step-up is enough. A union that [model.ScopesOf] cannot send (more than model.MaxScopes) is a plain refusal, never cut
// short: a cut challenge would be challenged again.
//
// An inner write (a Hook's Writer, a step of a flow, a cascade: Outer is set, and all asks of one write share it) is judged by the rules
// alone: the token was checked once, for the scope of the action the client asked, and that scope covers everything the action does,
// the writes it makes inside included (every ask of an inner write skips the token, check A on a Ref it names anew too). The inner write is not noted for a replay either: a replay holds the token to the scope of the outer write.
// Law: Replay.first_run_scope_is_outer
func scopeWith(ctx context.Context, rd *reader, r model.Resource, reqs ...model.Request) ([]model.Where, error) {
	var (
		want  []string
		cause error
		fs    []model.Where
	)
	inner := len(reqs) > 0 && reqs[0].Outer != nil
	// lacking keeps the scopes of err and says whether it was a refusal that names some
	lacking := func(err error) bool {
		ref, ok := errors.AsType[*model.Refusal](err)
		if !ok || len(ref.Scopes) == 0 {
			return false
		}
		want, cause = append(want, ref.Scopes...), cmp.Or(cause, ref.Cause)
		return true
	}
	ruled := make([][]model.Where, len(reqs))
	for i, req := range reqs {
		got, err := ruleScope(ctx, rd, r, req)
		if err != nil && !lacking(err) {
			return nil, top(err, reqs)
		}
		ruled[i] = got
	}
	for i, req := range reqs {
		got := ruled[i]
		if !inner {
			var err error
			if got, err = checkToken(ctx, r, req, got); err != nil && !lacking(err) {
				return nil, top(err, reqs)
			}
		}
		fs = append(fs, got...)
	}
	if want == nil {
		if !inner {
			model.NoteScopes(ctx, r, reqs...) // only the asks that passed: a refusal the write tolerates (the activate of a create) is no name it needs
		}
		return fs, nil
	}
	if want = model.ScopesOf(&model.ScopeError{Scopes: want}); want == nil {
		cause = nil // no challenge can be sent: a denial, to the probe too
	}
	return nil, top(&model.Refusal{Cause: cause, Resource: r.Name, Scopes: want}, reqs)
}

// top is err with the mark of the request's own top-level judgement when it is a refusal of the rows of reqs, the asks of a request with no
// Outer (a client's, a Do's write, a question): a write a Hook queued, a cascade and every write below another are judged with an Outer, and so
// never carry it. The flow driver keeps a refusal a step expects only with it.
// Law: FlowExpect.nested_never_kept
func top(err error, reqs []model.Request) error {
	if ref, ok := errors.AsType[*model.Refusal](err); ok && len(reqs) > 0 && reqs[0].Outer == nil {
		ref.Top = true
	}
	return err
}

// asksOf are the requests of one write the rule is asked: req for old and rec, and, when the write is a move that also makes another edit,
// the plain ask of the edits as well (the record must be in both scopes, and the token holds both names).
func asksOf(r model.Resource, req model.Request, old, rec model.Record) []model.Request {
	req.Old, req.New = old, rec
	asks := []model.Request{req}
	if m, ok := r.ActionByName(req.Action); ok && rec != nil && len(r.Edits(m, old, rec, model.NamedOf(req))) > 0 {
		asks = append(asks, model.PlainAsk(req))
	}
	return asks
}

// readUnder is ctx for the read a refused write makes to learn whether the actor can get its record (see target and OpRead). The read is the
// write's own, covered by the scope of the write (one action, one scope), so it does not ask the token for the record's :read, but ONLY when the
// token passes the scope check of EVERY ask of the write. Any other token reads checked and so learns what a get tells it: nothing of the
// record without :read (not found). It is decided by the request alone, never by the refusal: a 403 that names a scope derived from the record's
// state, or the denial of a rule, would tell a token with no scope of the resource that the record exists and what state it is in.
// Law: Scopes.exact_scope
func readUnder(ctx context.Context, r model.Resource, reqs ...model.Request) context.Context {
	held, checked := model.ActorFrom(ctx).CheckedScopes()
	if !checked {
		return ctx
	}
	for _, req := range reqs {
		if len(r.CheckScopes(held, req)) > 0 {
			return ctx
		}
	}
	return unchecked(ctx)
}

// admits is the one test of a write against the rule: the scope of req for old and rec (the record the write leaves; nil for a create,
// a delete and a restore), the move and another edit asked of the rule twice, then rec in the scope and old in the scope, in that
// order. The write (target) and the probe of the controls (denies) both call it, so a control offered is a write accepted. A scope
// that fails, and a rec the scope leaves out, are a *model.Refusal; an old the scope leaves out is (false, nil); old is nil for a create.
func admits(ctx context.Context, rd *reader, r model.Resource, req model.Request, old, rec model.Record) (bool, error) {
	return admitsAll(ctx, rd, r, asksOf(r, req, old, rec), old, rec)
}

// admitsAll is admits with the questions asks.
func admitsAll(ctx context.Context, rd *reader, r model.Resource, asks []model.Request, old, rec model.Record) (bool, error) {
	fs, err := scopeWith(ctx, rd, r, asks...)
	if err != nil {
		return false, err
	}
	if rec != nil {
		if in, err := model.Matches(rd.readTx(), fs, rec); err != nil || !in {
			if err == nil {
				err = leftOut(ctx, rd, r, rec, asks...)
			}
			return false, err
		}
	}
	if old == nil {
		return true, nil
	}
	in, err := model.Matches(rd.readTx(), fs, old)
	if err != nil || in {
		return in, err
	}
	// a restore, whose record the rule cannot test itself: a refusal when the rule says why, else the record is not found
	why, err := whyOut(ctx, rd, r, old, asks...)
	if why != nil {
		err = top(&model.Refusal{Resource: r.Name, Why: why}, asks)
	}
	return false, err
}

// waiting is err, the refusal of a write of r that leaves rec of old and was asked as asks, saying besides whether it only waits for the approval of
// others (model.Refusal.Approvable): each question of the write is asked again on each record, in the same transaction, and all of them have to
// allow it to the run that everybody else approved. A refusal that is not the rows' own, that a stronger login lifts or that names a
// scope, and an inner write, whose rows meet no citation, say nothing of it. err comes back as it is but for that word; the error of the
// database takes its place. No decision reads the word.
// Law: Controls.unanswered_no_word
func waiting(ctx context.Context, rd *reader, r model.Resource, err error, old, rec model.Record, asks ...model.Request) error {
	ref, ok := errors.AsType[*model.Refusal](err)
	if !ok || !byRows(ref) || asks[0].Outer != nil {
		return err
	}
	if r.Waits == nil {
		return err
	}
	row := ref.Why.Row
	if len(asks) > 1 {
		row = "" // it is of one of the questions, and says nothing of the other
	}
	yes, dbErr := askAgain(ctx, rd, r, old, rec, asks, func(ctx context.Context, rd model.Reader, req model.Request, one model.Record, holds func(model.Cond) (bool, error)) (bool, error) {
		return r.Waits(ctx, rd, req, one, row, holds)
	})
	if dbErr != nil || !yes {
		return cmp.Or(dbErr, err)
	}
	for _, req := range asks {
		if _, lacks := checkToken(ctx, r, req, nil); lacks != nil {
			return err
		}
	}
	ref.Approvable = true
	return err
}

// byRows says the refusal ref is the rows' own: no rule failed, no scope is missing, and no stronger login lifts it.
func byRows(ref *model.Refusal) bool {
	return ref.Cause == nil && len(ref.Scopes) == 0 && ref.Why != nil && !ref.Why.StepUp
}

// askAgain asks a second question of a write of r that was refused, once for each question of the write and each of its records (the one it leaves, then the
// stored one), in the same transaction, and says whether every answer is yes. One that cannot be answered is a no, and is logged; err is the database's alone.
func askAgain(ctx context.Context, rd *reader, r model.Resource, old, rec model.Record, asks []model.Request,
	ask func(context.Context, model.Reader, model.Request, model.Record, func(model.Cond) (bool, error)) (bool, error)) (bool, error) {
	again := &reader{tx: rd.tx, peers: rd.peers, memo: rd.memo}
	if again.memo == nil {
		again.memo = newMemo() // nothing is written any more under this refusal
	}
	inside := asking(ctx, again)
	for _, req := range asks {
		for _, one := range []model.Record{rec, old} {
			if one == nil {
				continue
			}
			var readErr error
			on := model.HoldsOn(r, again.readTx(), one)
			yes, askErr := ask(inside, again, asked(req), one, func(c model.Cond) (bool, error) {
				in, err := on(c)
				readErr = cmp.Or(readErr, model.StoreFault(err))
				return in, err
			})
			if dbErr := cmp.Or(again.dbErr, readErr); dbErr != nil {
				return false, dbErr
			}
			if askErr != nil {
				slog.ErrorContext(ctx, "z0: policy error", "resource", r.Name, "error", askErr)
			}
			if askErr != nil || !yes {
				return false, nil
			}
		}
	}
	return true, nil
}

// Holds is whether the condition c, which reads no field of a record of the resource, is true: a rule that asks one thing of a whole list (a count
// of the caller's own records) asks it once.
func (rd *reader) Holds(resource string, c model.Cond) (bool, error) {
	return rd.HoldsOn(resource, model.Record{}, c)
}

// HoldsOn is whether the condition c is true of rec, a record of the resource in hand: the one a create would make, which no read finds.
func (rd *reader) HoldsOn(resource string, rec model.Record, c model.Cond) (bool, error) {
	r, err := rd.peer(resource)
	if err != nil {
		return false, err
	}
	in, err := model.HoldsOn(r, rd.readTx(), rec)(c)
	if fault := model.StoreFault(err); fault != nil {
		rd.fail(fault)
	}
	return in, err
}

// leftOut is the refusal of rec, a record the scopes of reqs leave out, or the error of the database met while asking why.
func leftOut(ctx context.Context, rd *reader, r model.Resource, rec model.Record, reqs ...model.Request) error {
	why, err := whyOut(ctx, rd, r, rec, reqs...)
	if err != nil {
		return err
	}
	return top(&model.Refusal{Resource: r.Name, Why: why}, reqs)
}

// checkToken is the automatic check of the scopes of the token, run AFTER the rules and only when none denied (a denial stays a
// denial, so a probe never offers a control to a token whose user the rule refuses). A request with no token, or whose token is not
// checked, is let through. A token that lacks the exact scope the request needs is refused with it, which answers 403
// insufficient_scope for a record the actor can get. The check grants nothing: it only refuses. It is made for the request of a client
// alone (scopeWith skips it for an inner write).
func checkToken(ctx context.Context, r model.Resource, req model.Request, fs []model.Where) ([]model.Where, error) {
	held, ok := model.ActorFrom(ctx).CheckedScopes()
	if !ok {
		return fs, nil
	}
	if need := r.CheckScopes(held, req); len(need) > 0 {
		return nil, &model.Refusal{Resource: r.Name, Scopes: need}
	}
	return fs, nil
}

// AsOperation is the check of a route that is one operation with a scope of its own (an upload, a download, an open) and makes its reads
// and asks of the rows under that scope alone: it refuses a checked token that lacks scope (naming it), and otherwise returns ctx with
// the check of the token off and its scope names kept, so that a row still reads $request.scopes. A token that is not checked passes as it is.
// Law: Scopes.exact_scope
func AsOperation(ctx context.Context, r model.Resource, scope string) (context.Context, error) {
	held, checked := model.ActorFrom(ctx).CheckedScopes()
	if !checked {
		return ctx, nil
	}
	if !slices.Contains(held, scope) {
		return nil, &model.Refusal{Resource: r.Name, Scopes: []string{scope}}
	}
	return unchecked(ctx), nil
}

// UnderOverride is ctx, whose actor a Do has just rebuilt (z0.As, z0.AsHandlerFor), with the check of the token off when ctx is the request
// of an override route (model.WithCovered) and the actor has that actor and that Via: the Do of an override is the row's own operation,
// whose scope AsOperation asked. Any other actor stays checked. The mark keys on the actor and the Via alone, so a principal a module builds with
// them is unchecked too, whatever its scopes and CheckScopes: it widens nothing, a module's code chooses the principal it acts as and the rows
// judge every write.
// Law: Replay.override_do_is_inner
func UnderOverride(ctx context.Context) context.Context {
	a := model.ActorFrom(ctx)
	if id, via, ok := model.Covered(ctx); ok && a.ID != "" && a.ID == id && a.Via == via {
		return unchecked(ctx)
	}
	return ctx
}

// unchecked is ctx whose token keeps its scope names and is no longer checked against the names of the schema.
func unchecked(ctx context.Context) context.Context {
	a := model.ActorFrom(ctx)
	if a.Token == nil || !a.Token.Check {
		return ctx
	}
	t := *a.Token
	t.Check = false
	a.Token = &t
	return model.WithActor(ctx, a)
}

// ruleScope is scopeWith without the check of the token: what the rule of r allows. It keeps the field mask of the decision in rd.mask,
// and what the table leaves out of the reads in rd.hides. Every write, the outer and each inner one, is asked of its own rows.
// Law: Replay.first_run_within_rows
func ruleScope(ctx context.Context, rd *reader, r model.Resource, req model.Request) ([]model.Where, error) {
	if err := refusedOrigin(ctx, rd.tx, r, req); err != nil {
		return nil, err
	}
	// a handler-only write (r.Only), before any row: its op and its action, named or derived, are both asked, so neither key hides the other
	asker := onlyAsker(ctx)
	for _, k := range [...]string{string(req.Op), req.Action} {
		if h, ok := r.Only[k]; ok && h != owner(ctx, r, req.Old, req.Handler) && h != asker {
			return nil, &model.Refusal{Resource: r.Name}
		}
	}
	if confirmsFact(ctx, r, req) { // after the guards above, before any row: a fact its handler checked itself
		return nil, nil
	}
	if r.Judge == nil { // z0 gives the engine no resource without a rule (the assembly closes them): this is the engine's own test fixtures
		return nil, nil
	}
	req = asked(req)
	d, err := ask(ctx, r, rd, req)
	if rd.dbErr != nil { // whatever the rule did with it: the transaction is to be run again, or to answer 5xx
		return nil, rd.dbErr
	}
	if err != nil {
		return nil, &model.Refusal{Cause: err, Resource: r.Name, Scopes: model.ScopesOf(err)}
	}
	if !d.Allowed {
		return nil, &model.Refusal{Resource: r.Name, Why: d.Why, Undecided: d.Undecided, NoTable: d.NoTable, NoOwner: d.NoOwner}
	}
	fs, err := r.Scope(d.Conds)
	if err != nil {
		return nil, &model.Refusal{Cause: err, Resource: r.Name}
	}
	rd.mask, rd.writes, rd.hides, rd.hidesKnown = d.Mask, d.Writes, d.Hides, d.HidesKnown
	return fs, nil
}

type onlyAskerKey struct{}

// AsOnlyOwner is ctx, the context of a question (z0.Allowed), marked as asked by the handler h inside its own Do for the principal that Do acts
// for: the key check of Only passes h's entries, and the rows judge the question unmarked ($request.handler empty), as the principal the Do
// recorded from its request's verifier (none: without login claims), as if the action were not claimed. Only z0.Allowed and core's own question of a
// marked route ([asOwnerOf]) set it.
// Law: ModuleWrite.only_owner_asks
func AsOnlyOwner(ctx context.Context, h string) context.Context {
	return context.WithValue(ctx, onlyAskerKey{}, h)
}

// onlyAsker is the handler AsOnlyOwner marked ctx with, "" when none did or when ctx is no question.
func onlyAsker(ctx context.Context) string {
	h, _ := ctx.Value(onlyAskerKey{}).(string)
	if !model.IsQuestion(ctx) {
		return ""
	}
	return h
}

// confirmsFact says req is the write of an action its handler declared as confirming a fact (r.Confirms), made by that handler's own mark with
// nobody behind it: then no row is asked. Every condition is one the law holds: a PATCH (the action route or a Move; a PUT that
// derives the action goes to the rows), the action owned by name (r.Only) by the request's handler, no actor, no visitor (a Principal that is none
// fails closed: Anonymous), the kind unknown, no agent, no parent (a Hook's inner write goes to the rows), and no effect of another action in
// the record (effectFault with only this action as its own). The guards (the key check above, the 404, the version, the effect check and the
// token check) all still run.
// Law: ConfirmFact.fact_then_rows
func confirmsFact(ctx context.Context, r model.Resource, req model.Request) bool {
	a := req.Action
	return req.Op == model.OpPatch && r.Confirms[a] && req.Old != nil && req.New != nil && req.Handler != "" && r.Only[a] == req.Handler && req.Actor == "" && !req.Anonymous &&
		req.Kind == model.KindUnknown && req.Via == "" && req.Outer == nil &&
		effectFault(ctx, r, req.Old, req.New, func(move string) bool { return move == a }) == nil
}

// ask calls the rule of r: the judge, a function of core.
func ask(ctx context.Context, r model.Resource, rd *reader, req model.Request) (model.Verdict, error) {
	return r.Judge(asking(ctx, rd), rd, req)
}

// asking is ctx for the rule that reads through rd: a question (z0.Allowed) from it reads through the transaction the rule is asked in, never a
// second one: a request that holds a connection and waits for another would block a pool smaller than its callers.
func asking(ctx context.Context, rd *reader) context.Context {
	return model.WithAsker(ctx, func(c context.Context, q model.Request) error { return allowed(c, rd, rd.peers, q) })
}

// reader is the model.Reader of a rule: it reads the transaction of the request, raw.
type reader struct {
	tx     model.Tx
	peers  map[string]model.Resource
	dbErr  error                 // the first error of the transaction
	memo   *memo                 // the reads of a probe, shared by its rule calls; nil for a request that writes, whose reads must see its own writes
	mask   map[string]model.Cond // the field mask of the last decision that allowed (model.MaskOf): what the answer of the request shows
	writes *model.Writes         // what the last decision that allowed said of the fields a patch may change (model.WritesOf); nil: it did not say
	// hides is what the table of that decision leaves out of some allow read row (Decision.Hides), when hidesKnown: the write's audit row
	// keeps no value of them, and the table is not read a second time. A write the rows did not judge (a step, a confirmed fact) has none.
	hides      []string
	hidesKnown bool
	// named is the provenance of a client's update or patch (finish): each field the caller's mask hides on the stored record, true when the
	// body names it, a replace writes it (it is not outside) or the Hook changed it. Such a field changed when, and only when, it is true
	// (MaskWrite.changed); nil: by value.
	named map[string]bool
	// given is what the client gives of the fields (givenOf): the audit row keeps a new value the writer may not see where it is the one given.
	given model.Record
	// code says the reader is the raw read of a Hook, a Match or a Do, made by the code of the plugins by (none: the app's): a sealed Secret of a
	// resource that code does not own is left out of what it reads (model.Resource.OpenedBy). Any other reader (a rule's, the engine's) reads
	// every value as the store gives it.
	code  bool
	match bool
	by    []string
}

// cut is rec, a record of r read through rd, as rd's code may see it: without the sealed Secrets of a resource it does not own.
func (rd *reader) cut(r model.Resource, rec map[string]any) map[string]any {
	if !rd.code || rec == nil || r.OpenedBy(rd.by) {
		return rec
	}
	return model.Unopened(r, rec)
}

// codeOf is the reader of a Do or a Match of the handler named h ("" for a Do of no handler: the app's code) over tx.
func codeOf(tx model.Tx, peers map[string]model.Resource, h string) *reader {
	rd := &reader{tx: tx, peers: peers, code: true}
	if h != "" {
		rd.by = []string{h}
	}
	return rd
}

// memo holds what the rules of one probe read, in the read-only snapshot of its View: that snapshot cannot change under it. Every key is
// text of the question's content (a resource, an id, model.FilterDigest), never a printed pointer.
type memo struct {
	gets   map[[2]string]getAnswer
	lists  map[string][]map[string]any
	aggs   map[string]aggAnswer
	owners *string // [reader.OwnerIDs], nil until read
}

// newMemo is the one way to make a memo: the probe of a read, the controls and the start probe build it here.
func newMemo() *memo {
	return &memo{gets: map[[2]string]getAnswer{}, lists: map[string][]map[string]any{}, aggs: map[string]aggAnswer{}}
}

type aggAnswer struct {
	v  string
	ok bool
}

type getAnswer struct {
	rec map[string]any
	ok  bool
}

// readTx is the Tx an aggregate of the scope reads through: the transaction itself, and for a probe the transaction behind its memo, so
// that each aggregate is one read for each record however many controls ask it.
func (rd *reader) readTx() model.Tx {
	if rd.memo == nil {
		return rd.tx
	}
	return memoTx{rd.tx, rd.memo}
}

// memoTx is the Tx of the filters of a scope (model.Matches), which read only through Aggregate and Members.
type memoTx struct {
	model.Tx
	m *memo
}

// Aggregate answers an equal aggregate already computed from the memo of the probe: a count of the peers is one read however many
// controls ask it.
func (t memoTx) Aggregate(resource string, g model.Agg, field string, filters []model.Where) (string, bool, error) {
	digest, err := model.FilterDigest(filters)
	if err != nil {
		return "", false, err
	}
	key := fmt.Sprintf("%s %v %s %s", resource, g, field, digest)
	if a, hit := t.m.aggs[key]; hit {
		return a.v, a.ok, nil
	}
	v, ok, err := t.Tx.Aggregate(resource, g, field, filters)
	if err != nil {
		return "", false, err
	}
	t.m.aggs[key] = aggAnswer{v, ok}
	return v, ok, nil
}

func (rd *reader) fail(err error) {
	if rd.dbErr == nil {
		rd.dbErr = err
	}
}

func (rd *reader) peer(name string) (model.Resource, error) {
	r, ok := rd.peers[name]
	if !ok {
		return r, fmt.Errorf("the rule reads %q, which is not a resource of the app", name)
	}
	// Law: Duties.builder_read
	if rd.controlOnly() && !slices.Contains(model.ClosedResources(), name) {
		return r, fmt.Errorf("the control transaction cannot read %q", name)
	}
	if r.Private { // read by its module's SQL alone: no Reader, Hook, Match or Do reads it
		return r, fmt.Errorf("the read names %q, which is Private: its module reads it with its own SQL", name)
	}
	return r, nil
}

// Law: Duties.listed_dependency
func (rd *reader) controlOnly() bool {
	p, ok := rd.tx.(interface{ ControlReader() bool })
	return rd.match && ok && p.ControlReader()
}

func (rd *reader) Get(resource, id string) (map[string]any, bool, error) {
	r, err := rd.peer(resource)
	if err != nil {
		return nil, false, err
	}
	id = model.CanonicalID(id)
	if a, hit := rd.memo.get(resource, id); hit {
		return rd.cut(r, maps.Clone(a.rec)), a.ok, nil
	}
	rec, ok, err := GetLive(rd.tx, resource, id)
	if err != nil {
		rd.fail(err)
		return nil, false, err
	}
	if ok && rd.controlOnly() {
		held, err := Control(rd.tx, resource, rec)
		if err != nil || !held {
			return nil, false, err
		}
	}
	rd.memo.putGet(resource, id, getAnswer{maps.Clone(rec), ok})
	return rd.cut(r, maps.Clone(rec)), ok, nil
}

func (rd *reader) List(resource string, limit int, conds ...model.Cond) ([]map[string]any, error) {
	r, err := rd.peer(resource)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > model.MaxLimit {
		return nil, fmt.Errorf("the rule lists %d records of %s: one to %d", limit, resource, model.MaxLimit)
	}
	fs, err := r.Scope(conds)
	if err != nil {
		return nil, err
	}
	digest, err := model.FilterDigest(fs)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%s %d %s", resource, limit, digest) // the scoped fs, never conds: a bound value is a pointer
	if out, hit := rd.memo.list(key); hit {
		return rd.cutAll(r, out), nil
	}
	recs, err := rd.tx.List(resource, model.Query{ControlOnly: rd.controlOnly(), Filters: fs, SortField: "created_at", SortType: model.Time, Limit: limit})
	if err != nil {
		rd.fail(err)
		return nil, err
	}
	// A store stops reading at the record that takes the sum over model.PageBytes (a page of the API needs no more), and only
	// then: fewer than limit records of that weight may be a list cut short, and a rule that decides on the absence of a record
	// (a block list, a revoked grant) must never decide on it. The read fails like the database does: 5xx, closed.
	if len(recs) < limit {
		if size := listSize(recs); size > model.PageBytes {
			err := fmt.Errorf("the rule reads %d bytes of %s: more than a rule may read (%d); narrow the read with a filter or a smaller limit", size, resource, model.PageBytes)
			rd.fail(err)
			return nil, err
		}
	}
	out := make([]map[string]any, len(recs))
	for i, rec := range recs {
		out[i] = maps.Clone(rec)
	}
	rd.memo.putList(key, out)
	return rd.cutAll(r, cloneAll(out)), nil
}

// OwnerIDs is the set of the owners in force as the newest declaration holds it ("" for none), what $actor.owner is asked of: read in the
// transaction of the rule, once for each probe, whose memo ends with its snapshot, and kept nowhere else.
// Law: Sources.handover_moves_the_owner
func (rd *reader) OwnerIDs() (string, error) {
	if rd.memo != nil && rd.memo.owners != nil {
		return *rd.memo.owners, nil
	}
	ids, err := rd.tx.OwnerIDs()
	if err != nil {
		rd.fail(err)
		return "", err
	}
	if rd.memo != nil {
		rd.memo.owners = &ids
	}
	return ids, nil
}

// Compute is the value of the bound expression e as the where of the resource anchor reads it, in the transaction of the rule: the output term
// of a value table over its inputs. Each distinct read of it is asked once (the memo of the probe, else one of this call); ok is false when it
// cannot be computed.
func (rd *reader) Compute(anchor string, e *model.Expr) (any, bool, error) {
	r, err := rd.peer(anchor)
	if err != nil {
		return nil, false, err
	}
	fs, err := r.Scope([]model.Cond{model.CondExpr("", e, model.IsNull)}) // checked as one side of a comparison is
	if err != nil {
		return nil, false, err
	}
	m := rd.memo
	if m == nil {
		m = newMemo()
	}
	v, ok, err := fs[0].Left.Compute(memoTx{rd.tx, m})
	if err != nil {
		rd.fail(err)
	}
	return v, ok, err
}

// cutAll is cut of each record of recs, in place in the slice.
func (rd *reader) cutAll(r model.Resource, recs []map[string]any) []map[string]any {
	for i, rec := range recs {
		recs[i] = rd.cut(r, rec)
	}
	return recs
}

func cloneAll(recs []map[string]any) []map[string]any {
	out := make([]map[string]any, len(recs))
	for i, rec := range recs {
		out[i] = maps.Clone(rec)
	}
	return out
}

// The methods of a nil *memo remember nothing, so a request that writes uses the reader unchanged.
func (m *memo) get(resource, id string) (getAnswer, bool) {
	if m == nil {
		return getAnswer{}, false
	}
	a, hit := m.gets[[2]string{resource, id}]
	return a, hit
}

func (m *memo) putGet(resource, id string, a getAnswer) {
	if m != nil {
		m.gets[[2]string{resource, id}] = a
	}
}

func (m *memo) list(key string) ([]map[string]any, bool) {
	if m == nil {
		return nil, false
	}
	recs, hit := m.lists[key]
	return cloneAll(recs), hit
}

func (m *memo) putList(key string, recs []map[string]any) {
	if m != nil {
		m.lists[key] = recs
	}
}

func listSize(recs []model.Record) (n int) {
	for _, rec := range recs {
		n += model.RecordSize(rec)
	}
	return n
}

// ReplayScope is the scope a kept answer of r is tested with before it is sent again: the one a Get of r is answered with,
// asked once (op get, no Old or New; deleted records included when the kept record is a deleted one), and the field mask of that
// get, which the replayed record is masked with (Mask). No rule is asked, and nothing read, when the app has no policy. A
// *model.Refusal is a denial, an error of the rule, or no rule while another resource has one.
func ReplayScope(ctx context.Context, tx model.Tx, r model.Resource, deleted bool) ([]model.Where, map[string]model.Cond, error) {
	req := request(ctx, r, model.OpGet)
	req.IncludeDeleted = deleted
	return scopeMask(ctx, tx, r, req)
}

// ReplayCheck is the check of the token of a replay of a kept answer: it must hold every scope name the write asked of the rule (the
// names kept with the answer), and the read is no part of it (a token that may not read the record is told nothing of it, see the replay
// in package rest). It reads nothing and asks no rule. One *model.Refusal names every scope the token lacks. A token that is not checked
// passes, as it does for a write.
// Law: Replay.replay_needs_every_stored_scope
func ReplayCheck(ctx context.Context, r model.Resource, names []string) error {
	held, ok := model.ActorFrom(ctx).CheckedScopes()
	if !ok {
		return nil
	}
	need := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(held, n) })
	if len(need) == 0 {
		return nil
	}
	// a union that cannot be sent as a challenge (see scopeWith) is a plain refusal
	return &model.Refusal{Resource: r.Name, Scopes: model.ScopesOf(&model.ScopeError{Scopes: need})}
}

// canGet is what check A asks of a target: the filters of the get scope of the target's resource t, and whether t has one.
// A refusal means the actor can get none of its records. mask is the field mask of the get.
func canGet(ctx context.Context, tx model.Tx, t model.Resource) (fs []model.Where, can bool, mask map[string]model.Cond, err error) {
	return canDo(ctx, tx, t, model.OpGet)
}

// canDo is canGet for the read op (get or list) of t: the filters it allows, whether the actor may do it at all, and its field mask.
func canDo(ctx context.Context, tx model.Tx, t model.Resource, op model.Op) (fs []model.Where, can bool, mask map[string]model.Cond, err error) {
	fs, mask, err = scopeMask(ctx, tx, t, request(ctx, t, op))
	if ref, ok := errors.AsType[*model.Refusal](err); ok {
		if ref.Cause != nil { // the actor never learns of it: the log is where a broken rule shows
			slog.ErrorContext(ctx, "z0: policy error", "resource", t.Name, "error", ref.Cause)
		}
		return nil, false, nil, nil
	}
	return fs, err == nil, mask, err
}

// whyOut is why rec is outside the rule of r, when the decision that leaves it out says (model.Explain): nil when none does. Each rule
// of reqs is asked again (it is a pure function of its arguments and reads). The error is the database's, which is not a refusal.
func whyOut(ctx context.Context, rd *reader, r model.Resource, rec model.Record, reqs ...model.Request) (why *model.Why, err error) {
	if r.Judge == nil {
		return nil, nil
	}
	var readErr error
	on := model.HoldsOn(r, rd.readTx(), rec)
	holds := func(c model.Cond) (bool, error) {
		in, err := on(c)
		readErr = cmp.Or(readErr, model.StoreFault(err))
		return in, err
	}
	for _, req := range reqs {
		d, askErr := ask(ctx, r, rd, asked(req))
		told := d.Told
		if rd.dbErr != nil || askErr != nil || !d.Allowed || told == nil {
			continue
		}
		fs, scopeErr := r.Scope(d.Conds)
		if scopeErr != nil {
			continue
		}
		if in, err := model.Matches(rd.readTx(), fs, rec); err != nil {
			return nil, err
		} else if in {
			continue
		}
		said, saidErr := told(holds)
		if err := cmp.Or(rd.dbErr, readErr); err != nil {
			return nil, err
		}
		if saidErr != nil {
			slog.ErrorContext(ctx, "z0: policy error", "resource", r.Name, "error", saidErr)
		}
		return said.Why, nil
	}
	return nil, rd.dbErr
}

// Totals use the same live records and filters as List. Aggregate has no
// ControlOnly switch, so never use it for a Match on the control login.
func (rd *reader) total(resource, field string, op model.Agg, conds []model.Cond) (string, error) {
	r, err := rd.peer(resource)
	if err != nil {
		return "", err
	}
	if rd.controlOnly() || r.OnOutbox() {
		return "", fmt.Errorf("cannot total %q in this transaction", resource)
	}
	var f model.Field
	if op == model.AggSum {
		f, _ = r.Field(field)
		if f.Secret || !model.Numeric(f.Type) {
			return "", fmt.Errorf("cannot sum %s.%s: choose a non-secret number", resource, field)
		}
	}
	fs, err := r.Scope(conds)
	if err != nil {
		return "", err
	}
	v, ok, err := rd.tx.Aggregate(resource, op, field, fs)
	if err != nil {
		rd.fail(err)
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("cannot compute %s on %s: a value is missing", op, resource)
	}
	if f.Type == model.Decimal {
		v = model.Types[f.Type].Fit(f, v)
	}
	return v, nil
}

func (rd *reader) Count(resource string, conds ...model.Cond) (int, error) {
	v, err := rd.total(resource, "", model.AggCount, conds)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(v)
}

func (rd *reader) Sum(resource, field string, conds ...model.Cond) (string, error) {
	return rd.total(resource, field, model.AggSum, conds)
}
