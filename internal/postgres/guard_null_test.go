// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/storetest"
)

// The start check only warns of such a column (docs/schema.md), so a NULL written outside z0 can be in a required field.
func TestTheGuardOfAListTrustsNoDeclaredNotNull(t *testing.T) {
	rs := storetest.GuardResources()
	db := newDB(t, rs)
	if _, err := db.Exec(context.Background(), "ALTER TABLE blocks ALTER who DROP NOT NULL; ALTER TABLE docs ALTER owner DROP NOT NULL"); err != nil {
		t.Fatal(err)
	}
	storetest.GuardTrustsNoDeclaration(t, newStoreOver(t, db, rs...))
}
