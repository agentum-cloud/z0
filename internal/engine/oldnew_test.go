// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// patchDoc patches the doc id with rec as the actor of ctx and says how it answered.
func (a *app) patchDoc(ctx context.Context, id string, rec model.Record) (ok bool, err error) {
	err = a.do(ctx, func(tx model.Tx) error {
		_, ok, err = engine.OpPatch(ctx, tx, a.doc, id, rec, model.Stamp{}, 0)
		return err
	})
	return
}

// A denied write of a record the actor can get is a refusal; of one it cannot get, the answer of an absent id.
func TestRefusalOfAnInvisibleRecordIsNotFound(t *testing.T) {
	a := newApp(t, true)
	a.deny[model.ActionPatch] = true
	ctx := as(t, "alice") // team a
	if ok, err := a.patchDoc(ctx, a.id["da"], model.Record{"title": "x"}); ok || !isRefusal(err) {
		t.Errorf("a denied patch of a record alice can get: %v %v, want a refusal", ok, err)
	}
	if ok, err := a.patchDoc(ctx, a.id["db"], model.Record{"title": "x"}); ok || err != nil {
		t.Errorf("a denied patch of a record alice cannot get: %v %v, want not found", ok, err)
	}
	a.deny[model.ActionPatch] = false
	a.failWith = nil
	// a new record outside the scope: a refusal on a record that can be got, not found on one that cannot
	if ok, err := a.patchDoc(ctx, a.id["da"], model.Record{"team": "b"}); ok || !isRefusal(err) {
		t.Errorf("a patch of da out of the scope: %v %v, want a refusal", ok, err)
	}
	if ok, err := a.patchDoc(ctx, a.id["db"], model.Record{"team": "c"}); ok || err != nil {
		t.Errorf("a patch of db out of the scope: %v %v, want not found", ok, err)
	}
	// the old record outside the scope, the new one inside: not found
	if ok, err := a.patchDoc(ctx, a.id["db"], model.Record{"team": "a"}); ok || err != nil {
		t.Errorf("a patch that would take db into the scope: %v %v, want not found", ok, err)
	}
	// a rule that fails for every operation fails the get as well: nothing can be got, so a write is not found
	a.failWith = context.DeadlineExceeded
	if ok, err := a.patchDoc(ctx, a.id["da"], model.Record{"title": "x"}); ok || err != nil {
		t.Errorf("a patch with a failing rule: %v %v, want not found", ok, err)
	}
	if got := a.docs()[a.id["da"]]["title"]; got != "a doc" {
		t.Errorf("a refused write changed da: %v", got)
	}
}

// A create is always a refusal; a deleted record counts as one the actor can get when the get scope shows its stored row.
func TestRefusalOfACreateAndARestore(t *testing.T) {
	a := newApp(t, true)
	a.deny[model.ActionCreate], a.deny[model.ActionRestore] = true, true
	restore := func(user string) (bool, error) {
		ctx := as(t, user)
		var ok bool
		err := a.do(ctx, func(tx model.Tx) (err error) {
			_, ok, err = engine.OpRestore(ctx, tx, a.doc, a.id["gone"], model.Stamp{}, 0)
			return
		})
		return ok, err
	}
	ctx := as(t, "bob")
	err := a.do(ctx, func(tx model.Tx) error {
		_, err := engine.OpCreate(ctx, tx, a.doc, model.Record{"title": "x", "team": "b"}, model.Stamp{})
		return err
	})
	if !isRefusal(err) {
		t.Errorf("a denied create: %v, want a refusal", err)
	}
	if ok, err := restore("alice"); ok || !isRefusal(err) { // team a: the deleted doc is hers to get
		t.Errorf("a denied restore of a deleted doc of alice's team: %v %v, want a refusal", ok, err)
	}
	if ok, err := restore("bob"); ok || err != nil {
		t.Errorf("a denied restore of a deleted doc of another team: %v %v, want not found", ok, err)
	}
}

// The rule is asked once, with the record before (as stored) and after; nothing for a get or a list; and it is not asked
// about an id that has no record.
func TestRuleSeesOldAndNew(t *testing.T) {
	a := newApp(t, true)
	ctx := as(t, "alice")
	last := func() model.Request { return a.seen[len(a.seen)-1] }
	n := len(a.seen)
	if ok, err := a.patchDoc(ctx, "11111111-2222-4333-8444-555555555555", model.Record{"title": "x"}); ok || err != nil {
		t.Fatalf("a patch of an absent id: %v %v", ok, err)
	}
	if len(a.seen) != n {
		t.Errorf("the rule was asked about an absent id: %+v", a.seen[n:])
	}
	if ok, err := a.patchDoc(ctx, a.id["da"], model.Record{"title": "new"}); !ok || err != nil {
		t.Fatalf("patch: %v %v", ok, err)
	}
	if len(a.seen) != n+1 || last().Op != model.ActionPatch {
		t.Fatalf("the rule was asked %d times: %+v", len(a.seen)-n, a.seen[n:])
	}
	if r := last(); r.Resource != "doc" || r.Actor != "alice" { // the singular name of the type, spelt by hand: it is the object of a Casbin policy
		t.Errorf("patch: Resource %q, Actor %q", r.Resource, r.Actor)
	}
	if o, nw := last().Old, last().New; o["title"] != "a doc" || nw["title"] != "new" || o["team"] != "a" || nw["team"] != "a" || o["id"] != a.id["da"] || nw["id"] != a.id["da"] {
		t.Errorf("patch: Old %v, New %v", o, nw)
	}
	err := a.do(ctx, func(tx model.Tx) error {
		if _, err := engine.OpCreate(ctx, tx, a.doc, model.Record{"title": "c", "team": "a"}, model.Stamp{}); err != nil {
			return err
		}
		if r := last(); r.Op != model.ActionCreate || r.Old != nil || r.New["title"] != "c" {
			t.Errorf("create: %+v", r)
		}
		if _, _, err := engine.OpDelete(ctx, tx, a.doc, a.id["da2"], model.Stamp{}, 0); err != nil {
			return err
		}
		if r := last(); r.Op != model.ActionDelete || r.Old["title"] != "another a doc" || r.New != nil {
			t.Errorf("delete: %+v", r)
		}
		if _, _, err := engine.OpRestore(ctx, tx, a.doc, a.id["gone"], model.Stamp{}, 0); err != nil {
			return err
		}
		if r := last(); r.Op != model.ActionRestore || r.Old["title"] != "a deleted doc" || r.Old["deleted_at"] == nil || r.New != nil {
			t.Errorf("restore: %+v", r)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.get(ctx, a.id["da"], false); err != nil {
		t.Fatal(err)
	}
	if r := last(); r.Op != model.ActionGet || r.Old != nil || r.New != nil {
		t.Errorf("get: %+v", r)
	}
	if _, err := a.listIDs(ctx, false); err != nil {
		t.Fatal(err)
	}
	if r := last(); r.Op != model.ActionList || r.Old != nil || r.New != nil {
		t.Errorf("list: %+v", r)
	}
}

// A rule that changes the records it is given changes neither the store nor the write.
func TestRuleCannotChangeTheWrite(t *testing.T) {
	a := newApp(t, true)
	inner := a.doc.Policy
	a.doc.Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if req.Old != nil {
			req.Old["title"] = "tampered"
			req.New["title"] = "tampered"
		}
		return inner(ctx, rd, req)
	}
	ctx := as(t, "alice")
	var got model.Record
	err := a.do(ctx, func(tx model.Tx) (err error) {
		got, _, err = engine.OpPatch(ctx, tx, a.doc, a.id["da"], model.Record{"title": "new"}, model.Stamp{}, 0)
		return
	})
	if err != nil || got["title"] != "new" || a.docs()[a.id["da"]]["title"] != "new" {
		t.Errorf("patch %v: %v", got, err)
	}
}

// The locked document and the comments under it: the rule reads Old and New, and the document through the Reader.
func TestLockedDocumentAndItsComments(t *testing.T) {
	a := newApp(t, true)
	locked := func(rd model.Reader, id any) bool {
		s, _ := id.(string)
		d, ok, _ := rd.Get("doc", s)
		return ok && d["title"] == "locked"
	}
	inner := a.doc.Policy
	a.doc.Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if req.Old != nil && req.Old["title"] == "locked" { // once locked, no change, not even an unlock
			return model.Deny(), nil
		}
		return inner(ctx, rd, req)
	}
	a.cmt.Policy = func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		for _, rec := range []map[string]any{req.Old, req.New} {
			if rec != nil && locked(rd, rec["doc_id"]) {
				return model.Deny(), nil
			}
		}
		return model.Allow(), nil
	}
	ctx := as(t, "alice")
	if ok, err := a.patchDoc(ctx, a.id["da"], model.Record{"title": "locked"}); !ok || err != nil {
		t.Fatalf("locking: %v %v", ok, err)
	}
	if ok, err := a.patchDoc(ctx, a.id["da"], model.Record{"title": "open"}); ok || !isRefusal(err) {
		t.Errorf("editing a locked doc: %v %v, want a refusal", ok, err)
	}
	if ok, err := a.patchDoc(as(t, "bob"), a.id["da"], model.Record{"title": "open"}); ok || err != nil {
		t.Errorf("editing a locked doc of another team: %v %v, want not found", ok, err)
	}
	err := a.do(ctx, func(tx model.Tx) error {
		_, err := engine.OpCreate(ctx, tx, a.cmt, model.Record{"doc_id": a.id["da"]}, model.Stamp{})
		return err
	})
	if !isRefusal(err) {
		t.Errorf("a comment under a locked doc: %v, want a refusal", err)
	}
	err = a.do(ctx, func(tx model.Tx) error {
		_, err := engine.OpCreate(ctx, tx, a.cmt, model.Record{"doc_id": a.id["da2"]}, model.Stamp{})
		return err
	})
	if err != nil {
		t.Errorf("a comment under an open doc: %v", err)
	}
}

// A rule that panics refuses, and the answer is the one of any refusal: an id the actor cannot get answers as an absent id.
func TestAPanickingRuleDoesNotTellARecordFromAnAbsentId(t *testing.T) {
	a := newApp(t, true)
	inner := a.doc.Policy
	a.doc.Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.ActionPatch {
			var m map[string]any
			_ = m["x"].(string) // a type assertion on a value that is not there
		}
		return inner(ctx, rd, req)
	}
	ctx := as(t, "alice") // team a
	if ok, err := a.patchDoc(ctx, a.id["da"], model.Record{"title": "x"}); ok || !isRefusal(err) {
		t.Errorf("a panic on a record alice can get: %v %v, want a refusal", ok, err)
	}
	for label, id := range map[string]string{"a record of another team": a.id["db"], "an absent id": "11111111-2222-4333-8444-555555555555"} {
		if ok, err := a.patchDoc(ctx, id, model.Record{"title": "x"}); ok || err != nil {
			t.Errorf("a panic on %s: %v %v, want not found", label, ok, err)
		}
	}
}

// A write to a deleted id is refused as a GET of it is answered: when the actor can never read deleted records (the rule
// refuses any request that includes them) a deleted record is as an absent id, for a restore as well; when the get scope
// with the deleted shows it, a refused restore is a 403, and a restore the rule allows works.
func TestRestoreOfADeletedRecordAsAGetAnswersIt(t *testing.T) {
	a := newApp(t, true)
	ctx := as(t, "alice") // team a: the deleted doc "gone" is of her team
	absent := "11111111-2222-4333-8444-555555555555"
	writes := map[string]func(tx model.Tx, id string) (bool, error){
		"restore": func(tx model.Tx, id string) (ok bool, err error) {
			_, ok, err = engine.OpRestore(ctx, tx, a.doc, id, model.Stamp{}, 0)
			return
		},
		"update": func(tx model.Tx, id string) (ok bool, err error) {
			_, ok, err = engine.OpUpdate(ctx, tx, a.doc, id, model.Record{"title": "x", "team": "a"}, model.Stamp{}, 0)
			return
		},
		"patch": func(tx model.Tx, id string) (ok bool, err error) {
			_, ok, err = engine.OpPatch(ctx, tx, a.doc, id, model.Record{"title": "x"}, model.Stamp{}, 0)
			return
		},
		"delete": func(tx model.Tx, id string) (ok bool, err error) {
			_, ok, err = engine.OpDelete(ctx, tx, a.doc, id, model.Stamp{}, 0)
			return
		},
	}
	answer := func(op, id string) (bool, error) {
		var ok bool
		err := a.do(ctx, func(tx model.Tx) (err error) {
			ok, err = writes[op](tx, id)
			return
		})
		return ok, err
	}
	a.hideDeleted = true // every read that includes deleted records is refused; the live ones are as they were
	for _, op := range []string{"restore", "update", "patch", "delete"} {
		a.deny[model.ActionRestore], a.deny[model.ActionUpdate], a.deny[model.ActionPatch], a.deny[model.ActionDelete] = true, true, true, true
		for _, id := range []string{a.id["gone"], absent} {
			if ok, err := answer(op, id); ok || err != nil {
				t.Errorf("%s of %s with every write denied: %v %v, want not found", op, id, ok, err)
			}
		}
	}
	// the rule allows a restore: the scope holds the record, whatever the get of deleted records says
	a.deny = map[model.Action]bool{}
	if ok, err := answer("restore", a.id["gone"]); !ok || err != nil {
		t.Errorf("an allowed restore: %v %v", ok, err)
	}
	// the get scope with the deleted shows the record, and the rule refuses the restore: a refusal
	a = newApp(t, true)
	a.deny[model.ActionRestore] = true
	if ok, err := answer("restore", a.id["gone"]); ok || !isRefusal(err) {
		t.Errorf("a refused restore of a deleted record the actor can get: %v %v, want a refusal", ok, err)
	}
}

// An error of the rule on a write to a record the actor cannot get answers not found, and is logged all the same.
func TestARuleErrorUnderANotFoundIsLogged(t *testing.T) {
	a := newApp(t, true)
	inner := a.doc.Policy
	a.doc.Policy = func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if req.Op == model.ActionPatch {
			return model.Decision{}, errors.New("the rule failed on the stored record")
		}
		return inner(ctx, rd, req)
	}
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	if ok, err := a.patchDoc(as(t, "alice"), a.id["db"], model.Record{"title": "x"}); ok || err != nil { // team b: not hers to get
		t.Fatalf("a failing rule on a record of another team: %v %v, want not found", ok, err)
	}
	if log := buf.String(); !strings.Contains(log, "level=ERROR") || !strings.Contains(log, "resource=doc") || !strings.Contains(log, "the rule failed on the stored record") {
		t.Errorf("the error of the rule is not logged: %q", log)
	}
}
