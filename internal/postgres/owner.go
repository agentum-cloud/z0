// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

var declareOwnersIns = insertStmt(model.OwnerTable, map[string]string{"id": "$1", "owners": "$2", "owners_key": "$3", "at": "clock_timestamp()", "request_id": "$4", "ids": "$2"}) +
	` ON CONFLICT ("owners_key") DO NOTHING`

// newestOwnersIs says whether the newest declaration is the set of key $1. The order is the clock of the database (the insert's at), never
// a replica's own; ties of at are broken by id, as any order would do.
const newestOwnersIs = `SELECT owners_key = $1 FROM "z0_owner" ORDER BY "at" DESC, "id" DESC LIMIT 1`

func (tx *pgTx) DeclareOwners(r model.OwnerRow) (inserted, last bool, err error) {
	if !tx.write {
		return false, false, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, tx.platformSQL(declareOwnersIns), r.ID, r.Owners, r.OwnersKey, nullable(r.RequestID))
	if err != nil || tag.RowsAffected() == 1 {
		return err == nil, err == nil, err
	}
	err = tx.q.QueryRow(tx.ctx, tx.platformSQL(newestOwnersIs), r.OwnersKey).Scan(&last)
	return false, last, err
}

func (tx *pgTx) OwnerIDs() (string, error) {
	var ids string
	err := tx.q.QueryRow(tx.ctx, tx.platformSQL(`SELECT ids FROM "z0_owner" ORDER BY "at" DESC, "id" DESC LIMIT 1`)).Scan(&ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return ids, err
}

func (tx *pgTx) ResolveOwners(id, ids string) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	_, err := tx.q.Exec(tx.ctx, tx.platformSQL(`UPDATE "z0_owner" SET ids = $2 WHERE id = $1`), id, ids)
	return err
}

func (tx *pgTx) Known() ([]string, error) {
	rows, err := tx.q.Query(tx.ctx, tx.platformSQL(`SELECT "resource" FROM "z0_known"`))
	if err != nil { //mutant:equivalent drop-cond tx.q is a pgx transaction, whose Rows carry the error of Query, which CollectRows answers
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (tx *pgTx) Know(resources []string) error {
	if !tx.write { //mutant:equivalent drop-cond PostgreSQL refuses the INSERT of a READ ONLY transaction too (25006); this names it before
		return model.ErrReadOnly
	}
	if len(resources) == 0 { // a start that serves nothing new writes nothing, so two of them never meet
		return nil
	}
	_, err := tx.q.Exec(tx.ctx, tx.platformSQL(`INSERT INTO "z0_known" ("resource") SELECT unnest($1::text[]) ON CONFLICT DO NOTHING`), resources)
	return err
}
