// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"fmt"
	"strings"
	"testing"
)

func TestInputOrderAtTheWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk, withOpenFlowRules("decision", "decision_version"))
		id := w.make("/decisions", `{"name":"prices"}`)
		var bad []string
		for i := range 21 {
			bad = append(bad, fmt.Sprintf(`{"name":"x%d","value":{"ref":"$input.x%d"}}`, i, i))
		}
		save := func(inputs string) map[string]any {
			code, res := w.call("POST", "/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","inputs":[`+inputs+`],"outputs":[{"name":"per","type":"decimal"}],"default":{"per":0},"rows":[{"key":"r","then":{"per":1}}]}}`)
			if code != 422 || res["code"] != "hook_refused" || res["id"] != nil {
				t.Fatalf("%d %+v", code, res)
			}
			return res
		}
		for _, n := range []int{1, 20, 21} {
			res := save(strings.Join(bad[:n], ","))
			faults, _ := res["errors"].([]any)
			if len(faults) != min(20, n) || res["errors_truncated"] != (n > 20) {
				t.Fatal(res)
			}
			for i, x := range faults {
				f := x.(map[string]any)
				if f["code"] != "input_cycle" || f["field"] != fmt.Sprintf("/table/inputs/%d/value/ref", i) {
					t.Fatal(f)
				}
			}
		}
	})
}
