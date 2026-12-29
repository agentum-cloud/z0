// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"cmp"
	"context"
	"slices"
	"sync/atomic"

	"github.com/agentum-cloud/z0/internal/model"
)

// This file is the one place that says who may have asked for a write of a rule or a flow (model.IsDefinition), or of a request of approval or a vote
// about one: a request from outside, and a start of z0 itself. The code of the program, a step of a flow and the pass of retention ask for none.

type originKey struct{}

// origin is one request from outside, or one write of the start. over is set when it has been answered: a context that code kept is of no request.
type origin struct{ over atomic.Bool }

// FromOutside is ctx as the context of one request that came from outside, until end is called. Only what takes such a request in calls it
// (App.ServeHTTP, the mcp command), the declaration of the start and a question, which is of what such a request would meet.
func FromOutside(ctx context.Context) (out context.Context, end func()) {
	o := new(origin)
	return context.WithValue(ctx, originKey{}, o), func() { o.over.Store(true) }
}

// ByItself is ctx for the writes that code asks for by itself: whatever request ctx is of, they are not of it. Every Do and every api of a handler
// passes it, so no name, account or context makes such a write one from outside.
func ByItself(ctx context.Context) context.Context {
	return context.WithValue(ctx, originKey{}, (*origin)(nil))
}

func outside(ctx context.Context) bool {
	o, _ := ctx.Value(originKey{}).(*origin)
	return o != nil && !o.over.Load()
}

// refusedOrigin is asked before Only, Confirms and the rows, of every write: the refusal of req when it writes a control object and either no request from outside asked for it or a
// write above it is of any other record (a Hook of the program below an ordinary record, whoever asked for that one). What stands below a write of
// a control object is core's own, for no Hook of the program runs there. It reads the transaction of the write, and for an ordinary record nothing
// at all. With neither Old nor New in req (before a record is read, or in a question of none) a request of approval and a vote are not known yet, and pass.
// Law: Origin.explained
func refusedOrigin(ctx context.Context, tx model.Tx, r model.Resource, req model.Request) error {
	switch req.Op {
	case model.OpGet, model.OpList:
		return nil
	}
	if !model.IsDefinition(r.Name) && r.Name != model.ResApprovalRequest && r.Name != model.ResApproval {
		return nil
	}
	from := outside(ctx)
	if from && req.Outer == nil || slices.ContainsFunc(r.Reads, func(q model.ReadOp) bool { return q.Name == cmp.Or(req.Action, string(req.Op)) }) { // (evaluate is asked as a patch and writes nothing)
		return nil
	}
	ctl, err := Control(tx, r.Name, either(req))
	if err != nil || !ctl {
		return err
	}
	for o := req.Outer; from && o != nil; o = o.Outer {
		if from, err = Control(tx, o.Resource, either(*o)); err != nil {
			return err
		}
	}
	if from {
		return nil
	}
	asker := "the application's own code"
	if h := cmp.Or(model.InternalFrom(ctx), model.CodeFrom(ctx)); h != "" {
		asker = "the code of " + h
	}
	return &model.Refusal{Resource: r.Name, Asker: asker}
}

// either is the stored record of req, else the one it makes: what a request of approval is about, and the request a vote names, never change.
func either(req model.Request) model.Record {
	if req.Old != nil {
		return req.Old
	}
	return req.New
}

// Control says rec of resource is a control object: a rule or a flow, a request of approval whose write is of one, or a vote on such a request. What a
// vote is about its request says, as it is stored, a deleted one too, and one that is not there says yes, so that no vote comes before its request. A
// request about a request or a vote is taken for one, without a look at what that is about. rec nil is a record nobody has read: no.
// Law: Origin.vote_from_outside
func Control(tx model.Tx, resource string, rec model.Record) (bool, error) {
	switch {
	case model.IsDefinition(resource):
		return true, nil
	case rec == nil:
	case resource == model.ResApprovalRequest:
		return about(rec), nil
	case resource == model.ResApproval:
		id, _ := rec["approval_request_id"].(string)
		if _, ok := model.UUIDBytes(id); !ok {
			return true, nil
		}
		req, found, err := tx.Get(model.ResApprovalRequest, model.CanonicalID(id))
		return !found || about(req), err
	}
	return false, nil
}

// ApprovalControl classifies a stored request or vote without exposing its contents.
// A missing record cannot select the business login.
// Law: Duties.cited_request
func ApprovalControl(tx model.Tx, resource, id string) (control, found bool, err error) {
	if resource != model.ResApprovalRequest && resource != model.ResApproval {
		return true, false, model.ErrApprovalRefused
	}
	rec, ok, err := tx.Get(resource, id)
	if err != nil || !ok {
		return true, false, err
	}
	control, err = Control(tx, resource, rec)
	return control, true, err
}

// about says the request of approval req names a write of a control object: its resource is core's own stamp, from the operation.
func about(req model.Record) bool {
	res, _ := req["resource"].(string)
	return res == "" || model.IsDefinition(res) || res == model.ResApprovalRequest || res == model.ResApproval
}
