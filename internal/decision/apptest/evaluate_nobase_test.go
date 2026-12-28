// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// A version computed from the body alone (no reader) answers as a saved one does: a row on a constant NULL, a
// body with no record, a decimal given as its string, and a list with a NULL member.
func TestEvaluateDraftAnswersAsBefore(t *testing.T) {
	t.Parallel()
	schemas, opts, err := decisions([]z0.Interface{Refund{}, RefundApproval{}, Folder{}})
	if err != nil {
		t.Fatal(err)
	}
	app, j, err := assemble(schemas, append(opts, pgFor(t, schemas, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	const id = "11111111-1111-4111-8111-111111111111"
	const other = "22222222-2222-4222-8222-222222222222"
	mine := `{"field":"refund_id","eq":{"ref":"$record.id"}}`
	inputs := `[{"name":"total","value":{"sum":{"resource":"refund_approval","field":"refund_version","where":` + mine + `}}},
		{"name":"vers","value":{"values":{"resource":"refund_approval","field":"refund_id","where":{"field":"refund_version","gt":0}}}}]`
	allowF := func(key, when, fields string) string {
		return `{"key":"` + key + `","when":` + when + `,"then":{"effect":"allow","fields":[` + fields + `]}}`
	}
	tables := map[string]string{
		"nullAllow": permTable("", allowF("r1", `{"field":"amount","lte":500}`, `"amount"`)+","+allowF("r2", `{"field":"status","eq":"approved"}`, `"status"`)),
		"token":     permTable("", row("tok", "allow", `{"field":"$request.token","eq":"session"}`)),
		"sum":       permTable(inputs, row("sum", "allow", `{"field":"$input.total","gt":10}`)),
		"vers":      permTable(inputs, row("vals", "allow", `{"field":"id","in":{"ref":"$input.vers"}}`)),
	}
	rec := `"record":{"id":"` + id + `","amount":100}`
	for _, c := range []struct {
		name, table, body, effect, row string
		status                         int
		detail                         string // a part of the detail the answer carries
	}{
		{"a NULL allow row alone gives a changed field", "nullAllow", `{"version_id":"v1","action":"patch",` + rec + `,"old":{"amount":50,"status":"pending"},"new":{"amount":100,"status":"approved"}}`, "deny", "default", 200, ""},
		{"a body with no record", "token", `{"version_id":"v1","action":"get"}`, "", "tok", 422, ""},
		{"a decimal given as its string", "sum", `{"version_id":"v1","action":"get",` + rec + `,"inputs":{"total":"12.50","vers":[]}}`, "allow", "sum", 200, ""},
		{"a decimal given as a number", "sum", `{"version_id":"v1","action":"get",` + rec + `,"inputs":{"total":12.5,"vers":[]}}`, "allow", "sum", 200, ""},
		{"a list with a NULL member and a hit", "vers", `{"version_id":"v1","action":"get",` + rec + `,"inputs":{"total":1,"vers":["` + id + `",null]}}`, "", "", 400, ""},
		{"a list with a NULL member", "vers", `{"version_id":"v1","action":"get",` + rec + `,"inputs":{"total":1,"vers":["` + other + `",null]}}`, "", "", 400, ""},
		{"a member that is no id names the input", "vers", `{"version_id":"v1","action":"get",` + rec + `,"inputs":{"total":1,"vers":["not-an-id"]}}`, "", "", 400, "$input.vers"},
	} {
		var doc any
		if err := json.Unmarshal([]byte(tables[c.table]), &doc); err != nil {
			t.Fatal(c.name, err)
		}
		rd := onlyTables{t, map[string]any{"id": "d1", "name": "refunds", "resource": "refund"},
			map[string]any{"id": "v1", "decision_id": "d1", "status": "draft", "table": doc}}
		var body decision.EvaluateBody
		d := json.NewDecoder(strings.NewReader(c.body))
		d.UseNumber()
		if err := d.Decode(&body); err != nil {
			t.Fatal(c.name, err)
		}
		status, got, err := j.Evaluate(context.Background(), rd, z0.Request{Actor: "ann", At: time.Now()}, "d1", body)
		if err != nil {
			t.Fatal(c.name, err)
		}
		effect, _ := got["effect"].(string)
		r, _ := got["row"].(string)
		if detail, _ := got["detail"].(string); status != c.status || effect != c.effect || r != c.row || !strings.Contains(detail, c.detail) {
			t.Errorf("%s: %d %v, want %d %q %q, a detail with %q", c.name, status, got, c.status, c.effect, c.row, c.detail)
		}
	}
}

// A list that the body gives in the place of the input is read as the input is, who wrote a record beside ids and an id beside who wrote: an id in
// capitals names the same person, a name nobody, and the nil UUID of a body no name.
// Law: Intersects.given_list_same
func TestEvaluateReadsAGivenListAsTheInputItStandsFor(t *testing.T) {
	t.Parallel()
	schemas, opts, err := decisions(listSchemas())
	if err != nil {
		t.Fatal(err)
	}
	app, j, err := assemble(schemas, append(opts, pgFor(t, schemas, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	const (
		inputs = `[{"name":"people","value":{"values":{"resource":"share","field":"folder_id"}}},{"name":"makers","value":{"values":{"resource":"share","field":"created_by"}}}]`
		id     = "11111111-1111-4111-8111-111111111111"
		ana    = "6b1a0f0e-0000-4000-8000-00000000000a"
		other  = "22222222-2222-4222-8222-22222222222b"
		nobody = "00000000-0000-0000-0000-000000000000"
	)
	capitals := strings.ToUpper(ana)
	for _, c := range []struct{ name, field, list, value, given, in, notIn string }{
		{"a member", "created_by", "people", `"` + ana + `"`, `"` + other + `","` + ana + `"`, "allow", "deny"},
		{"a member in capitals", "created_by", "people", `"` + capitals + `"`, `"` + ana + `"`, "allow", "deny"},
		{"a member of a list in capitals", "created_by", "people", `"` + ana + `"`, `"` + capitals + `"`, "allow", "deny"},
		{"a stranger", "created_by", "people", `"` + other + `"`, `"` + ana + `"`, "deny", "allow"},
		{"a name", "created_by", "people", `"auth0|x"`, `"` + ana + `"`, "deny", "allow"},
		{"of nobody", "created_by", "people", `"` + ana + `"`, "", "deny", "allow"},
		{"nobody's name", "created_by", "people", `null`, `"` + ana + `"`, "", ""},
		{"nobody's name, of nobody", "created_by", "people", `null`, "", "deny", "allow"},
		{"an edge", "folder_id", "makers", `"` + ana + `"`, `"auth0|x","` + ana + `"`, "allow", "deny"},
		{"an edge, the maker in capitals", "folder_id", "makers", `"` + ana + `"`, `"auth0|x","` + capitals + `"`, "allow", "deny"},
		{"an edge among names", "folder_id", "makers", `"` + ana + `"`, `"auth0|x"`, "deny", "allow"},
		{"the nil UUID among names", "folder_id", "makers", `"` + nobody + `"`, `"auth0|x"`, "deny", "allow"},
		{"an edge of nobody", "folder_id", "makers", `"` + ana + `"`, "", "deny", "allow"},
		{"no edge", "folder_id", "makers", `null`, `"auth0|x"`, "", ""},
	} {
		for op, want := range map[string]string{"in": c.in, "not_in": c.notIn} {
			for _, field := range []string{c.field, "$old." + c.field} {
				var doc any
				if err := json.Unmarshal([]byte(permTable(inputs, row("r", "allow", `{"field":"`+field+`","`+op+`":{"ref":"$input.`+c.list+`"}}`))), &doc); err != nil {
					t.Fatal(err)
				}
				rd := onlyTables{t, map[string]any{"id": "d1", "name": "papers", "resource": "paper"}, map[string]any{"id": "v1", "decision_id": "d1", "status": "draft", "table": doc}}
				given := map[string]string{"people": "", "makers": ""}
				given[c.list] = c.given
				rec := `{"id":"` + id + `","` + c.field + `":` + c.value + `}`
				var body decision.EvaluateBody
				if err := json.Unmarshal([]byte(`{"version_id":"v1","action":"delete","record":`+rec+`,"old":`+rec+`,"inputs":{"people":[`+given["people"]+`],"makers":[`+given["makers"]+`]}}`), &body); err != nil {
					t.Fatal(err)
				}
				status, got, err := j.Evaluate(context.Background(), rd, z0.Request{Actor: "ann", At: time.Now()}, "d1", body)
				if err != nil {
					t.Fatal(err)
				}
				effect, _ := got["effect"].(string)
				if wantStatus := map[bool]int{true: 422, false: 200}[want == ""]; status != wantStatus || effect != want {
					t.Errorf("%s, %s %s: %d %v, want %d %q", c.name, field, op, status, got, wantStatus, want)
				}
			}
		}
	}
}
