// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// TestAnActionWithNoInputRefusesABody (18.30, D237): an action that declares no Input takes no member, so a body that names one is a 400
// unknown_field (as the same member sent to an action with an Input is), not ignored; no body and the empty object still work.
func TestAnActionWithNoInputRefusesABody(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "job", Plural: "jobs", Actions: []model.Action{{Name: "go", Field: "state", To: "done", From: []string{"new"}}},
		Fields: []model.Field{{Name: "s", Type: model.String, MaxLength: 5, Optional: true}, {Name: "state", Type: model.String, Enum: []string{"new", "done"}, Default: "new", Strict: true}}}
	h, err := Handler([]model.Resource{r}, testdb.NewStore(t, r))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		body string
		want int
	}{"no body": {"", 200}, "the empty object": {`{}`, 200}, "a field of the record": {`{"s":"z"}`, 400}, "a member that is no field": {`{"extra":1}`, 400}} {
		w := do(h, "POST", "/jobs", `{"s":"a"}`)
		var rec model.Record
		unmarshal(t, w.Body.Bytes(), &rec)
		got := call(h, "POST", "/jobs/"+rec["id"].(string)+"/go", c.body, map[string]string{"If-Match": `"1"`})
		if got.Code != c.want {
			t.Errorf("%s: %d %s, want %d", name, got.Code, got.Body, c.want)
		}
		if c.want == 400 {
			if codes := answered(got); len(codes) != 2 || codes[0] != "invalid_record" || codes[1] != "unknown_field" {
				t.Errorf("%s: the codes are %v, want invalid_record and unknown_field", name, codes)
			}
		}
	}
}
