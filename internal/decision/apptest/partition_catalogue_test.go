// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The root of the partitions has a link back for every edge that names it, except the partition column: every record of the app holds
// that one, so a link for it would be as long as the app (about 475 for an ERP). The catalogue says the column once instead.
func TestTheCatalogueSaysThePartitionOnceAndTheRootLinksNothingForIt(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		code, out := w.Call(w.lan, "GET", "/catalogue.json", "")
		if code != 200 {
			t.Fatalf("GET /catalogue.json: %d %s", code, out)
		}
		var cat struct {
			Partitioning *struct{ Root, Edge string }
		}
		if err := json.Unmarshal(out, &cat); err != nil {
			t.Fatal(err)
		}
		if cat.Partitioning == nil || cat.Partitioning.Root != "firm" || cat.Partitioning.Edge != "firm" {
			t.Errorf("catalogue.partitioning = %+v, want the root and the edge firm", cat.Partitioning)
		}
		code, firm := w.hm(w.lan, "/firms/"+w.A)
		if code != 200 {
			t.Fatalf("GET the firm: %d", code)
		}
		// seat and region are Global: their firm_id is an ordinary edge, and the firm links to them as before
		global := map[string]bool{"seats": true, "regions": true}
		links, _ := firm["_links"].(map[string]any)
		var hasPartner bool
		for name, l := range links {
			href, _ := l.(map[string]any)["href"].(string)
			if strings.Contains(href, "?firm_id=") && !global[name] {
				t.Errorf("the firm links %q to %s: the partition column gets no link", name, href)
			}
			hasPartner = hasPartner || strings.Contains(href, "?partner_id=")
		}
		if !hasPartner || links["seats"] == nil || links["regions"] == nil {
			t.Errorf("the firm lost the link of an edge that is no partition column: %v", links)
		}
		// the document of the service holds the same: no link of an answer to the invoices of the column, the Global edges keep theirs
		code, spec := w.Call(w.lan, "GET", "/openapi.json", "")
		flat := strings.Join(strings.Fields(string(spec)), "")
		const list = `"operationId":"list_%s","parameters":{"firm_id":`
		if code != 200 || strings.Contains(flat, fmt.Sprintf(list, "invoices")) || !strings.Contains(flat, fmt.Sprintf(list, "seats")) {
			t.Errorf("openapi links of the firm: %d, an invoices link %v, a seats link %v", code,
				strings.Contains(flat, fmt.Sprintf(list, "invoices")), strings.Contains(flat, fmt.Sprintf(list, "seats")))
		}
		// Not tested here: the column stays in the `required` list of a create body, because the value is not filled at create yet (a
		// later step does it, and takes the column out of that list). Until then a body must name it.
	})
}
