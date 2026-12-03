// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Guarded holds an open and a hidden kind of record: its ReadGuard shows only the open ones, whatever the rules allow.
type Guarded struct{ Schema }

func (Guarded) Fields() []Field { return []Field{String("kind").MaxLen(10), String("note").MaxLen(20)} }
func (Guarded) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}
func (Guarded) ReadGuard() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(Eq("kind", "open")), nil }
}

// Unguarded is a resource with a guard and no rule: the guard allows, and the resource stays closed.
type Unguarded struct{ Schema }

func (Unguarded) Fields() []Field { return []Field{String("kind").MaxLen(10)} }
func (Unguarded) ReadGuard() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

// TestAReadGuardNarrowsEveryRoadOfARead: whatever rule allows it (the Policy, or a source that allows everything), a record the guard hides
// is not read by a get, a list, a filter, the batch or MCP, and a guard opens nothing a rule closed.
func TestAReadGuardNarrowsEveryRoadOfARead(t *testing.T) {
	for name, opts := range map[string][]Option{"the Policy": nil, "an allow-all source": {withOpenRules()}} {
		t.Run(name, func(t *testing.T) {
			_, ts := memoryApp(t, []Interface{Guarded{}, Unguarded{}}, opts...)
			var ids [2]string
			for i, kind := range []string{"open", "hidden"} {
				code, _, body := hdo(t, "POST", ts.URL+"/guardeds", `{"kind":"`+kind+`","note":"`+kind+`-note"}`)
				var rec struct{ ID string }
				_ = json.Unmarshal([]byte(body), &rec)
				if code != 201 || rec.ID == "" {
					t.Fatalf("create %s: %d %s", kind, code, body)
				}
				ids[i] = rec.ID
			}
			if code, _, body := hdo(t, "GET", ts.URL+"/guardeds/"+ids[0], ""); code != 200 || !strings.Contains(body, "open-note") {
				t.Errorf("the guard hides an open record: %d %s", code, body)
			}
			seen := func(what string, code int, body string) {
				t.Helper()
				if strings.Contains(body, "hidden-note") {
					t.Errorf("%s: %d %s holds the hidden record", what, code, body)
				}
			}
			code, _, body := hdo(t, "GET", ts.URL+"/guardeds/"+ids[1], "")
			seen("get", code, body)
			if code != 404 && code != 403 {
				t.Errorf("get of a hidden record: %d", code)
			}
			for _, q := range []string{"", "?kind=hidden", "?sort=note", "?sort=-note&limit=5"} {
				code, _, body = hdo(t, "GET", ts.URL+"/guardeds"+q, "")
				seen("list"+q, code, body)
				if q == "" && (code != 200 || !strings.Contains(body, "open-note")) {
					t.Errorf("the list of open records: %d %s", code, body)
				}
			}
			ops := `{"operations":[{"resource":"guardeds","op":"get","id":"` + ids[1] + `"},{"resource":"guardeds","op":"list"}]}`
			code, _, body = hdo(t, "POST", ts.URL+"/batch", ops)
			seen("batch", code, body)
			cs := mcpSession(t, ts.URL+"/mcp")
			for _, href := range []string{"/guardeds", "/guardeds/" + ids[1], "/guardeds?kind=hidden"} {
				text, _ := tool(t, cs, "open", map[string]any{"href": href})
				seen("mcp open "+href, 0, text)
			}
			if code, _, _ = hdo(t, "GET", ts.URL+"/unguardeds", ""); name == "the Policy" && code != 403 { // an allow-all source rules it, as it says
				t.Errorf("a guard that allows opened a resource with no rule: %d", code)
			}
		})
	}
}
