// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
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
	outboxIns = insertStmt(model.OutboxTable, map[string]string{"id": "$1", "resource": "$2", "record_id": "$3", "op": "$4", "version": "$5",
		"actor": "$6", "created_at": "$7", "status": "'pending'", "attempts": "0", "due_at": "$7", "action": "$8", "request_id": "$9"})
)

func scanMessage(row pgx.Row) (model.Message, error) {
	var (
		m                            model.Message
		actor, by, lerr, action, rid *string
		until                        *time.Time
	)
	err := row.Scan(receivers(model.OutboxTable, map[string]any{"id": &m.ID, "resource": &m.Resource, "record_id": &m.RecordID, "op": &m.Op,
		"version": &m.Version, "actor": &actor, "created_at": &m.At, "status": &m.Status, "attempts": &m.Attempts, "due_at": &m.Due,
		"claimed_by": &by, "claimed_until": &until, "last_error": &lerr, "action": &action, "request_id": &rid})...)
	m.At, m.Due = m.At.UTC(), m.Due.UTC()
	if actor != nil {
		m.Actor = *actor
	}
	if by != nil {
		m.ClaimedBy = *by
	}
	if action != nil {
		m.Action = *action
	}
	if rid != nil {
		m.RequestID = *rid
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
	_, err := tx.q.Exec(tx.ctx, outboxIns,
		m.ID, m.Resource, m.RecordID, m.Op, m.Version, nullable(m.Actor), m.At, nullable(m.Action), nullable(m.RequestID))
	return err
}

// claimSQL takes the first message to deliver. Its ORDER BY is the column list of the index of the rows still to deliver
// (model.OutboxTable): when the two differ the database sorts every due row for each claim.
var claimSQL = `UPDATE ` + outboxName + ` SET status = 'claimed', claimed_by = $1, claimed_until = $2, attempts = attempts + 1
	WHERE id = (SELECT id FROM ` + outboxName + `
		WHERE (status = 'pending' AND due_at <= $3) OR (status = 'claimed' AND claimed_until <= $3)
		ORDER BY due_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
	RETURNING ` + outboxSel

// Claim takes one message in one indexed statement (the index of the rows still to deliver, ordered by due time): FOR UPDATE
// SKIP LOCKED makes two runners that claim at once take two different rows. It never reads the rest of the table, so under
// SERIALIZABLE it takes no lock that the writes of the app would conflict with.
func (tx *pgTx) Claim(runner string, now time.Time, lease time.Duration) (model.Message, bool, error) {
	if !tx.write {
		return model.Message{}, false, model.ErrReadOnly
	}
	m, err := scanMessage(tx.q.QueryRow(tx.ctx, claimSQL, runner, now.Add(lease), now))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Message{}, false, nil
	}
	return m, err == nil, err
}

// finish runs an UPDATE that only the runner that holds the message may make.
func (tx *pgTx) finish(set, id, runner string, args ...any) (bool, error) {
	if !tx.write {
		return false, model.ErrReadOnly
	}
	n := len(args)
	tag, err := tx.q.Exec(tx.ctx, `UPDATE `+outboxName+` SET `+set+`, claimed_by = NULL, claimed_until = NULL WHERE id = $`+strconv.Itoa(n+1)+
		` AND status = 'claimed' AND claimed_by = $`+strconv.Itoa(n+2), append(args, id, runner)...)
	return tag.RowsAffected() == 1, err
}

// Done delivers the message whoever holds it, unless it is delivered already: a handler that succeeded after its lease ended
// has done the effect, so the success counts (pending, claimed by another runner and dead alike). Retry and Bury keep the
// holder guard of finish: a stale failure must not undo the claim of the runner that holds the message now.
func (tx *pgTx) Done(id, _ string) (bool, error) {
	if !tx.write {
		return false, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, `UPDATE `+outboxName+` SET status = 'delivered', claimed_by = NULL, claimed_until = NULL WHERE id = $1 AND status <> 'delivered'`, id)
	return tag.RowsAffected() == 1, err
}

func (tx *pgTx) Retry(id, runner string, due time.Time, lastErr string) (bool, error) {
	return tx.finish(`status = 'pending', due_at = $1, last_error = $2`, id, runner, due, lastErr)
}

func (tx *pgTx) Bury(id, runner, lastErr string) (bool, error) {
	return tx.finish(`status = 'dead', last_error = $1`, id, runner, lastErr)
}

func (tx *pgTx) Message(id string) (model.Message, bool, error) {
	u, ok := model.UUIDBytes(id)
	if !ok {
		return model.Message{}, false, nil
	}
	m, err := scanMessage(tx.q.QueryRow(tx.ctx, `SELECT `+outboxSel+` FROM `+outboxName+` WHERE id = $1`, u))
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
