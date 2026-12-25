// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// tenancy is unique per seat while it is not released; desk per room while it is open or held; shift per crew, checked at the commit.
var (
	tenancy = model.Resource{Name: "tenancy", Plural: "tenancies", Uniques: []model.Unique{{Names: []string{"seat"}, Field: "released_at"}}, Fields: []model.Field{
		{Name: "seat", Type: model.String, MaxLength: 20},
		{Name: "released_at", Type: model.Time, Optional: true},
	}}
	desk = model.Resource{Name: "desk", Plural: "desks", Uniques: []model.Unique{{Names: []string{"room"}, Field: "state", In: []string{"open", "held"}}}, Fields: []model.Field{
		{Name: "room", Type: model.String, MaxLength: 20},
		{Name: "state", Type: model.String, Enum: []string{"open", "held", "closed"}},
	}}
	shift = model.Resource{Name: "shift", Plural: "shifts", Uniques: []model.Unique{{Names: []string{"crew"}, Deferred: true}}, Fields: []model.Field{
		{Name: "crew", Type: model.String, MaxLength: 20},
	}}
)

func put(s model.Store, resource string, i int, rec model.Record) (model.Record, error) {
	rec = model.NewRecord(rec, at(i, ""))
	return rec, s.Do(ctx, func(tx model.Tx) error { return tx.Insert(resource, rec) })
}

// uniqueWhereNullHoldsNoValueOutsideIt: a tenancy is unique per seat only while it has no released_at; any number of released ones share
// a seat, releasing frees the seat and taking a released tenancy back needs it free.
func uniqueWhereNullHoldsNoValueOutsideIt(t *testing.T, s model.Store) {
	const released = "2026-11-27T09:00:00Z"
	a, err := put(s, "tenancy", 0, model.Record{"seat": "A"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := put(s, "tenancy", 1, model.Record{"seat": "A"}); !conflicts(err, "seat") {
		t.Errorf("a second unreleased tenancy of one seat: %v, want a conflict", err)
	}
	for i := range 2 { // outside the predicate: no value
		if _, err := put(s, "tenancy", 2+i, model.Record{"seat": "A", "released_at": released}); err != nil {
			t.Errorf("a released tenancy of a held seat (%d): %v", i, err)
		}
	}
	free := copyRec(a)
	free["released_at"] = released
	if err := update(s, "tenancy", free); err != nil {
		t.Fatalf("releasing: %v", err)
	}
	b, err := put(s, "tenancy", 4, model.Record{"seat": "A"})
	if err != nil {
		t.Fatalf("the seat after its tenancy was released: %v", err)
	}
	if err := update(s, "tenancy", a); !conflicts(err, "seat") { // a is unreleased again: the seat is b's
		t.Errorf("taking a released tenancy back while the seat is held: %v, want a conflict", err)
	}
	if _, err := put(s, "tenancy", 5, model.Record{"seat": "B"}); err != nil {
		t.Errorf("another seat: %v", err)
	}
	if err := update(s, "tenancy", deleted(b)); err != nil { // a deleted record holds none, as before
		t.Fatal(err)
	}
	if err := update(s, "tenancy", a); err != nil {
		t.Errorf("taking the tenancy back once the seat is free: %v", err)
	}
}

// uniqueWhereInHoldsNoValueOutsideIt: a desk is unique per room only while its state is open or held.
func uniqueWhereInHoldsNoValueOutsideIt(t *testing.T, s model.Store) {
	a, err := put(s, "desk", 0, model.Record{"room": "R", "state": "open"})
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"open", "held"} {
		if _, err := put(s, "desk", 1, model.Record{"room": "R", "state": state}); !conflicts(err, "room") {
			t.Errorf("a %s desk of a room that has one: %v, want a conflict", state, err)
		}
	}
	for i := range 2 { // outside the predicate: no value
		if _, err := put(s, "desk", 2+i, model.Record{"room": "R", "state": "closed"}); err != nil {
			t.Errorf("a closed desk (%d): %v", i, err)
		}
	}
	closed, err := put(s, "desk", 4, model.Record{"room": "R", "state": "closed"})
	if err != nil {
		t.Fatal(err)
	}
	reopen := copyRec(closed)
	reopen["state"] = "held"
	if err := update(s, "desk", reopen); !conflicts(err, "room") {
		t.Errorf("a closed desk made held while the room has an open one: %v, want a conflict", err)
	}
	shut := copyRec(a)
	shut["state"] = "closed"
	if err := update(s, "desk", shut); err != nil {
		t.Fatalf("closing: %v", err)
	}
	if err := update(s, "desk", reopen); err != nil {
		t.Errorf("a closed desk made held once the room is free: %v", err)
	}
}

// deferredUniqueIsCheckedAtCommit: two writes of one transaction may pass through a clash and end clean; a clash left at the commit
// is a conflict and the transaction writes nothing.
func deferredUniqueIsCheckedAtCommit(t *testing.T, s model.Store) {
	a := model.NewRecord(model.Record{"crew": "X"}, at(0, ""))
	b := model.NewRecord(model.Record{"crew": "X"}, at(1, ""))
	err := s.Do(ctx, func(tx model.Tx) error { // the clash is gone before the commit
		if err := tx.Insert("shift", a); err != nil {
			return err
		}
		if err := tx.Insert("shift", b); err != nil {
			return err
		}
		return tx.Update("shift", deleted(a))
	})
	if err != nil {
		t.Fatalf("a clash that is gone before the commit: %v", err)
	}
	if rows := list(t, s, "shift", newest()); len(rows) != 1 || rows[0]["id"] != b["id"] {
		t.Errorf("the shifts after it: %v, want b alone", rows)
	}
	c := model.NewRecord(model.Record{"crew": "X"}, at(2, ""))
	err = s.Do(ctx, func(tx model.Tx) error { return tx.Insert("shift", c) })
	if !conflicts(err, "crew") {
		t.Errorf("a clash left at the commit: %v, want a conflict", err)
	}
	if rows := list(t, s, "shift", newest()); len(rows) != 1 {
		t.Errorf("the shifts after a refused commit: %d, want 1", len(rows))
	}
	d := model.NewRecord(model.Record{"crew": "Y"}, at(3, ""))
	e := model.NewRecord(model.Record{"crew": "Y"}, at(4, ""))
	err = s.Do(ctx, func(tx model.Tx) error { // a clash inside one transaction, still there at its end
		if err := tx.Insert("shift", d); err != nil {
			return err
		}
		return tx.Insert("shift", e)
	})
	if !conflicts(err, "crew") {
		t.Errorf("two writes of one transaction that clash at its end: %v, want a conflict", err)
	}
	if rows := list(t, s, "shift", newest()); len(rows) != 1 {
		t.Errorf("the shifts after it: %d, want 1", len(rows))
	}
}
