// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// OutboxJudged is what the policy judged of one outbox row (one message of one handler): its key message_id and the values of every
// column the resource outbox_message shows that can change. Requeue and Discard carry all of them in their WHERE, so the row the statement
// changes is the row the question judged: a value that changed since is ErrOutboxStale, and a value that is equal is what the policy saw.
type OutboxJudged struct {
	MessageID string
	Status    string
	Attempts  int64
	LastError *string
	Due       string // the Record's text of a time (model.TimeText)
}

var (
	// ErrOutboxGone is the answer for a message_id no row has.
	ErrOutboxGone = errors.New("postgres: no such outbox row")
	// ErrOutboxNotDead is the answer for a row that is as it was judged and is not one the statement may change: not dead (a retry), not dead and
	// not an orphan (a discard).
	ErrOutboxNotDead = errors.New("postgres: the outbox row is not dead")
	// ErrOutboxStale is the answer for a row whose status, attempts, last_error or due_at changed after the policy judged it.
	ErrOutboxStale = errors.New("postgres: the outbox row changed after it was judged")
)

// judged is the WHERE every statement of this file begins with: the row by its own key and the judged values.
const judged = `message_id = $1::uuid AND status = $2 AND attempts = $3 AND last_error IS NOT DISTINCT FROM $4 AND due_at = $5::timestamptz`

// Requeue puts the dead row j back to pending with no attempt, so a runner claims it again. One statement at READ COMMITTED, by message_id and
// the judged values; it inserts no row, so no handler hears of it. The due time stays: a dead row was claimed, so it is due. A late Done of a
// holder that outlived the lease still delivers (Done matches the status, not the holder), and a row that is not dead, a claimed one above all,
// is never changed: the lease law of the runner is untouched.
// Law: Outbox.requeue_only_dead
func (s *Store) Requeue(ctx context.Context, j OutboxJudged) error {
	return s.outboxAdmin(ctx, j, `UPDATE "`+model.OutboxTable.Name+`" SET status = 'pending', attempts = 0, claimed_by = NULL, claimed_until = NULL WHERE `+judged+` AND status = 'dead'`)
}

// Discard deletes the row j when it is dead, or when it is an orphan: a row of a handler this instance does not run (Store.Handlers, which has
// at least one: a Store with none discards no orphan), that is not held (not claimed, or claimed with a lease that ran out: its holder is
// gone and no runner of a removed handler takes it back), and was enqueued before this instance started (Store.Started, the database's
// instant). One statement at READ COMMITTED, by message_id and the judged values; the handlers and the start are the instance's own, never a
// request's. A row of a live handler that is not dead is ErrOutboxNotDead.
// Law: Outbox.discard_only_dead_or_orphan
func (s *Store) Discard(ctx context.Context, j OutboxJudged) error {
	return s.outboxAdmin(ctx, j, `DELETE FROM "`+model.OutboxTable.Name+`" WHERE `+judged+
		` AND (status = 'dead' OR (cardinality($6::text[]) > 0 AND handler <> ALL($6::text[]) AND (status <> 'claimed' OR claimed_until < now()) AND enqueued_at < $7::timestamptz))`,
		append([]string{}, s.Handlers...), s.Started)
}

// outboxAdmin runs the one statement stmt of an operator on the row j at READ COMMITTED. When it changes no row, one read of the row tells why
// (the error only: the statement already ran), in the same transaction.
func (s *Store) outboxAdmin(ctx context.Context, j OutboxJudged, stmt string, extra ...any) error {
	return s.runWith(ctx, RunOptions{ReadCommitted: true}, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, stmt, append([]any{j.MessageID, j.Status, j.Attempts, j.LastError, j.Due}, extra...)...)
		if err != nil || tag.RowsAffected() == 1 {
			return err
		}
		var (
			status   string
			attempts int64
			lerr     *string
			due      time.Time
		)
		err = tx.QueryRow(ctx, `SELECT status, attempts, last_error, due_at FROM "`+model.OutboxTable.Name+`" WHERE message_id = $1::uuid`, j.MessageID).Scan(&status, &attempts, &lerr, &due)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrOutboxGone
		case err != nil:
			return err
		case status == j.Status && attempts == j.Attempts && (lerr == nil) == (j.LastError == nil) && (lerr == nil || *lerr == *j.LastError) && model.TimeText(due) == j.Due:
			return ErrOutboxNotDead
		}
		return ErrOutboxStale
	})
}
