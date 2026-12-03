// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/settings"
)

// With no policy engine judging the moves, an app whose own rules admit everyone still cannot confirm or reject a high-impact change: a
// proposal is made, and stays one, whoever asks (a person, the proposer, an agent), by a patch, a batch or the named move.
func TestWithNoEngineNobodyConfirmsOrRejectsAProposal(t *testing.T) {
	h := newHIWith(t, settings.Setting{}, ungovernedOptions())
	id := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50"}`), "id")
	confirm, reject := `{"proposal":"none","proposed_value":"50"}`, `{"proposal":"rejected"}`
	for _, tok := range []string{"ann", "bob", "agent7", "agentk", "svc"} {
		for name, body := range map[string]string{"confirm": confirm, "reject": reject} {
			if c, m := h.call(tok, "PATCH", "/settings/"+id, body); c != 422 || str(m, "code") != "hook_refused" {
				t.Errorf("%s of %s by patch: %d %v, want the hook's refusal", name, tok, c, m)
			}
			if c, m := h.call(tok, "POST", "/settings/"+id+"/"+name, ""); c < 400 {
				t.Errorf("%s of %s by the named move: %d %v", name, tok, c, m)
			}
		}
	}
	for _, body := range []string{confirm, reject} { // the batch runs the same hook: no operation of it succeeds
		b := `{"operations":[{"resource":"settings","op":"patch","id":"` + id + `","if_match":1,"body":` + body + `}]}`
		if c, m := h.call("ann", "POST", "/batch", b); c < 400 || strings.Contains(fmtJSON(m), `"status":200`) {
			t.Errorf("batch %s: %d %v", body, c, m)
		}
	}
	_, m := h.call("ann", "GET", "/settings/"+id, "")
	if str(m, "proposal") != "set" || str(m, "status") != "inactive" || m["value"] != nil {
		t.Fatalf("a proposal was decided with no engine: %v", m)
	}
	if got := h.probe(); got != "10 5" {
		t.Fatalf("the setting changed: %s", got)
	}
	// a proposal is still made, replaced and, for a first one that nothing applied, deleted by the one who made it
	h.must(200, "bob", "PATCH", "/settings/"+id, `{"value":"60"}`)
	h.must(204, "ann", "DELETE", "/settings/"+id, "")
}

func fmtJSON(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }
