// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package prop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/decision/apptest"
)

// allText allows every request: what is in force while a table is tried.
var allText = apptest.TableJSON("", apptest.RowJSON("all", "allow", ""))

// someText allows as much and shows two fields to nobody: what is in force in half the parts, where a trial has to answer without them or not at all.
var someText = apptest.TableJSON("", apptest.RowJSON("see", "allow", `{"field":"$request.action","in":["get","list"]}`, `"fields":["amount","owner","stage","label","rank","created_by","updated_by"]`),
	apptest.RowJSON("rest", "allow", `{"field":"$request.action","not_in":["get","list"]}`))

// A tried is one request, as a trial says it and as it is made.
type tried struct {
	tok, action string
	rec         map[string]any
	writers     []any
	send        map[string]any
	effect, row string
	status      int
	said        string
	approvable  bool
	fields      []string
	hidden      bool // the trial says that it would read what the caller is not shown
}

// A table that is tried says of a request what the request meets once the table is in force: 2,000 requests of persons, an agent, a service and a visitor on records with
// NULLs, by random tables, some of which count records, each asked first with evaluate and then made (in a batch that keeps nothing). The effect is one, and so is the row; what the subject would see
// is what a get of theirs shows; and where the refusal says that others can approve it, so does the trial. Where two
// fields are shown to nobody the trial has no value of them, and says so wherever that would make another answer.
// Law: Trial.trial_is_the_write
func TestATrialSaysWhatTheRequestMeets(t *testing.T) {
	t.Parallel()
	const parts, tables, each = 4, 20, 25
	for part := range parts {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(20261231, uint64(part)))
			w := apptest.NewPooledWorld(t)
			creators, bodies := apptest.RandomRecords(rng, 24)
			w.Seed(creators, bodies)
			w.Put("item", allText)
			for i := range 8 { // some records are past the step that starts from draft
				if code, out := w.Setup("ann", "POST", "/items/"+fmt.Sprint(w.Recs[i]["id"])+"/submit", `{}`, "If-Match", `"1"`); code != 200 && code != 204 {
					t.Fatalf("a submit: %d %s", code, out)
				}
				_, out := w.Call("ann", "GET", "/items/"+fmt.Sprint(w.Recs[i]["id"]), "")
				rec, d := map[string]any{}, json.NewDecoder(bytes.NewReader(out))
				d.UseNumber()
				if err := d.Decode(&rec); err != nil || rec["stage"] != "review" {
					t.Fatalf("a submitted item: %s", out)
				}
				w.Recs[i] = rec
			}
			var page struct{ Items []struct{ ID string } }
			if code, out := w.Call("ann", "GET", "/decisions?resource=item", ""); code != 200 || json.Unmarshal(out, &page) != nil || len(page.Items) != 1 {
				t.Fatalf("the decision of item: %d %s", code, out)
			}
			d, inForce := page.Items[0].ID, []string{allText, someText}[part%2]
			w.Put("item", inForce)
			seen := map[string]int{}
			for n := 0; n < tables; {
				rows := apptest.Render(apptest.RandomTable(rng))
				if rng.IntN(3) > 0 { // a request that is refused says so to whoever may get the record
					rows = strings.Replace(rows, `"rows":[`, `"rows":[{"key":"see","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}},`, 1)
				}
				switch rng.IntN(6) {
				case 0, 1: // one that counts what the subject made
					rows = strings.Replace(rows, `"rows":[`, `"inputs":[{"name":"mine","value":{"count":{"resource":"item","where":{"field":"created_by","eq":{"ref":"$actor.id"}}}}}],"rows":[`+
						fmt.Sprintf(`{"key":"many","when":{"field":"$input.mine","gte":%d},"then":{"effect":%q}},`, 3+rng.IntN(6), []string{"allow", "deny"}[rng.IntN(2)]), 1)
				case 2, 3: // one that asks for the vote of somebody else, in one of the three ways to write it
					steps := `{"field":"$request.action","in":["patch","submit","delete"]}`
					rows = strings.Replace(rows, `"rows":[`, `"inputs":[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"}]}}}}],"rows":[`+[]string{
						`{"key":"voted","when":{"all":[` + steps + `,{"field":"$input.votes","gte":1}]},"then":{"effect":"allow"}},`,
						`{"key":"few","when":{"all":[` + steps + `,{"field":"$input.votes","lt":1}]},"then":{"effect":"deny"}},{"key":"else","then":{"effect":"allow"}},`,
						`{"key":"none","when":{"all":[` + steps + `,{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}},{"key":"else","then":{"effect":"allow"}},`,
					}[rng.IntN(3)], 1)
				case 4: // one on who wrote the record, with no word of the step: it is NULL to a get
					rows = strings.Replace(rows, `"rows":[`, fmt.Sprintf(`"rows":[{"key":"wrote","when":{"field":"$request.writers","has":{"ref":"$actor.id"}},"then":{"effect":%q}},`, []string{"allow", "deny"}[rng.IntN(2)]), 1)
				}
				if apptest.CheckOnly(w.Cat, "item", rows) != nil || decision.PlanOf(w.Cat, "item", []byte(rows)).Closed != "" {
					continue
				}
				n++
				var v struct{ ID string }
				if code, out := w.Setup("ann", "POST", "/decision_versions", `{"decision_id":"`+d+`","table":`+rows+`}`); code != 201 || json.Unmarshal(out, &v) != nil {
					t.Fatalf("a save: %d %s\n%s", code, out, rows)
				}
				cases, read := make([]*tried, each), map[string][]string{} // the facts that the table reads for an action
				for i := range cases {
					cases[i] = draw(rng, w.Recs)
					if part%2 == 1 && cases[i].tok != "" && rng.IntN(2) == 0 { // whose trial is of a stored record
						cases[i].tok = "ann"
					}
					ask(t, w, d, v.ID, cases[i], read)
				}
				w.Put("item", rows)
				for _, c := range cases {
					seen[sent(t, w, c, rows)]++
					if c.approvable {
						seen["approvable"]++
					}
				}
				w.Put("item", inForce)
			}
			t.Log(seen)
			if seen["approvable"] == 0 {
				t.Errorf("nothing waits for others: %v", seen)
			}
			for _, much := range append([]string{"allow", "deny", "undetermined", "state"}, []string{"hidden"}[:part%2]...) {
				if seen[much] < 3 {
					t.Errorf("the draw is too thin: %v", seen)
				}
			}
		})
	}
}

// draw is a request on one of the records.
func draw(rng *rand.Rand, recs []map[string]any) *tried {
	i := rng.IntN(len(recs))
	c := &tried{tok: []string{"ann", "bob", "cat", "bot", "svc", ""}[rng.IntN(6)], action: []string{"get", "create", "update", "patch", "patch", "submit", "submit", "delete"}[rng.IntN(8)], rec: recs[i]}
	c.writers = []any{c.rec["created_by"]}
	if by := c.rec["updated_by"]; by != c.rec["created_by"] {
		c.writers = append(c.writers, by)
	}
	if c.tok == "" { // a visitor writes nothing here
		c.action = "get"
	}
	field := func() (string, any) {
		switch rng.IntN(6) {
		case 0:
			return "status", []any{"new", "open", "closed", nil}[rng.IntN(4)]
		case 1:
			return "amount", []any{rng.IntN(12), nil}[rng.IntN(2)]
		case 2:
			return "flag", rng.IntN(2) == 0
		case 3:
			return "owner", []any{"ann", "bob", nil}[rng.IntN(3)]
		case 4:
			return "stage", []any{"draft", "review"}[rng.IntN(2)]
		}
		return "label", fmt.Sprint("r", rng.IntN(24))
	}
	if slices.Contains([]string{"create", "update", "patch"}, c.action) {
		c.send = map[string]any{}
		for range 1 + rng.IntN(3) {
			name, v := field()
			c.send[name] = v
		}
	}
	return c
}

// ask tries the request by the version v of the decision d: what the answer says is missing is said, as it is in fact.
func ask(t *testing.T, w *apptest.World, d, v string, c *tried, read map[string][]string) {
	t.Helper()
	fact := map[string]any{"$actor.id": nil, "$actor.via": []any{}, "$actor.owner": c.tok == "ann", "$request.kind": "unknown", "$request.anonymous": c.tok == "", "$request.writers": c.writers}
	if c.tok != "" {
		fact["$actor.id"], fact["$request.kind"] = c.tok, string(kinds[c.tok])
	}
	facts := map[string]any{"$actor.id": fact["$actor.id"]}
	asks := fmt.Sprint(c.action, c.send["stage"] == "review") // a patch that may be a step is asked by the rows of the step too
	for _, name := range read[asks] {
		facts[name] = fact[name]
	}
	body := map[string]any{"version_id": v, "action": c.action, "facts": facts}
	switch {
	case c.action == "create":
	case c.tok == "ann" || c.tok == "":
		body["record_id"] = c.rec["id"]
	default: // nobody has a record in this application, so somebody else is tried on a record made up: this one, field by field
		full := map[string]any{"status": nil, "amount": nil, "flag": nil, "owner": nil, "label": nil, "created_by": nil, "updated_by": nil}
		for k, x := range c.rec {
			full[k] = x
		}
		body["record"] = full
	}
	if c.send != nil {
		body["new"] = c.send
	}
	for range 2 {
		b, _ := json.Marshal(body)
		code, out := w.Call("ann", "POST", "/decisions/"+d+"/evaluate", string(b))
		var got struct {
			Code, Effect, Row string
			State             any
			Approvable        bool
			Fields            []string
			Errors            []struct{ Field, Code string }
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%s: %d %s", b, code, out)
		}
		missing := false
		for _, e := range got.Errors {
			if name, isFact := strings.CutPrefix(e.Field, "/facts/"); isFact && e.Code == "required" {
				facts[name], missing = fact[name], true
				read[asks] = append(read[asks], name)
			}
		}
		if missing {
			continue
		}
		c.hidden, c.approvable, c.fields = got.Code == "not_shown", got.Approvable, got.Fields
		c.status, c.effect, c.row, c.said = code, got.Effect, got.Row, fmt.Sprintf("%s\n%s", b, out)
		if got.State != nil {
			c.effect += " state"
		}
		if len(got.Fields) == 0 {
			c.effect += " unseen"
		}
		return
	}
	t.Fatalf("the answer asks twice for what is said: %v", body)
}

// sent makes the request, with nothing kept, and compares.
func sent(t *testing.T, w *apptest.World, c *tried, table string) string {
	t.Helper()
	if c.hidden {
		return "hidden"
	}
	op := map[string]any{"resource": "items", "op": c.action}
	if c.action != "create" {
		op["id"] = c.rec["id"]
	}
	if !slices.Contains([]string{"create", "get"}, c.action) {
		op["if_match"] = json.Number(fmt.Sprint(c.rec["version"]))
	}
	if c.send != nil {
		op["body"] = c.send
	}
	b, _ := json.Marshal(map[string]any{"dry_run": true, "operations": []any{op}})
	method, path := "POST", "/batch"
	if c.action == "get" {
		method, path, b = "GET", "/items/"+fmt.Sprint(c.rec["id"]), nil
	}
	code, out := w.Call(c.tok, method, path, string(b))
	var got struct {
		Code, Row  string
		Approvable bool
	}
	_ = json.Unmarshal(out, &got)
	if got.Approvable && !c.approvable && c.rec["stage"] == "draft" {
		t.Fatalf("%s of %q waits for others: %s\n%s\nby %s", c.action, c.tok, out, c.said, table)
	}
	if c.status == 200 && c.action != "create" {
		var rec map[string]any
		if code, out := w.Call(c.tok, "GET", "/items/"+fmt.Sprint(c.rec["id"]), ""); code != 200 || json.Unmarshal(out, &rec) != nil {
			rec = nil
		}
		for _, name := range []string{"created_by", "updated_by", "amount", "flag", "label", "owner", "rank", "stage", "status"} {
			if _, shows := rec[name]; c.rec[name] != nil && shows != slices.Contains(c.fields, name) { // (an empty one is in no answer)
				t.Fatalf("%q would see %v, and a get has %v: %s\nby %s", c.tok, c.fields, rec, c.said, table)
			}
		}
	}

	stuck := c.action == "submit" && c.rec["stage"] != "draft" // the write is no step at all: that is said beside what the rows say of the step that was named
	if c.status == 200 && stuck != strings.Contains(c.effect, "state") {
		t.Fatalf("%s from %v: %s", c.action, c.rec["stage"], c.said)
	}
	if stuck {
		if code < 300 {
			t.Fatalf("%s from a state that it does not start from: %d %s\n%s", c.action, code, out, c.said)
		}
		return "state"
	}
	has := func(s string) bool { return strings.Contains(c.effect, s) }
	kind, ok := "", false
	switch {
	case code < 300:
		kind, ok = "allow", c.status == 200 && has("allow")
	case code == 403 && (got.Code == "undetermined" || got.Row == "few" && c.status == 422): // (no vote is stored here, so the request counts none; the trial reads no vote and has no number)
		kind, ok = "undetermined", c.status == 422 && c.row == got.Row
	case code == 403:
		kind, ok = "deny", c.status == 200 && has("deny") && c.row == got.Row
	case code == 401:
		kind, ok = "visitor", c.status != 200 || has("deny")
	case code == 404: // the record is not shown to the subject, and the refusal hides behind that
		kind, ok = "unseen", c.status != 200 || has("deny") && has("unseen")
	case code == 400:
		kind, ok = "bad", c.status == 400
	}
	if !ok {
		t.Fatalf("%s of %q: the request answers %d %s\nthe trial, sent and answered %d:\n%s\nby %s", c.action, c.tok, code, out, c.status, c.said, table)
	}
	return kind
}
