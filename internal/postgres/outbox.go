// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// The statements of the outbox are built from model.OutboxTable and name every column they use (see keys.go). Every time is
// a parameter, never now(), so a test controls the clock.
var (
	outboxName = `"` + model.OutboxTable.Name + `"`
	outboxSel  = selectList(model.OutboxTable)
	// a message is written pending, with no attempt and due when it was written; the claim columns and the error stay NULL
	outboxIns = insertStmt(model.OutboxTable, map[string]string{"id": "$1", "handler": "$2", "resource": "$3", "record_id": "$4", "op": "$5",
		"version": "$6", "actor": "$7", "created_at": "$8", "status": "'pending'", "attempts": "0", "due_at": "$8", "action": "$9", "request_id": "$10", "tags": "$11", "internal_by": "$12"})
)

// outboxInsAll writes all the rows of one write with one statement, the same rows outboxIns writes one by one: the arrays are the columns
// of the rows in order, a tag list is a JSON array of text (NULL for none).
var outboxInsAll = insertSelect(model.OutboxTable, map[string]string{"id": "m.id::uuid", "handler": "m.handler", "resource": "m.resource", "record_id": "m.record_id::uuid",
	"op": "m.op", "version": "m.version", "actor": "m.actor", "created_at": "m.at", "status": "m.status", "attempts": "0", "due_at": "m.at", "action": "m.action",
	"request_id": "m.request_id", "tags": "CASE WHEN m.tags IS NULL THEN NULL ELSE ARRAY(SELECT jsonb_array_elements_text(m.tags::jsonb)) END", "internal_by": "m.internal_by",
	"last_error": "m.last_error"},
	`unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::bigint[], $7::text[], $8::timestamptz[], $9::text[], $10::text[], $11::text[], $12::text[], $13::text[], $14::text[])
	AS m(id, handler, resource, record_id, op, version, actor, at, action, request_id, tags, internal_by, status, last_error)`)

func scanMessage(row pgx.Row) (model.Message, error) {
	var (
		m                                model.Message
		actor, by, lerr, action, rid, ib *string
		until                            *time.Time
	)
	err := row.Scan(receivers(model.OutboxTable, map[string]any{"id": &m.ID, "handler": &m.Handler, "resource": &m.Resource, "record_id": &m.RecordID, "op": &m.Op,
		"version": &m.Version, "actor": &actor, "created_at": &m.At, "status": &m.Status, "attempts": &m.Attempts, "due_at": &m.Due,
		"claimed_by": &by, "claimed_until": &until, "last_error": &lerr, "action": &action, "request_id": &rid, "tags": &m.Tags, "internal_by": &ib})...)
	m.At, m.Due = m.At.UTC(), m.Due.UTC()
	if len(m.Tags) == 0 {
		m.Tags = nil // NULL and an empty array read back alike
	}
	if actor != nil {
		m.Actor = *actor
	}
	if by != nil {
		m.ClaimedBy = *by
	}
	if action != nil {
		m.Move = *action
	}
	if rid != nil {
		m.RequestID = *rid
	}
	if ib != nil {
		m.InternalBy = *ib
	}
	if until != nil {
		m.ClaimedUntil = until.UTC()
	}
	if lerr != nil {
		m.LastError = *lerr
	}
	return m, err
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (tx *pgTx) Enqueue(m model.Message) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	if err := model.CheckTags(m.Tags); err != nil {
		return err
	}
	var tags []string // NULL for none: the column is NULL for a row without tags
	if len(m.Tags) > 0 {
		tags = m.Tags
	}
	_, err := tx.q.Exec(tx.ctx, outboxIns,
		m.ID, m.Handler, m.Resource, m.RecordID, m.Op, m.Version, nullable(m.Actor), m.At, nullable(m.Move), nullable(m.RequestID), tags, nullable(m.InternalBy))
	return err
}

// EnqueueAll is Enqueue of every row of ms in one statement, which is issued for none as well (z0.Wrote: what a write costs does not tell
// how many handlers it selected).
func (tx *pgTx) EnqueueAll(ms []model.Message) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	n := len(ms)
	var (
		ids, handlers, resources, recs, ops = make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
		versions                            = make([]int64, n)
		ats                                 = make([]time.Time, n)
		actors, actions, rids, tags, ibs    = make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n)
		statuses, lerrs                     = make([]string, n), make([]*string, n)
	)
	for i, m := range ms {
		statuses[i], lerrs[i] = model.MsgPending, nullable(m.LastError)
		if m.Status == model.MsgDead { // a row born dead (z0.Wrote: the Match of its handler failed); every other row is written pending
			statuses[i] = model.MsgDead
		}
		if err := model.CheckTags(m.Tags); err != nil {
			return err
		}
		ids[i], handlers[i], resources[i], recs[i], ops[i], versions[i], ats[i] = m.ID, m.Handler, m.Resource, m.RecordID, string(m.Op), m.Version, m.At
		actors[i], actions[i], rids[i], ibs[i] = nullable(m.Actor), nullable(m.Move), nullable(m.RequestID), nullable(m.InternalBy)
		if len(m.Tags) > 0 {
			b, err := json.Marshal(m.Tags)
			if err != nil {
				return err
			}
			tags[i] = nullable(string(b))
		}
	}
	_, err := tx.q.Exec(tx.ctx, outboxInsAll, ids, handlers, resources, recs, ops, versions, actors, ats, actions, rids, tags, ibs, statuses, lerrs)
	return err
}

// claimSQL takes the first row of one handler to deliver. Its WHERE and ORDER BY are the column list of the index of the rows
// still to deliver (model.OutboxTable): when they differ the database sorts every due row of the handler for each claim.
var claimSQL = `UPDATE ` + outboxName + ` SET status = 'claimed', claimed_by = $1, claimed_until = $2, attempts = attempts + 1
	WHERE (id, handler) = (SELECT id, handler FROM ` + outboxName + `
		WHERE handler = $4 AND ((status = 'pending' AND due_at <= $3) OR (status = 'claimed' AND claimed_until <= $3))
			AND last_error IS DISTINCT FROM '` + model.MatchFailedError + `'
		ORDER BY due_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
	RETURNING ` + outboxSel

// Claim takes one row of handler in one indexed statement (the index of the rows still to deliver, ordered by due time): FOR
// UPDATE SKIP LOCKED makes two runners that claim at once take two different rows. It never reads the rest of the table, so
// under SERIALIZABLE it takes no lock that the writes of the app would conflict with.
func (tx *pgTx) Claim(runner, handler string, now time.Time, lease time.Duration) (model.Message, bool, error) {
	if !tx.write {
		return model.Message{}, false, model.ErrReadOnly
	}
	m, err := scanMessage(tx.q.QueryRow(tx.ctx, claimSQL, runner, now.Add(lease), now, handler))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Message{}, false, nil
	}
	return m, err == nil, err
}

// finish runs an UPDATE that only the runner that holds the row (id, handler) may make.
func (tx *pgTx) finish(set, id, handler, runner string, args ...any) (bool, error) {
	if !tx.write {
		return false, model.ErrReadOnly
	}
	n := len(args)
	tag, err := tx.q.Exec(tx.ctx, `UPDATE `+outboxName+` SET `+set+`, claimed_by = NULL, claimed_until = NULL WHERE id = $`+strconv.Itoa(n+1)+
		` AND handler = $`+strconv.Itoa(n+2)+` AND status = 'claimed' AND claimed_by = $`+strconv.Itoa(n+3), append(args, id, handler, runner)...)
	return tag.RowsAffected() == 1, err
}

// Done delivers the row whoever holds it, unless it is delivered already: a handler that succeeded after its lease ended
// has done the effect, so the success counts (pending, claimed by another runner and dead alike). Retry, Wait and Bury keep
// the holder guard of finish: a stale failure must not undo the claim of the runner that holds the row now.
func (tx *pgTx) Done(id, handler, _ string) (bool, error) {
	if !tx.write {
		return false, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, `UPDATE `+outboxName+` SET status = 'delivered', claimed_by = NULL, claimed_until = NULL WHERE id = $1 AND handler = $2 AND status <> 'delivered'`, id, handler)
	return tag.RowsAffected() == 1, err
}

func (tx *pgTx) Retry(id, handler, runner string, due time.Time, lastErr string) (bool, error) {
	return tx.finish(`status = 'pending', due_at = $1, last_error = $2`, id, handler, runner, due, model.HandlerError(lastErr))
}

// Wait gives the attempt of the claim back: the handler asked to be called again at due, which is no failure.
func (tx *pgTx) Wait(id, handler, runner string, due time.Time) (bool, error) {
	return tx.finish(`status = 'pending', due_at = $1, attempts = attempts - 1`, id, handler, runner, due)
}

func (tx *pgTx) Bury(id, handler, runner, lastErr string) (bool, error) {
	return tx.finish(`status = 'dead', last_error = $1`, id, handler, runner, model.HandlerError(lastErr))
}

func (tx *pgTx) Message(id, handler string) (model.Message, bool, error) {
	u, ok := model.UUIDBytes(id)
	if !ok {
		return model.Message{}, false, nil
	}
	m, err := scanMessage(tx.q.QueryRow(tx.ctx, `SELECT `+outboxSel+` FROM `+outboxName+` WHERE id = $1 AND handler = $2`, u, handler))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Message{}, false, nil
	}
	return m, err == nil, err
}

// PurgeOutbox scans the table: the partial index holds only the rows still to deliver.
// ponytail: an index on created_at where delivered if the scan of a big table shows in the hourly purge.
func (tx *pgTx) PurgeOutbox(before time.Time) (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, `DELETE FROM `+outboxName+` WHERE status = 'delivered' AND created_at < $1`, before)
	return int(tag.RowsAffected()), err
}
