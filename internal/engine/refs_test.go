// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"maps"
	"strings"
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
		if _, _, err := engine.OpUpdate(t.Context(), tx, order, o["id"].(string), model.Record{"customer_id": ghost}, by, 0); err == nil {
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
	viaTeam := func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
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
		{Name: "member", Plural: "members", Policy: viaTeam, Fields: []model.Field{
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
	for { // every message of the handler: one for each write, the cascade's deletes included
		var m model.Message
		var ok bool
		if err := s.Do(t.Context(), func(tx model.Tx) (err error) {
			m, ok, err = tx.Claim("r", "h", at.AddDate(10, 0, 0), time.Minute)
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
	if err == nil {
		t.Fatal("a team with a member whose rule refuses its delete was deleted")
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

// Law Reference.cascade_is_chain (C2): at most maxInner (1,000) writes follow one delete: a team with 1,000 badges loses them all with it, one
// with 1,001 is 409 referenced, the detail naming the batch path, and nothing is deleted.
func TestACascadeOfMoreThanMaxInnerIsReferencedAndTheBoundPasses(t *testing.T) {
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
	err := del(over)
	ref, ok := errors.AsType[*engine.Referenced](err)
	if !ok || !ref.Cascade || ref.Resource != "badge" || ref.Field != "team_id" || !strings.Contains(ref.Error(), "/batch") {
		t.Fatalf("a delete of a team with 1,001 badges: %v", err)
	}
	if err := s.Do(t.Context(), func(tx model.Tx) error {
		if !isLive(t, tx, "team", over) {
			t.Error("the refused delete of a team with 1,001 badges deleted the team")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := del(teamWith(1000)); err != nil {
		t.Errorf("a delete of a team with exactly 1,000 badges: %v", err)
	}
}

// Law Reference.cascade_is_chain (C2, the depth bound): a cascade passes maxDepth (4) levels no further than any Writer chain does: a root
// with four generations below it goes, one with five is 409 referenced.
func TestACascadePastMaxDepthIsReferenced(t *testing.T) {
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
		if ref, refused := errors.AsType[*engine.Referenced](err); c.ok != (err == nil) || !c.ok && (!refused || !ref.Cascade) {
			t.Errorf("a delete of a root with %d generations below it: %v", c.levels, err)
		}
	}
}
