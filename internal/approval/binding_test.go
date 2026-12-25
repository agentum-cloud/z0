// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

const requestID, itemID = "22222222-3333-4444-8555-666666666666", "33333333-3333-4444-8555-666666666666"

// requestTx is a transaction that holds one approval_request and one item, and keeps the last update.
type requestTx struct {
	model.Tx
	request model.Record
	wrote   model.Record
}

func (t *requestTx) Get(resource, id string) (model.Record, bool, error) {
	if resource == model.ResApprovalRequest {
		return t.request, id == requestID, nil
	}
	return model.Record{"id": itemID, "version": json.Number("3")}, id == itemID, nil
}

func (t *requestTx) Update(resource string, rec model.Record) error {
	if resource != model.ResApprovalRequest {
		return errors.New("an update of " + resource)
	}
	t.wrote = rec
	return nil
}

// bound is a request of ann to close the item, open until an hour after the instant of ctx, and the ctx of ann.
func bound() (context.Context, *requestTx) {
	ctx := model.WithActor(model.WithAt(context.Background()), model.Actor{ID: "ann", Kind: model.KindPerson})
	return ctx, &requestTx{request: model.Record{"id": requestID, "operation": "close_item", "resource": "item", "record_id": itemID, "record_version": json.Number("3"),
		"status": model.RequestOpen, "input": map[string]any{}, "created_by": "ann", "created_kind": string(model.KindPerson),
		"version": json.Number("1"), "expires_at": model.TimeText(model.AtFrom(ctx).Add(time.Hour))}}
}

// The Hook of the request is put on core's resource, names an operation of the app, and takes a request made open alone.
func TestARequestIsMadeOpenForAnOperationOfTheApp(t *testing.T) {
	t.Parallel()
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "note", Type: model.String, Optional: true}}}
	rs := Hooks([]model.Resource{item, {Name: model.ResApprovalRequest, Plural: "approval_requests", Unstored: true}}, nil, nil)
	if len(rs) != 2 || rs[0].Hook != nil || rs[1].Hook == nil {
		t.Fatalf("the Hooks: %v", rs)
	}
	for _, c := range []struct{ operation, status, field, code string }{
		{"close_nothing", model.RequestOpen, "/operation", model.CodeUnknownOperation},
		{"update_item", model.RequestUsed, "/status", model.CodeGenerated},
		{"update_item", model.RequestOpen, "/record_id", model.CodeRequired}, // open: it goes on to the record
	} {
		var fe model.FieldError
		err := rs[1].Hook(context.Background(), model.Request{Resource: model.ResApprovalRequest, Op: model.OpCreate}, map[string]any{"operation": c.operation, "status": c.status})
		if !errors.As(err, &fe) || fe.Field != c.field || fe.Code != c.code {
			t.Errorf("%s made %s: %v, want %s at %s", c.operation, c.status, err, c.code, c.field)
		}
	}
}

// A vote is withdrawn while its request is open, and no more once it is used.
func TestAVoteOnAUsedRequestIsNotWithdrawn(t *testing.T) {
	t.Parallel()
	c := catalogue{allowed: func(context.Context, model.Request) error { return nil }}
	for status, want := range map[string]string{model.RequestOpen: "", model.RequestUsed: model.CodeRequestClosed} {
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: oneRow{model.Record{"id": requestID, "status": status}}})
		err := c.vote(ctx, model.Request{Resource: model.ResApproval, Op: model.OpDelete}, map[string]any{"approval_request_id": requestID})
		var fe model.FieldError
		if errors.As(err, &fe); fe.Code != want || (err == nil) != (want == "") {
			t.Errorf("a withdrawal from a request that is %s: %v, want %q", status, err, want)
		}
	}
}

// A read binds the open request its own principal made for the record, and no other.
func TestAReadBindsTheRequestOfItsPrincipal(t *testing.T) {
	t.Parallel()
	ctx, tx := bound()
	ann := model.ActorFrom(ctx)
	reads := func(record string, a model.Actor) bool {
		op, ok := Readable(ctx, tx, "item", record, requestID, a)
		if want := tx.request["operation"]; ok && op != want || !ok && op != "" {
			t.Errorf("the read says the operation %q of a request for %v (bound %v)", op, want, ok)
		}
		return ok
	}
	if !reads(itemID, ann) {
		t.Error("ann's read of the item does not bind her request")
	}
	if reads(itemID, model.Actor{ID: "bob", Kind: model.KindPerson}) || reads(requestID, ann) {
		t.Error("the request is bound for another person or another record")
	}
	tx.request["status"] = model.RequestUsed
	if reads(itemID, ann) {
		t.Error("a used request is bound")
	}
}

// The question that the handler of a marked row asks reads the request its caller cites, as a get does, and marks nothing used; with no mark, no
// request cited, no approval in the app, or a request of somebody else or of another record, it reads none.
func TestTheQuestionOfAMarkedRowReadsTheRequestItIsCited(t *testing.T) {
	t.Parallel()
	marked, plain := &model.Action{Name: "close", Served: &model.Served{AsksRows: true}}, &model.Action{Name: "close", Served: &model.Served{}}
	kept := map[string]model.Resource{model.ResApprovalRequest: {Name: model.ResApprovalRequest}}
	cites := func(a *model.Action, record string) *model.Pending {
		return &model.Pending{ID: requestID, Resource: "item", Record: record, Op: model.Operation{Action: a}}
	}
	for name, c := range map[string]struct {
		pending *model.Pending
		peers   map[string]model.Resource
		as      string
		reads   bool
	}{
		"a marked row":          {cites(marked, itemID), kept, "ann", true},
		"another person":        {cites(marked, itemID), kept, "bob", false},
		"another record":        {cites(marked, requestID), kept, "ann", false},
		"a row with no mark":    {cites(plain, itemID), kept, "ann", false},
		"an action of core's":   {cites(&model.Action{Name: "close"}, itemID), kept, "ann", false},
		"no action":             {cites(nil, itemID), kept, "ann", false},
		"nothing cited":         {nil, kept, "ann", false},
		"an app of no approval": {cites(marked, itemID), nil, "ann", false},
	} {
		ctx, tx := bound()
		ctx = model.WithActor(ctx, model.Actor{ID: c.as, Kind: model.KindPerson})
		if c.pending != nil {
			ctx = model.WithPending(ctx, c.pending)
		}
		want := model.Citation{}
		if c.reads {
			want = model.Citation{ID: requestID, Resource: "item", Record: itemID, Actor: "ann", Kind: model.KindPerson}
		}
		if got := model.VerifiedFrom(Reading(ctx, tx, c.peers)); got != want || tx.wrote != nil {
			t.Errorf("%s: %+v, wrote %v, want %+v", name, got, tx.wrote, want)
		}
	}
}

// A run that cites its request answers what the write answered and marks the request used; the binding of an outbox action does the same
// before its effect; a request that is used runs nothing.
func TestACitedRunUsesItsRequestOnce(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "item", Plural: "items"}
	o := model.Operation{ID: "close_item", On: model.OnRecord, Writes: true}
	ran := 0
	run := Cited(o, func(context.Context, model.Tx, model.Resource, string, model.Record, engine.Names, model.Stamp, int64) (model.Record, bool, error) {
		ran++
		return model.Record{"id": itemID}, true, nil
	})
	outside := func(ctx context.Context, tx *requestTx) error {
		cur, _, _ := tx.Get("item", itemID)
		return BindOutside(ctx, tx, o, r, itemID, cur, requestID, func(context.Context) error { ran++; return nil })
	}
	inside := func(ctx context.Context, tx *requestTx) error {
		rec, found, err := run(model.Cite(ctx, requestID), tx, r, itemID, nil, engine.Names{}, model.StampOf(ctx), 0)
		if err == nil && (!found || rec["id"] != itemID) {
			t.Errorf("the run answered %v, found %v", rec, found)
		}
		return err
	}
	for name, bind := range map[string]func(context.Context, *requestTx) error{"a run": inside, "an outbox action": outside} {
		ran = 0
		ctx, tx := bound()
		before := maps.Clone(tx.request)
		if err := bind(ctx, tx); err != nil || ran != 1 || tx.wrote["status"] != model.RequestUsed || tx.request["status"] != before["status"] {
			t.Errorf("%s: %v, ran %d, wrote %v", name, err, ran, tx.wrote)
		}
		tx.request, tx.wrote = tx.wrote, nil
		if err := bind(ctx, tx); !errors.Is(err, model.ErrApprovalRefused) || ran != 1 || tx.wrote != nil {
			t.Errorf("%s of a used request: %v, ran %d, wrote %v", name, err, ran, tx.wrote)
		}
	}
}
