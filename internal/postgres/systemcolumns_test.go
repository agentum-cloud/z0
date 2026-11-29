// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/storetest"
)

// docs/stability.md section 2: a record that was just created with no actor has version 1, is live (deleted_at IS NULL), and every
// *_by column is NULL (not an empty text): a trigger or a row-level policy of the user reads exactly this.
func TestTheSystemColumnsOfAFreshRecordWithNoActor(t *testing.T) {
	rs := storetest.Resources()
	db := newDB(t, rs)
	if code, body, err := storetest.Post(rs, newStoreOver(t, db), "/orders", `{"number":"A-1"}`); err != nil || code != 201 {
		t.Fatalf("create: %d %s %v", code, body, err)
	}
	var version int64
	var createdBy, updatedBy, deletedBy *string
	var deletedAt, createdAt, updatedAt *string
	err := db.QueryRow(t.Context(), `SELECT version, created_by, updated_by, deleted_by, deleted_at::text, created_at::text, updated_at::text FROM orders WHERE number = 'A-1'`).
		Scan(&version, &createdBy, &updatedBy, &deletedBy, &deletedAt, &createdAt, &updatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if version != 1 || createdBy != nil || updatedBy != nil || deletedBy != nil || deletedAt != nil || createdAt == nil || updatedAt == nil || *createdAt != *updatedAt {
		t.Errorf("version %d, created_by %v, updated_by %v, deleted_by %v, deleted_at %v, created_at %v, updated_at %v", version, createdBy, updatedBy, deletedBy, deletedAt, createdAt, updatedAt)
	}
}
