// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package fixture

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// The columns of the items table of apptest's testdata/fixture.sql past the system ones are the fields Item declares, in order: the DDL the
// tests run on is regenerated (testdata/ddlfixture) whenever Fields changes.
func TestTheFixtureDDLHoldsTheDeclaredFields(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../apptest/testdata/fixture.sql")
	if err != nil {
		t.Fatal(err)
	}
	table := regexp.MustCompile(`(?s)CREATE TABLE "items" \((.*?)\n\);`).FindSubmatch(b)
	if table == nil {
		t.Fatal("no items table in fixture.sql")
	}
	var columns []string
	for _, m := range regexp.MustCompile(`(?m)^  "(\w+)" `).FindAllSubmatch(table[1], -1) {
		columns = append(columns, string(m[1]))
	}
	var fields []string
	for _, f := range (Item{}).Fields() {
		fields = append(fields, f.Info().Name)
	}
	if i := slices.Index(columns, "z0_writers"); i < 0 || !slices.Equal(columns[i+1:], fields) {
		t.Errorf("fixture.sql's items columns %v, the declared fields %v: regenerate it (testdata/ddlfixture)", columns, fields)
	}
}
