// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A RaceNote is the record of a write that races the activation of its own table. A step of the test, in the context of the request, runs at two
// points of the write's transaction: "begun", in the Hook, after a read has fixed what the transaction sees and before the table is asked; and
// "judged", in the Match of a handler, after the table allowed the record and it was stored, before the commit.
type RaceNote struct{ Schema }

func (RaceNote) Fields() []Field { return []Field{String("body").MaxLen(40).Default("")} }
func (RaceNote) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		if _, err := ReaderFrom(ctx).List("race_note", 1); err != nil {
			return err
		}
		raceStep(ctx, "begun")
		return nil
	}
}

type raceKey struct{}

func raceStep(ctx context.Context, at string) {
	if f, ok := ctx.Value(raceKey{}).(func(string)); ok {
		f(at)
	}
}

// A write and the activation of a table that refuses it race in two transactions, in every order. The write is judged by the table its own
// transaction reads, so the outcome is always that of one after the other: a write that began before the activation committed may commit after it,
// as the one that came first; one whose transaction PostgreSQL could not put first is run again, and meets the new table.
func TestAWriteRacingAnActivationIsJudgedByTheTableItReads(t *testing.T) {
	t.Parallel()
	match := func(ctx context.Context, _ Request) []string { raceStep(ctx, "judged"); return nil } // no tag: no row for the handler
	a, err := pgNew(t, []Interface{RaceNote{}}, append(allowTables(RaceNote{}), owned,
		withHandler(Handler{Name: "race", Func: (&sink{}).handle, Resources: []string{"race_note"}, Match: match}))...)
	if err != nil {
		t.Fatal(err)
	}
	owner := As(Principal{Actor: tableOwner, Kind: KindPerson})
	post := func(t *testing.T, step func(at string)) *httptest.ResponseRecorder {
		t.Helper()
		ctx := WithActor(t.Context(), "ann")
		if step != nil {
			ctx = context.WithValue(ctx, raceKey{}, step)
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/race_notes", strings.NewReader(`{"body":"x"}`))
		r.Host = "localhost"
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	want := func(t *testing.T, what string, w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code || code == http.StatusForbidden && !strings.Contains(w.Body.String(), `"row":"deny-create"`) {
			t.Errorf("%s: %d %s, want %d", what, w.Code, w.Body, code)
		}
	}
	closing := denyAction("create")
	// draft makes a version that refuses a create, and is the activation of it in the transaction of a Do.
	draft := func(t *testing.T) func(Tx) error {
		t.Helper()
		var d, v string
		if err := Do(a.Context(t.Context()), owner, func(tx Tx) error {
			ds, err := tx.List("decision", 1, Eq("resource", "race_note"))
			if err != nil {
				return err
			}
			d, _ = ds[0]["id"].(string)
			rec, err := tx.Create("decision_version", map[string]any{"decision_id": d, "table": tableOf(closing)})
			v, _ = rec["id"].(string)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return func(tx Tx) error {
			_, err := tx.Action("decision", d, "activate", map[string]any{"active_version_id": v})
			return err
		}
	}
	notes := func(t *testing.T, tx Tx) int {
		t.Helper()
		ns, err := tx.List("race_note", 200)
		if err != nil {
			t.Error(err)
		}
		return len(ns)
	}

	// the activation commits inside the write's transaction, before the table is asked and after it
	for _, at := range []string{"begun", "judged"} {
		t.Run("the activation commits once the write has "+at, func(t *testing.T) {
			activate(t, a, "", RaceNote{}, "["+allowRow+"]")
			ran := 0
			w := post(t, func(now string) {
				if now != at {
					return
				}
				if ran++; ran == 1 {
					activate(t, a, "", RaceNote{}, closing)
				}
			})
			want(t, "the write, which came first", w, http.StatusCreated)
			if ran != 1 {
				t.Errorf("the write ran %d times, want 1: nothing it read or wrote conflicts with the activation both ways", ran)
			}
			want(t, "the next write", post(t, nil), http.StatusForbidden)
		})
	}

	t.Run("the write commits while the activation is open", func(t *testing.T) {
		activate(t, a, "", RaceNote{}, "["+allowRow+"]")
		put := draft(t)
		if err := Do(a.Context(t.Context()), owner, func(tx Tx) error {
			if err := put(tx); err != nil {
				return err
			}
			want(t, "the write, judged by the table in force and not by the one that is not committed", post(t, nil), http.StatusCreated)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		want(t, "the next write", post(t, nil), http.StatusForbidden)
	})

	// Here the activation reads the records: its transaction closes the resource because of what it saw. No order of the two could give both
	// answers, so the database refuses the second commit, and its transaction runs again on what the first one left.
	t.Run("the activation that saw no write of ann commits first: the write is judged again", func(t *testing.T) {
		activate(t, a, "", RaceNote{}, "["+allowRow+"]")
		put, before, ran := draft(t), 0, 0
		w := post(t, func(now string) {
			if now != "judged" {
				return
			}
			if ran++; ran > 1 {
				return
			}
			if err := Do(a.Context(t.Context()), owner, func(tx Tx) error { before = notes(t, tx); return put(tx) }); err != nil {
				t.Errorf("the activation: %v", err)
			}
		})
		want(t, "the write", w, http.StatusForbidden)
		if ran != 1 { // the second run ends at the table, before the Match
			t.Errorf("the write was allowed %d times, want once: its second run meets the new table", ran)
		}
		if err := Do(a.Context(t.Context()), owner, func(tx Tx) error {
			if n := notes(t, tx); n != before {
				t.Errorf("%d notes, want the %d the activation saw", n, before)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("the write commits first: the activation runs again and sees it", func(t *testing.T) {
		activate(t, a, "", RaceNote{}, "["+allowRow+"]")
		put := draft(t)
		var saw []int
		if err := Do(a.Context(t.Context()), owner, func(tx Tx) error {
			saw = append(saw, notes(t, tx))
			if err := put(tx); err != nil {
				return err
			}
			if len(saw) == 1 {
				want(t, "the write", post(t, nil), http.StatusCreated)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(saw) != 2 || saw[1] != saw[0]+1 {
			t.Errorf("the activation saw %v notes, want two runs, the second with one more", saw)
		}
		want(t, "the next write", post(t, nil), http.StatusForbidden)
	})
}
