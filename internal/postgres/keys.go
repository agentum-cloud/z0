// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// keysTable is the table of the Idempotency-Keys; its columns are those of
// model.KeysTable, in order: actor, key, fingerprint, value, created_at.
var (
	keysTable  = model.KeysTable.Name
	keysSelect = quoteAll(model.KeysTable.Columns[2:])
	keysInsert = quoteAll(model.KeysTable.Columns)
	keysMarks  = marks(len(model.KeysTable.Columns))
)

func quoteAll(cs []model.Column) string {
	var q []string
	for _, c := range cs {
		q = append(q, `"`+c.Name+`"`)
	}
	return strings.Join(q, ", ")
}

func marks(n int) string {
	var m []string
	for i := 1; i <= n; i++ {
		m = append(m, fmt.Sprintf("$%d", i))
	}
	return strings.Join(m, ", ")
}

func (tx *pgTx) LoadKey(actor, key string, since time.Time) (model.KeyRecord, bool, error) {
	k := model.KeyRecord{Actor: actor, Key: key}
	err := tx.q.QueryRow(tx.ctx, `SELECT `+keysSelect+` FROM "`+keysTable+
		`" WHERE "actor" = $1 AND "key" = $2 AND "created_at" >= $3`, actor, key, since).
		Scan(&k.Fingerprint, &k.Value, &k.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.KeyRecord{}, false, nil
	}
	return k, err == nil, err
}

// SaveKey drops the same key if it is older than since, then inserts: a fresher
// one makes the insert fail on the primary key (23505), and Do runs the
// transaction again, which then finds the key and replays it.
func (tx *pgTx) SaveKey(k model.KeyRecord, since time.Time) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	if _, err := tx.q.Exec(tx.ctx, `DELETE FROM "`+keysTable+`" WHERE "actor" = $1 AND "key" = $2 AND "created_at" < $3`,
		k.Actor, k.Key, since); err != nil {
		return err
	}
	_, err := tx.q.Exec(tx.ctx, `INSERT INTO "`+keysTable+`" (`+keysInsert+`) VALUES (`+keysMarks+`)`, k.Actor, k.Key, k.Fingerprint, k.Value, k.At)
	return err
}

func (tx *pgTx) PurgeKeys(before time.Time) (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, `DELETE FROM "`+keysTable+`" WHERE "created_at" < $1`, before)
	return int(tag.RowsAffected()), err
}
