// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// The tests are named after the theorems of the law of policy. The app: docs that belong to a team, members that put a user
// in a team (a rule reads them through the Reader), comments that name a doc, and tags, which have no rule.

var teams = []string{"a", "b", "c"}

type app struct {
	rs     []model.Resource
	store  model.Store
	doc    model.Resource
	member model.Resource
	cmt    model.Resource
	tag    model.Resource
	id     map[string]string // seeded records by label
	// what the doc rule does
	deny        map[model.Op]bool // operations it refuses
	hideDeleted bool              // it refuses a request that includes deleted records
	failWith    error             // it returns this error
	seen        []model.Request   // the requests it was asked
}

func newApp(t *testing.T, withPolicy bool) *app {
	t.Helper()
	a := &app{id: map[string]string{}, deny: map[model.Op]bool{}}
	team := model.Field{Name: "team", Type: model.String, Enum: teams, Filter: true}
	doc := model.Resource{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "title", Type: model.String}, team}}
	member := model.Resource{Name: "member", Plural: "members", Fields: []model.Field{{Name: "user", Type: model.String, Filter: true, MaxLength: model.MaxIndexed}, team}}
	cmt := model.Resource{Name: "cmt", Plural: "cmts", Fields: []model.Field{{Name: "doc_id", Type: model.Ref, Target: "doc", Filter: true}}}
	tag := model.Resource{Name: "tag", Plural: "tags", Fields: []model.Field{{Name: "name", Type: model.String}}}
	if withPolicy {
		tag.Judge = model.Closed // the assembly gives this to a resource nothing rules
		doc.Judge = a.docRule
		member.Judge = func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
			return model.Allow(model.CondEq("user", req.Actor)), nil // a user reads and writes only their own rows
		}
		cmt.Judge = func(context.Context, model.Reader, model.Request) (model.Verdict, error) { return model.Allow(), nil }
	}
	a.rs = model.Link([]model.Resource{doc, member, cmt, tag})
	a.doc, a.member, a.cmt, a.tag = a.rs[0], a.rs[1], a.rs[2], a.rs[3]
	a.store = testdb.NewStore(t, a.rs...)
	by := model.Stamp{}
	seed := func(label string, r model.Resource, rec model.Record) {
		rec = model.NewRecord(rec, by)
		a.id[label] = rec["id"].(string)
		if err := a.store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert(r.Name, rec) }); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range [][2]string{{"alice", "a"}, {"bob", "b"}, {"carol", "a"}, {"carol", "b"}} {
		seed("m-"+m[0]+m[1], member, model.Record{"user": m[0], "team": m[1]})
	}
	seed("da", doc, model.Record{"title": "a doc", "team": "a"})
	seed("db", doc, model.Record{"title": "b doc", "team": "b"})
	seed("da2", doc, model.Record{"title": "another a doc", "team": "a"})
	seed("gone", doc, model.Record{"title": "a deleted doc", "team": "a"})
	if err := a.store.Do(t.Context(), func(tx model.Tx) error {
		old, _, _ := tx.Get("doc", a.id["gone"])
		return tx.Update("doc", model.StampDelete(old, by))
	}); err != nil {
		t.Fatal(err)
	}
	return a
}

// docRule lets a user act on the docs of the teams a member row puts them in, read through the Reader.
func (a *app) docRule(_ context.Context, rd model.Reader, req model.Request) (model.Verdict, error) {
	a.seen = append(a.seen, req)
	switch {
	case a.failWith != nil:
		return model.Verdict{}, a.failWith
	case a.deny[req.Op], a.hideDeleted && req.IncludeDeleted:
		return model.Deny(), nil
	}
	rows, err := rd.List("member", min(model.MaxLimit, model.MaxIn), model.CondEq("user", req.Actor))
	if err != nil {
		return model.Verdict{}, err
	}
	var vs []any
	for _, m := range rows {
		vs = append(vs, m["team"])
	}
	if len(vs) == 0 {
		return model.Deny(), nil
	}
	return model.Allow(model.CondIn("team", vs...)), nil
}

func as(t *testing.T, user string) context.Context {
	return model.WithActor(t.Context(), model.Actor{ID: user})
}

func (a *app) get(ctx context.Context, id string, deleted bool) (model.Record, bool, error) {
	return engine.Get(ctx, a.store, a.doc, id, deleted)
}

func (a *app) listIDs(ctx context.Context, deleted bool) ([]string, error) {
	recs, _, err := engine.List(ctx, a.store, a.doc, model.Query{SortField: "created_at", SortType: model.Time, Limit: model.MaxLimit, IncludeDeleted: deleted}, "")
	var ids []string
	for _, r := range recs {
		ids = append(ids, r["id"].(string))
	}
	slices.Sort(ids)
	return ids, err
}

func (a *app) do(ctx context.Context, fn func(tx model.Tx) error) error {
	return a.store.Do(ctx, fn)
}

func (a *app) docs() map[string]model.Record {
	out := map[string]model.Record{}
	_ = a.store.View(context.Background(), func(tx model.Tx) error {
		recs, err := tx.List("doc", model.Query{SortField: "created_at", SortType: model.Time, Limit: model.MaxLimit, IncludeDeleted: true})
		for _, r := range recs {
			out[r["id"].(string)] = r
		}
		return err
	})
	return out
}

func isRefusal(err error) bool { return errors.Is(err, model.ErrForbidden) }

// open_without_any_policy: with no rule anywhere nothing is a scope, and a missing record is not a refusal.
func TestOpenWithoutAnyPolicy(t *testing.T) {
	t.Parallel()
	a := newApp(t, false)
	ctx := t.Context() // no actor at all
	if _, ok, err := a.get(ctx, a.id["db"], false); !ok || err != nil {
		t.Errorf("get: %v %v", ok, err)
	}
	ids, err := a.listIDs(ctx, false)
	if err != nil || len(ids) != 3 {
		t.Errorf("list: %v %v", ids, err)
	}
	err = a.do(ctx, func(tx model.Tx) error {
		if _, ok, err := engine.OpDelete(ctx, tx, a.doc, a.id["db"], model.Stamp{}, 0); !ok || err != nil {
			t.Errorf("delete: %v %v", ok, err)
		}
		if _, ok, err := engine.OpDelete(ctx, tx, a.doc, a.id["gone"], model.Stamp{}, 0); ok || err != nil {
			t.Errorf("delete of a deleted record: %v %v, want not found", ok, err)
		}
		_, err := engine.OpCreate(ctx, tx, a.tag, model.Record{"name": "x"}, model.Stamp{})
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

// deny_by_default: a resource with no rule (while another has one), and a rule that denies, errs or answers the zero
// Decision, refuse every get, list and create, and answer a write to an id as an absent one (the record cannot be got
// either), and leave the state as it was.
func TestDenyByDefault(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "alice")
	before := a.docs()
	refuse := func(label string, err error) {
		t.Helper()
		if !isRefusal(err) {
			t.Errorf("%s: %v, want a refusal", label, err)
		}
	}
	ops := func(r model.Resource, id string, rec model.Record) {
		_, _, err := engine.Get(ctx, a.store, r, id, false)
		refuse(r.Name+" get", err)
		_, _, err = engine.List(ctx, a.store, r, model.Query{SortField: "created_at", SortType: model.Time, Limit: 5}, "")
		refuse(r.Name+" list", err)
		err = a.do(ctx, func(tx model.Tx) error {
			_, err := engine.OpCreate(ctx, tx, r, rec, model.Stamp{})
			refuse(r.Name+" create", err)
			// a write to an id answers as an absent id when the actor cannot get the record, and the closed ones cannot
			notFound := func(label string, ok bool, err error) {
				t.Helper()
				if ok || err != nil {
					t.Errorf("%s %s: %v %v, want not found", r.Name, label, ok, err)
				}
			}
			_, ok, err := engine.OpUpdate(ctx, tx, r, id, rec, engine.NamesOf(rec), model.Stamp{}, 0)
			notFound("update", ok, err)
			_, ok, err = engine.OpPatch(ctx, tx, r, id, rec, model.Stamp{}, 0)
			notFound("patch", ok, err)
			_, ok, err = engine.OpDelete(ctx, tx, r, id, model.Stamp{}, 0)
			notFound("delete", ok, err)
			_, ok, err = engine.OpRestore(ctx, tx, r, id, model.Stamp{}, 0)
			notFound("restore", ok, err)
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}
	ops(a.tag, "11111111-2222-4333-8444-555555555555", model.Record{"name": "x"}) // no rule, a policy elsewhere: closed
	for _, mode := range []string{"denies", "errs", "zero"} {
		rule := func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
			switch mode {
			case "errs":
				return model.Allow(), errors.New("boom") // an error beats the decision it comes with
			case "zero":
				return model.Verdict{}, nil
			}
			return model.Deny(), nil
		}
		r := a.doc
		r.Judge = rule
		ops(r, a.id["da"], model.Record{"title": "x", "team": "a"})
	}
	if after := a.docs(); len(after) != len(before) {
		t.Errorf("the docs changed: %d, then %d", len(before), len(after))
	}
	for id, rec := range before {
		if got := a.docs()[id]; model.Version(got) != model.Version(rec) {
			t.Errorf("doc %s changed", id)
		}
	}
}

// invisible_is_absent: a target outside the scope answers exactly as an id nobody has, for every operation that looks one
// up, and an If-Match does not tell them apart.
func TestInvisibleIsAbsent(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "bob")
	ghost := "11111111-2222-4333-8444-555555555555"
	for _, id := range []string{a.id["da"], ghost, a.id["gone"]} { // invisible, absent, deleted and invisible
		if _, ok, err := a.get(ctx, id, true); ok || err != nil {
			t.Errorf("get %s: %v %v, want not found", id, ok, err)
		}
		err := a.do(ctx, func(tx model.Tx) error {
			for name, op := range map[string]func() (model.Record, bool, error){
				"update": func() (model.Record, bool, error) {
					return engine.OpUpdate(ctx, tx, a.doc, id, model.Record{"title": "x", "team": "b"}, engine.NamesOf(model.Record{"title": "x", "team": "b"}), model.Stamp{}, 99)
				},
				"patch": func() (model.Record, bool, error) {
					return engine.OpPatch(ctx, tx, a.doc, id, model.Record{"title": "x"}, model.Stamp{}, 99)
				},
				"delete":  func() (model.Record, bool, error) { return engine.OpDelete(ctx, tx, a.doc, id, model.Stamp{}, 99) },
				"restore": func() (model.Record, bool, error) { return engine.OpRestore(ctx, tx, a.doc, id, model.Stamp{}, 99) },
			} {
				if _, ok, err := op(); ok || err != nil {
					t.Errorf("%s %s: %v %v, want not found", name, id, ok, err)
				}
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}
	// a visible one that is deleted: update, patch and delete find no live record, a restore finds the deleted one
	a2 := as(t, "alice")
	if err := a.do(a2, func(tx model.Tx) error {
		if _, ok, err := engine.OpDelete(a2, tx, a.doc, a.id["gone"], model.Stamp{}, 0); ok || err != nil {
			t.Errorf("delete of a deleted doc: %v %v", ok, err)
		}
		if _, ok, err := engine.OpRestore(a2, tx, a.doc, a.id["gone"], model.Stamp{}, 0); !ok || err != nil {
			t.Errorf("restore of a visible deleted doc: %v %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
}

// A restore of a live record the actor can see answers ok and changes nothing (policy_only_restricts).
func TestRestoreOfALiveRecordChangesNothing(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "alice")
	before := a.docs()[a.id["da"]]
	err := a.do(ctx, func(tx model.Tx) error {
		rec, ok, err := engine.OpRestore(ctx, tx, a.doc, a.id["da"], model.Stamp{}, 0)
		if !ok || err != nil || model.Version(rec) != model.Version(before) {
			t.Errorf("restore: %v %v %v", rec, ok, err)
		}
		return nil
	})
	if err != nil || model.Version(a.docs()[a.id["da"]]) != model.Version(before) {
		t.Errorf("the record changed: %v", err)
	}
}

// list_iff_get: what a list returns is what get returns, deleted records included when asked, under the same scope.
func TestListIffGet(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	for _, user := range []string{"alice", "bob", "carol", "dave"} {
		for _, deleted := range []bool{false, true} {
			ctx := as(t, user)
			ids, err := a.listIDs(ctx, deleted)
			if user == "dave" { // in no team: the rule denies, so a list is a refusal, and so is a get
				if !isRefusal(err) {
					t.Errorf("%s list: %v", user, err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for id := range a.docs() {
				if _, ok, err := a.get(ctx, id, deleted); err != nil {
					t.Fatal(err)
				} else if ok {
					got = append(got, id)
				}
			}
			slices.Sort(got)
			if !slices.Equal(ids, got) {
				t.Errorf("%s (deleted %v): list %v, get %v", user, deleted, ids, got)
			}
		}
	}
	alice, _ := a.listIDs(as(t, "alice"), false)
	if len(alice) != 2 {
		t.Errorf("alice sees %d live docs of team a, want 2", len(alice))
	}
	aliceAll, _ := a.listIDs(as(t, "alice"), true)
	carol, _ := a.listIDs(as(t, "carol"), false)
	if len(aliceAll) != 3 || len(carol) != 3 {
		t.Errorf("alice with the deleted: %d (want 3), carol: %d (want 3)", len(aliceAll), len(carol))
	}
}

// The rule sees IncludeDeleted and the actor, and may refuse a request for deleted records.
func TestRuleSeesTheRequest(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	a.hideDeleted = true
	ctx := as(t, "alice")
	if _, err := a.listIDs(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.listIDs(ctx, true); !isRefusal(err) {
		t.Errorf("a list with the deleted: %v, want a refusal", err)
	}
	last := a.seen[len(a.seen)-1]
	if last.At.IsZero() {
		t.Error("the rule was given no time of the request")
	}
	last.At = time.Time{}
	if !reflect.DeepEqual(last, model.Request{Resource: "doc", Actor: "alice", Op: model.OpList, IncludeDeleted: true}) {
		t.Errorf("the rule was asked %+v", last)
	}
}

// write_within_scope: a create, update or patch whose new record is outside the scope is refused and changes nothing.
func TestWriteWithinScope(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "alice")
	before := len(a.docs())
	err := a.do(ctx, func(tx model.Tx) error {
		if _, err := engine.OpCreate(ctx, tx, a.doc, model.Record{"title": "x", "team": "b"}, model.Stamp{}); !isRefusal(err) {
			t.Errorf("a create in team b: %v", err)
		}
		if _, _, err := engine.OpUpdate(ctx, tx, a.doc, a.id["da"], model.Record{"title": "x", "team": "b"}, engine.NamesOf(model.Record{"title": "x", "team": "b"}), model.Stamp{}, 0); !isRefusal(err) {
			t.Errorf("an update that moves the doc to team b: %v", err)
		}
		if _, _, err := engine.OpPatch(ctx, tx, a.doc, a.id["da"], model.Record{"team": "b"}, model.Stamp{}, 0); !isRefusal(err) {
			t.Errorf("a patch that moves the doc to team b: %v", err)
		}
		// inside the scope all three succeed
		if _, err := engine.OpCreate(ctx, tx, a.doc, model.Record{"title": "x", "team": "a"}, model.Stamp{}); err != nil {
			t.Errorf("a create in team a: %v", err)
		}
		if _, ok, err := engine.OpUpdate(ctx, tx, a.doc, a.id["da"], model.Record{"title": "y", "team": "a"}, engine.NamesOf(model.Record{"title": "y", "team": "a"}), model.Stamp{}, 0); !ok || err != nil {
			t.Errorf("an update in team a: %v %v", ok, err)
		}
		if rec, ok, err := engine.OpPatch(ctx, tx, a.doc, a.id["da"], model.Record{"title": "z"}, model.Stamp{}, 0); !ok || err != nil || rec["title"] != "z" {
			t.Errorf("a patch in team a: %v %v", ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(a.docs()); got != before+1 {
		t.Errorf("%d docs, want %d", got, before+1)
	}
	if a.docs()[a.id["da"]]["team"] != "a" {
		t.Error("the doc left team a")
	}
}

// A refusal inside a transaction that is then rolled back leaves no trace: the refused create is not stored.
func TestRefusedWriteChangesNothing(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "alice")
	before := len(a.docs())
	err := a.do(ctx, func(tx model.Tx) error {
		_, err := engine.OpCreate(ctx, tx, a.doc, model.Record{"title": "x", "team": "b"}, model.Stamp{})
		return err
	})
	if !isRefusal(err) || len(a.docs()) != before {
		t.Errorf("%v, %d docs", err, len(a.docs()))
	}
}

// A rule reads the transaction of the request, not an older one: a member made in the same transaction counts.
func TestReaderReadsTheRequestsTransaction(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "dave")
	err := a.do(ctx, func(tx model.Tx) error {
		if _, err := engine.OpCreate(ctx, tx, a.doc, model.Record{"title": "x", "team": "c"}, model.Stamp{}); !isRefusal(err) {
			t.Errorf("before dave is a member: %v", err)
		}
		if _, err := engine.OpCreate(ctx, tx, a.member, model.Record{"user": "dave", "team": "c"}, model.Stamp{}); err != nil {
			return err
		}
		_, err := engine.OpCreate(ctx, tx, a.doc, model.Record{"title": "x", "team": "c"}, model.Stamp{})
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

// reference_invisible_is_unknown, reference_reads_get_scope: a target the actor cannot get is unknown_reference, whatever the
// scope of the write; one she can get is accepted.
func TestReferencesReadTheGetScope(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	unknown := func(err error) bool {
		inv, ok := errors.AsType[*engine.Invalid](err)
		return ok && inv.Code == model.CodeUnknownReference
	}
	ctx := as(t, "alice")
	err := a.do(ctx, func(tx model.Tx) error {
		if _, err := engine.OpCreate(ctx, tx, a.cmt, model.Record{"doc_id": a.id["db"]}, model.Stamp{}); !unknown(err) {
			t.Errorf("a comment on a doc of team b: %v", err)
		}
		if _, err := engine.OpCreate(ctx, tx, a.cmt, model.Record{"doc_id": a.id["da"]}, model.Stamp{}); err != nil {
			t.Errorf("a comment on a doc of team a: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// the get scope decides, not the scope of the write: a rule that lets alice read but not write docs of team a
	a.deny[model.OpCreate], a.deny[model.OpUpdate] = true, true // docs only; the comment rule is open
	err = a.do(ctx, func(tx model.Tx) error {
		if _, err := engine.OpCreate(ctx, tx, a.cmt, model.Record{"doc_id": a.id["da"]}, model.Stamp{}); err != nil {
			t.Errorf("a comment on a doc she can get but not write: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// a get that is refused hides every target
	a.deny[model.OpGet] = true
	err = a.do(ctx, func(tx model.Tx) error {
		if _, err := engine.OpCreate(ctx, tx, a.cmt, model.Record{"doc_id": a.id["da"]}, model.Stamp{}); !unknown(err) {
			t.Errorf("a comment on a doc when the get is refused: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// referenced_ignores_scope: a delete counts every live referrer, the actor can see it or not (an accepted disclosure).
func TestReferencedIgnoresScope(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	if err := a.do(as(t, "bob"), func(tx model.Tx) error { // bob cannot get da, but a comment of his names it: seed it raw
		return tx.Insert("cmt", model.NewRecord(model.Record{"doc_id": a.id["da"]}, model.Stamp{}))
	}); err != nil {
		t.Fatal(err)
	}
	ctx := as(t, "alice")
	err := a.do(ctx, func(tx model.Tx) error {
		_, _, err := engine.OpDelete(ctx, tx, a.doc, a.id["da"], model.Stamp{}, 0)
		if _, ok := errors.AsType[*engine.Referenced](err); !ok {
			t.Errorf("a delete of a doc a comment names: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// create_existing_id_discloses: a client-chosen id that exists outside the scope is a conflict (an accepted disclosure).
func TestCreateExistingIdDiscloses(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "alice")
	var got error
	// the conflict is the database's: the transaction is aborted by it, so the closure returns it and the commit is not asked
	_ = a.do(ctx, func(tx model.Tx) error {
		_, got = engine.OpCreate(ctx, tx, a.doc, model.Record{"id": a.id["db"], "title": "x", "team": "a"}, model.Stamp{})
		return got
	})
	if !errors.Is(got, model.ErrConflict) {
		t.Errorf("a create with the id of an invisible doc: %v", got)
	}
}

// failTx fails a list of one resource with err, as a database does.
type failTx struct {
	model.Tx
	resource string
	err      error
}

func (f failTx) List(resource string, q model.Query) ([]model.Record, error) {
	if resource == f.resource {
		return nil, f.err
	}
	return f.Tx.List(resource, q)
}

// An error of the Reader (the database's) goes up as it is, so that Do runs the transaction again: it is not a refusal, even
// when the rule swallows it. An error the rule makes itself is a refusal that keeps its cause.
func TestReaderErrorIsNotARefusal(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "alice")
	serialization := errors.New("40001")
	err := a.store.View(ctx, func(tx model.Tx) error {
		_, _, err := engine.OpDelete(ctx, failTx{tx, "member", serialization}, a.doc, a.id["da"], model.Stamp{}, 0)
		return err
	})
	if err != serialization {
		t.Errorf("got %v, want the error of the database as it is", err)
	}
	r := a.doc
	r.Judge = func(_ context.Context, rd model.Reader, _ model.Request) (model.Verdict, error) {
		_, _ = rd.List("member", 5) // the rule ignores the error
		return model.Allow(), nil
	}
	err = a.store.View(ctx, func(tx model.Tx) error {
		_, _, err := engine.OpDelete(ctx, failTx{tx, "member", serialization}, r, a.id["da"], model.Stamp{}, 0)
		return err
	})
	if err != serialization {
		t.Errorf("a rule that ignores the error: %v", err)
	}
	a.failWith = errors.New("no way")
	_, _, err = a.get(ctx, a.id["da"], false)
	ref, ok := errors.AsType[*model.Refusal](err)
	if !ok || ref.Cause != a.failWith {
		t.Errorf("an error of the rule: %v, want a refusal with its cause", err)
	}
}

// A rule that reads what the app does not have, asks for too many rows or answers a scope that does not fit refuses.
func TestBadRuleAnswersRefuse(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	ctx := as(t, "alice")
	for name, rule := range map[string]model.JudgeFunc{
		"unknown resource": func(_ context.Context, rd model.Reader, _ model.Request) (model.Verdict, error) {
			_, err := rd.List("nobody", 1)
			return model.Allow(), err
		},
		"limit": func(_ context.Context, rd model.Reader, _ model.Request) (model.Verdict, error) {
			_, err := rd.List("member", model.MaxLimit+1)
			return model.Allow(), err
		},
		"unknown field": func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
			return model.Allow(model.CondEq("nope", "a")), nil
		},
		"wrong type": func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
			return model.Allow(model.CondEq("team", 5)), nil
		},
		"too many values": func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
			return model.Allow(model.CondIn("team", make([]any, model.MaxIn+1)...)), nil
		},
		"a cond nobody made": func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
			return model.Allow(model.Cond{}), nil
		},
	} {
		r := a.doc
		r.Judge = rule
		_, _, err := engine.Get(ctx, a.store, r, a.id["da"], false)
		if ref, ok := errors.AsType[*model.Refusal](err); !ok || ref.Cause == nil {
			t.Errorf("%s: %v, want a refusal with a cause", name, err)
		}
	}
}

// The cursor is bound to the filters of the policy too: a page made under one scope does not continue under another.
func TestCursorIsBoundToThePolicy(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 1}
	recs, bound, err := engine.List(as(t, "alice"), a.store, a.doc, q, "")
	if err != nil || len(recs) != 1 {
		t.Fatal(recs, err)
	}
	cursor, err := model.EncodeCursor("created_at", false, bound, recs[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.List(as(t, "alice"), a.store, a.doc, q, cursor); err != nil {
		t.Errorf("the same scope: %v", err)
	}
	if _, _, err := engine.List(as(t, "bob"), a.store, a.doc, q, cursor); !errors.As(err, new(*engine.InvalidCursor)) {
		t.Errorf("another scope: %v, want an invalid cursor", err)
	}
}

// A write whose new record is outside the scope AND names a target the actor cannot get is refused for the scope (a
// Refusal, 403), not for the target (unknown_reference, 422): the scope is tested first.
func TestScopeIsTestedBeforeTargets(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	a.cmt.Judge = func(context.Context, model.Reader, model.Request) (model.Verdict, error) {
		return model.Allow(model.CondEq("doc_id", a.id["da"])), nil // alice acts on comments of one doc
	}
	ctx := as(t, "alice")
	err := a.do(ctx, func(tx model.Tx) error {
		// a doc of team b is outside the scope and invisible to alice
		if _, err := engine.OpCreate(ctx, tx, a.cmt, model.Record{"doc_id": a.id["db"]}, model.Stamp{}); !isRefusal(err) {
			t.Errorf("a create outside the scope that names an invisible doc: %v", err)
		}
		c, err := engine.OpCreate(ctx, tx, a.cmt, model.Record{"doc_id": a.id["da"]}, model.Stamp{})
		if err != nil {
			return err
		}
		if _, _, err := engine.OpPatch(ctx, tx, a.cmt, c["id"].(string), model.Record{"doc_id": a.id["db"]}, model.Stamp{}, 0); !isRefusal(err) {
			t.Errorf("a patch outside the scope that names an invisible doc: %v", err)
		}
		if _, _, err := engine.OpUpdate(ctx, tx, a.cmt, c["id"].(string), model.Record{"doc_id": a.id["db"]}, engine.NamesOf(model.Record{"doc_id": a.id["db"]}), model.Stamp{}, 0); !isRefusal(err) {
			t.Errorf("an update outside the scope that names an invisible doc: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A delete does not check the targets of the record it hides: alice deletes her comment on a doc she cannot get.
func TestDeleteDoesNotCheckTargets(t *testing.T) {
	t.Parallel()
	a := newApp(t, true)
	c := model.NewRecord(model.Record{"doc_id": a.id["db"]}, model.Stamp{})
	if err := a.store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("cmt", c) }); err != nil {
		t.Fatal(err)
	}
	ctx := as(t, "alice")
	if err := a.do(ctx, func(tx model.Tx) error {
		_, ok, err := engine.OpDelete(ctx, tx, a.cmt, c["id"].(string), model.Stamp{}, 0)
		if !ok {
			t.Error("not found")
		}
		return err
	}); err != nil {
		t.Fatalf("delete of a comment naming an invisible doc: %v", err)
	}
}

func TestConditionalWarningsWithoutStoredWarnings(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "version", Plural: "versions", Fields: []model.Field{
		{Name: "flow_id", Type: model.String}, {Name: "definition", Type: model.JSON}, {Name: "warnings", Type: model.JSON, Optional: true},
	}}
	r.Judge = func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		v := model.Allow()
		v.Mask = map[string]model.Cond{"warnings": model.CondEq("created_by", req.Actor), "created_by": model.CondEq("created_by", "other")}
		return v, nil
	}
	r.SourceWarnings = func(context.Context, model.Reader, model.Request, model.Asks, model.Record) []any {
		return []any{model.Record{"code": model.WarnHiddenSource}}
	}
	st := testdb.NewStore(t, r)
	rec := model.NewRecord(model.Record{"definition": map[string]any{}, "flow_id": "f"}, model.Stamp{By: "author"})
	if err := st.Do(t.Context(), func(tx model.Tx) error { return tx.Insert(r.Name, rec) }); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"author", "reader"} {
		got, ok, err := engine.Get(model.WithActor(t.Context(), model.Actor{ID: actor}), st, r, rec["id"].(string), false)
		if err != nil || !ok || got["created_by"] != nil || (got["warnings"] != nil) != (actor == "author") {
			t.Errorf("%s: %v %v", actor, got, err)
		}
	}
}
