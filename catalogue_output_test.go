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

// TestAnOutputSchemaIsWhatTheRouteAnswers: for every row of two resources and the batch, a request
// with a body the input schema accepts answers 2xx, and its body validates against the output schema (an empty body when there is none).
func TestAnOutputSchemaIsWhatTheRouteAnswers(t *testing.T) {
	t.Parallel()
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
		"patch_decision": `{"title":"p"}`, "patch_flow": `{"title":"p"}`,
	}
	// the runs, steps, waits, scans and tasks are written by the flow engine alone: no client makes the record an operation starts from
	engineWritten := []string{"flow_run", "flow_step", "flow_wait", "flow_scan", "flow_task"}
	// core's table of the approval requests grants get, list, create and cancel only: the generic writes of a request answer 403, by design
	refusedByTheSeed := []string{"update_approval_request", "patch_approval_request", "delete_approval_request", "restore_approval_request",
		"erase_approval_request", "erase_approval", "erase_decision", "erase_decision_version"} // the seed rows of core never name erase: closed by default
	table := `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`
	open := owned                                                // core's decision rows are the owner's, who is the actor of every request (tableOwner, below); the schema's rows for the rest
	ann := WithMiddleware(func(next http.Handler) http.Handler { // the hooks of the decision rows ask the rule for an actor; a person (core's table refuses an approval of any other kind)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: tableOwner, Kind: KindPerson})))
		})
	})
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
					return `{"decision_id":"` + post("/decisions", creating("decision")) + `","table":` + table + `}`
				case "flow":
					return fmt.Sprintf(`{"name":"f%d"}`, made)
				case "flow_version":
					return `{"flow_id":"` + post("/flows", creating("flow")) + `","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`
				case "approval_request": // a request to patch a decision
					return `{"operation":"patch_decision","record_id":"` + post("/decisions", creating("decision")) + `","input":{"title":"p"},"expires_at":"2099-01-01T00:00:00Z"}`
				case "approval":
					return `{"approval_request_id":"` + post("/approval_requests", creating("approval_request")) + `","verdict":"approve"}`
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
				if slices.Contains(engineWritten, op.Resource) || slices.Contains(refusedByTheSeed, op.ID) {
					continue
				}
				// a fresh record of the resource, brought to the state the operation starts from
				id, path, setup := "", op.Path, ""
				var deletedMatch []string // the If-Match of a restore or an erase: the version a delete makes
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
					if op.Name == "restore" || op.Name == "erase" {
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
				case "create_decision", "create_decision_version", "create_flow", "create_flow_version", "create_approval_request", "create_approval":
					body = creating(op.Resource)
				case "update_decision", "update_decision_version", "update_flow", "update_flow_version": // a PUT of what it was made with
					body = setup
				case "evaluate_decision": // a version of the decision, on what the body gives
					body = `{"version_id":"` + post("/decision_versions", `{"decision_id":"`+id+`","table":`+table+`}`) + `"}`
				case "activate_decision": // the parent's action names a version of it (RT98)
					body = `{"active_version_id":"` + post("/decision_versions", `{"decision_id":"`+id+`","table":`+table+`}`) + `"}`
				case "activate_flow":
					body = `{"active_version_id":"` + post("/flow_versions", `{"flow_id":"`+id+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`) + `"}`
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
