// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"strings"
	"testing"
)

// Guarded holds an open and a hidden kind of record: its table allows everything and denies a get or a list of a record not open.
type Guarded struct{ Schema }

func (Guarded) Fields() []Field { return []Field{String("kind").MaxLen(10), String("note").MaxLen(20)} }

// Unguarded is a resource with no table: it stays closed.
type Unguarded struct{ Schema }

func (Unguarded) Fields() []Field { return []Field{String("kind").MaxLen(10)} }

// guardedSeed is Guarded's table: the deny row of what ReadGuard hid, over an allow-all row.
var guardedSeed = []byte(`[{"name":"guardeds","resource":"guarded","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
	`"default":{"effect":"deny"},"rows":[` +
	`{"key":"hidden","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"kind","ne":"open"}]},"then":{"effect":"deny"}},` +
	`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}]`)

// TestAReadGuardNarrowsEveryRoadOfARead: a record a deny row hides is not read by a get, a list, a filter, the batch or MCP, though a row
// allows everything else, and a resource with no table stays closed.
func TestAReadGuardNarrowsEveryRoadOfARead(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string][]Option{"a table": {WithSeed(guardedSeed)}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, ts := postgresApp(t, []Interface{Guarded{}, Unguarded{}}, opts...)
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
			if code, _, _ = hdo(t, "GET", ts.URL+"/unguardeds", ""); name == "a table" && code != 403 {
				t.Errorf("a guard that allows opened a resource with no rule: %d", code)
			}
		})
	}
}
