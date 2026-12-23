// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// dryB is an id no test of this file creates.
const dryB = "22222222-2222-4222-8222-222222222222"

// dryRun: a batch with "dry_run": true answers what the real batch answers, keeps no record, no outbox row and no Idempotency-Key,
// whatever the Store, and also when the Store runs the batch twice (a serialization failure).
func dryRun(t *testing.T, s model.Store) {
	for _, st := range []struct {
		name, id string
		s        model.Store
	}{{"once", "11111111-1111-4111-8111-111111111111", s}, {"twice", "33333333-3333-4333-8333-333333333333", Rerun(s)}} {
		dryA := st.id
		t.Run(st.name, func(t *testing.T) {
			hit := 0
			h := apiMatch(t, st.s, model.OutboxHandler{Name: "n", Match: func(context.Context, model.Request) []string { hit++; return []string{"t"} }})
			ops := `{"resource":"orders","op":"create","body":{"id":"` + dryA + `","number":"D-` + st.name + `"}},
				{"resource":"orders","op":"patch","id":"` + dryA + `","if_match":1,"body":{"number":"E-` + st.name + `"}}`
			before := len(rowsOfHandler(t, s, "n"))
			dry := call(h, "POST", "/batch", `{"dry_run":true,"operations":[`+ops+`]}`)
			results, _ := dry.rec["results"].([]any)
			if dry.code != 200 || dry.rec["dry_run"] != true || len(results) != 2 {
				t.Fatalf("dry run: %d %s, want 200, dry_run true and two results", dry.code, dry.body)
			}
			last := results[1].(map[string]any)["record"].(map[string]any)
			if last["number"] != "E-"+st.name || last["id"] != dryA || last["version"] != float64(2) {
				t.Errorf("the answered record %v is not the patched one", last)
			}
			if g := call(h, "GET", "/orders/"+dryA, ""); g.code != 404 {
				t.Errorf("after a dry run a GET answers %d %s, want 404", g.code, g.body)
			}
			if rows := rowsOfHandler(t, s, "n"); len(rows) != before {
				t.Errorf("the dry run left %d outbox rows after %d, want none more", len(rows), before)
			}
			if hit == 0 { // the match ran inside the dry run, so a row was made and rolled back
				t.Error("the outbox match did not run in the dry run")
			}
			for _, key := range []string{"k-" + st.name, `"k-` + st.name + `"`} {
				if r := call(h, "POST", "/batch", `{"dry_run":true,"operations":[`+ops+`]}`, "Idempotency-Key", key); r.code != 400 || r.rec["code"] != "invalid_header" {
					t.Errorf("dry run with Idempotency-Key %s: %d %s, want 400 invalid_header", key, r.code, r.body)
				}
			}
			for _, bad := range []string{`"yes"`, `1`, `null`} {
				if r := call(h, "POST", "/batch", `{"dry_run":`+bad+`,"operations":[`+ops+`]}`); r.code != 400 || r.rec["code"] != "invalid_batch" {
					t.Errorf("dry_run %s: %d %s, want 400 invalid_batch", bad, r.code, r.body)
				}
			}
			if g := call(h, "GET", "/orders/"+dryA, ""); g.code != 404 {
				t.Errorf("after the refused dry runs a GET answers %d, want 404", g.code)
			}
			// false is a real batch (with a key, which a real batch may have), and the same body then succeeds with the ids it named
			real := call(h, "POST", "/batch", `{"dry_run":false,"operations":[`+ops+`]}`, "Idempotency-Key", "real-"+st.name)
			if _, has := real.rec["dry_run"]; real.code != 200 || has {
				t.Fatalf("dry_run false: %d %s, want the answer of a real batch", real.code, real.body)
			}
			if g := call(h, "GET", "/orders/"+dryA, ""); g.code != 200 || !strings.Contains(g.body, "E-"+st.name) {
				t.Errorf("the real batch kept %d %s", g.code, g.body)
			}
			if rows := rowsOfHandler(t, s, "n"); len(rows) != before+2 {
				t.Errorf("the real batch left %d outbox rows after %d, want 2 more", len(rows), before)
			}
			// a clash (the second create meets the sku of the first, in the same dry transaction) and a refusal answer what a real batch
			// answers, and keep nothing
			prod := `{"resource":"products","op":"create","body":{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"DRY-` + st.name + `"}}`
			clash := call(h, "POST", "/batch", `{"dry_run":true,"operations":[`+prod+`,`+prod+`]}`)
			if clash.code != http.StatusConflict || !strings.Contains(clash.body, "sku") {
				t.Errorf("a dry run of a unique clash: %d %s, want 409", clash.code, clash.body)
			}
			if l := call(h, "GET", "/products?limit=100", ""); l.code != 200 || strings.Contains(l.body, "DRY-") {
				t.Errorf("a refused dry run kept a product: %d %s", l.code, l.body)
			}
			gone := call(h, "POST", "/batch", `{"dry_run":true,"operations":[{"resource":"orders","op":"delete","id":"`+dryB+`","if_match":1}]}`)
			if gone.code != http.StatusNotFound {
				t.Errorf("a dry run of a delete of nothing: %d %s, want 404", gone.code, gone.body)
			}
		})
	}
}
