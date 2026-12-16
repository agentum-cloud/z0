// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// The store stops reading at model.PageBytes: it weighs a row without its Secret fields, so the length of a page and its next
// cursor do not depend on the size of a Secret (two stores that differ only in it give the same page).
func TestThePageDoesNotDependOnTheSizeOfASecret(t *testing.T) {
	t.Parallel()
	vault := model.Link([]model.Resource{{Name: "vault", Plural: "vaults", Fields: []model.Field{
		{Name: "memo", Type: model.Text}, {Name: "pin", Type: model.Text, Secret: true}}}})
	page := func(secret string) (n int, bound string) {
		store, err := postgres.New(t.Context(), newDB(t, vault), vault)
		if err != nil {
			t.Fatal(err)
		}
		store.Keys = sealKeys
		memo := strings.Repeat("m", 25<<10)
		for i := range 210 {
			rec := model.StampCreate(model.Record{"id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "memo": memo, "pin": secret}, model.Stamp{})
			if err := store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("vault", rec) }); err != nil {
				t.Fatal(err)
			}
		}
		recs, _, _, err := engine.ListExpand(t.Context(), store, vault[0], model.Query{SortField: "created_at", SortType: model.Time, Limit: 201}, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range recs {
			if _, has := r["pin"]; has {
				t.Fatal("the page holds a Secret")
			}
		}
		n = model.PageLen(recs)
		if bound, err = model.EncodeCursor("created_at", false, nil, recs[n-1]); err != nil {
			t.Fatal(err)
		}
		return n, bound
	}
	small, smallNext := page("x")
	big, bigNext := page(strings.Repeat("s", 25<<10))
	if small != big || smallNext != bigNext || small != 201 {
		t.Errorf("a page of %d (next %s) with small Secrets, %d (next %s) with large ones; want 201 (limit and the one more) and the same", small, smallNext, big, bigNext)
	}
}
