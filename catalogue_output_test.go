// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestAnOutputSchemaIsWhatTheRouteAnswers: for every row of two resources and the batch, on the memory store and on PostgreSQL, a request
// with a body the input schema accepts answers 2xx, and its body validates against the output schema (an empty body when there is none).
func TestAnOutputSchemaIsWhatTheRouteAnswers(t *testing.T) {
	// Purchase has a rule, which would close every other resource of the service: one service for each
	for _, c := range []struct {
		schema Interface
		batch  string
	}{
		{Purchase{}, `{"operations":[{"resource":"purchases","op":"create","body":{"status":"new","note":"b"}}]}`},
		{Docket{}, `{"operations":[{"resource":"dockets","op":"create","body":{"state":"open","title":"b"}}]}`},
	} {
		t.Run(c.batch[:30], func(t *testing.T) { answersItsOutputSchema(t, c.schema, c.batch) })
	}
}

func answersItsOutputSchema(t *testing.T, schema Interface, batch string) {
	schemas := []Interface{schema}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{
		"create_purchase": `{"status":"new","note":"n"}`, "update_purchase": `{"status":"new","note":"m"}`, "patch_purchase": `{"note":"p"}`,
		"cancel_purchase": `{"cancel_reason":"late"}`, "reopen_purchase": `{"status":"paid"}`,
		"create_docket": `{"state":"open","title":"t"}`, "update_docket": `{"state":"open","title":"u"}`, "patch_docket": `{"title":"p"}`,
		"patch_decision": `{"title":"p"}`, "patch_decision_version": `{"reason":"p"}`, "patch_flow": `{"title":"p"}`, "patch_flow_version": `{"definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`,
	}
	// the hooks of core's decision rows refuse these whatever the rule says: an approval never changes and a withdrawn one is not
	// restored, a version is retired only by the activation of another
	refused := []string{"update_decision_approval", "patch_decision_approval", "restore_decision_approval", "retire_decision_version", "retire_flow_version"}
	// the runs, steps and waits are written by the flow engine alone: no client makes the record an operation starts from
	engineWritten := []string{"flow_run", "flow_step", "flow_wait"}
	table := `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`
	open := WithDecisionTables([]string{"ann"})                  // core's decision rows are the owner's, who is the actor of every request (ann, below); the schema's rows for the rest
	ann := WithMiddleware(func(next http.Handler) http.Handler { // the hooks of the decision rows ask the rule for an actor; a person (core's table refuses an approval of any other kind)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindPerson})))
		})
	})
	onBothStores(t, func(t *testing.T, mk appMaker) {
		{
			_, ts := mk(t, schemas, open, ann, withOpenFlowRules("flow", "flow_version"))
			base := ts.URL
			call := func(method, path, body string, h ...string) (int, http.Header, string) {
				t.Helper()
				return hdo(t, method, base+path, body, h...)
			}
			post := func(path, body string) string {
				t.Helper()
				code, _, rec := call("POST", path, body)
				var r struct{ ID string }
				if err := json.Unmarshal([]byte(rec), &r); code != 201 || err != nil {
					t.Fatalf("POST %s %s: %d %s", path, body, code, rec)
				}
				return r.ID
			}
			// creating is the body that creates a record of res; for core's, the records it names are made first
			made := 0
			var creating func(res string) string
			creating = func(res string) string {
				made++
				switch res {
				case "decision":
					return fmt.Sprintf(`{"name":"d%d"}`, made)
				case "decision_version":
					return `{"decision_id":"` + post("/decisions", creating("decision")) + `","status":"draft","table":` + table + `}`
				case "decision_approval":
					return `{"decision_version_id":"` + post("/decision_versions", creating("decision_version")) + `","record_version":1}`
				case "flow":
					return fmt.Sprintf(`{"name":"f%d"}`, made)
				case "flow_version":
					return `{"flow_id":"` + post("/flows", creating("flow")) + `","status":"draft","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`
				}
				return bodies["create_"+res]
			}
			// match is the If-Match of a record as it is now
			match := func(record string) []string {
				t.Helper()
				_, h, _ := call("GET", record, "")
				return []string{"If-Match", h.Get("ETag")}
			}
			for _, op := range ops {
				if slices.Contains(refused, op.ID) || slices.Contains(engineWritten, op.Resource) {
					continue
				}
				// a fresh record of the resource, brought to the state the operation starts from
				id, path, setup := "", op.Path, ""
				var deletedMatch []string // the If-Match of a restore: the version a delete makes
				if op.Resource != "" {
					plural := strings.Split(op.Path, "/")[1]
					setup = creating(op.Resource)
					code, _, rec := call("POST", "/"+plural, setup)
					var r struct{ ID string }
					if err := json.Unmarshal([]byte(rec), &r); code != 201 || err != nil {
						t.Fatalf("%s: setting up: %d %s", op.ID, code, rec)
					}
					id = r.ID
					path = strings.ReplaceAll(op.Path, "{id}", id)
					if op.ID == "ship_purchase" {
						if c, _, b := call("POST", "/"+plural+"/"+id+"/pay", "", match("/"+plural+"/"+id)...); c != 200 {
							t.Fatalf("%s: preparing: %d %s", op.ID, c, b)
						}
					}
					if op.Name == "restore" {
						c, _, b := call("DELETE", "/"+plural+"/"+id, "", match("/"+plural+"/"+id)...)
						if c != 204 {
							t.Fatalf("%s: preparing: %d %s", op.ID, c, b)
						}
						deletedMatch = []string{"If-Match", `"2"`} // the delete made version 2
					}
				}
				body := bodies[op.ID]
				switch op.ID {
				case "batch":
					body = batch
				case "create_decision", "create_decision_version", "create_decision_approval", "create_flow", "create_flow_version":
					body = creating(op.Resource)
				case "update_decision", "update_decision_version", "update_flow", "update_flow_version": // a PUT of what it was made with
					body = setup
				case "evaluate_decision": // a version of the decision, on what the body gives
					body = `{"version_id":"` + post("/decision_versions", `{"decision_id":"`+id+`","status":"draft","table":`+table+`}`) + `"}`
				}
				if body != "" && !validates(t, op.InputSchema, body) {
					t.Errorf("%s: the input schema refuses the body %s", op.ID, body)
				}
				var hdr []string
				if op.IfMatch && id != "" {
					hdr = append(hdr, deletedMatch...)
					if deletedMatch == nil {
						hdr = append(hdr, match("/"+strings.Split(op.Path, "/")[1]+"/"+id)...)
					}
				}
				if body != "" && op.Method == "PATCH" {
					hdr = append(hdr, "Content-Type", "application/merge-patch+json")
				}
				code, _, answer := call(op.Method, path, body, hdr...)
				if code < 200 || code > 299 {
					t.Errorf("%s: %d %.200s", op.ID, code, answer)
					continue
				}
				switch {
				case op.OutputSchema == nil && answer != "":
					t.Errorf("%s: no output schema, but the answer is %.100s", op.ID, answer)
				case op.OutputSchema != nil && !validates(t, op.OutputSchema, answer):
					t.Errorf("%s: the answer does not validate against the output schema: %.300s", op.ID, answer)
				}
			}
		}
	})
}
