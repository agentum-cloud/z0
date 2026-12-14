// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"reflect"
	"testing"
)

// The writers of a record read as a set of ids: each actor and each id of each chain, an empty id never one, NULL for a record with none
// (the Go twin of the SQL of postgres.row; the differential is in internal/postgres/expr_row_test.go).
func TestWriterIDsAreTheActorsAndTheChainsWithNoEmptyId(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		rec  Record
		want []any
	}{
		"none recorded is NULL":             {Record{}, nil},
		"empty is the empty set":            {Record{WritersField: []any{}}, []any{}},
		"an actor":                          {Record{WritersField: []Author{{Actor: "p"}}}, []any{"p"}},
		"an actor and its chain":            {Record{WritersField: []Author{{Actor: "p", Via: Chain("a", "b")}}}, []any{"p", "a", "b"}},
		"an empty id of a chain is dropped": {Record{WritersField: []Author{{Actor: "p", Via: "a" + ViaSep + ViaSep + "b"}, {Actor: ""}}}, []any{"p", "a", "b"}},
	} {
		if got := WriterIDs(tc.rec); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %#v, want %#v", name, got, tc.want)
		}
	}
}
