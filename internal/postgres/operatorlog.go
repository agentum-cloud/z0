// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import "github.com/agentum-cloud/z0/internal/model"

var operatorLogIns = insertStmt(model.OperatorLogTable, map[string]string{"id": "$1", "at": "$2", "actor": "$3", "kind": "$4", "action": "$5",
	"key": "$6", "old_digest": "$7", "new_digest": "$8", "reason": "$9", "request_id": "$10"})

func (tx *pgTx) AppendOperatorLog(r model.OperatorLogRow) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	_, err := tx.q.Exec(tx.ctx, operatorLogIns, r.ID, r.At, r.Actor, r.Kind, r.Action, r.Key, nullable(r.OldDigest), nullable(r.NewDigest), r.Reason, nullable(r.RequestID))
	return err
}
