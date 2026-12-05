// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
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
	}
	for _, pg := range []bool{false, true} {
		name := map[bool]string{false: "memory", true: "postgres"}[pg]
		t.Run(name, func(t *testing.T) {
			base := writerServer(t, pg, schemas...)
			call := func(method, path, body string, h ...string) (int, http.Header, string) {
				t.Helper()
				return hdo(t, method, base+path, body, h...)
			}
			// match is the If-Match of a record as it is now
			match := func(record string) []string {
				t.Helper()
				_, h, _ := call("GET", record, "")
				return []string{"If-Match", h.Get("ETag")}
			}
			for _, op := range ops {
				if coreResource(op.Resource) { // core's decision rows need a table and its edges: the decision tests cover them
					continue
				}
				// a fresh record of the resource, brought to the state the operation starts from
				id, path := "", op.Path
				var deletedMatch []string // the If-Match of a restore: the version a delete makes
				if op.Resource != "" {
					plural := strings.Split(op.Path, "/")[1]
					code, _, rec := call("POST", "/"+plural, bodies["create_"+op.Resource])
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
				if op.ID == "batch" {
					body = batch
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
		})
	}
}
