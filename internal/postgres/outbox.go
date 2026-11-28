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

// The statements of the outbox. Every time is a parameter, never now(), so a test controls the clock. Column order is
// that of model.OutboxTable.
var (
	outboxName = `"` + model.OutboxTable.Name + `"`
	outboxCols = quoteAll(model.OutboxTable.Columns)
	// id and record_id are read as text: pgx hands a uuid column to a string only through the text form.
	outboxSel = `id::text, resource, record_id::text, op, version, actor, created_at, status, attempts, due_at, claimed_by, claimed_until, last_error`
)

func scanMessage(row pgx.Row) (model.Message, error) {
	var (
		m               model.Message
		actor, by, lerr *string
		until           *time.Time
	)
	err := row.Scan(&m.ID, &m.Resource, &m.RecordID, &m.Op, &m.Version, &actor, &m.At, &m.Status, &m.Attempts, &m.Due, &by, &until, &lerr)
	m.At, m.Due = m.At.UTC(), m.Due.UTC()
	if actor != nil {
		m.Actor = *actor
	}
	if by != nil {
		m.ClaimedBy = *by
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
	_, err := tx.q.Exec(tx.ctx, `INSERT INTO `+outboxName+` (`+outboxCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', 0, $7, NULL, NULL, NULL)`,
		m.ID, m.Resource, m.RecordID, m.Op, m.Version, nullable(m.Actor), m.At)
	return err
}

// Claim buries the claimed messages whose lease ended after their last attempt, then takes one message: FOR UPDATE
// SKIP LOCKED makes two runners that claim at once take two different rows.
func (tx *pgTx) Claim(runner string, now time.Time, lease time.Duration, max int) (model.Message, bool, error) {
	if !tx.write {
		return model.Message{}, false, model.ErrReadOnly
	}
	if _, err := tx.q.Exec(tx.ctx, `UPDATE `+outboxName+` SET status = 'dead', claimed_by = NULL, claimed_until = NULL,
		last_error = 'the lease ended after the last attempt' WHERE status = 'claimed' AND claimed_until <= $1 AND attempts >= $2`, now, max); err != nil {
		return model.Message{}, false, err
	}
	m, err := scanMessage(tx.q.QueryRow(tx.ctx, `UPDATE `+outboxName+` SET status = 'claimed', claimed_by = $1, claimed_until = $2, attempts = attempts + 1
		WHERE id = (SELECT id FROM `+outboxName+` WHERE attempts < $4
			AND ((status = 'pending' AND due_at <= $3) OR (status = 'claimed' AND claimed_until <= $3))
			ORDER BY due_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+outboxSel, runner, now.Add(lease), now, max))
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

func (tx *pgTx) Done(id, runner string) (bool, error) {
	return tx.finish(`status = 'delivered'`, id, runner)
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
