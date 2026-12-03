// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// TestActivationCostOfTheWholeCheckAgainstTheDigests prints (go test -v) what the activation costs on a catalogue of 40 resources: the whole
// check it used to run inside the head-writing transaction, and the digests it compares now.
func TestActivationCostOfTheWholeCheckAgainstTheDigests(t *testing.T) {
	base, err := NewCatalogue([]z0.Interface{Order{}, Tag{}, Membership{}})
	if err != nil {
		t.Fatal(err)
	}
	cat := Catalogue{}
	var tables []string
	for i := range 40 {
		r := base["order"]
		r.Name = fmt.Sprintf("order%d", i)
		cat[r.Name] = r
		tables = append(tables, fmt.Sprintf(`{"key":"t%d","title":"T","resource":%q,"columns":%s,"rows":[%s,%s]}`, i, r.Name, cols, rowA, rowB))
	}
	docWith := func(rows string) []byte {
		return []byte(`{"schema":1,"tables":[` + strings.Join(tables, ",") + `],"meta":` + metaOne + `}` + rows)
	}
	active := docWith("")
	draft := []byte(strings.Replace(string(active), rowB, rowB+","+rowD, 1))
	people, _ := people()
	start := time.Now()
	fs, _ := check(cat, draft, active)
	extra, _ := checkRun(cat, map[string]z0.Interface{}, draft, active, people, true)
	whole := time.Since(start)
	for _, f := range append(fs, extra...) {
		if f.Severity == sevRefuses {
			t.Fatalf("the document is refused: %v", f)
		}
	}
	start = time.Now()
	h := cat.Hash()
	d := populationDigest(people, true)
	sum := time.Since(start)
	t.Logf("40 resources: the whole check %v, the digests %v (%s %s) %d findings", whole, sum, h[:8], d[:8], len(fs)+len(extra))
	if sum >= whole {
		t.Errorf("the digests cost no less than the whole check: %v against %v", sum, whole)
	}
}
