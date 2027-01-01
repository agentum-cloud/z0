// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

// flow makes a flow and gives its id.
func (s *shop) flow(name string) string {
	s.t.Helper()
	return s.want(201, shopOwner, "POST", "/flows", `{"name":"`+name+`"}`, 0)["id"].(string)
}

// TestWhatTheCatalogueOffersAFlowIsSaved: an operation that the catalogue says starts a flow, or is a step of one, is taken by the save, and each that it does not say so
// of is refused. So is every wait and action on one new record, of which the page makes a flow.
//
//testhygiene:serial newShop sets Z0_OWNER
func TestWhatTheCatalogueOffersAFlowIsSaved(t *testing.T) {
	s := newShop(t, "offered")
	flow := s.flow("offered")
	saved := func(definition string) (bool, string) {
		code, doc := s.do(shopOwner, "POST", "/flow_versions", `{"flow_id":"`+flow+`","definition":`+definition+`}`, 0)
		if code != 201 && code != 422 {
			t.Fatalf("%s: %d %v", definition, code, doc)
		}
		return code == 201, fmt.Sprint(doc["errors"])
	}
	type operation struct {
		ID, Name, Resource, Path, Op, Sets, To string
		Flow                                   []string
	}
	rows := func(query string) []operation {
		b, _ := json.Marshal(s.want(200, shopOwner, "GET", "/catalogue.json"+query, "", 0)["operations"])
		var out []operation
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	full, offered := rows(""), map[string]int{}
	compact := rows("?view=compact")
	if len(full) != len(compact) {
		t.Fatalf("%d rows, and %d in the compact view", len(full), len(compact))
	}
	for i, o := range full {
		if compact[i].ID != o.ID || !slices.Equal(compact[i].Flow, o.Flow) {
			t.Errorf("%s: %v, and in the compact view %s %v", o.ID, o.Flow, compact[i].ID, compact[i].Flow)
		}
		parameters := ""
		if strings.Contains(o.Path, "{id}") {
			parameters = `,"parameters":{"id":"11111111-1111-4111-8111-111111111111"}`
		}
		if o.Resource == "decision" && o.Name == "evaluate" {
			parameters = `,"parameters":{"id":"accounts"},"requestBody":{"record_id":"11111111-1111-4111-8111-111111111111","action":"get"}` // (a table that is there, by its name, and what one of a permission is asked)
		}
		for use, definition := range map[string]string{
			"start": `{"trigger":{"type":"` + o.Resource + "." + o.Name + `"},"steps":[{"stepId":"a","delay":"1h"}]}`,
			"step":  `{"steps":[{"stepId":"a","operationId":"` + o.ID + `"` + parameters + `}]}`,
		} {
			if is, why := saved(definition); is != slices.Contains(o.Flow, use) {
				t.Errorf("%s as a %s: saved %v %s, and the catalogue says %v", o.ID, use, is, why, o.Flow)
			}
			if slices.Contains(o.Flow, use) {
				offered[use]++
			}
		}
	}
	pairs := 0
	for _, start := range full {
		if start.Name != "create" || !slices.Contains(start.Flow, "start") {
			continue
		}
		for _, state := range full {
			for _, call := range full {
				if state.Resource != start.Resource || state.Sets == "" || state.To == "" || call.Resource != start.Resource || call.Op != "patch" || call.To == "" || !slices.Contains(call.Flow, "step") {
					continue
				}
				pairs++
				definition := `{"trigger":{"type":"` + start.Resource + `.create"},"steps":[{"stepId":"waiting","wait":{"record":{"resource":"` + start.Resource + `","id":"$input.id"},"until":{"field":"` + state.Sets + `","in":["` + state.To + `"]},"timeout":"20s"},"expect":["wait_timeout"]},` +
					`{"stepId":"on_timeout","when":{"field":"$steps.waiting.code","ne":null},"operationId":"` + call.ID + `","parameters":{"id":"$input.id"}}]}`
				if is, why := saved(definition); !is {
					t.Errorf("until %s, then %s: %s", state.ID, call.ID, why)
				}
			}
		}
	}
	if offered["start"] < 20 || offered["step"] < 20 || pairs < 10 {
		t.Errorf("only %v and %d pairs were tried", offered, pairs)
	}
}

// TestAnInvoiceCancelledByHandEndsTheWait: where the states that end a wait are all that the action does not start from, a record that reached one of them by hand ends its run
// without an incident and is not asked again; one that nobody touched is cancelled once, and not above the amount at which the line refuses that the step names.
//
//testhygiene:serial newShop sets Z0_OWNER
func TestAnInvoiceCancelledByHandEndsTheWait(t *testing.T) {
	s := newShop(t, "start")
	flow := s.flow("late")
	s.force("invoice", counting("", ownersRow, `{"key":"late","when":{"all":[{"field":"$actor.id","eq":"`+flow+`"},{"field":"$request.action","in":["get","list","cancel"]}]},"then":{"effect":"allow"}}`,
		`{"key":"large","when":{"all":[{"field":"$actor.id","eq":"`+flow+`"},{"field":"$request.action","eq":"cancel"},{"field":"amount","gt":1000}]},"then":{"effect":"deny"}}`))
	version := s.want(201, shopOwner, "POST", "/flow_versions", `{"flow_id":"`+flow+`","definition":{"trigger":{"type":"invoice.create"},"steps":[
		{"stepId":"waiting","wait":{"record":{"resource":"invoice","id":"$input.id"},"until":{"field":"status","in":["approved","cancelled"]},"timeout":"4s"},"expect":["wait_timeout"]},
		{"stepId":"on_timeout","when":{"field":"$steps.waiting.code","ne":null},"operationId":"cancel_invoice","parameters":{"id":"$input.id"},"expect":[{"row":"large"}]}]}}`, 0)
	s.want(200, shopOwner, "POST", "/flows/"+flow+"/activate", `{"active_version_id":"`+version["id"].(string)+`"}`, 1)
	invoice := func(step, amount string) string {
		t.Helper()
		id := s.want(201, shopOwner, "POST", "/invoices", `{"customer":"Florist","amount":"`+amount+`","issued":"2026-12-01"}`, 0)["id"].(string)
		if step != "" {
			s.want(200, shopOwner, "POST", "/invoices/"+id+"/"+step, "{}", 1)
		}
		return id
	}
	for _, one := range []struct {
		id, status string
		version    float64
	}{{invoice("cancel", "10.00"), "cancelled", 2}, {invoice("approve", "10.00"), "approved", 2}, {invoice("", "1000.00"), "cancelled", 2}, {invoice("", "1000.01"), "new", 1}} {
		var run map[string]any
		for end := time.Now().Add(pgtest.Patience); run == nil || run["status"] == "running"; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the run of %s has not ended: %v", one.id, run)
			}
			if items := s.want(200, shopOwner, "GET", "/flow_runs?record_id="+one.id, "", 0)["items"].([]any); len(items) == 1 {
				run = items[0].(map[string]any)
			}
		}
		now := s.want(200, shopOwner, "GET", "/invoices/"+one.id, "", 0)
		if run["status"] != "completed" || run["incident_code"] != nil || now["status"] != one.status || now["version"] != one.version {
			t.Errorf("the run is %v %v, and the invoice %v at version %v, want %s at %v", run["status"], run["incident_code"], now["status"], now["version"], one.status, one.version)
		}
	}
}
