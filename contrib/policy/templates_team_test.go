// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"fmt"
	"testing"
)

// installTeamTemplate puts the expansion of z0/team (the notes of a team, the seats as its members) in force for the notes.
func (w *world) installTeamTemplate() {
	w.t.Helper()
	d, _ := expandDoc(w.t, prov("team", map[string]any{"resource": "note", "members": "seat", "person_field": "user"}), prov("person-only", nil))
	c := Compile(d, w.cat, "")
	if len(c.Health) != 0 {
		w.t.Fatalf("health: %v", c.Health)
	}
	recRules.Store("note", c.Rules["note"])
}

func TestTemplateTeamJudgesEveryReadPathAndEveryAttack(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t, store)
			ids := map[string]string{}
			for _, n := range []string{`{"title":"n1","team_id":"A"}`, `{"title":"n2","team_id":"B"}`, `{"title":"n3"}`, `{"title":"n4","team_id":"C"}`} {
				ids[n[10:12]] = w.make("notes", n)
			}
			for _, s := range []string{
				`{"team_id":"A","user":"mona","active":true}`,
				`{"team_id":"B","user":"mona","active":false}`, // an inactive membership
				`{"user":"mona","active":true}`,                // a membership of no team: NULL matches nothing
				`{"team_id":"C","user":"ann","active":true}`,
				`{"team_id":"A","user":"bob"}`, // active unknown
			} {
				w.make("seats", s)
			}
			w.installTeamTemplate()
			for who, want := range map[string]string{"mona": "[n1]", "ann": "[n4]", "bob": "[]"} {
				if got := fmt.Sprint(w.titles(who, "")); got != want {
					t.Errorf("%s lists %s, want %s", who, got, want)
				}
			}
			if got := fmt.Sprint(w.titles("viabot", "")); got != "[n1]" {
				t.Errorf("mona through an agent lists %s: a person through an agent is the person the token names", got)
			}
			for n, want := range map[string]int{"n1": 200, "n2": 404, "n3": 404, "n4": 404} { // another team, no team on the record
				if code, _ := w.call("mona", "GET", "/notes/"+ids[n], ""); code != want {
					t.Errorf("get %s: %d, want %d", n, code, want)
				}
			}
			for _, q := range []string{"&title=n2", "&title=n3", "&team_id=B", "&sort=created_at", "&sort=-updated_at"} {
				for _, got := range w.titles("mona", q) {
					if got != "n1" {
						t.Errorf("mona lists %q through %s: a record the rule refuses is reachable by a filter or an order", got, q)
					}
				}
			}
			if code, out := w.call("mona", "POST", "/batch", `{"operations":[{"resource":"notes","op":"patch","id":"`+ids["n2"]+`","body":{"title":"x"},"if_match":1}]}`); code == 200 {
				t.Errorf("a batch item patched a record of another team: %s", out)
			}
		})
	}
}

func TestTemplateTeamAWriteThatChangesTheTeamIsJudgedOnBothTeams(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t, store)
			n1 := w.make("notes", `{"title":"n1","team_id":"A"}`)
			n2 := w.make("notes", `{"title":"n2","team_id":"B"}`)
			w.make("seats", `{"team_id":"A","user":"mona","active":true}`)
			w.make("seats", `{"team_id":"B","user":"ann","active":true}`)
			w.make("seats", `{"team_id":"A","user":"ann","active":true}`)
			w.installTeamTemplate()
			if code, _ := w.call("mona", "POST", "/notes", `{"title":"x","team_id":"B"}`); code != 403 {
				t.Errorf("mona creates a note for team B: %d", code)
			}
			if code, _ := w.call("mona", "POST", "/notes", `{"title":"x"}`); code != 403 {
				t.Errorf("mona creates a note with no team: %d", code)
			}
			if got := w.write("mona", "PATCH", "/notes/"+n1, `{"team_id":"B"}`); got != 403 {
				t.Errorf("mona moves a note of A to B (the new team is not hers): %d", got)
			}
			if got := w.write("ann", "PATCH", "/notes/"+n2, `{"team_id":"A"}`); got != 200 {
				t.Errorf("ann is in A and B and moves a note from B to A: %d", got)
			}
			if got := w.write("mona", "PATCH", "/notes/"+n2, `{"title":"y"}`); got != 200 { // now a note of A
				t.Errorf("mona patches the note that moved to her team: %d", got)
			}
			if got := w.write("ann", "PATCH", "/notes/"+n1, `{"team_id":"B"}`); got != 200 {
				t.Errorf("ann moves a note of A to B: %d", got)
			}
			if got, _ := w.call("mona", "PATCH", "/notes/"+n1, `{"title":"z"}`, "If-Match", `"1"`); got != 404 { // no longer hers: not there for her
				t.Errorf("mona patches a note that left her team: %d", got)
			}
			if code, _ := w.call("mona", "DELETE", "/notes/"+n2, "", "If-Match", w.tag("mona", "/notes/"+n2)); code != 403 {
				t.Errorf("a member deletes: %d (delete is not in the default actions)", code)
			}
		})
	}
}
