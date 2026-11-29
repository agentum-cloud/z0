// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"

	"github.com/agentum-cloud/z0/internal/model"
)

// This file is the one place a policy is evaluated. Every Get, List and Op* asks scope for the filters of its operation
// and uses them: a list ANDs them into its query, anything else tests the record in hand with model.Matches. REST,
// /batch, /mcp and the explorer reach the engine and nothing else, so none of them can skip it.

// scope returns the filters op of r allows, nil when it allows every record. The answer is a *model.Refusal when no rule
// allows the operation: none declared while another resource has one (closed by default), a denial, an error of the rule
// or a scope that does not fit the resource. An error of the Reader (the database's, which may be retryable) is returned as
// it is: it is not a refusal.
func scope(ctx context.Context, tx model.Tx, r model.Resource, op model.Action, withDeleted bool, old, rec model.Record) ([]model.Filter, error) {
	if r.Policy == nil {
		if r.AnyPolicy {
			return nil, &model.Refusal{Resource: r.Name}
		}
		return nil, nil
	}
	rd := &reader{tx: tx, peers: r.Peers}
	d, err := ask(ctx, r, rd, model.Request{Resource: r.Name, Actor: model.ActorFrom(ctx).ID, Op: op, IncludeDeleted: withDeleted, Old: maps.Clone(old), New: maps.Clone(rec)})
	if rd.dbErr != nil { // whatever the rule did with it: the transaction is to be run again, or to answer 5xx
		return nil, rd.dbErr
	}
	if err != nil {
		return nil, &model.Refusal{Cause: err, Resource: r.Name, Scopes: model.ScopesOf(err)}
	}
	allowed, conds := model.ScopeOf(d)
	if !allowed {
		return nil, &model.Refusal{Resource: r.Name}
	}
	fs, err := r.Scope(conds)
	if err != nil {
		return nil, &model.Refusal{Cause: err, Resource: r.Name}
	}
	return fs, nil
}

// ask calls the rule of r. A rule that panics is a rule that refuses (the panic is logged, never shown): the answer to a
// request must not depend on a panic, which would tell a record the actor cannot see from an absent id.
func ask(ctx context.Context, r model.Resource, rd model.Reader, req model.Request) (d model.Decision, err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "z0: the rule panicked", "resource", r.Name, "op", req.Op, "panic", p)
			d, err = model.Decision{}, fmt.Errorf("the rule panicked: %v", p)
		}
	}()
	return r.Policy(ctx, rd, req)
}

// reader is the model.Reader of a rule: it reads the transaction of the request, raw.
type reader struct {
	tx    model.Tx
	peers map[string]model.Resource
	dbErr error // the first error of the transaction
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
	return r, nil
}

func (rd *reader) Get(resource, id string) (map[string]any, bool, error) {
	if _, err := rd.peer(resource); err != nil {
		return nil, false, err
	}
	rec, ok, err := GetLive(rd.tx, resource, model.CanonicalID(id))
	if err != nil {
		rd.fail(err)
		return nil, false, err
	}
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
	return out, nil
}

func listSize(recs []model.Record) (n int) {
	for _, rec := range recs {
		n += model.RecordSize(rec)
	}
	return n
}

// ReplayScope is the scope a kept answer of r is tested with before it is sent again: the one a Get of r is answered with,
// asked once (op get, deleted records not included, no Old or New). No rule is asked, and nothing read, when the app has
// no policy. A *model.Refusal is a denial, an error of the rule, or no rule while another resource has one.
func ReplayScope(ctx context.Context, tx model.Tx, r model.Resource) ([]model.Filter, error) {
	return scope(ctx, tx, r, model.ActionGet, false, nil, nil)
}

// canGet is what check A asks of a target: the filters of the get scope of the target's resource t, and whether t has one.
// A refusal means the actor can get none of its records.
func canGet(ctx context.Context, tx model.Tx, t model.Resource) ([]model.Filter, bool, error) {
	fs, err := scope(ctx, tx, t, model.ActionGet, false, nil, nil)
	if ref, ok := errors.AsType[*model.Refusal](err); ok {
		if ref.Cause != nil { // the actor never learns of it: the log is where a broken rule shows
			slog.ErrorContext(ctx, "z0: policy error", "resource", t.Name, "error", ref.Cause)
		}
		return nil, false, nil
	}
	return fs, err == nil, err
}
