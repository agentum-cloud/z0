// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import "github.com/agentum-cloud/z0/internal/model"

var declareOwnersIns = insertStmt(model.OwnerTable, map[string]string{"id": "$1", "owners": "$2", "owners_key": "$3", "at": "$4", "request_id": "$5"}) +
	` ON CONFLICT ("owners_key") DO NOTHING`

func (tx *pgTx) DeclareOwners(r model.OwnerRow) (bool, error) {
	if !tx.write {
		return false, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, declareOwnersIns, r.ID, r.Owners, r.OwnersKey, r.At, nullable(r.RequestID))
	return tag.RowsAffected() == 1, err
}
