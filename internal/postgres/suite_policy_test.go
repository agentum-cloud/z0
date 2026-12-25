// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"net/url"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// RunPolicyAPI runs the tests of a policy, a hook and an Immutable field that go through the API over the Store that mk returns.
func RunPolicyAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	t.Run("PagesUnderAFilter", func(t *testing.T) { policyPages(t, mk) })
	t.Run("RangeAndOwnerScopes", func(t *testing.T) { policyRanges(t, mk) })
	t.Run("Vocabulary", func(t *testing.T) { policyVocabulary(t, mk) })
	t.Run("InOwnerScope", func(t *testing.T) { policyOwnerIn(t, mk) })
	t.Run("ScopeTree", func(t *testing.T) { runPolicyTreeAPI(t, mk) })
	t.Run("Hook", func(t *testing.T) { runHookAPI(t, mk) })
	t.Run("Immutable", func(t *testing.T) { runImmutableAPI(t, mk) })
	t.Run("Replay", func(t *testing.T) { runReplayAPI(t, mk) })
	t.Run("ReplayKeys", func(t *testing.T) { runReplayKeys(t, mk) })
	t.Run("NoPartialList", func(t *testing.T) { runNoPartialList(t, mk) })
	t.Run("Expand", func(t *testing.T) { runExpandAPI(t, mk) })
	t.Run("InsufficientScope", func(t *testing.T) { runInsufficientScopeAPI(t, mk) })
	t.Run("Anonymous", func(t *testing.T) { runAnonymousAPI(t, mk) })
	t.Run("Probe", func(t *testing.T) { runProbeAPI(t, mk) })
	t.Run("ProbeAgrees", func(t *testing.T) { runProbeAgrees(t, mk) })
	t.Run("ProbeMemo", func(t *testing.T) { runProbeMemo(t, mk) })
	t.Run("ProbeExists", func(t *testing.T) { runProbeExists(t, mk) })
	t.Run("ProbeCut", func(t *testing.T) { runProbeCut(t, mk) })
	t.Run("ProbeSecret", func(t *testing.T) { runProbeSecret(t, mk) })
	t.Run("GrantCondition", func(t *testing.T) { runGrantConditionAPI(t, mk) })
}

// policyPages: a list under a rule with a filter goes past its first page, to the last, and a cursor made for the scope of one
// actor is no cursor for another.
func policyPages(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	page := model.Resource{Name: "page", Plural: "pages", Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 50, Optional: true},
		{Name: "owner", Type: model.String, MaxLength: 20, Filter: true},
	}, Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
		if req.Actor == "" {
			return model.Deny(), nil
		}
		return model.Allow(model.CondEq("owner", req.Actor)), nil
	}}
	rs := model.Link([]model.Resource{page})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	alice, bob := as(h, "alice"), as(h, "bob")
	for range 5 {
		mustCreate(t, alice, "pages", `{"title":"a","owner":"alice"}`)
	}
	mustCreate(t, bob, "pages", `{"title":"b","owner":"bob"}`)

	path, seen, sizes, firstNext := "/pages?limit=2", map[any]bool{}, []int{}, ""
	for path != "" {
		r := call(alice, "GET", path, "")
		if r.code != 200 {
			t.Fatalf("GET %s: %d %s", path, r.code, r.body)
		}
		items := anyItems(r.rec)
		sizes = append(sizes, len(items))
		for _, it := range items {
			if it["owner"] != "alice" || seen[it["id"]] {
				t.Errorf("a page outside the scope or seen twice: %v", it)
			}
			seen[it["id"]] = true
		}
		path = ""
		if next, _ := r.rec["next"].(string); next != "" {
			path = "/pages?limit=2&cursor=" + url.QueryEscape(next)
			if firstNext == "" {
				firstNext = next
			}
		}
		if len(sizes) > 5 {
			t.Fatal("the pages do not end")
		}
	}
	if len(seen) != 5 || len(sizes) != 3 || sizes[2] != 1 {
		t.Errorf("alice's pages: %d seen in pages of %v, want 5 in 2, 2, 1", len(seen), sizes)
	}
	if r := call(bob, "GET", "/pages?limit=2&cursor="+url.QueryEscape(firstNext), ""); r.code != 400 {
		t.Errorf("the cursor of alice used by bob: %d %s, want 400", r.code, r.body)
	}
}
