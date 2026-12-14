// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// Note and Seat: a note of a team is read and written by the active seats of that team, the rule of the team read of a document.
type Note struct{ z0.Schema }

func (Note) Fields() []z0.Field {
	return []z0.Field{
		z0.String("title").MaxLen(20).Optional().Filter(),
		z0.String("team_id").MaxLen(20).Optional().Filter(),
		z0.Enum("stage").Values("draft", "published").Default("draft").Strict(),
		z0.Decimal("amount", 10, 2).Optional(),
		z0.Time("due").Optional(),
	}
}
func (Note) Edges() []z0.Edge { return []z0.Edge{z0.To("owner", Seat{}).Optional()} }
func (Note) Actions() []z0.Action {
	return []z0.Action{z0.Act("publish").Sets("stage", "published").From("draft")}
}

type Seat struct{ z0.Schema }

func (Seat) Fields() []z0.Field {
	return []z0.Field{z0.String("team_id").MaxLen(20).Optional(), z0.String("user").MaxLen(40).Optional(), z0.Bool("active").Optional(),
		z0.String("role").MaxLen(20).Optional(), z0.Decimal("approval_limit", 10, 0).Optional(), z0.Time("valid_until").Optional(),
		z0.String("delegate").MaxLen(40).Optional(), z0.Time("delegate_ends").Optional()}
}
func (Seat) Indexes() []z0.Index { return []z0.Index{z0.Fields("team_id")} } // the seats of the record's team, read by the tables

func recVerify(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{itemAud, itemAud + "/mcp"}, Claims: map[string]any{"token_kind": "access"}} // a login: only a login's kind is direct
	switch tok {
	case worldOwner:
		p.Scopes = allScopes // the owner creates the records too: it is checked, as it holds names of the catalogue
	case "mona", "bob":
	case "viabot": // mona, through an agent
		p.Actor, p.Via = "mona", "bot"
	case "keymona": // mona's API key
		p.Actor, p.Claims = "mona", map[string]any{"token_kind": "key"}
	case "nokind": // mona, a principal whose verifier sets no token kind
		p.Actor, p.Claims = "mona", nil
	case "triggermona": // mona, as the trigger's pre-read of a record is made: claims with no token_kind
		p.Actor, p.Claims = "mona", map[string]any{"trigger_key": "ev:v"}
	case "runmona": // mona, as a run's call is made
		p.Actor, p.Claims = "mona", map[string]any{"token_kind": "run", "run_id": "r"}
	default:
		if len(tok) != 36 { // a UUID is an actor whose id names a record
			return z0.Principal{}, z0.ErrInvalidToken
		}
	}
	return p, nil
}

func newRecWorld(t *testing.T) *World {
	t.Helper()
	itemDBWith(t, "testdata/records.sql")
	return serve(t, []z0.Interface{Note{}, Seat{}}, z0.WithAuth(itemAud, recVerify, "https://idp.test"), seedAllow("note", "seat"))
}

// teamRow lets an active seat of the record's own team do the actions.
const teamRow = `{"field":"$request.action","in":["get","list","create","update","patch","delete","restore","publish"]},{"exists":"seat","where":[
{"field":"team_id","eq":{"ref":"$record.team_id"}},{"field":"user","eq":{"ref":"$actor.id"}},{"field":"active","eq":true}]}`

func (w *World) installNotes(rows ...string) *decision.Plan {
	w.T.Helper()
	doc := TableJSON("", rows...)
	c := decision.PlanOf(w.Cat, "note", []byte(doc))
	if len(HealthOf(c)) != 0 {
		w.T.Fatalf("health: %v", HealthOf(c))
	}
	w.Put("note", doc)
	return c
}

// make creates a record as ann under the rule in force and returns its id.
func (w *World) make(res, body string) string {
	w.T.Helper()
	code, out := w.Call("ann", "POST", "/"+res, body)
	if code != 201 {
		w.T.Fatalf("create %s %s: %d %s", res, body, code, out)
	}
	var r struct{ ID string }
	_ = json.Unmarshal(out, &r)
	return r.ID
}

func (w *World) titles(tok, query string) []string {
	w.T.Helper()
	code, out := w.Call(tok, "GET", "/notes?limit=200"+query, "")
	if code != 200 {
		w.T.Fatalf("list as %q %s: %d %s", tok, query, code, out)
	}
	var page struct{ Items []struct{ Title string } }
	_ = json.Unmarshal(out, &page)
	ls := []string{}
	for _, it := range page.Items {
		ls = append(ls, it.Title)
	}
	return ls
}

// tag is the ETag of the record at path, for an If-Match.
func (w *World) tag(tok, path string) string {
	w.T.Helper()
	r, _ := http.NewRequest("GET", w.url+path, nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Accept", "application/vnd.z0+json") // a deleted record is shown at its address in this type only
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		w.T.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.Header.Get("ETag")
}

// write sends a write that needs the ETag of the record it changes.
func (w *World) write(tok, method, path, body string) int {
	w.T.Helper()
	self := "/" + strings.Join(strings.Split(strings.TrimPrefix(path, "/"), "/")[:2], "/")
	c, _ := w.Call(tok, method, path, body, "If-Match", w.tag(tok, self))
	return c
}

func stores() []string { return []string{"postgres"} }

//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestRecordsTheTeamReadJudgesEveryReadPath(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			ids := map[string]string{}
			for _, n := range []string{`{"title":"n1","team_id":"A"}`, `{"title":"n2","team_id":"B"}`, `{"title":"n3"}`, `{"title":"n4","team_id":"C"}`} {
				ids[n[10:12]] = w.make("notes", n)
			}
			for _, s := range []string{
				`{"team_id":"A","user":"mona","active":true}`,
				`{"team_id":"B","user":"mona","active":false}`, // inactive
				`{"team_id":"C","user":"ann","active":true}`,
				`{"team_id":"A","user":"bob"}`, // active NULL
			} {
				w.make("seats", s)
			}
			noTeam := w.make("seats", `{"user":"mona","active":true}`)
			w.installNotes(RowJSON("members", "allow", teamRow))
			// a seat of mona with no team is neither in the record's team nor out of it, so the count of her seats cannot be computed
			// and the seat of team A lets nothing through (Cond3 null_field_refuses); ann's count is FALSE on it by the user
			if got := w.titles("mona", ""); len(got) != 0 {
				t.Fatalf("mona lists %v beside a seat with no team", got)
			}
			if code, _ := w.Call("mona", "GET", "/notes/"+ids["n1"], ""); code != 404 {
				t.Fatalf("get n1 beside a seat with no team: %d", code)
			}
			if got := fmt.Sprint(w.titles("ann", "")); got != "[n4]" {
				t.Fatalf("ann lists %s", got)
			}
			if code := w.write("ann", "DELETE", "/seats/"+noTeam, ""); code != 204 {
				t.Fatalf("delete the seat with no team: %d", code)
			}
			if got := fmt.Sprint(w.titles("mona", "")); got != "[n1]" {
				t.Fatalf("mona lists %s", got)
			}
			if got := fmt.Sprint(w.titles("ann", "")); got != "[n4]" {
				t.Fatalf("ann lists %s", got)
			}
			if got := w.titles("bob", ""); len(got) != 0 {
				t.Fatalf("bob (active NULL) lists %v", got)
			}
			for n, want := range map[string]int{"n1": 200, "n2": 404, "n3": 404, "n4": 404} {
				if code, _ := w.Call("mona", "GET", "/notes/"+ids[n], ""); code != want {
					t.Fatalf("get %s: %d, want %d", n, code, want)
				}
			}
			// a record the rule refuses cannot be counted, filtered or ordered: the oracle stays shut
			for _, q := range []string{"&title=n2", "&title=n3", "&team_id=B", "&sort=created_at", "&sort=-updated_at"} {
				for _, got := range w.titles("mona", q) {
					if got != "n1" {
						t.Fatalf("mona lists %q through %s", got, q)
					}
				}
			}
			if got := w.titles("mona", "&title=n2"); len(got) != 0 {
				t.Fatalf("a filter reaches a hidden record: %v", got)
			}
			// the same record through a batch item
			code, out := w.Call("mona", "POST", "/batch", `{"operations":[{"resource":"notes","op":"patch","id":"`+ids["n2"]+`","body":{"title":"x"},"if_match":1}]}`)
			if code == 200 {
				t.Fatalf("a batch item patched a hidden record: %s", out)
			}
		})
	}
}

//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestRecordsAWriteJudgesTheNewRecordAndTheOldOne(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			n1 := w.make("notes", `{"title":"n1","team_id":"A"}`)
			n5 := w.make("notes", `{"title":"n5","team_id":"D"}`)
			w.make("seats", `{"team_id":"A","user":"mona","active":true}`)
			w.make("seats", `{"team_id":"B","user":"mona","active":false}`)
			w.installNotes(RowJSON("members", "allow", teamRow))
			status := func(method, path, body string) int {
				if method == "POST" && strings.Count(path, "/") == 1 {
					c, _ := w.Call("mona", method, path, body)
					return c
				}
				return w.write("mona", method, path, body)
			}
			if c, out := w.Call("mona", "POST", "/notes", `{"title":"c","team_id":"A"}`); c != 201 {
				t.Fatalf("create in her team: %d %s", c, out)
			}
			for _, body := range []string{`{"title":"c","team_id":"B"}`, `{"title":"c"}`, `{"title":"c","team_id":"Z"}`} {
				if c := status("POST", "/notes", body); c != 403 {
					t.Fatalf("create %s: %d, want 403 (new record judged; a NULL never matches)", body, c)
				}
			}
			// the new record only: the old one is hers, the new one is a team she left
			if c := status("PATCH", "/notes/"+n1, `{"team_id":"B"}`); c == 200 {
				t.Fatal("moved a note into a team of an inactive seat")
			}
			// the old record only: the new one would be hers, the old one is not
			if c := status("PATCH", "/notes/"+n5, `{"team_id":"A"}`); c == 200 {
				t.Fatal("took a note of another team into hers")
			}
			// a patch is judged as the stored record merged with it: the unpatched team_id keeps its value, never NULL
			if c := status("PATCH", "/notes/"+n1, `{"title":"x"}`); c != 200 {
				t.Fatalf("patch of an unpatched team_id: %d", c)
			}
			// a named move
			if c := status("POST", "/notes/"+n1+"/publish", ``); c != 200 {
				t.Fatalf("move: %d", c)
			}
			if c := status("POST", "/notes/"+n5+"/publish", ``); c == 200 {
				t.Fatal("moved a note of another team")
			}
			// delete and restore judge the stored record
			if c := status("DELETE", "/notes/"+n5, ``); c == 204 {
				t.Fatal("deleted a note of another team")
			}
			if c := status("DELETE", "/notes/"+n1, ``); c != 204 {
				t.Fatalf("delete in her team: %d", c)
			}
			if c := status("POST", "/notes/"+n1+"/restore", ``); c != 200 {
				t.Fatalf("restore in her team: %d", c)
			}
			w.Put("note", allowAllTable)
			w.Call("ann", "DELETE", "/notes/"+n5, ``)
			w.installNotes(RowJSON("members", "allow", teamRow))
			if c := status("POST", "/notes/"+n5+"/restore", ``); c == 200 {
				t.Fatal("restored a note of another team")
			}
		})
	}
}

//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestRecordsTheExistsReadsOnTheTransactionOfTheWrite(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			s1 := w.make("seats", `{"team_id":"A","user":"mona","active":true}`)
			n1 := w.make("notes", `{"title":"n1","team_id":"A"}`)
			w.installNotes(RowJSON("members", "allow", teamRow))
			// in ONE transaction: a seat of team E, then a note of team E: allowed only when the exists sees the write's own insert
			code, out := w.Call("mona", "POST", "/batch", `{"operations":[
{"resource":"seats","op":"create","body":{"team_id":"E","user":"mona","active":true}},
{"resource":"notes","op":"create","body":{"title":"e","team_id":"E"}}]}`)
			if code != 200 {
				t.Fatalf("a seat and a note of its team in one batch: %d %s", code, out)
			}
			// in ONE transaction: the seat deactivated, then the note updated: refused
			code, out = w.Call("mona", "POST", "/batch", `{"operations":[
{"resource":"seats","op":"patch","id":"`+s1+`","body":{"active":false},"if_match":1},
{"resource":"notes","op":"patch","id":"`+n1+`","body":{"title":"y"},"if_match":1}]}`)
			if code == 200 {
				t.Fatalf("a note updated after its seat was deactivated in the same batch: %s", out)
			}
			if got := w.titles("mona", ""); strings.Contains(fmt.Sprint(got), "y") {
				t.Fatalf("the refused batch left a write: %v", got)
			}
		})
	}
}

func TestRecordsADirectActorIsOneWhoseChainIsEmpty(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	build := func(effect, when string) *decision.Plan {
		c := decision.PlanOf(cat, "note", []byte(TableJSON("", RowJSON("r", effect, when))))
		if len(HealthOf(c)) != 0 {
			t.Fatalf("health %v", HealthOf(c))
		}
		return c
	}
	allow := func(c *decision.Plan, req z0.Request) bool {
		d, _, err := onPlan(c).Decide(req, decision.Credential{Held: true, Kind: "access"}) // a login: only a login's kind is direct
		if err != nil {
			t.Fatal(err)
		}
		return d.Allowed && d.All // no record cell: the answer is all or nothing
	}
	direct := build("allow", `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`)
	indirect := build("allow", `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`)
	for _, tc := range []struct {
		name         string
		req          z0.Request
		wantD, wantI bool
	}{
		{"a direct person", z0.Request{Resource: "note", Op: z0.OpGet, Actor: "mona", Kind: z0.KindPerson}, true, false},
		{"a person through an agent", z0.Request{Resource: "note", Op: z0.OpGet, Actor: "mona", Via: "bot", Kind: z0.KindPerson}, false, true},
		{"no actor: the cell is NULL, folded", z0.Request{Resource: "note", Op: z0.OpGet}, false, false},
	} {
		if got := allow(direct, tc.req); got != tc.wantD {
			t.Errorf("direct eq true, %s: %v", tc.name, got)
		}
		if got := allow(indirect, tc.req); got != tc.wantI {
			t.Errorf("direct eq false, %s: %v", tc.name, got)
		}
	}
	// a deny row on "not direct" fires on no actor too (NULL fires a deny)
	deny := build("deny", `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`)
	d, _, _ := onPlan(deny).Decide(z0.Request{Resource: "note", Op: z0.OpGet}, decision.Credential{})
	if d.Allowed && d.All {
		t.Error("a deny row on direct eq false lets the request with no actor through")
	}
}

// A run is never direct, whatever its chain: a run with no starter (a trigger of a write with no actor, a schedule) has an empty chain, and an
// empty chain alone would read as a direct login, so a row that demands one (the admin rows) would admit a flow.
func TestRecordsARunIsNeverDirect(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	decide := func(effect, when string, cr decision.Credential) bool {
		t.Helper()
		rows := []string{RowJSON("r", effect, when)}
		if effect == "deny" {
			rows = append(rows, RowJSON("all", "allow", `{"field":"$request.action","eq":"get"}`))
		}
		c := decision.PlanOf(cat, "note", []byte(TableJSON("", rows...)))
		d, _, err := onPlan(c).Decide(z0.Request{Resource: "note", Op: z0.OpGet, Actor: "flow", Kind: z0.KindService}, cr)
		if err != nil {
			t.Fatal(err)
		}
		return d.Allowed && d.All
	}
	run := decision.CredentialOf(nil, map[string]any{"token_kind": "run"})
	login := decision.CredentialOf(nil, map[string]any{"token_kind": "access"})
	if decide("allow", `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`, run) {
		t.Error("a row that demands a direct login admits a run with an empty chain")
	}
	if !decide("allow", `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`, login) {
		t.Error("a direct login is no longer direct")
	}
	if decide("deny", `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`, run) {
		t.Error("a deny row on not-direct lets a run through")
	}
	if !decide("deny", `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`, login) {
		t.Error("a deny row on not-direct fires on a direct login")
	}
}

// The documented direct row (docs/policy.md): only a token kind that a person's login makes (session, access, key, oauth), with an empty chain, is direct. A run's call,
// the trigger's pre-read of the record (a principal with claims but no token_kind), a request with no token at all, a kind outside TokenKinds and
// the engine-side kind delegation are never direct, whatever the chain; a deny row on not-direct fires on each, an allow row on direct never matches.
func TestTheDocumentedDirectRow(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	decide := func(effect, when string, cr decision.Credential) bool {
		t.Helper()
		rows := []string{RowJSON("r", effect, when)}
		if effect == "deny" {
			rows = append(rows, RowJSON("all", "allow", `{"field":"$request.action","eq":"get"}`))
		}
		c := decision.PlanOf(cat, "note", []byte(TableJSON("", rows...)))
		d, _, err := onPlan(c).Decide(z0.Request{Resource: "note", Op: z0.OpGet, Actor: "flow", Kind: z0.KindService}, cr)
		if err != nil {
			t.Fatal(err)
		}
		return d.Allowed && d.All
	}
	kind := func(k string) decision.Credential { return decision.CredentialOf(nil, map[string]any{"token_kind": k}) }
	for name, c := range map[string]struct {
		cr     decision.Credential
		direct bool
	}{
		"a run's call":            {kind("run"), false},
		"the trigger's pre-read":  {decision.CredentialOf(nil, map[string]any{"trigger_key": "ev:v"}), false},
		"a token with no kind":    {decision.CredentialOf(nil, map[string]any{}), false},
		"no token at all":         {decision.Credential{}, false},
		"a kind outside the list": {kind("magic"), false},
		"a delegation":            {kind("delegation"), false},
		"a login (access)":        {kind("access"), true},
		"an API key of a person":  {kind("key"), true},
		"a session":               {kind("session"), true},
		"an OAuth login":          {kind("oauth"), true},
	} {
		if got := decide("allow", `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`, c.cr); got != c.direct {
			t.Errorf("%s: a row that demands a direct login admits it: %v, want %v", name, got, c.direct)
		}
		if got := decide("deny", `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`, c.cr); got != c.direct {
			t.Errorf("%s: a deny row on not-direct lets it through: %v, want %v", name, got, c.direct)
		}
	}
	// any chain, whatever the login kind, is refused by the allow row and fires the deny row
	for _, via := range []string{"bot", "bot\x1ebot2"} {
		for effect, when := range map[string]string{
			"allow": `{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`,
			"deny":  `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`,
		} {
			rows := []string{RowJSON("r", effect, when)}
			if effect == "deny" {
				rows = append(rows, RowJSON("all", "allow", `{"field":"$request.action","eq":"get"}`))
			}
			c := decision.PlanOf(cat, "note", []byte(TableJSON("", rows...)))
			d, _, err := onPlan(c).Decide(z0.Request{Resource: "note", Op: z0.OpGet, Actor: "mona", Via: via, Kind: z0.KindPerson}, kind("access"))
			if err != nil {
				t.Fatal(err)
			}
			if d.Allowed && d.All {
				t.Errorf("a login through the chain %q passes the %s row of the documented direct row", via, effect)
			}
		}
	}
}

// The same over HTTP on PostgreSQL: a row on direct reads a person's login and API key as direct, and a principal with no token kind, the trigger's
// pre-read and a run's call as not direct, by an allow row and by a deny row on not-direct.
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestRecordsOnlyALoginKindIsDirectOverHTTP(t *testing.T) {
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			w := newRecWorld(t)
			get := `{"field":"$request.action","in":["get","list"]}`
			for name, rows := range map[string][]string{
				"allow": {RowJSON("see", "allow", get+`,{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`)},
				"deny":  {RowJSON("see", "allow", get), RowJSON("indirect", "deny", `{"any":[{"field":"$actor.via","intersects":{"ref":"$actor.via"}},{"field":"$request.token","not_in":["session","access","key","oauth"]}]}`)},
			} {
				w.rows("note", rows...)
				for tok, want := range map[string]int{"mona": 200, "keymona": 200, "viabot": 403, "nokind": 403, "triggermona": 403, "runmona": 403} {
					if code, _ := w.Call(tok, "GET", "/notes", ""); code != want {
						t.Errorf("%s row, list as %s: %d, want %d", name, tok, code, want)
					}
				}
			}
		})
	}
}

func TestRecordsTheDocumentIsRefusedWhenTheReferenceCannotBeJudged(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(name, effect, when, want string) {
		t.Helper()
		err := CheckOnly(cat, "note", TableJSON("", RowJSON("r", effect, when)))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	ex := func(cond string) string {
		return `{"field":"$request.action","eq":"get"},{"exists":"seat","where":[` + cond + `]}`
	}
	refuse("$record outside an exists", "allow", `{"field":"title","eq":{"ref":"$record.title"}}`, "record")
	refuse("a missing field", "allow", ex(`{"field":"team_id","eq":{"ref":"$record.nothing"}}`), "nothing")
	refuse("a field of another kind", "allow", ex(`{"field":"active","eq":{"ref":"$record.title"}}`), "kind")
	refuse("a missing related field", "allow", ex(`{"field":"nothing","eq":{"ref":"$record.title"}}`), "nothing")
	refuse("in with a reference", "allow", ex(`{"field":"team_id","in":[{"ref":"$record.team_id"}]}`), "/where/in")
	refuse("a range with a reference", "allow", ex(`{"field":"team_id","gt":{"ref":"$record.team_id"}}`), "/where/gt")
}

func TestRecordsTheLimitsCountAReferenceAsOneCondition(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	ref := `{"field":"team_id","eq":{"ref":"$record.team_id"}}`
	table := func(i int, exists int) string { // a row of the one table
		var when []string
		when = append(when, `{"field":"$request.action","eq":"get"}`)
		for range exists {
			when = append(when, fmt.Sprintf(`{"exists":"seat","where":[%s]}`, ref))
		}
		return RowJSON(fmt.Sprintf("r%d", i), "allow", strings.Join(when, ","))
	}
	doc := func(rows ...string) error {
		return CheckOnly(cat, "note", TableJSON("", rows...))
	}
	if err := doc(table(0, 2), table(1, 2), table(2, 2), table(3, 2)); err != nil {
		t.Fatalf("8 exists: %v", err)
	}
}

func TestRecordsTheSameDocumentCompilesToTheSameRule(t *testing.T) {
	t.Parallel()
	cat, err := appOf([]z0.Interface{Note{}, Seat{}})
	if err != nil {
		t.Fatal(err)
	}
	d := Checked(t, cat, "note", TableJSON("", RowJSON("members", "allow", teamRow)))
	req := z0.Request{Resource: "note", Op: z0.OpList, Actor: "mona", Kind: z0.KindPerson}
	a, _, _ := decision.Compile(cat, cat.Resources["note"], d).Decide(req, decision.Credential{})
	b, _, _ := decision.Compile(cat, cat.Resources["note"], d).Decide(req, decision.Credential{})
	if !reflect.DeepEqual(a, b) {
		t.Fatal("two compiles of one document differ")
	}
}

// the relations instance: the related record is the one the record names (id = $record.<ref>), and a second condition holds the same value on both
func TestRecordsAnExistsMayNameTheRelatedRecordByTheReferenceOfTheRecord(t *testing.T) {
	t.Parallel()
	if c := decision.PlanOf(catalogue(t), "membership", []byte(TableJSON("",
		RowJSON("r", "allow", `{"field":"$request.action","eq":"get"},{"exists":"order","where":[{"field":"id","eq":{"ref":"$record.order_id"}},{"field":"id","eq":{"ref":"$record.order_id"}}]}`)))); len(HealthOf(c)) != 0 {
		t.Fatalf("the reference of the record: %v", HealthOf(c))
	}
}
