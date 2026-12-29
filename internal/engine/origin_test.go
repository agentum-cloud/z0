// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// oneRequest is a transaction whose only record is a request of approval: every other read of it panics.
type oneRequest struct {
	model.Tx
	id  string
	rec model.Record
}

func (o oneRequest) Get(resource, id string) (model.Record, bool, error) {
	if resource != model.ResApprovalRequest {
		panic("the question read " + resource)
	}
	return o.rec, o.id == id, nil
}

// Law: Origin.next_up_suffices
// The question by its parts: the road of the context, the writes above at every depth, and what a request and a vote are about. A write of an ordinary
// record reads nothing: its transaction is nil here.
func TestWhoMayAskForAWriteOfARule(t *testing.T) {
	t.Parallel()
	request, over := FromOutside(t.Context())
	ended, end := FromOutside(t.Context())
	end()
	defer over()
	of := func(resource string, rec model.Record, outer *model.Request) *model.Request {
		return &model.Request{Resource: resource, Op: model.OpCreate, New: rec, Outer: outer}
	}
	const id = "0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8"
	vote := model.Record{"approval_request_id": id}
	ruled := oneRequest{id: id, rec: model.Record{"resource": "flow", "deleted_at": "2026-01-01T00:00:00Z"}}
	plain := oneRequest{id: id, rec: model.Record{"resource": "order"}}
	none := oneRequest{}
	order := of("order", model.Record{}, nil)
	decision := of("decision", model.Record{}, nil)
	for name, c := range map[string]struct {
		ctx     context.Context
		tx      model.Tx
		req     *model.Request
		refused bool
	}{
		"code: an ordinary record":                            {t.Context(), nil, order, false},
		"code: below a rule, an ordinary record":              {t.Context(), nil, of("order", nil, decision), false},
		"code: a rule":                                        {t.Context(), nil, decision, true},
		"code: a version of a flow":                           {t.Context(), nil, of("flow_version", nil, nil), true},
		"code: a flow task":                                   {t.Context(), nil, of("flow_task", nil, nil), true},
		"code: a run of a flow":                               {t.Context(), nil, of("flow_run", nil, nil), false},
		"code: a rule below a rule":                           {t.Context(), nil, of("decision_version", nil, decision), true},
		"code: a request about a rule":                        {t.Context(), nil, of("approval_request", model.Record{"resource": "decision"}, nil), true},
		"code: a request about a vote":                        {t.Context(), nil, of("approval_request", model.Record{"resource": "approval"}, nil), true},
		"code: a request about nothing":                       {t.Context(), nil, of("approval_request", model.Record{}, nil), true},
		"code: a request about a record":                      {t.Context(), nil, of("approval_request", model.Record{"resource": "order"}, nil), false},
		"code: a request nobody has read":                     {t.Context(), nil, of("approval_request", nil, nil), false},
		"code: a vote about a rule, its request deleted":      {t.Context(), ruled, of("approval", vote, nil), true},
		"code: a vote about a record":                         {t.Context(), plain, of("approval", vote, nil), false},
		"code: a vote on a request that is not there":         {t.Context(), none, of("approval", vote, nil), true},
		"code: a vote on what is no id":                       {t.Context(), nil, of("approval", model.Record{"approval_request_id": "x"}, nil), true},
		"in a context kept from a request":                    {ended, nil, decision, true},
		"by itself in a request":                              {ByItself(request), nil, decision, true},
		"a request":                                           {request, nil, decision, false},
		"a request: a vote":                                   {request, nil, of("approval", vote, nil), false},
		"a request: a rule below a rule":                      {request, nil, of("decision_version", nil, decision), false},
		"a request: a vote below the request about a rule":    {request, ruled, of("approval", vote, of("approval_request", ruled.rec, nil)), false},
		"a request: a rule below an ordinary record":          {request, nil, of("decision", nil, order), true},
		"a request: a rule below a rule below an ordinary":    {request, nil, of("decision", nil, of("decision", nil, order)), true},
		"a request: a rule below an ordinary below a rule":    {request, nil, of("decision", nil, of("order", nil, decision)), true},
		"a request: a vote about a rule below an ordinary":    {request, ruled, of("approval", vote, order), true},
		"a request: a vote about a record below an ordinary":  {request, plain, of("approval", vote, order), false},
		"a request: a rule below a request about an ordinary": {request, nil, of("flow", nil, of("approval_request", plain.rec, nil)), true},
	} {
		err := refusedOrigin(c.ctx, c.tx, model.Resource{Name: c.req.Resource}, *c.req)
		ref, _ := errors.AsType[*model.Refusal](err)
		if refused := ref != nil && ref.Asker != "" && ref.Resource == c.req.Resource && errors.Is(err, model.ErrForbidden); refused != c.refused || !c.refused && err != nil {
			t.Errorf("%s: %v, want it refused: %t", name, err, c.refused)
		}
	}
	// what writes nothing is code's as ever: a get, a list, and a read that is asked as an action
	r := model.Resource{Name: "decision", Reads: []model.ReadOp{{Name: "evaluate"}}}
	for _, req := range []model.Request{{Op: model.OpGet}, {Op: model.OpList}, {Op: model.OpPatch, Action: "evaluate"}, {Op: "evaluate"}} {
		if err := refusedOrigin(t.Context(), nil, r, req); err != nil {
			t.Errorf("%s %s of a rule by code: %v", req.Op, req.Action, err)
		}
	}
	for _, c := range []struct {
		who string
		ctx context.Context
	}{{"the application's own code", t.Context()}, {"the code of crew", model.WithCode(t.Context(), "crew")}, {"the code of crew", model.WithActor(t.Context(), model.Actor{Handler: "crew"})}} {
		if err := refusedOrigin(c.ctx, nil, r, *decision); err == nil || err.Error() != "z0: forbidden: "+c.who+" asked for a write of decision: "+model.OnlyRequests {
			t.Errorf("%s is not named in %v", c.who, err)
		}
	}
}

// unread is a transaction whose reads fail, as the database's do.
type unread struct{ model.Tx }

var errRead = errors.New("the read failed")

func (unread) Get(string, string) (model.Record, bool, error) { return nil, false, errRead }

// An error of the database is no answer: it comes back as it is, for the transaction to run again.
func TestTheQuestionOfAVoteHandsOnTheErrorOfTheDatabase(t *testing.T) {
	t.Parallel()
	req := model.Request{Resource: "approval", Op: model.OpCreate, New: model.Record{"approval_request_id": "0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8"}}
	if err := refusedOrigin(t.Context(), unread{}, model.Resource{Name: "approval"}, req); !errors.Is(err, errRead) || errors.Is(err, model.ErrForbidden) {
		t.Errorf("a vote whose request cannot be read: %v", err)
	}
	outside, end := FromOutside(t.Context())
	defer end()
	below := model.Request{Resource: "decision", Op: model.OpCreate, Outer: &req}
	if err := refusedOrigin(outside, unread{}, model.Resource{Name: "decision"}, below); !errors.Is(err, errRead) {
		t.Errorf("a rule below a vote whose request cannot be read: %v", err)
	}
}
