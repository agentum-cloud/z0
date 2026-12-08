// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

// A table that has a deny row of its own beside the partition: the page that the merge of the partitions answers (the walk of the sort index
// found a short page) keeps that deny row, from the first page through the cursor to the last.
func TestTheMergedPageKeepsTheDenyRowsOfTheTable(t *testing.T) {
	w := newPartition(t, "postgres")
	c := w.create(worldOwner, "/firms", `{"name":"C"}`)
	cee := w.create(worldOwner, "/people", `{"name":"cee"}`)
	w.seat(cee, c)
	for range 200 { // the oldest rows, in a firm mai has no seat in: the walk of 40 rows reads only these and is short
		w.create(cee, "/invoices", fmt.Sprintf(`{"total":1,"firm_id":%q}`, c))
	}
	denied := w.create(w.mai, "/invoices", fmt.Sprintf(`{"total":66,"firm_id":%q}`, w.A))
	w.create(w.mai, "/invoices", fmt.Sprintf(`{"total":67,"firm_id":%q}`, w.B))
	w.Put("invoice", TableJSON("", RowJSON("all", "allow", ""), RowJSON("d66", "deny", `{"field":"total","eq":66}`)))
	var seen []string
	path := "/invoices?limit=2"
	for range 50 {
		code, out := w.Call(w.mai, "GET", path, "")
		if code != 200 {
			t.Fatalf("%s: %d %s", path, code, out)
		}
		var page struct {
			Items []struct{ ID string }
			Next  string
		}
		if err := json.Unmarshal(out, &page); err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			seen = append(seen, it.ID)
		}
		if page.Next == "" {
			break
		}
		path = "/invoices?limit=2&cursor=" + page.Next
	}
	if slices.Contains(seen, denied) {
		t.Errorf("the merged page shows the invoice the deny row refuses")
	}
	if len(seen) != 3 {
		t.Errorf("mai's pages hold %d invoices, want 3 (the two of the fixture and the one of total 67)", len(seen))
	}
}
