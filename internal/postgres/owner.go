// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
)

var declareOwnersIns = insertStmt(model.OwnerTable, map[string]string{"id": "$1", "owners": "$2", "owners_key": "$3", "at": "clock_timestamp()", "request_id": "$4", "ids": "$2"}) +
	` ON CONFLICT ("owners_key") DO NOTHING`

// newestOwners is the newest declaration, its key and its ids. The order is the clock of the database (the insert's at), never a replica's own;
// ties of at are broken by id, as any order would do. No index is on at, so the read scans the (small) table: under SERIALIZABLE a declaration
// that commits after it is a conflict of the reader's transaction, a phantom no row lock would see (Accounts.handover_disable_race).
const newestOwners = `SELECT owners_key, ids FROM "z0_owner" ORDER BY "at" DESC, "id" DESC LIMIT 1`

func (tx *pgTx) DeclareOwners(r model.OwnerRow) (inserted, last bool, err error) {
	if !tx.write {
		return false, false, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, declareOwnersIns, r.ID, r.Owners, r.OwnersKey, nullable(r.RequestID))
	if err != nil || tag.RowsAffected() == 1 {
		return err == nil, err == nil, err
	}
	var key, ids string
	err = tx.q.QueryRow(tx.ctx, newestOwners).Scan(&key, &ids)
	return false, key == r.OwnersKey, err
}

func (tx *pgTx) ResolveOwners(id, ids string) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	_, err := tx.q.Exec(tx.ctx, `UPDATE "z0_owner" SET ids = $2 WHERE id = $1`, id, ids)
	return err
}

// Owners reads the ids of the newest declaration, in the write's transaction: a declaration that commits after the read is a phantom of it
// (Accounts.handover_disable_race).
// Law: Accounts.last_live_owner
func (tx *pgTx) Owners() ([]string, error) {
	var key, ids string
	err := tx.q.QueryRow(tx.ctx, newestOwners).Scan(&key, &ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	return out, json.Unmarshal([]byte(ids), &out)
}
