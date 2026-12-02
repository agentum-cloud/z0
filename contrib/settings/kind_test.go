// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// Only a person confirms, by every route: a person does (200, applied); an agent (Via), an agent without Via, a service, an unknown
// kind (the zero value) and a verifier's system kind (lowered to unknown, never a person) are refused, under the module's Policy and under an app's own Policy that allows everyone (the Hook alone).
func TestOnlyAPersonConfirms(t *testing.T) {
	for name, schema := range map[string]z0.Interface{"module": settings.Setting{}, "own": Setting{}} {
		t.Run(name, func(t *testing.T) {
			h := newHIOf(t, schema)
			n := 0
			version := func(id string) int {
				t.Helper()
				r, _ := http.NewRequest("GET", h.url+"/settings/"+id, nil)
				r.Header.Set("Authorization", "Bearer ann")
				resp, err := http.DefaultClient.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				v, err := strconv.Atoi(strings.Trim(resp.Header.Get("ETag"), `W/"`))
				if err != nil {
					t.Fatalf("the version of %s: %q", id, resp.Header.Get("ETag"))
				}
				return v
			}
			mcpRun := func(tok, id, input string) bool {
				t.Helper()
				cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(),
					&mcp.StreamableClientTransport{Endpoint: h.url + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = cs.Close() }()
				var in map[string]any
				if err = json.Unmarshal([]byte(input), &in); err != nil {
					t.Fatal(err)
				}
				res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "run", Arguments: map[string]any{
					"href": "/settings/" + id, "control": "patch", "input": in, "version": version(id)}})
				return err == nil && !res.IsError
			}
			routes := map[string]func(tok, id, v string) bool{
				"rest": func(tok, id, v string) bool {
					c, _ := h.call(tok, "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"`+v+`"}`)
					return c == 200
				},
				"columns": func(tok, id, v string) bool { // the proposal columns rewritten in the same write
					c, _ := h.call(tok, "PATCH", "/settings/"+id, `{"proposal":"none","proposed_value":"`+v+`","proposed_by":"zed","proposers":"[\"zed\"]"}`)
					return c == 200
				},
				"batch": func(tok, id, v string) bool {
					n++
					bt := fmt.Sprintf(`{"operations":[{"resource":"settings","op":"patch","id":%q,"if_match":%d,"body":{"proposal":"none","proposed_value":"%s"}}]}`, id, version(id), v)
					code, body := do(t, h.url, tok, "POST", "/batch", bt, "Idempotency-Key", fmt.Sprintf("k-%s-%d", tok, n))
					if code == 400 {
						t.Fatalf("an invalid batch, not a refusal: %s", body)
					}
					return code == 200 && strings.Contains(body, `"results"`)
				},
				"mcp": func(tok, id, v string) bool {
					return mcpRun(tok, id, `{"proposal":"none","proposed_value":"`+v+`"}`)
				},
			}
			rid := str(h.must(201, "agent7", "POST", "/settings", `{"key":"shop.api.rate","value":"5"}`), "id") // proposed by an agent
			next := 5
			for _, route := range []string{"rest", "columns", "batch", "mcp"} {
				confirm := routes[route]
				v := strconv.Itoa(next)
				for _, tok := range []string{"agent7", "agent7id", "agentk", "viap", "svc", "unk", "sys"} {
					if confirm(tok, rid, v) {
						t.Fatalf("%s confirms by %s", tok, route)
					}
					if _, m := h.call("ann", "GET", "/settings/"+rid, ""); str(m, "proposal") != "set" {
						t.Fatalf("the proposal did not stay pending after %s by %s: %v", route, tok, m)
					}
				}
				if name == "own" && route == "rest" { // the Hook's refusal says the rule in words
					c, m := h.call("svc", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"`+v+`"}`)
					if c != 422 || !strings.Contains(fmt.Sprint(m), "only a person confirms a high-impact change") {
						t.Fatalf("the refusal of a service: %d %v", c, m)
					}
				}
				if !confirm("ann", rid, v) {
					t.Fatalf("a person does not confirm by %s", route)
				}
				h.waitProbe(v + " 5 false")
				next++
				h.must(200, "ann", "PATCH", "/settings/"+rid, `{"value":"`+strconv.Itoa(next)+`"}`) // the next proposal
			}
		})
	}
}
