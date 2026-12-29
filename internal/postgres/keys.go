// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// The statements of the Idempotency-Keys are built from model.KeysTable and name every column they use: a column added to
// the table, at the front or in the middle, changes nothing here.
var (
	keysTable  = model.KeysTable.Name
	keysSelect = selectList(model.KeysTable)
	keysInsert = insertStmt(model.KeysTable, map[string]string{"actor": "$1", "key": "$2", "fingerprint": "$3", "value": "$4", "created_at": "$5"})
)

// selectList is the SELECT list of every column of t, in t's order. A uuid is read as text: pgx hands a uuid column to a
// string only through the text form.
func selectList(t model.Table) string {
	q := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		q[i] = `"` + c.Name + `"`
		if c.Type == "uuid" {
			q[i] += "::text"
		}
	}
	return strings.Join(q, ", ")
}

// receivers are the values to Scan a row of selectList(t) into: for each column of t, in order, the one named in by; a
// column that by does not name is read and dropped.
func receivers(t model.Table, by map[string]any) []any {
	out := make([]any, len(t.Columns))
	for i, c := range t.Columns {
		if out[i] = by[c.Name]; out[i] == nil {
			out[i] = new(any)
		}
	}
	return out
}

// insertStmt is the INSERT of one row of t: vals gives the SQL of the value of a column by its name ("$1", "'pending'"), and a
// column it does not name is NULL, unless the table has a default for it (Table.Defaults): the column is then left out, and the database fills it.
func insertStmt(t model.Table, vals map[string]string) string {
	names, vs := insertParts(t, vals)
	return `INSERT INTO "` + t.Name + `" (` + names + `) VALUES (` + vs + `)`
}

// insertSelect is insertStmt for the rows of a query: vals name the SQL over its columns, from is what follows FROM.
func insertSelect(t model.Table, vals map[string]string, from string) string {
	names, vs := insertParts(t, vals)
	return `INSERT INTO "` + t.Name + `" (` + names + `) SELECT ` + vs + ` FROM ` + from
}

func insertParts(t model.Table, vals map[string]string) (names, values string) {
	var ns, vs []string
	for _, c := range t.Columns {
		v, named := vals[c.Name]
		if _, dflt := t.Defaults[c.Name]; dflt && !named {
			continue
		}
		if !named {
			v = "NULL"
		}
		ns, vs = append(ns, `"`+c.Name+`"`), append(vs, v)
	}
	return strings.Join(ns, ", "), strings.Join(vs, ", ")
}

// Law: Duties.no_planted_answer
func (tx *pgTx) LoadKey(actor, key string, since time.Time) (model.KeyRecord, bool, error) {
	k := model.KeyRecord{Actor: actor, Key: key}
	err := tx.q.QueryRow(tx.ctx, tx.platformSQL(`SELECT `+keysSelect+` FROM "`+keysTable+
		`" WHERE "actor" = $1 AND "key" = $2 AND "created_at" >= $3`), actor, key, since).
		Scan(receivers(model.KeysTable, map[string]any{"fingerprint": &k.Fingerprint, "value": &k.Value, "created_at": &k.At})...)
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
	if _, err := tx.q.Exec(tx.ctx, tx.platformSQL(`DELETE FROM "`+keysTable+`" WHERE "actor" = $1 AND "key" = $2 AND "created_at" < $3`),
		k.Actor, k.Key, since); err != nil {
		return err
	}
	sql := keysInsert
	// Law: Duties.own_answer
	if tx.s.privileged {
		sql = strings.Replace(sql, ") VALUES (", ", control) VALUES (", 1)
		sql = strings.TrimSuffix(sql, ")") + ", true)"
	}
	_, err := tx.q.Exec(tx.ctx, tx.platformSQL(sql), k.Actor, k.Key, k.Fingerprint, k.Value, k.At)
	return err
}

func (tx *pgTx) PurgeKeys(before time.Time, limit int) (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, tx.platformSQL(`DELETE FROM "`+keysTable+`" WHERE ctid = ANY (ARRAY (SELECT ctid FROM "`+keysTable+`" WHERE "created_at" < $1 LIMIT $2))`), before, limit)
	return int(tag.RowsAffected()), err
}
