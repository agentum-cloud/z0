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

// A version computed from the body alone (no reader) answers as before 18.12 (differential against d6cb7201): a row on a constant NULL, a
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
