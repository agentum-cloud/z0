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
	return model.Request{Resource: r.Name, Actor: a.ID, Anonymous: a.Anonymous, Op: op, At: model.AtFrom(ctx), ID: model.RequestIDFrom(ctx), Outer: outerFrom(ctx), Via: a.Via, Kind: a.Kind, Internal: model.InternalFrom(ctx) != "", Handler: model.InternalFrom(ctx)}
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
// step-up is enough (Lean L116). A union that [model.ScopesOf] cannot send (more than model.MaxScopes) is a plain refusal, never cut
// short: a cut challenge would be challenged again.
func scopeWith(ctx context.Context, rd *reader, r model.Resource, reqs ...model.Request) ([]model.Where, error) {
	var (
		want  []string
		cause error
		fs    []model.Where
	)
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
			return nil, err
		}
		ruled[i] = got
	}
	for i, req := range reqs {
		got, err := checkToken(ctx, r, req, ruled[i])
		if err != nil && !lacking(err) {
			return nil, err
		}
		fs = append(fs, got...)
	}
	if want == nil {
		return fs, nil
	}
	if want = model.ScopesOf(&model.ScopeError{Scopes: want}); want == nil {
		cause = nil // no challenge can be sent: a denial, to the probe too
	}
	return nil, &model.Refusal{Cause: cause, Resource: r.Name, Scopes: want}
}

// admits is the one test of a write against the rule: the scope of req for old and rec (the record the write leaves; nil for a create,
// a delete and a restore), the move and another edit asked of the rule twice, then rec in the scope and old in the scope, in that
// order. The write (target) and the probe of the controls (denies) both call it, so a control offered is a write accepted. A scope
// that fails, and a rec the scope leaves out, are a *model.Refusal; an old the scope leaves out is (false, nil); old is nil for a create.
func admits(ctx context.Context, rd *reader, r model.Resource, req model.Request, old, rec model.Record) (bool, error) {
	req.Old, req.New = old, rec
	asks := []model.Request{req}
	if m, ok := r.MoveByName(req.Move); ok && rec != nil && len(edits(r, m, old, rec)) > 0 {
		// the move and another edit: the rule is asked for the edits as well, and the record must be in both scopes
		plain := req
		plain.Move = ""
		asks = append(asks, plain)
	}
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
		err = &model.Refusal{Resource: r.Name, Why: why}
	}
	return false, err
}

// leftOut is the refusal of rec, a record the scopes of reqs leave out, or the error of the database met while asking why.
func leftOut(ctx context.Context, rd *reader, r model.Resource, rec model.Record, reqs ...model.Request) error {
	why, err := whyOut(ctx, rd, r, rec, reqs...)
	if err != nil {
		return err
	}
	return &model.Refusal{Resource: r.Name, Why: why}
}

// checkToken is the automatic check of the scopes of the token, run AFTER the rules and only when none denied (a denial stays a
// denial, so a probe never offers a control to a token whose user the rule refuses). A request with no token, or whose token is not
// checked, is let through. A token that lacks the exact scope the request needs is refused with it, which answers 403
// insufficient_scope for a record the actor can get. The check grants nothing: it only refuses.
func checkToken(ctx context.Context, r model.Resource, req model.Request, fs []model.Where) ([]model.Where, error) {
	held, ok := model.ScopeCheckFrom(ctx)
	if !ok {
		return fs, nil
	}
	if need := r.CheckScopes(held, req); len(need) > 0 {
		return nil, &model.Refusal{Resource: r.Name, Scopes: need}
	}
	return fs, nil
}

// ruleScope is scopeWith without the check of the token: what the rule of r allows. It keeps the field mask of the decision in rd.mask.
func ruleScope(ctx context.Context, rd *reader, r model.Resource, req model.Request) ([]model.Where, error) {
	if r.Policy == nil { // z0 gives the engine no resource without a rule (the assembly closes them): this is the engine's own test fixtures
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
	allowed, conds := model.ScopeOf(d)
	if !allowed {
		return nil, &model.Refusal{Resource: r.Name, Why: model.WhyOf(d), Undecided: model.IsUndecided(d)}
	}
	fs, err := r.Scope(conds)
	if err != nil {
		return nil, &model.Refusal{Cause: err, Resource: r.Name}
	}
	rd.mask, rd.writes = model.MaskOf(d), model.WritesOf(d)
	return fs, nil
}

// partitioned says some resource of the app is judged by the partition row: a table of any resource may read it with an aggregate.
func partitioned(peers map[string]model.Resource) bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(peers)), func(p model.Resource) bool { return p.Partition.Judged })
}

// ask calls the rule of r: the judge, a function of core.
func ask(ctx context.Context, r model.Resource, rd *reader, req model.Request) (model.Decision, error) {
	// a question (z0.Allowed) from the rule reads through the transaction the rule is asked in, never a second one: a request that holds a
	// connection and waits for another would block a pool smaller than its callers
	ctx = model.WithAsker(ctx, func(c context.Context, q model.Request) error { return allowed(c, rd, rd.peers, q) })
	// The list is read in the transaction of this attempt, once, and only when a plan the request evaluates reads it. A resource the judge
	// partitions always does (its generated row), so it is read here; for any other resource the judge asks the loader when its plan holds an
	// aggregate over a partitioned resource, and a request on a Global resource of a partitioned app reads nothing.
	load := func(q model.Request) ([]string, bool, error) {
		ps, set, err := partitionsOf(rd.tx, rd.peers, q, "") // ponytail: the request's bound is the next argument when core binds a request (P4a)
		if err != nil {
			rd.fail(err)
		}
		return ps, set, err
	}
	if !req.Partitions.Set() && r.Partition.Judged {
		ps, set, err := load(req)
		if err != nil {
			return model.Decision{}, err
		}
		req.Partitions = model.NewPartitionList(ps, set)
	}
	return r.Policy(model.WithPartitionLoader(ctx, load), rd, req)
}

// reader is the model.Reader of a rule: it reads the transaction of the request, raw.
type reader struct {
	tx     model.Tx
	peers  map[string]model.Resource
	dbErr  error                 // the first error of the transaction
	memo   *memo                 // the reads of a probe, shared by its rule calls; nil for a request that writes, whose reads must see its own writes
	mask   map[string]model.Cond // the field mask of the last decision that allowed (model.MaskOf): what the answer of the request shows
	writes *model.Writes         // what the last decision that allowed said of the fields a patch may change (model.WritesOf); nil: it did not say
}

// memo holds what the rules of one probe read, in the read-only snapshot of its View: that snapshot cannot change under it.
type memo struct {
	gets  map[[2]string]getAnswer
	lists map[string][]map[string]any
	aggs  map[string]aggAnswer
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

// memoTx answers a List an equal query already made from the memo of the probe.
type memoTx struct {
	model.Tx
	m *memo
}

func (t memoTx) List(resource string, q model.Query) ([]model.Record, error) {
	key := fmt.Sprintf("tx %s %#v", resource, q) // "tx": apart from the keys of rd.List, which have no such word first
	if out, hit := t.m.list(key); hit {
		recs := make([]model.Record, len(out))
		for i, rec := range out {
			recs[i] = rec
		}
		return recs, nil
	}
	recs, err := t.Tx.List(resource, q)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, len(recs))
	for i, rec := range recs {
		out[i] = rec
	}
	t.m.putList(key, out)
	return recs, nil
}

// Aggregate answers an equal aggregate already computed from the memo of the probe: a count of the peers is one read however many
// controls ask it.
func (t memoTx) Aggregate(resource string, g model.Agg, field string, filters []model.Where) (string, bool, error) {
	key := fmt.Sprintf("%s %v %s %s", resource, g, field, model.FilterDigest(filters))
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
	r.Peers = rd.peers // a peer has none of its own: an Exists of the filters it is given names the others
	return r, nil
}

func (rd *reader) Get(resource, id string) (map[string]any, bool, error) {
	if _, err := rd.peer(resource); err != nil {
		return nil, false, err
	}
	id = model.CanonicalID(id)
	if a, hit := rd.memo.get(resource, id); hit {
		return maps.Clone(a.rec), a.ok, nil
	}
	rec, ok, err := GetLive(rd.tx, resource, id)
	if err != nil {
		rd.fail(err)
		return nil, false, err
	}
	rd.memo.putGet(resource, id, getAnswer{maps.Clone(rec), ok})
	return maps.Clone(rec), ok, nil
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
	key := fmt.Sprintf("%s %d %#v", resource, limit, conds)
	if out, hit := rd.memo.list(key); hit {
		return out, nil
	}
	recs, err := rd.tx.List(resource, model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: limit})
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
	return cloneAll(out), nil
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
// asked once (op get, deleted records not included, no Old or New), and the field mask of that get, which the replayed record is
// masked with (Mask). No rule is asked, and nothing read, when the app has no policy. A *model.Refusal is a denial, an error of the
// rule, or no rule while another resource has one.
func ReplayScope(ctx context.Context, tx model.Tx, r model.Resource) ([]model.Where, map[string]model.Cond, error) {
	return scopeMask(ctx, tx, r, request(ctx, r, model.OpGet))
}

// ReplayDelete is what a kept answer of a delete that shows no record is tested with: the scope of the token for the delete, as
// [checkToken] asks it, with no rule asked and nothing read. A token that lacks it is a *model.Refusal.
func ReplayDelete(ctx context.Context, r model.Resource) error {
	_, err := checkToken(ctx, r, request(ctx, r, model.OpDelete), nil)
	return err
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
	if r.Policy == nil {
		return nil, nil
	}
	var readErr error
	holds := func(c model.Cond) (bool, error) {
		fs, err := r.Scope([]model.Cond{c})
		if err != nil {
			return false, err
		}
		in, err := model.Matches(rd.readTx(), fs, rec)
		readErr = cmp.Or(readErr, err)
		return in, err
	}
	for _, req := range reqs {
		d, askErr := ask(ctx, r, rd, asked(req))
		allowed, conds := model.ScopeOf(d)
		told := model.ExplainerOf(d)
		if rd.dbErr != nil || askErr != nil || !allowed || told == nil {
			continue
		}
		fs, scopeErr := r.Scope(conds)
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
		return model.WhyOf(said), nil
	}
	return nil, rd.dbErr
}
