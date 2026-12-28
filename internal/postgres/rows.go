// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

type table struct {
	s          *Store
	r          model.Resource
	cols       map[string]bool     // column names
	unique     map[string][]string // unique index name to its columns
	name       string              // quoted
	all        []string            // the columns sel selects, in the order of r.Columns()
	sel        string              // SELECT <columns> FROM <table>
	cut        []string            // all, with NULL in place of each sealed column: what a read that opens no Secret selects
	selCut     string              // SELECT <cut> FROM <table>
	insertHead string              // INSERT of the columns z0 writes, up to the VALUES
	insert     string              // INSERT of the columns z0 writes, RETURNING every column
	update     string              // UPDATE: every column z0 writes but id, WHERE id = $1, RETURNING every column
	written    []int               // the positions in the columns of the ones z0 writes (a Generated field's is not)
	sealed     []sealedCol         // the columns of the Secret fields, which hold seals
}

// sealedCol is the column of a sealed field: its position in the columns (and in a row read) and in the parameters of a write.
type sealedCol struct {
	f        model.Field
	col, arg int
}

// sealArgs puts in args, the parameters of a write of rec, the seal of each Secret value of rec at its address (the resource, the field and the
// id of rec), under the current key: a fresh nonce on every write, so a write never puts back seal bytes it read. A NULL stays NULL and needs
// no key; a value with no key is model.ErrNoKEK, and the write stores nothing. The id is in its one canonical text, as a read gives it back.
// Law: Sealed.no_kek_fails_closed
func (t *table) sealArgs(rec model.Record, args []any) error {
	s, _ := rec["id"].(string)
	// Law: Sealed.id_text_collides
	id := model.CanonicalID(s)
	for _, c := range t.sealed {
		v := rec[c.f.Name]
		if v == nil {
			args[c.arg] = nil
			continue
		}
		if id == "" { // the address needs the id drawn before the seal: a seal at no id would open nowhere
			return fmt.Errorf("postgres: the Secret %s of a %s record with no id cannot be sealed", c.f.Name, t.r.Name)
		}
		s, err := t.s.Keys.SealValue(t.r.Name, c.f.Name, id, v)
		if err != nil {
			return err
		}
		args[c.arg] = s
	}
	return nil
}

// record is the Record of a row read (vals in the order of the columns). A sealed column is opened when open says so, with the AAD of the row's
// own address, never read as null when it does not open (a *model.SealError fails the read); otherwise its value is left out, never opened.
// Law: Sealed.moved_row_refused
func (t *table) record(vals []any, open bool) (model.Record, error) {
	seals := make([]any, len(t.sealed))
	for i, c := range t.sealed {
		seals[i], vals[c.col] = vals[c.col], nil
	}
	rec := t.r.FromValues(vals)
	if !open {
		return rec, nil
	}
	id, _ := rec["id"].(string)
	for i, c := range t.sealed {
		s, ok := seals[i].(string)
		if !ok {
			continue
		}
		v, err := t.s.Keys.OpenValue(t.r.Name, c.f.Name, id, s)
		if err != nil {
			return nil, err
		}
		rec[c.f.Name] = v
	}
	return rec, nil
}

func (s *Store) table(resource string) (*table, error) {
	t := s.tables[resource]
	if t == nil {
		return nil, fmt.Errorf("postgres: unknown resource %q", resource)
	}
	return t, nil
}

// ErrOutboxRead is the refusal of a read of a resource whose rows are the outbox's (model.Resource.OnOutbox) in a write transaction: no
// SERIALIZABLE transaction reads z0_outbox, because its predicate locks would make the runners and the writes of the app
// abort each other. A View (REPEATABLE READ, READ ONLY) takes no such lock and reads it. This is the one guard every path goes through: z0.Do,
// a Hook's Reader, a flow step and a Match all read through Get and List.
var ErrOutboxRead = errors.New("postgres: the rows of this resource are the outbox's, which no SERIALIZABLE transaction reads; read it in a View")

// readable is nil when the transaction may read t.
func (tx *pgTx) readable(t *table) error {
	if tx.write && t.r.OnOutbox() {
		return ErrOutboxRead
	}
	return nil
}

func (tx *pgTx) Get(resource, id string) (model.Record, bool, error) {
	return tx.getBy(resource, id, "")
}

// Now is the database's now() in the transaction: the instant it began (model.NowFrom).
func (tx *pgTx) Now() (time.Time, error) {
	var t time.Time
	err := tx.q.QueryRow(tx.ctx, "SELECT now()").Scan(&t)
	return t.UTC(), err
}

// GetForShare is Get that holds a share lock on the row until the transaction ends: a write of it waits, so what the caller read is what it acts on.
func (tx *pgTx) GetForShare(resource, id string) (model.Record, bool, error) {
	return tx.getBy(resource, id, " FOR SHARE")
}

// getBy reads the record of id, with the locking clause lock ("" for none).
func (tx *pgTx) getBy(resource, id, lock string) (model.Record, bool, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, false, err
	}
	if err := tx.readable(t); err != nil {
		return nil, false, err
	}
	u, ok := model.UUIDBytes(id)
	if !ok {
		return nil, false, nil
	}
	// A write opens the Secret values: it seals them again, and the engine hands them on to the code that owns the resource alone (its Hook, its
	// plugin's Match and Do; model.Resource.OpenedBy). A read-only transaction (a get or a list answered to a client, which cut them) neither
	// selects nor opens them, so a seal that does not open fails no read.
	sel := t.selCut
	if tx.write {
		sel = t.sel
	}
	recs, err := t.rows(tx.ctx, tx.q, false, tx.write, nil, sel+` WHERE "id" = $1`+lock, u)
	if err != nil || len(recs) == 0 {
		return nil, false, err
	}
	return recs[0], true, nil
}

// Announce keeps what the next write is (model.Tx.Announce); announced sends it with that write.
func (tx *pgTx) Announce(resource, id string, op model.Op, action string, n model.Noted) {
	if !tx.write {
		return
	}
	tx.pending = note(resource, id, op, action, n)
}

// note is the announcement of a write as the setting z0.write holds it (JSON), read by the audit trigger. The two lists of the sides to keep are there
// only when they name one, as the trigger of a release that knows neither has it.
func note(resource, id string, op model.Op, action string, n model.Noted) string {
	if n.Hidden == nil {
		n.Hidden = []string{}
	}
	if n.Secrets == nil {
		n.Secrets = []string{}
	}
	b, _ := json.Marshal(struct {
		Resource string   `json:"resource"`
		ID       string   `json:"id"`
		Op       string   `json:"op"`
		Action   string   `json:"action"`
		Hidden   []string `json:"hidden"`
		Secrets  []string `json:"secrets"`
		KeepOld  []string `json:"keep_old,omitempty"`
		KeepNew  []string `json:"keep_new,omitempty"`
	}{resource, id, string(op), action, n.Hidden, n.Secrets, n.KeepOld, n.KeepNew}) // strings and string slices always marshal
	return string(b)
}

// writer is the db of a write: tx.q, or, when an announcement waits, a db whose Query sends it ahead of the statement and clears it after. An
// announcement is for ONE write: the database holds it for that statement alone, so a write with none of its own (a Part parent's bump, a
// raw statement of Tx.SQL) finds none, and the trigger takes it as unannounced.
func (tx *pgTx) writer() db {
	if tx.pending == "" {
		return tx.q
	}
	return announced{tx.q, tx}
}

// announced is the db of a write that has an announcement: Query sends set_config('z0.write', ..., true), the statement and a set_config
// that empties the setting as ONE batch (one round trip), and reads the statement's rows. The row triggers run at the end of the
// statement, before the emptying. The setting is local to the transaction, so it ends with it, behind a pooler too.
type announced struct {
	db
	tx *pgTx
}

func (a announced) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	b := &pgx.Batch{}
	b.Queue("SELECT set_config('z0.write', $1, true)", a.tx.pending)
	b.Queue(sql, args...)
	b.Queue("SELECT set_config('z0.write', '', true)")
	a.tx.pending = ""
	br := a.SendBatch(ctx, b)
	if _, err := br.Exec(); err != nil {
		_ = br.Close()
		return nil, err
	}
	rows, err := br.Query()
	if err != nil {
		_ = br.Close()
		return nil, err
	}
	return batchRows{rows, br}, nil
}

// batchRows closes its batch with its rows.
type batchRows struct {
	pgx.Rows
	br pgx.BatchResults
}

func (r batchRows) Close() {
	r.Rows.Close()
	_ = r.br.Close() // an error of the batch is the rows': Err has it
}

func (tx *pgTx) Insert(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	return t.store(tx, t.insert, rec)
}

// InsertIfAbsent stores rec, or says which live record holds its key, in ONE statement: an INSERT that does nothing on a clash of the unique
// index key (never an update: a taken key leaves the store as it was, no new version and no UPDATE trigger) and a SELECT of the record that holds
// the key, which the INSERT's own snapshot does not show, so the SELECT finds the taken record and never the new one. The index is a partial one
// (live rows, and the tuple's own condition): the conflict target and the SELECT both name that predicate, so a key held only by a deleted record
// is free. The answer is the stored record (made) or the one that holds the key. Under SERIALIZABLE a concurrent uncommitted insert of the
// same key makes the INSERT end in 40001, and the caller runs again.
func (tx *pgTx) InsertIfAbsent(resource string, rec model.Record, key model.UniqueIndex) (model.Record, bool, error) {
	if !tx.write {
		return nil, false, model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, false, err
	}
	all := t.r.Values(rec)
	args := make([]any, len(t.written))
	param := map[string]int{} // the number of the parameter that holds each written column
	for i, c := range t.written {
		args[i] = all[c]
		param[t.r.Columns()[c].Name] = i + 1
	}
	if err := t.sealArgs(rec, args); err != nil {
		return nil, false, err
	}
	live := model.LiveSQL
	if key.Where != "" {
		live = key.Where + " AND " + live
	}
	var cols, match []string
	for _, c := range key.Columns {
		n, ok := param[c]
		if !ok {
			return nil, false, fmt.Errorf("postgres: the unique key %s of %s has a column the database gives, not the caller: %s", key.Name, resource, c)
		}
		cols = append(cols, `"`+c+`"`)
		match = append(match, fmt.Sprintf(`"%s" = $%d`, c, n))
	}
	sel := strings.Join(t.all, ", ")
	sql := "WITH ins AS (" + t.insertHead + " ON CONFLICT (" + strings.Join(cols, ", ") + ") WHERE " + live + " DO NOTHING RETURNING " + sel + ") " +
		"SELECT " + sel + ", true FROM ins UNION ALL SELECT " + sel + ", false FROM " + t.name +
		" WHERE " + strings.Join(match, " AND ") + " AND " + live + " AND NOT EXISTS (SELECT 1 FROM ins)"
	if err := tooMany(args); err != nil {
		return nil, false, err
	}
	rows, err := tx.writer().Query(tx.ctx, sql, args...)
	if err != nil {
		return nil, false, t.fail(err)
	}
	defer rows.Close()
	var (
		stored model.Record
		made   bool
	)
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, false, err
		}
		if stored, err = t.record(vals[:len(vals)-1], true); err != nil {
			return nil, false, err
		}
		made = vals[len(vals)-1] == true
	}
	if err := rows.Err(); err != nil {
		return nil, false, t.fail(err)
	}
	if stored == nil { // neither inserted nor found: the clash was on another unique index that has no target here
		return nil, false, model.Conflict(key.Columns, errors.New("postgres: the insert did nothing and no live record holds the key"))
	}
	return stored, made, nil
}

func (tx *pgTx) Update(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	return t.store(tx, t.update, rec)
}

// UpdateAll sends the writes of ws as ONE batch (one round trip): for each, the set_config of its own announcement and its UPDATE, then one
// emptying, so the trigger of each row reads that write's announcement (announced sends one write the same way). Each record is left as the row
// the database stored (store); a failure stops the batch, and the transaction with it.
func (tx *pgTx) UpdateAll(resource string, ws []model.Announced) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil || len(ws) == 0 {
		return err
	}
	b := &pgx.Batch{}
	for _, w := range ws {
		args, err := t.args(w.Rec)
		if err == nil {
			err = tooMany(args)
		}
		if err != nil {
			return err
		}
		id, _ := w.Rec["id"].(string)
		b.Queue("SELECT set_config('z0.write', $1, true)", note(resource, id, w.Op, w.Action, w.Noted))
		b.Queue(t.update, args...)
	}
	b.Queue("SELECT set_config('z0.write', '', true)")
	br := tx.q.SendBatch(tx.ctx, b)
	defer func() { _ = br.Close() }()
	for _, w := range ws {
		if _, err := br.Exec(); err != nil {
			return t.fail(err)
		}
		rows, err := br.Query()
		if err != nil {
			return t.fail(err)
		}
		stored, err := t.read(rows, false, true, nil)
		if err := t.keep(w.Rec, stored, err); err != nil {
			return err
		}
	}
	_, err = br.Exec()
	return err
}

// Erase deletes the row of id. A DELETE is announced to no trigger: that it is one says all there is. An edge's foreign key (NO ACTION, checked at the end of the statement) refuses it while
// any record names it: model.ErrStillNamed. A record that names itself goes with it.
func (tx *pgTx) Erase(resource, id string) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	u, ok := model.UUIDBytes(id)
	if !ok {
		return model.ErrNotFound
	}
	if err := tx.maskInputs(t, []string{id}); err != nil {
		return err
	}
	rows, err := tx.q.Query(tx.ctx, "DELETE FROM "+t.name+` WHERE "id" = $1 RETURNING "id"`, u)
	if err != nil {
		return stillNamed(err)
	}
	defer rows.Close()
	gone := rows.Next()
	rows.Close()
	if err := rows.Err(); err != nil {
		return stillNamed(err)
	}
	if !gone {
		return model.ErrNotFound
	}
	return nil
}

// DeleteNaming is UPDATE t SET version = version + 1, deleted_at, deleted_by WHERE field = id AND the row is live (model.LiveSQL): the
// stamps of a delete, on every live record that names id, in one statement. Under SERIALIZABLE its read of the rows that name id conflicts with a raw
// insert that read the parent live (Reference.raw_put_preserves), so one of the two retries.
// Law: SetWrite.const_set_once
func (tx *pgTx) DeleteNaming(resource, field, id string, by model.Stamp) (int64, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return 0, err
	}
	if f, ok := t.r.Field(field); !ok || f.Type != model.Ref {
		return 0, fmt.Errorf("postgres: %s has no edge field %q", resource, field)
	}
	u, ok := model.UUIDBytes(id)
	if !ok {
		return 0, nil
	}
	var who any // NULL for a write with no actor, as the stamp of a delete leaves deleted_by out
	if by.By != "" {
		who = by.By
	}
	tag, err := tx.q.Exec(tx.ctx, "UPDATE "+t.name+` SET "version" = "version" + 1, "deleted_at" = $2, "deleted_by" = $3 WHERE "`+field+`" = $1 AND `+model.LiveSQL, u, by.At, who)
	if err != nil {
		return 0, t.fail(err)
	}
	return tag.RowsAffected(), nil
}

// EraseSet deletes the rows of every id of every resource of set in one statement: WITH d0 AS (DELETE FROM t0 ...), ... SELECT the counts. NO
// ACTION foreign keys are checked at the end of the statement, so a set closed under its edges, a cycle across two tables included, goes
// whole, and 23503 means a record outside it still names a member (model.ErrStillNamed). Each table's AFTER DELETE triggers run inside it.
// Law: Reference.erase_set_of_one
func (tx *pgTx) EraseSet(set map[string][]string) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	var ctes, counts []string
	var args []any
	want := 0
	for i, resource := range slices.Sorted(maps.Keys(set)) {
		t, err := tx.s.table(resource)
		if err != nil {
			return err
		}
		marks := make([]string, 0, len(set[resource]))
		for _, id := range set[resource] {
			u, ok := model.UUIDBytes(id)
			if !ok {
				return model.ErrNotFound
			}
			args = append(args, u)
			marks = append(marks, fmt.Sprintf("$%d", len(args)))
		}
		if len(marks) == 0 {
			continue
		}
		want += len(marks)
		ctes = append(ctes, fmt.Sprintf(`d%d AS (DELETE FROM %s WHERE "id" IN (%s) RETURNING 1)`, i, t.name, strings.Join(marks, ", ")))
		counts = append(counts, fmt.Sprintf("(SELECT count(*) FROM d%d)", i))
	}
	if want == 0 {
		return nil
	}
	if err := tooMany(args); err != nil {
		return err
	}
	for _, resource := range slices.Sorted(maps.Keys(set)) {
		if len(set[resource]) == 0 {
			continue
		}
		if err := tx.maskInputs(tx.s.tables[resource], set[resource]); err != nil { // found above, or the loop returned
			return err
		}
	}
	rows, err := tx.q.Query(tx.ctx, "WITH "+strings.Join(ctes, ", ")+" SELECT "+strings.Join(counts, " + "), args...)
	if err != nil {
		return stillNamed(err)
	}
	defer rows.Close()
	var got int64
	if rows.Next() {
		if err := rows.Scan(&got); err != nil {
			return err
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return stillNamed(err)
	}
	if got != int64(want) {
		return model.ErrNotFound
	}
	return nil
}

// store runs a write that returns the row the database stored and leaves rec as that row: a value a trigger or a generated column
// gave is in the answer, its ETag and its outbox message. No row is the record gone (ErrNotFound; an INSERT always has one).
func (t *table) store(tx *pgTx, sql string, rec model.Record) error {
	args, err := t.args(rec)
	if err != nil {
		return err
	}
	stored, err := t.rows(tx.ctx, tx.writer(), false, true, nil, sql, args...)
	return t.keep(rec, stored, err)
}

// args are the parameters of an INSERT or an UPDATE of rec: the columns z0 writes, a Secret sealed.
func (t *table) args(rec model.Record) ([]any, error) {
	all := t.r.Values(rec)
	args := make([]any, len(t.written))
	for i, c := range t.written {
		args[i] = all[c]
	}
	if err := t.sealArgs(rec, args); err != nil {
		return nil, err
	}
	return args, nil
}

// keep leaves rec as the row the database stored, the first of stored (err the read's): no row is the record gone.
func (t *table) keep(rec model.Record, stored []model.Record, err error) error {
	if err != nil {
		return t.fail(err)
	}
	if len(stored) == 0 {
		return model.ErrNotFound
	}
	clear(rec)
	maps.Copy(rec, stored[0])
	return nil
}
