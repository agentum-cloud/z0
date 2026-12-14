// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"flag"
	"fmt"
	"testing"
	"time"
)

var listCost = flag.String("listcost", "", "a label (postgres) that has TestHypermediaListCost measure; the store is PostgreSQL")

// TestHypermediaListCost measures a hypermedia list whose every row is probed for its controls (docs/policy.md, "A document offers a
// control only when the table would not deny it now"). It is a measure, not a check of the gate: it runs only with
// `go test -run TestHypermediaListCost -args -listcost=postgres`, and logs the time of one list of 20 and of 200 rows
// (3 to 4 controls per row, each a question to the judge).
//
//testhygiene:serial t.Setenv of Z0_OWNER: the environment is the process's
func TestHypermediaListCost(t *testing.T) {
	store := *listCost
	if store == "" {
		t.Skip("a measure: -args -listcost=postgres")
	}
	w := NewWorld(t)
	w.Put("item", TableJSON("", RowJSON("own", "allow", `{"field":"created_by","eq":{"ref":"$actor.id"}}`)))
	for i := range 200 {
		if code, out := w.Call("bob", "POST", "/items", fmt.Sprintf(`{"label":"r%d","status":"new","amount":%d}`, i, i)); code != 201 {
			t.Fatalf("seed: %d %s", code, out)
		}
	}
	for _, accept := range []string{"application/vnd.z0+json", "application/json"} {
		hdr := []string{"Accept", accept}
		for _, n := range []int{20, 200} {
			path := fmt.Sprintf("/items?limit=%d", n)
			code, out, _ := w.Do("bob", "GET", path, "", hdr...)
			if accept == "application/vnd.z0+json" {
				var page struct {
					Items []struct {
						Controls map[string]any `json:"_controls"`
					} `json:"_items"`
				}
				if err := json.Unmarshal(out, &page); err != nil || code != 200 || len(page.Items) != n || len(page.Items[0].Controls) == 0 {
					t.Fatalf("list of %d: %d, %d items, %v: %.200s", n, code, len(page.Items), err, out)
				}
			} else if code != 200 {
				t.Fatalf("plain list of %d: %d: %.200s", n, code, out)
			}
			r := testing.Benchmark(func(b *testing.B) {
				for range b.N {
					if code, out, _ := w.Do("bob", "GET", path, "", hdr...); code != 200 {
						b.Fatalf("list of %d: %d: %.200s", n, code, out)
					}
				}
			})
			t.Logf("%s, %s, %d rows: %v per list (%d runs)", store, accept, n, time.Duration(r.NsPerOp()), r.N)
		}
	}
}
