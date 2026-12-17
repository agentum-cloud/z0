// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"testing"
)

// The table of a Private resource holds in the database what no engine write checks for it (18.8-P1b): the defaults of the system columns
// and of each constant Default, a CHECK of each Pattern (anchored) and Enum, and its uniques over every row (a deleted one too: the module finds a
// row it ended by its digest). A routed resource of the same fields has none of these, and its uniques are of the live rows.
func TestAPrivateTableHoldsItsRules(t *testing.T) {
	t.Parallel()
	vault := Resource{Name: "vault", Plural: "vaults", Fields: []Field{
		{Name: "digest", Type: String, MaxLength: 64, Pattern: "[0-9a-f]{64}", Unique: true},
		{Name: "kind", Type: String, MaxLength: 10, Enum: []string{"a", "b"}},
		{Name: "tries", Type: Int, Default: 0},
		{Name: "open", Type: Bool, Default: false},
		{Name: "who", Type: String, MaxLength: 10, Default: "o'neil"},
	}}
	routed := vault.Table()
	vault.Private = true
	private := vault.Table()
	if len(routed.Checks) != 0 || len(routed.Defaults) != 0 {
		t.Errorf("a routed table has rules of its own: %+v %+v", routed.Checks, routed.Defaults)
	}
	want := map[string]string{"id": "gen_random_uuid()", "version": "1", "created_at": "now()", "updated_at": "now()", "tries": "0", "open": "false", "who": "'o''neil'::text"}
	for k, v := range want {
		if private.Defaults[k] != v {
			t.Errorf("the default of %s: %q, want %q", k, private.Defaults[k], v)
		}
	}
	checks := []Check{{"vaults_digest_check", "(digest ~ '^(?:[0-9a-f]{64})$'::text)"}, {"vaults_kind_check", "(kind = ANY (ARRAY['a'::text, 'b'::text]))"}}
	if !slices.Equal(private.Checks, checks) {
		t.Errorf("the checks: %+v, want %+v", private.Checks, checks)
	}
	ix := slices.IndexFunc(private.Indexes, func(i Index) bool { return i.Unique })
	rx := slices.IndexFunc(routed.Indexes, func(i Index) bool { return i.Unique })
	if ix < 0 || private.Indexes[ix].Live || private.Indexes[ix].Where != "" || rx < 0 || !routed.Indexes[rx].Live {
		t.Errorf("the unique of the digest: private %+v, routed %+v", private.Indexes, routed.Indexes)
	}
}
