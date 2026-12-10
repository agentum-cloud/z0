// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import "github.com/agentum-cloud/z0/internal/model"

var declareOwnersIns = insertStmt(model.OwnerTable, map[string]string{"id": "$1", "owners": "$2", "owners_key": "$3", "at": "$4", "request_id": "$5"}) +
	` ON CONFLICT ("owners_key") DO NOTHING`

// newestOwnersIs says whether the newest declaration is the set of key $1 (ties of at are broken by id, as any order would do).
const newestOwnersIs = `SELECT owners_key = $1 FROM "z0_owner" ORDER BY "at" DESC, "id" DESC LIMIT 1`

func (tx *pgTx) DeclareOwners(r model.OwnerRow) (inserted, last bool, err error) {
	if !tx.write {
		return false, false, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, declareOwnersIns, r.ID, r.Owners, r.OwnersKey, r.At, nullable(r.RequestID))
	if err != nil || tag.RowsAffected() == 1 {
		return err == nil, err == nil, err
	}
	err = tx.q.QueryRow(tx.ctx, newestOwnersIs, r.OwnersKey).Scan(&last)
	return false, last, err
}
