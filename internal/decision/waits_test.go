// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// Where the word may not be given, the record is asked no question whose answer the caller may not know: the number of them, and with it the time
// of the refusal, is the same whatever a hidden field holds.
// Law: Controls.word_tells_nothing_new
func TestAWordThatMayNotBeGivenAsksTheSameWhateverAHiddenFieldHolds(t *testing.T) {
	t.Parallel()
	res := model.Resource{Name: "w", Plural: "ws", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "hold", Type: model.Bool}}}
	j := New([]model.Resource{res}, nil, Options{})
	table := func(shown string) json.RawMessage {
		return json.RawMessage(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"reads","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow","fields":` + shown + `}},` +
			`{"key":"writes","when":{"field":"$request.action","eq":"patch"},"then":{"effect":"allow"}},` +
			`{"key":"needs-a-vote","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.approval_request","eq":null}]},"then":{"effect":"deny"}},` +
			`{"key":"held","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"hold","eq":true}]},"then":{"effect":"deny"}}]}`)
	}
	asked := func(shown string, hold bool) (word bool, questions int) {
		t.Helper()
		rd := inForceReads{map[string]map[string]any{"d": {"id": "d-id", "name": "d", "resource": "w", "active_version_id": "v1"}}, map[string]map[string]any{"v1": {"id": "v1", "decision_id": "d-id", "table": table(shown)}}}
		rec := model.Record{"id": "1", "version": int64(1), "title": "a", "hold": hold}
		req := model.Request{Resource: "w", Op: model.OpPatch, Actor: "ana", Kind: "person", At: time.Now(), Old: rec, New: rec}
		on := model.HoldsOn(res, nil, rec)
		word, err := j.Waits("w")(t.Context(), rd, req, rec, "needs-a-vote", func(c model.Cond) (bool, error) { questions++; return on(c) })
		if err != nil {
			t.Fatal(err)
		}
		return word, questions
	}
	heldWord, held := asked(`["title"]`, true)
	freeWord, free := asked(`["title"]`, false)
	if heldWord || freeWord || held != free {
		t.Errorf("a hidden hold: the word %v after %d questions when it is set, %v after %d when it is not; want no word and as many", heldWord, held, freeWord, free)
	}
	if word, _ := asked(`["title","hold"]`, false); !word {
		t.Error("the hold is shown and not set: want the word")
	}
	if word, _ := asked(`["title","hold"]`, true); word {
		t.Error("the hold is shown and set: want no word")
	}
}
