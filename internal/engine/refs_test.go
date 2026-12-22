// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

const ghost = "11111111-2222-4333-8444-555555555555" // a v4 id nobody has

// shop is customers, orders that name a customer, and employees that name a manager among themselves.
func shop(t *testing.T) ([]model.Resource, model.Store) {
	rs := model.Link([]model.Resource{
		{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String}}},
		{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true}}},
		{Name: "employee", Plural: "employees", Fields: []model.Field{{Name: "manager_id", Type: model.Ref, Target: "employee", Optional: true, Filter: true}}},
	})
	return rs, testdb.NewStore(t, rs...)
}

func TestReferencesAreChecked(t *testing.T) {
	t.Parallel()
	rs, store := shop(t)
	customer, order, employee := rs[0], rs[1], rs[2]
	by := model.Stamp{}
	err := store.Do(t.Context(), func(tx model.Tx) error {
		// check A: a create, an update, a patch name a live target
		_, err := engine.OpCreate(t.Context(), tx, order, model.Record{"customer_id": ghost}, by)
		if inv, ok := errors.AsType[*engine.Invalid](err); !ok || inv.Code != model.CodeUnknownReference || inv.Errs[0].Field != "/customer_id" {
			t.Errorf("an order of a customer nobody has: %v", err)
		}
		c, err := engine.OpCreate(t.Context(), tx, customer, model.Record{"name": "a"}, by)
		if err != nil {
			return err
		}
		cid := c["id"].(string)
		o, err := engine.OpCreate(t.Context(), tx, order, model.Record{"customer_id": cid}, by)
		if err != nil {
			t.Errorf("an order of a customer: %v", err)
			return nil
		}
		if _, _, err := engine.OpUpdate(t.Context(), tx, order, o["id"].(string), model.Record{"customer_id": ghost}, engine.NamesOf(model.Record{"customer_id": ghost}), by, 0); err == nil {
			t.Error("an update to a customer nobody has")
		}
		if _, _, err := engine.OpPatch(t.Context(), tx, order, o["id"].(string), model.Record{"customer_id": ghost}, by, 0); err == nil {
			t.Error("a patch to a customer nobody has")
		}
		// check B: the customer cannot go while the order names it
		_, _, err = engine.OpDelete(t.Context(), tx, customer, cid, by, 0)
		if ref, ok := errors.AsType[*engine.Referenced](err); !ok || ref.Resource != "order" || ref.Field != "customer_id" {
			t.Errorf("a delete of a customer that an order names: %v", err)
		}
		// the order goes, then the customer; the order cannot come back to a deleted customer
		if _, _, err := engine.OpDelete(t.Context(), tx, order, o["id"].(string), by, 0); err != nil {
			t.Errorf("a delete of an order: %v", err)
		}
		if _, _, err := engine.OpDelete(t.Context(), tx, customer, cid, by, 0); err != nil {
			t.Errorf("a delete of a customer no order names: %v", err)
		}
		if _, _, err := engine.OpRestore(t.Context(), tx, order, o["id"].(string), by, 0); !errors.As(err, new(*engine.Invalid)) {
			t.Errorf("a restore of an order whose customer is deleted: %v", err)
		}
		if _, _, err := engine.OpRestore(t.Context(), tx, customer, cid, by, 0); err != nil {
			t.Errorf("a restore of a customer: %v", err)
		}
		if _, _, err := engine.OpRestore(t.Context(), tx, order, o["id"].(string), by, 0); err != nil {
			t.Errorf("a restore of an order whose customer is back: %v", err)
		}

		// a record that names itself, and two that name each other, can still be deleted and restored
		boss, err := engine.OpCreate(t.Context(), tx, employee, model.Record{}, by)
		if err != nil {
			return err
		}
		bid := boss["id"].(string)
		if _, _, err := engine.OpPatch(t.Context(), tx, employee, bid, model.Record{"manager_id": bid}, by, 0); err != nil {
			t.Errorf("an employee that names itself: %v", err)
		}
		if _, _, err := engine.OpDelete(t.Context(), tx, employee, bid, by, 0); err != nil {
			t.Errorf("a delete of an employee that names itself: %v", err)
		}
		if _, _, err := engine.OpRestore(t.Context(), tx, employee, bid, by, 0); err != nil {
			t.Errorf("a restore of an employee that names itself: %v", err)
		}
		other, err := engine.OpCreate(t.Context(), tx, employee, model.Record{"manager_id": bid}, by)
		if err != nil {
			return err
		}
		if _, _, err := engine.OpDelete(t.Context(), tx, employee, bid, by, 0); !errors.As(err, new(*engine.Referenced)) {
			t.Errorf("a delete of a manager that another employee names: %v", err)
		}
		_ = other
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// cascadeApp is a team whose members and badges name it through a Cascade() edge, a task that names a member through one (a chain of
// two), and a seat that names the team through a restrict edge. A member judges its own delete by Outer: its rule lets it go only with
// the delete of a team, and never when its name is "keep".
func cascadeApp(t *testing.T) ([]model.Resource, model.Store) {
	t.Helper()
	viaTeam := func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
		if req.Op != model.OpDelete {
			return model.Allow(), nil
		}
		if req.Outer == nil || req.Outer.Resource != "team" || req.Outer.Op != model.OpDelete || req.Old["name"] == "keep" {
			return model.Deny(), nil
		}
		return model.Allow(), nil
	}
	rs := model.Link([]model.Resource{
		{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}},
		{Name: "member", Plural: "members", Judge: viaTeam, Fields: []model.Field{
			{Name: "name", Type: model.String, Optional: true},
			{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}},
		{Name: "badge", Plural: "badges", Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}},
		{Name: "task", Plural: "tasks", Fields: []model.Field{{Name: "member_id", Type: model.Ref, Target: "member", Filter: true, Cascade: true}}},
		{Name: "seat", Plural: "seats", Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true}}},
	})
	rs, err := model.EnableOutbox(rs, []model.OutboxHandler{{Name: "h"}})
	if err != nil {
		t.Fatal(err)
	}
	return rs, testdb.NewStore(t, rs...)
}

func resourceOf(rs []model.Resource, name string) model.Resource {
	for _, r := range rs {
		if r.Name == name {
			return r
		}
	}
	panic("no resource " + name)
}

// created makes a record of the resource through the engine and returns its id.
func created(t *testing.T, tx model.Tx, rs []model.Resource, resource string, rec model.Record) string {
	t.Helper()
	out, err := engine.OpCreate(t.Context(), tx, resourceOf(rs, resource), rec, model.Stamp{})
	if err != nil {
		t.Fatalf("a create of a %s: %v", resource, err)
	}
	return out["id"].(string)
}

func isLive(t *testing.T, tx model.Tx, resource, id string) bool {
	t.Helper()
	_, ok, err := engine.GetLive(tx, resource, id)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// Law Reference.cascade_is_chain (C1, C5 and Frame): a delete of the parent deletes every live record that names it through a Cascade()
// edge, and those that name those, each by its own delete: judged by its own rule with the delete of the one above as Outer (a member
// goes only so), with its own outbox message. A record of another team stays, and a delete with no Outer is still refused.
func TestACascadeDeletesEachReferrerJudgedAsOuterAndLeavesTheRest(t *testing.T) {
	t.Parallel()
	rs, s := cascadeApp(t)
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	by := model.Stamp{At: at}
	err := s.Do(t.Context(), func(tx model.Tx) error {
		team, other := created(t, tx, rs, "team", model.Record{}), created(t, tx, rs, "team", model.Record{})
		m1 := created(t, tx, rs, "member", model.Record{"team_id": team})
		m2 := created(t, tx, rs, "member", model.Record{"team_id": team})
		badge := created(t, tx, rs, "badge", model.Record{"team_id": team})
		far := created(t, tx, rs, "member", model.Record{"team_id": other})
		task := created(t, tx, rs, "task", model.Record{"member_id": m1})
		if _, _, err := engine.OpDelete(t.Context(), tx, resourceOf(rs, "member"), m1, by, 0); err == nil {
			t.Error("a member was deleted with no Outer: its own rule was not asked")
		}
		if _, ok, err := engine.OpDelete(t.Context(), tx, resourceOf(rs, "team"), team, by, 0); err != nil || !ok {
			t.Fatalf("a delete of a team whose members, badge and tasks cascade: %v", err)
		}
		for what, c := range map[string][2]string{"the team": {"team", team}, "member 1": {"member", m1}, "member 2": {"member", m2}, "the badge": {"badge", badge}, "the task of member 1": {"task", task}} {
			if isLive(t, tx, c[0], c[1]) {
				t.Errorf("%s is still live after the delete of its team", what)
			}
		}
		if !isLive(t, tx, "team", other) || !isLive(t, tx, "member", far) {
			t.Error("the delete of a team touched another team or its member")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	deletes := map[string]int{}
	testdb.Runs(t, s, "h")
	for { // every message of the handler: one for each write, the cascade's deletes included
		var m model.Message
		var ok bool
		if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
			m, ok, err = testdb.Claim(tx, "r", "h", at.AddDate(10, 0, 0), time.Minute)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if m.Op == "delete" {
			deletes[m.Resource]++
		}
	}
	if want := map[string]int{"team": 1, "member": 2, "badge": 1, "task": 1}; !maps.Equal(deletes, want) {
		t.Errorf("the delete messages are %v, want one for each record deleted: %v", deletes, want)
	}
}

// Law Reference.cascade_is_chain (C3): a child whose own rule refuses its delete fails the delete of the parent whole: the Do ends with the
// error and the records before the refusing one are alive again. A restrict edge stays the default (C5): a seat refuses the delete as
// ever, and the members the cascade had queued are not deleted either.
func TestARefusingChildOrARestrictReferrerFailsTheWholeDelete(t *testing.T) {
	t.Parallel()
	rs, s := cascadeApp(t)
	var team, kept string
	var members []string
	setup := func(tx model.Tx) error {
		team = created(t, tx, rs, "team", model.Record{})
		members = []string{created(t, tx, rs, "member", model.Record{"team_id": team}), created(t, tx, rs, "member", model.Record{"team_id": team})}
		return nil
	}
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		if err := setup(tx); err != nil {
			return err
		}
		kept = created(t, tx, rs, "member", model.Record{"team_id": team, "name": "keep"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := s.Do(t.Context(), func(tx model.Tx) error {
		_, _, err := engine.OpDelete(t.Context(), tx, resourceOf(rs, "team"), team, model.Stamp{}, 0)
		return err
	})
	if ref, ok := errors.AsType[*engine.Referenced](err); !ok || ref.Resource != "member" || ref.Field != "team_id" || ref.Cascade {
		t.Fatalf("a team with a member whose rule refuses its delete: %v, want 409 referenced naming member and team_id (a bare refusal says nothing)", err)
	}
	check := func(what string) {
		t.Helper()
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			for _, c := range append([][2]string{{"team", team}, {"member", kept}}, [][2]string{{"member", members[0]}, {"member", members[1]}}...) {
				if !isLive(t, tx, c[0], c[1]) {
					t.Errorf("%s: the %s %s is gone", what, c[0], c[1])
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check("a refusing child")

	// the same team with no refusing child but a seat that names it through a restrict edge
	var team2 string
	var kid string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		team2 = created(t, tx, rs, "team", model.Record{})
		kid = created(t, tx, rs, "member", model.Record{"team_id": team2})
		created(t, tx, rs, "seat", model.Record{"team_id": team2})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err = s.Do(t.Context(), func(tx model.Tx) error {
		_, _, err := engine.OpDelete(t.Context(), tx, resourceOf(rs, "team"), team2, model.Stamp{}, 0)
		return err
	})
	if ref, ok := errors.AsType[*engine.Referenced](err); !ok || ref.Resource != "seat" || ref.Cascade {
		t.Errorf("a delete of a team a seat names through a restrict edge: %v", err)
	}
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		if !isLive(t, tx, "team", team2) || !isLive(t, tx, "member", kid) {
			t.Error("a restrict referrer refused the delete and the cascade's member or the team is gone")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Law Reference.cascade_is_chain, SetWrite (18.7: the children of an edge are a set, with no cap of writes): a team with 1,000 badges loses them
// all with it, and one with 1,001, past the maxInner of a Hook's writes, too; no badge is left live.
func TestACascadeOfMoreThanMaxInnerGoesWhole(t *testing.T) {
	t.Parallel()
	rs, s := cascadeApp(t)
	teamWith := func(n int) (team string) {
		t.Helper()
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			team = created(t, tx, rs, "team", model.Record{})
			for range n { // raw rows: the point is the delete of the team, not 1,001 creates
				if err := tx.Insert("badge", model.NewRecord(model.Record{"team_id": team}, model.Stamp{})); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return team
	}
	del := func(team string) error {
		return s.Do(t.Context(), func(tx model.Tx) error {
			_, _, err := engine.OpDelete(t.Context(), tx, resourceOf(rs, "team"), team, model.Stamp{}, 0)
			return err
		})
	}
	over := teamWith(1001)
	if err := del(over); err != nil {
		t.Fatalf("a delete of a team with 1,001 badges: %v", err)
	}
	if err := del(teamWith(1000)); err != nil {
		t.Errorf("a delete of a team with exactly 1,000 badges: %v", err)
	}
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		if isLive(t, tx, "team", over) {
			t.Error("the delete of a team with 1,001 badges left the team")
		}
		left, err := tx.List("badge", model.Query{SortField: "created_at", SortType: model.Time, Limit: 1})
		if len(left) != 0 {
			t.Errorf("a badge is live after the deletes of its teams")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// Law Reference.cascade_is_chain (C2, the depth bound): a cascade passes maxDepth (4) levels no further than any Writer chain does: a root
// with four generations below it goes, one with five is 409 referenced.
func TestACascadePastMaxDepthIsReferenced(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{{Name: "employee", Plural: "employees", Fields: []model.Field{
		{Name: "manager_id", Type: model.Ref, Target: "employee", Optional: true, Filter: true, Cascade: true}}}})
	s := testdb.NewStore(t, rs...)
	for _, c := range []struct {
		levels int
		ok     bool
	}{{4, true}, {5, false}} {
		var root string
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			up := ""
			for i := 0; i <= c.levels; i++ {
				rec := model.Record{}
				if up != "" {
					rec["manager_id"] = up
				}
				if up = created(t, tx, rs, "employee", rec); i == 0 {
					root = up
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		err := s.Do(t.Context(), func(tx model.Tx) error {
			_, _, err := engine.OpDelete(t.Context(), tx, rs[0], root, model.Stamp{}, 0)
			return err
		})
		if ref, refused := errors.AsType[*engine.Referenced](err); c.ok != (err == nil) || !c.ok && (!refused || !ref.Cascade || !strings.Contains(err.Error(), "nested deeper than one request deletes")) {
			t.Errorf("a delete of a root with %d generations below it: %v", c.levels, err)
		}
	}
}

// Law Reference.cascade_is_chain (C2 after 18.7): the children of an edge have no cap on their number, so one request's cascade is bounded by its
// depth (TestACascadePastMaxDepthIsReferenced) and by its time: the request's context, whose deadline (30 s, cli.go requestTimeout) cancels the
// statement on the server. A cascade whose context ends while it runs fails at its next statement and writes nothing: the team and every badge
// stay live, and no outbox row is left; the same delete with a live context goes, with its rows (the control).
func TestACascadeEndsWithItsRequestsContextAndWritesNothing(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var judged atomic.Int32
	rs := model.Link([]model.Resource{
		{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}},
		{Name: "badge", Plural: "badges", // the request's context ends while its badges are judged: a deadline that passes in the cascade
			Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
				if req.Op == model.OpDelete {
					if judged.Add(1) == 10 {
						cancel()
					}
				}
				return model.Allow(), nil
			},
			Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}},
	})
	s := testdb.NewStore(t, rs...)
	var team string
	var all [][2]string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		team = created(t, tx, rs, "team", model.Record{})
		all = [][2]string{{"team", team}}
		for range 1000 {
			rec := model.NewRecord(model.Record{"team_id": team}, model.Stamp{})
			if err := tx.Insert("badge", rec); err != nil {
				return err
			}
			all = append(all, [2]string{"badge", rec["id"].(string)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	on, err := model.EnableOutbox(rs, []model.OutboxHandler{{Name: "h"}}) // the delete's resources give every write an outbox row
	if err != nil {
		t.Fatal(err)
	}
	if err := deleteIn(t, ctx, s, on, "team", team); err == nil || judged.Load() < 10 {
		t.Fatalf("a cascade of 1,000 badges whose context ended after %d judgements: %v, want an error", judged.Load(), err)
	}
	liveAll(t, s, true, all...)
	if n := pendingOf(t, s); n != 0 {
		t.Errorf("%d outbox rows after a cascade its context ended, want none", n)
	}
	if err := deleteIn(t, t.Context(), s, on, "team", team); err != nil {
		t.Fatalf("the same delete with a live context: %v", err)
	}
	if n := pendingOf(t, s); n != len(all) {
		t.Errorf("%d outbox rows after the delete of the team and its badges, want %d: the control proves nothing", n, len(all))
	}
}

// pendingOf claims every outbox row of the handler h and answers how many there were.
func pendingOf(t *testing.T, s model.Store) (n int) {
	t.Helper()
	testdb.Runs(t, s, "h") // the claims below are fenced by a live instance that runs h
	for {
		ok := false
		if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
			_, ok, err = testdb.Claim(tx, "r", "h", time.Now().AddDate(10, 0, 0), time.Minute)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !ok {
			return n
		}
		n++
	}
}

// deleteIn runs the delete of the record id of resource in its own transaction.
func deleteIn(t *testing.T, ctx context.Context, s model.Store, rs []model.Resource, resource, id string) error {
	t.Helper()
	return s.Do(ctx, func(tx model.Tx) error {
		_, _, err := engine.OpDelete(ctx, tx, resourceOf(rs, resource), id, model.Stamp{}, 0)
		return err
	})
}

// liveAll says each (resource, id) pair is live (want true) or gone.
func liveAll(t *testing.T, s model.Store, want bool, pairs ...[2]string) {
	t.Helper()
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for _, c := range pairs {
			if isLive(t, tx, c[0], c[1]) != want {
				t.Errorf("the %s %s is live: %v, want %v", c[0], c[1], !want, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Law Reference.cascade_is_chain (the hidden child, review of G5-C): a child the actor cannot get, and one whose rule refuses its delete,
// make the delete of a parent the actor can see 409 referenced, which is a restrict edge's answer: never 404 (the actor would take the
// team for gone) and never a bare refusal. The answer names the resource and the edge, no record; nothing is deleted.
func TestAHiddenChildIsReferencedNotNotFoundAndTheParentStays(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{
		{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}},
		{Name: "vault", Plural: "vaults", // the actor can create one and never get, change or delete it
			Judge: func(_ context.Context, _ model.Reader, req model.Request) (model.Verdict, error) {
				if req.Op == model.OpCreate {
					return model.Allow(), nil
				}
				return model.Deny(), nil
			},
			Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}},
	})
	s := testdb.NewStore(t, rs...)
	var team, vault string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		team = created(t, tx, rs, "team", model.Record{})
		rec := model.NewRecord(model.Record{"team_id": team}, model.Stamp{})
		vault = rec["id"].(string)
		return tx.Insert("vault", rec)
	}); err != nil {
		t.Fatal(err)
	}
	err := deleteIn(t, t.Context(), s, rs, "team", team)
	ref, ok := errors.AsType[*engine.Referenced](err)
	if !ok || ref.Resource != "vault" || ref.Field != "team_id" || ref.Cascade || errors.Is(err, model.ErrNotFound) || strings.Contains(err.Error(), vault) {
		t.Fatalf("a delete of a team with a child the actor cannot get: %v, want 409 referenced naming vault and team_id, no record", err)
	}
	liveAll(t, s, true, [2]string{"team", team}, [2]string{"vault", vault})
}

// Law Reference.cascade_is_chain (a record that names itself): a self edge with Cascade() does not queue the record itself (it would find
// itself deleted: not found); it goes with the one deleted, and so does the record below it.
func TestACascadeSelfNamedRecordGoesWithTheDelete(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{{Name: "employee", Plural: "employees", Fields: []model.Field{
		{Name: "manager_id", Type: model.Ref, Target: "employee", Optional: true, Filter: true, Cascade: true}}}})
	s := testdb.NewStore(t, rs...)
	var boss, sub string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		boss = created(t, tx, rs, "employee", model.Record{})
		if _, _, err := engine.OpPatch(t.Context(), tx, rs[0], boss, model.Record{"manager_id": boss}, model.Stamp{}, 0); err != nil {
			return err
		}
		sub = created(t, tx, rs, "employee", model.Record{"manager_id": boss})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := deleteIn(t, t.Context(), s, rs, "employee", boss); err != nil {
		t.Fatalf("a delete of an employee that names itself, with one below it: %v", err)
	}
	liveAll(t, s, false, [2]string{"employee", boss}, [2]string{"employee", sub})
}

// Law Reference.cascade_is_chain (the diamond): a record the cascade reaches by two paths is deleted once, and the answer does not depend on
// the order of the declarations. A pin names a team and a member of it, both edges Cascade(): whether pin or member is declared first, the
// delete of the team passes (the member's check B does not take the pin, which the team's cascade has queued, for a live referrer). A
// record that names the team through two Cascade() edges is one delete too.
func TestACascadeReachingARecordTwiceDeletesItOnceWhateverTheDeclarationOrder(t *testing.T) {
	t.Parallel()
	team := model.Resource{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}}
	member := model.Resource{Name: "member", Plural: "members", Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}}
	pin := model.Resource{Name: "pin", Plural: "pins", Fields: []model.Field{
		{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true},
		{Name: "member_id", Type: model.Ref, Target: "member", Filter: true, Cascade: true}}}
	pair := model.Resource{Name: "pair", Plural: "pairs", Fields: []model.Field{
		{Name: "a_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true, Inverse: "pairs_a"},
		{Name: "b_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true, Inverse: "pairs_b"}}}
	for name, order := range map[string][]model.Resource{"member first": {team, member, pin, pair}, "pin first": {team, pin, member, pair}} {
		t.Run(name, func(t *testing.T) {
			rs := model.Link(slices.Clone(order))
			s := testdb.NewStore(t, rs...)
			var ids [][2]string
			var teamID string
			if err := s.Do(t.Context(), func(tx model.Tx) error {
				teamID = created(t, tx, rs, "team", model.Record{})
				m := created(t, tx, rs, "member", model.Record{"team_id": teamID})
				p := created(t, tx, rs, "pin", model.Record{"team_id": teamID, "member_id": m})
				q := created(t, tx, rs, "pair", model.Record{"a_id": teamID, "b_id": teamID})
				ids = [][2]string{{"team", teamID}, {"member", m}, {"pin", p}, {"pair", q}}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := deleteIn(t, t.Context(), s, rs, "team", teamID); err != nil {
				t.Fatalf("a delete of a team a pin reaches by two paths and a pair by two edges: %v", err)
			}
			liveAll(t, s, false, ids...)
		})
	}
}

// Law Reference.cascade_is_chain (a record the chain wrote and does not delete): a Do creates a badge of a team and then deletes the team;
// the cascade does not delete a record the same request wrote, and the delete is refused 409 referenced (never left live under a deleted
// team): nothing is deleted.
func TestACascadeLeavesNoLiveKidWhenTheRequestAlreadyWroteIt(t *testing.T) {
	t.Parallel()
	rs, s := cascadeApp(t)
	err := s.Do(t.Context(), func(tx model.Tx) error {
		team := created(t, tx, rs, "team", model.Record{})
		h := engine.NewHandle(t.Context(), tx, rs[0].Peers, model.Stamp{})
		if _, err := h.Create("badge", map[string]any{"team_id": team}); err != nil {
			t.Fatalf("a create of a badge: %v", err)
		}
		_, err := h.Delete("team", team)
		if ref, ok := errors.AsType[*engine.Referenced](err); !ok || ref.Resource != "badge" {
			t.Errorf("a delete of a team whose badge the same Do made: %v, want 409 referenced naming badge", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Law Reference.cascade_is_chain, SetWrite (18.7): the children of a cascade count against no bound of writes, a request's either (a /batch's
// operations, [engine.WithBudget]): two teams of 600 badges each go in one budget as they go one by one.
func TestTwoCascadesInOneBudgetCountAgainstNoCap(t *testing.T) {
	t.Parallel()
	rs, s := cascadeApp(t)
	var teams [2]string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		for i := range teams {
			teams[i] = created(t, tx, rs, "team", model.Record{})
			for range 600 {
				if err := tx.Insert("badge", model.NewRecord(model.Record{"team_id": teams[i]}, model.Stamp{})); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	both := func(ctx context.Context) error {
		return s.Do(ctx, func(tx model.Tx) error {
			for _, team := range teams {
				if _, _, err := engine.OpDelete(ctx, tx, resourceOf(rs, "team"), team, model.Stamp{}, 0); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err := both(engine.WithBudget(t.Context())); err != nil {
		t.Fatalf("two deletes of 600 cascading badges in one budget: %v", err)
	}
	liveAll(t, s, false, [2]string{"team", teams[0]}, [2]string{"team", teams[1]})
}

// Law Reference.cascade_is_chain (Inv under SERIALIZABLE, review of G5-C): a delete of a team that cascades and a create of a badge of the
// same team, at once: whichever PostgreSQL aborts, the retry sees the other, and no live badge names a deleted team. Run with -count.
func TestACascadeAgainstANewReferrerLeavesNoOrphan(t *testing.T) {
	t.Parallel()
	rs, s := cascadeApp(t)
	for round := range 30 {
		var team string
		if err := s.Do(t.Context(), func(tx model.Tx) error {
			team = created(t, tx, rs, "team", model.Record{})
			created(t, tx, rs, "badge", model.Record{"team_id": team})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var badge string
		var delErr, addErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			delErr = deleteIn(t, t.Context(), s, rs, "team", team)
		}()
		go func() {
			defer wg.Done()
			addErr = s.Do(t.Context(), func(tx model.Tx) error {
				rec, err := engine.OpCreate(t.Context(), tx, resourceOf(rs, "badge"), model.Record{"team_id": team}, model.Stamp{})
				if err == nil {
					badge = rec["id"].(string)
				}
				return err
			})
		}()
		wg.Wait()
		if delErr != nil {
			t.Fatalf("round %d: the delete of the team: %v", round, delErr)
		}
		if _, refused := errors.AsType[*engine.Invalid](addErr); addErr != nil && !refused {
			t.Fatalf("round %d: the create of the badge: %v", round, addErr)
		}
		liveAll(t, s, false, [2]string{"team", team})
		if addErr == nil {
			liveAll(t, s, false, [2]string{"badge", badge})
		}
	}
}

// Law Reference.cascade_is_chain (check B reads past the queued, review of G5-C): the delete of a team cascades to a member and to pins P1 and
// P2 (the team and the member named); a live pin P3 of another team names the same member through a restrict edge. The member goes first
// (declared first); its check B must read past the queued P1 and P2 to P3, which stays live: the delete is 409 referenced naming pin,
// nothing is deleted. Without the raised limit it reads P1 and P2, skips both, and leaves P3 naming a deleted member.
func TestACascadeCheckBReadsPastTheQueuedToALiveReferrer(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{
		{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}},
		{Name: "member", Plural: "members", Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}},
		{Name: "pin", Plural: "pins", Fields: []model.Field{
			{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true},
			{Name: "member_id", Type: model.Ref, Target: "member", Filter: true}}},
	})
	s := testdb.NewStore(t, rs...)
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var all [][2]string
	var team string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		n := 0
		mk := func(resource string, rec model.Record) string { // each a second after the one before: the order of the read is the order here
			t.Helper()
			out, err := engine.OpCreate(t.Context(), tx, resourceOf(rs, resource), rec, model.Stamp{At: at.Add(time.Duration(n) * time.Second)})
			if err != nil {
				t.Fatalf("a create of a %s: %v", resource, err)
			}
			n++
			id := out["id"].(string)
			all = append(all, [2]string{resource, id})
			return id
		}
		team = mk("team", model.Record{})
		other := mk("team", model.Record{})
		m := mk("member", model.Record{"team_id": team})
		mk("pin", model.Record{"team_id": team, "member_id": m})
		mk("pin", model.Record{"team_id": team, "member_id": m})
		mk("pin", model.Record{"team_id": other, "member_id": m})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := deleteIn(t, t.Context(), s, rs, "team", team)
	if ref, ok := errors.AsType[*engine.Referenced](err); !ok || ref.Resource != "pin" || ref.Field != "member_id" {
		t.Fatalf("a delete of a team whose member a third pin of another team still names: %v, want 409 referenced naming pin and member_id", err)
	}
	liveAll(t, s, true, all...)
}

// syncLog is a log destination that the tests of a package, running side by side, may write to and read.
type syncLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// Law Reference.cascade_is_chain (a Hook that refuses, ruling of G5-C): a child whose Hook refuses its delete makes the delete of the parent
// 409 referenced, as a hidden child does: not the Hook's 422, no record and no reason in the answer, the team stays; the Hook's reason is
// logged at error level.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAChildWhoseHookRefusesItsDeleteIsReferencedAndTheReasonIsLogged(t *testing.T) {
	const reason = "the lock holds the team"
	rs := model.Link([]model.Resource{
		{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}},
		{Name: "lock", Plural: "locks",
			Hook: func(_ context.Context, req model.Request, _ map[string]any) error {
				if req.Op == model.OpDelete {
					return errors.New(reason)
				}
				return nil
			},
			Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}},
	})
	s := testdb.NewStore(t, rs...)
	var team, lock string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		team = created(t, tx, rs, "team", model.Record{})
		lock = created(t, tx, rs, "lock", model.Record{"team_id": team})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var logged syncLog
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	err := deleteIn(t, t.Context(), s, rs, "team", team)
	_, hooked := errors.AsType[*engine.HookRefusal](err)
	ref, ok := errors.AsType[*engine.Referenced](err)
	if !ok || hooked || ref.Resource != "lock" || ref.Field != "team_id" || ref.Cascade || strings.Contains(err.Error(), reason) || strings.Contains(err.Error(), lock) {
		t.Fatalf("a delete of a team whose lock's Hook refuses: %v, want 409 referenced naming lock and team_id, no reason, no record", err)
	}
	if !strings.Contains(logged.String(), reason) || !strings.Contains(logged.String(), "level=ERROR") {
		t.Errorf("the reason of the Hook was not logged at error level: %q", logged.String())
	}
	liveAll(t, s, true, [2]string{"team", team}, [2]string{"lock", lock})
}

// Law Reference.cascade_is_chain (a Hook's fault is not a refusal, lead ruling on the r3 findings of G5-C): a child whose Hook panics on its
// delete did not answer: the delete of the parent fails with the Hook's own fault (a *HookRefusal marked fault, the server's 500 to a
// client of the API), not 409 referenced, and nothing is deleted.
func TestAChildWhoseHookPanicsOnItsDeleteIsNotReferenced(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{
		{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}},
		{Name: "lock", Plural: "locks",
			Hook: func(_ context.Context, req model.Request, _ map[string]any) error {
				if req.Op == model.OpDelete {
					panic("the lock broke")
				}
				return nil
			},
			Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}},
	})
	s := testdb.NewStore(t, rs...)
	var team, lock string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		team = created(t, tx, rs, "team", model.Record{})
		lock = created(t, tx, rs, "lock", model.Record{"team_id": team})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := deleteIn(t, t.Context(), s, rs, "team", team)
	_, referenced := errors.AsType[*engine.Referenced](err)
	hook, hooked := errors.AsType[*engine.HookRefusal](err)
	if err == nil || referenced || !hooked || hook.Msg != "the hook failed" {
		t.Fatalf("a delete of a team whose lock's Hook panics: %v, want the Hook's own fault, not 409 referenced", err)
	}
	liveAll(t, s, true, [2]string{"team", team}, [2]string{"lock", lock})
}

// rereadTx fails the Get of a member that follows the delete of a task, as PostgreSQL does with a 40001: the re-read of a record whose own
// queue ran (a member with a cascade below it).
type rereadTx struct {
	model.Tx
	armed, hit *bool
}

func (x rereadTx) Update(resource string, rec model.Record) error {
	if resource == "task" {
		*x.armed = true
	}
	return x.Tx.Update(resource, rec)
}

func (x rereadTx) Get(resource, id string) (model.Record, bool, error) {
	if resource == "member" && *x.armed {
		*x.hit = true
		return nil, false, errSerialization
	}
	return x.Tx.Get(resource, id)
}

// Law Reference.cascade_is_chain (a database error is not a missing kid, review of G5-C): a database error met in a kid's delete (here the
// re-read of a member whose task went with it) reaches the caller as it is, to be retried on a 40001, and is not turned into 409 referenced.
func TestADatabaseErrorInAKidsDeleteIsNotTakenForAHiddenKid(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{
		{Name: "team", Plural: "teams", Fields: []model.Field{{Name: "name", Type: model.String, Optional: true}}},
		{Name: "member", Plural: "members", Fields: []model.Field{{Name: "team_id", Type: model.Ref, Target: "team", Filter: true, Cascade: true}}},
		{Name: "task", Plural: "tasks", Fields: []model.Field{{Name: "member_id", Type: model.Ref, Target: "member", Filter: true, Cascade: true}}},
	})
	s := testdb.NewStore(t, rs...)
	var team, member, task string
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		team = created(t, tx, rs, "team", model.Record{})
		member = created(t, tx, rs, "member", model.Record{"team_id": team})
		task = created(t, tx, rs, "task", model.Record{"member_id": member})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var hit bool
	err := s.Do(t.Context(), func(tx model.Tx) error {
		_, _, err := engine.OpDelete(t.Context(), rereadTx{tx, new(bool), &hit}, resourceOf(rs, "team"), team, model.Stamp{}, 0)
		return err
	})
	if _, referenced := errors.AsType[*engine.Referenced](err); !hit || referenced || !errors.Is(err, errSerialization) {
		t.Fatalf("a delete of a team whose member's re-read fails (reached: %v): %v, want the 40001 as it is", hit, err)
	}
	liveAll(t, s, true, [2]string{"team", team}, [2]string{"member", member}, [2]string{"task", task})
}
