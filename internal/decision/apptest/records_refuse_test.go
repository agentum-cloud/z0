// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// Locker holds a Secret field, to say what a reference to it is told.
type Locker struct{ z0.Schema }

func (Locker) Fields() []z0.Field {
	return []z0.Field{z0.String("team_id").MaxLen(20).Optional(), z0.String("pin").MaxLen(20).Optional().Secret()}
}

// nestedMember is the world of a nested exists: an active seat of the actor, and inside it a second exists whose reference names a team.
func nestedMember(inner string) string {
	return `{"field":"$request.action","in":["get","list"]},{"exists":"seat","where":[{"field":"user","eq":{"ref":"$actor.id"}},{"field":"active","eq":true},
{"exists":{"resource":"seat","where":[` + inner + `]}}]}`
}

func validateNote(t *testing.T, cat decision.App, resource, when string) error {
	t.Helper()
	// a nested exists is refused when the table is read: there is no exists node, and an aggregate holds no aggregate
	return CheckOnly(cat, resource, TableJSON("", RowJSON("r", "allow", when)))
}

func TestRecordsAReferenceToTheRecordIsRefusedInANestedExistsAndUnderAnAny(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ when, want string }{
		"a nested exists names a team":         {nestedMember(`{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"user","eq":"boss"}`), "unknown_key"},
		"a nested exists names a user":         {nestedMember(`{"field":"user","eq":{"ref":"$record.user"}}`), "unknown_key"},
		"the record has no field user":         {`{"field":"$request.action","eq":"get"},{"exists":"seat","where":[{"field":"user","eq":{"ref":"$record.user"}}]}`, "user"},
		"the record has no field of that name": {`{"field":"$request.action","eq":"get"},{"exists":"seat","where":[{"field":"team_id","eq":{"ref":"$record.active"}}]}`, "active"},
	} {
		if err := validateNote(t, cat, "note", tc.when); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the reference of the outermost exists, and an any that holds none, still stand
	for name, when := range map[string]string{
		"the outermost reference": `{"field":"$request.action","eq":"get"},{"exists":"seat","where":[{"field":"team_id","eq":{"ref":"$record.team_id"}}]}`,
		"an any beside it":        `{"field":"$request.action","eq":"get"},{"exists":"seat","where":[{"any":[{"field":"user","eq":"a"},{"field":"user","eq":"b"}]},{"field":"team_id","eq":{"ref":"$record.team_id"}}]}`,
	} {
		if err := validateNote(t, cat, "note", when); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// the world of the review: n1 is of team Z, mona and boss sit in team A; the nested reference would have read the seat of boss, not the note.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestRecordsANestedReferenceCannotGrantAccessToARecordOfAnotherTeam(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			n1 := w.make("notes", `{"title":"n1","team_id":"Z"}`)
			w.make("seats", `{"team_id":"A","user":"mona","active":true}`)
			w.make("seats", `{"team_id":"A","user":"boss","active":true}`)
			// the document is refused when it is read, so nothing of it is in force: the resource stays closed
			if err := CheckOnly(w.Cat, "note", TableJSON("",
				RowJSON("members", "allow", nestedMember(`{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"user","eq":"boss"}`)))); err == nil {
				t.Fatal("the document is accepted")
			}
			w.Put("note", closedTable)
			if code, out := w.Call("mona", "GET", "/notes/"+n1, ""); code == 200 {
				t.Fatalf("mona reads a note of team Z: %s", out)
			}
		})
	}
}

func TestRecordsAReferenceToASecretFieldIsToldItIsSecret(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Locker{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(cond string) error {
		return CheckOnly(cat, "locker", TableJSON("",
			RowJSON("r", "allow", `{"field":"$request.action","eq":"get"},{"exists":"seat","where":[`+cond+`]}`)))
	}
	if err := check(`{"field":"team_id","eq":{"ref":"$record.pin"}}`); err == nil || !strings.Contains(err.Error(), "Secret") || strings.Contains(err.Error(), "not a field") {
		t.Errorf("a reference to a Secret field: %v", err)
	}
	if err := check(`{"field":"team_id","eq":{"ref":"$record.team_id"}}`); err != nil {
		t.Errorf("a reference to an ordinary field: %v", err)
	}
}

func TestRecordsTheActorIdMayBeInAListOfConstantIds(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	doc := func(effect, who string) string {
		return TableJSON("", RowJSON("r", effect, `{"field":"$request.action","eq":"get"},`+who))
	}
	build := func(effect, who string) *decision.Plan {
		t.Helper()
		c := decision.PlanOf(cat, "note", []byte(doc(effect, who)))
		if len(HealthOf(c)) != 0 {
			t.Fatalf("health %v", HealthOf(c))
		}
		return c
	}
	allowed := func(c *decision.Plan, actor string) bool {
		d, _, err := onPlan(c).Decide(z0.Request{Resource: "note", Op: z0.OpGet, Actor: actor, Kind: z0.KindPerson}, decision.Credential{})
		if err != nil {
			t.Fatal(err)
		}
		return d.Allowed && d.All
	}
	in := build("allow", `{"field":"$actor.id","in":["mona","ann"]}`)
	for actor, want := range map[string]bool{"mona": true, "ann": true, "bob": false, "": false} { // no actor: NULL, folded
		if got := allowed(in, actor); got != want {
			t.Errorf("allow in [mona, ann], actor %q: %v", actor, got)
		}
	}
	// a deny row on the list fires on its members, and on no actor (NULL fires a deny row), beside an allow row that admits every get
	deny := decision.PlanOf(cat, "note", []byte(TableJSON("",
		RowJSON("open", "allow", `{"field":"$request.action","eq":"get"}`), RowJSON("closed", "deny", `{"field":"$actor.id","in":["mona"]}`))))
	if len(HealthOf(deny)) != 0 {
		t.Fatalf("health %v", HealthOf(deny))
	}
	for actor, want := range map[string]bool{"mona": false, "ann": true, "": false} {
		if got := allowed(deny, actor); got != want {
			t.Errorf("deny in [mona], actor %q: allowed %v", actor, got)
		}
	}
	ids := make([]string, 201)
	for i := range ids {
		ids[i] = fmt.Sprintf(`"u%d"`, i)
	}
	for name, who := range map[string]string{
		"an empty list": `{"field":"$actor.id","in":[]}`,
		"a list of 201": `{"field":"$actor.id","in":[` + strings.Join(ids, ",") + `]}`,
	} {
		err := CheckOnly(cat, "note", doc("allow", who))
		if err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	err = CheckOnly(cat, "note", doc("allow", `{"field":"$actor.id","in":[`+strings.Join(ids[:200], ",")+`]}`))
	if err != nil {
		t.Errorf("a list of 200: %v", err)
	}
}

func TestRecordsTheSystemPrincipalHasNoActorForDirect(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	for name, cond := range map[string]string{
		"the documented row": `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`,
		"its negation":       `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`,
	} {
		c := decision.PlanOf(cat, "note", []byte(TableJSON("", RowJSON("r", "allow", cond))))
		got, _, err := onPlan(c).Decide(z0.Request{Resource: "note", Op: z0.OpGet, Kind: z0.KindService}, decision.Credential{})
		if err != nil {
			t.Fatal(err)
		}
		if got.Allowed && got.All {
			t.Errorf("a system request, which has no actor, meets %s", name)
		}
	}
}

// TestSaveRefusesDirectWriterWriterVia: the three names are gone (18.20): a row that names one is refused at save as an unknown path, so a
// table written before them fails loudly instead of closing silently.
func TestSaveRefusesDirectWriterWriterVia(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, when := range []string{
		`{"field":"$actor.direct","eq":true}`,
		`{"field":"$request.writers","has":{"ref":"$actor.writer"}}`,
		`{"field":"$request.writers","has":{"ref":"$actor.writer_via"}}`,
	} {
		if err := validateNote(t, cat, "note", when); err == nil || !strings.Contains(err.Error(), "unknown_path") {
			t.Errorf("%s: %v", when, err)
		}
	}
}

// a record the team read hides is hidden on every transport: the hypermedia list and get of the explorer, and the open tool of /mcp
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestRecordsAHiddenRecordIsHiddenFromTheExplorerAndFromMcp(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			w.make("notes", `{"title":"visible","team_id":"A"}`)
			hidden := w.make("notes", `{"title":"hidden","team_id":"B"}`)
			w.make("seats", `{"team_id":"A","user":"mona","active":true}`)
			w.installNotes(RowJSON("members", "allow", teamRow))
			get := func(path, accept string) (int, string) {
				r, _ := http.NewRequest("GET", w.url+path, nil)
				r.Header.Set("Authorization", "Bearer mona")
				r.Header.Set("Accept", accept)
				resp, err := http.DefaultClient.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = resp.Body.Close() }()
				var b strings.Builder
				_, _ = io.Copy(&b, resp.Body)
				return resp.StatusCode, b.String()
			}
			for _, accept := range []string{"application/vnd.z0+json", "text/html"} {
				code, body := get("/notes", accept)
				if code != 200 || strings.Contains(body, "hidden") || strings.Contains(body, hidden) {
					t.Errorf("list as %s: %d, the hidden note shows: %s", accept, code, body)
				}
				if accept == "application/vnd.z0+json" && !strings.Contains(body, "visible") {
					t.Errorf("list as %s lacks the visible note: %s", accept, body)
				}
				if code, _ := get("/notes/"+hidden, accept); code == 200 {
					t.Errorf("get of the hidden note as %s: %d", accept, code)
				}
			}
			open := func(href string) string {
				body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"open","arguments":{"href":"` + href + `"}}}`
				r, _ := http.NewRequest("POST", w.url+"/mcp", strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer mona")
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "application/json, text/event-stream")
				resp, err := http.DefaultClient.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = resp.Body.Close() }()
				var b strings.Builder
				_, _ = io.Copy(&b, resp.Body)
				if resp.StatusCode != 200 {
					t.Fatalf("mcp open %s: %d %s", href, resp.StatusCode, b.String())
				}
				return b.String()
			}
			if out := open("/notes"); !strings.Contains(out, "visible") || strings.Contains(out, "hidden") || strings.Contains(out, hidden) {
				t.Errorf("mcp list: %s", out)
			}
			if out := open("/notes/" + hidden); strings.Contains(out, `"title\":\"hidden`) || strings.Contains(out, `"status\":200`) {
				t.Errorf("mcp get of the hidden note: %s", out)
			}
		})
	}
}
