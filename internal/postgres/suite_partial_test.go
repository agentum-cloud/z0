// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// runNoPartialList: a rule never decides on a list that a store cut short at model.PageBytes. The rule allows an actor unless
// a block record of the actor says "ban", and the ban is the newest record, after enough big ones to take the list over the cap:
// a store that stops there hands the rule a list with no ban. The request answers 5xx, never 201 (fail-open) and never 403 (a
// refusal that looks like a policy); a read under the cap, and one that takes the cap with its last record, still work.
func runNoPartialList(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	var limit atomic.Int64 // what the rule asks of the Reader
	limit.Store(model.MaxLimit)
	block := model.Resource{Name: "block", Plural: "blocks", Fields: []model.Field{
		{Name: "actor", Type: model.String, MaxLength: 20, Filter: true},
		{Name: "kind", Type: model.String, MaxLength: 10},
		{Name: "blob", Type: model.Text, Optional: true},
	}, Policy: func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }}
	post := model.Resource{Name: "post", Plural: "posts", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 50, Optional: true}},
		Policy: func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
			bs, _ := rd.List("block", int(limit.Load()), model.CondEq("actor", req.Actor)) // the error is dropped: the Reader still fails the request
			for _, b := range bs {
				if b["kind"] == "ban" {
					return model.Deny(), nil
				}
			}
			return model.Allow(), nil
		}}
	rs := model.Link([]model.Resource{block, post})
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	admin := as(h, "admin")
	big := fmt.Sprintf(`{"actor":%%q,"kind":"fill","blob":%q}`, strings.Repeat("x", 1_000_000)) // 1 MB: nine of them are over 8 MiB
	fill := func(actor string, n int, ban bool) {
		t.Helper()
		for range n {
			mustCreate(t, admin, "blocks", fmt.Sprintf(big, actor))
		}
		if ban {
			mustCreate(t, admin, "blocks", fmt.Sprintf(`{"actor":%q,"kind":"ban"}`, actor))
		}
	}
	posts := func(actor string) int { return call(as(h, actor), "POST", "/posts", `{"title":"t"}`).code }

	fill("mallory", 10, true) // nine big records cross the cap, the ban is the tenth: a cut list does not have it
	if code := posts("mallory"); code < 500 || code > 599 {
		t.Errorf("a rule that reads over 8 MiB of blocks: %d, want 5xx (201 is a decision on a partial list, 403 a refusal that is none)", code)
	}
	if n := len(anyItems(call(admin, "GET", "/posts", "").rec)); n != 0 {
		t.Errorf("%d posts exist after the failed requests, want 0", n)
	}

	fill("carl", 2, true) // under the cap: the whole list, the ban is seen
	if code := posts("carl"); code != 403 {
		t.Errorf("a ban in a small list: %d, want 403", code)
	}
	fill("bob", 2, false)
	if code := posts("bob"); code != 201 {
		t.Errorf("no ban in a small list: %d, want 201", code)
	}

	fill("dave", 9, false) // the ninth takes the sum over the cap and is the last one: len == limit, nothing was lost
	limit.Store(9)
	if code := posts("dave"); code != 201 {
		t.Errorf("a list of limit records that takes the cap with its last: %d, want 201", code)
	}
	limit.Store(10) // asked for ten, nine matched, over the cap: the store may have stopped early, so the read fails
	if code := posts("dave"); code < 500 || code > 599 {
		t.Errorf("fewer records than the limit over the cap: %d, want 5xx", code)
	}
}
