// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// OwnerIDs is the ids of the newest declaration: none before any, then the ids of the last set declared, as its resolve wrote them; a set
// declared again writes no row, so the newest stays the set in force.
func TestOwnerIDsIsTheNewestDeclaration(t *testing.T) {
	t.Parallel()
	rs := Resources()
	s, err := postgres.New(t.Context(), newDB(t, rs), rs, model.OwnerTable)
	if err != nil {
		t.Fatal(err)
	}
	ctx := model.WithAt(t.Context())
	do := func(f func(tx model.Tx) error) {
		t.Helper()
		if err := s.Do(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	ids := func() (out string) {
		t.Helper()
		do(func(tx model.Tx) (err error) { out, err = tx.OwnerIDs(); return err })
		return out
	}
	declare := func(owners string, wantInserted, wantLast bool) string {
		t.Helper()
		id := model.NewID()
		do(func(tx model.Tx) error {
			inserted, last, err := tx.DeclareOwners(model.OwnerRow{ID: id, Owners: owners, OwnersKey: owners})
			if err == nil && (inserted != wantInserted || last != wantLast) {
				t.Errorf("%s: inserted %t, newest %t, want %t, %t", owners, inserted, last, wantInserted, wantLast)
			}
			return err
		})
		return id
	}
	if got := ids(); got != "" {
		t.Errorf("no declaration: %q, want none", got)
	}
	ann := declare(`["ann"]`, true, true)
	if got := ids(); got != `["ann"]` {
		t.Errorf("one declaration: %q", got)
	}
	do(func(tx model.Tx) error { return tx.ResolveOwners(ann, `["id-ann"]`) })
	if got := ids(); got != `["id-ann"]` {
		t.Errorf("after the resolve: %q", got)
	}
	declare(`["bob"]`, true, true)
	declare(`["bob"]`, false, true)
	declare(`["ann"]`, false, false) // declared before: no row
	if got := ids(); got != `["bob"]` {
		t.Errorf("after bob, then ann again: %q, want bob's", got)
	}
}
