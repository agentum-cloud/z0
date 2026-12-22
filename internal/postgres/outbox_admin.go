// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// OutboxJudged is what the policy judged of one outbox row (one message of one handler): its key message_id, the values of every
// column the resource outbox_message shows that can change, and the row's revision (model.OutboxRevision, which every UPDATE raises). Requeue
// and Discard carry all of them in their WHERE, so the row the statement changes is the row the question judged: a row changed since (its
// revision moved) is ErrOutboxStale, and a row at the judged revision is what the policy saw.
type OutboxJudged struct {
	MessageID string
	Status    string
	Attempts  int64
	LastError *string
	Due       string // the Record's text of a time (model.TimeText)
	Revision  int64
}

// OutboxStep is one statement of an operator on one row: a requeue, or a discard.
type OutboxStep struct {
	Judged  OutboxJudged
	Discard bool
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

// judged is the WHERE every statement of this file begins with: the row by its own key, the judged values and the judged revision.
const judged = `message_id = $1::uuid AND status = $2 AND attempts = $3 AND last_error IS NOT DISTINCT FROM $4 AND due_at = $5::timestamptz AND revision = $6`

// requeueSQL puts a dead row back to pending with no attempt, so a runner claims it again. It inserts no row, so no handler hears of it. The due
// time stays: a dead row was claimed, so it is due. A late Done of a holder that outlived the lease still delivers (Done matches the status, not
// the holder), and a row that is not dead, a claimed one above all, is never changed: the lease law of the runner is untouched.
// Law: Outbox.requeue_only_dead
var requeueSQL = `UPDATE "` + model.OutboxTable.Name + `" SET status = 'pending', attempts = 0, claimed_by = NULL, claimed_until = NULL WHERE ` + judged + ` AND status = 'dead'`

// discardSQL deletes a row that is dead, or an orphan: a row of a handler that no live instance of the deployment runs (no entry of the registry
// names it with a heartbeat within B, on PostgreSQL's clock), that is not held (not claimed, or claimed with a lease that ran out: its holder is
// gone and no runner of a removed handler takes it back). The judgement is the registry's, whichever instance serves the discard, never a
// request's: the NOT EXISTS reads the registry at the statement's snapshot, and the lease guard is rechecked on the row it locks.
// Law: Outbox.discard_only_dead_or_orphan
var discardSQL = `DELETE FROM ` + outboxName + ` WHERE ` + judged +
	` AND (status = 'dead' OR (NOT EXISTS (SELECT 1 FROM ` + instancesName + ` i WHERE ` + outboxName + `.handler = ANY(i.handlers) AND i.beat_at >= ` + liveSince +
	`) AND (status <> 'claimed' OR claimed_until < now())))`

// Requeue is OutboxSteps of one requeue of the dead row j.
func (s *Store) Requeue(ctx context.Context, j OutboxJudged) error {
	_, err := s.OutboxSteps(ctx, []OutboxStep{{Judged: j}}, false)
	return err
}

// Discard is OutboxSteps of one discard of the row j, dead or an orphan. A row of a live handler that is not dead is ErrOutboxNotDead.
func (s *Store) Discard(ctx context.Context, j OutboxJudged) error {
	_, err := s.OutboxSteps(ctx, []OutboxStep{{Judged: j, Discard: true}}, false)
	return err
}

// errDryRun rolls the transaction of a dry run of OutboxSteps back.
var errDryRun = errors.New("postgres: a dry run of the outbox steps")

// OutboxSteps runs the statements of an operator on rows, in order, in ONE transaction at READ COMMITTED: each one by its row's message_id, the
// judged values and the judged revision, so it reads and locks its own row only (no other row and no other table is read). The first that
// changes no row rolls the whole transaction back, and failed is its index; one read of that row, in the same transaction, tells why (the
// error only: the statement already ran): ErrOutboxGone, ErrOutboxNotDead for a row at its judged revision, ErrOutboxStale for one that changed
// (a row named twice is changed by the first statement: the second meets it changed). dry rolls the transaction back when every statement passed.
// An error that is no step's (a BEGIN that failed, on the first try or after a step's deadlock was run again; the COMMIT) names none: failed is -1.
// Law: OverridePaths.req_batch_all_or_none
func (s *Store) OutboxSteps(ctx context.Context, steps []OutboxStep, dry bool) (failed int, err error) {
	failed = -1
	var stepErr error // the error of the step failed, maybe of an earlier try
	at := func(i int, err error) error { failed, stepErr = i, err; return err }
	err = s.runWith(ctx, RunOptions{ReadCommitted: true}, func(tx pgx.Tx) error {
		for i, st := range steps {
			j := st.Judged
			args := []any{j.MessageID, j.Status, j.Attempts, j.LastError, j.Due, j.Revision}
			stmt := requeueSQL
			if st.Discard {
				stmt = discardSQL
			}
			tag, err := tx.Exec(ctx, stmt, args...)
			if err != nil {
				return at(i, err)
			}
			if tag.RowsAffected() == 1 {
				continue
			}
			var rev int64
			err = tx.QueryRow(ctx, `SELECT revision FROM "`+model.OutboxTable.Name+`" WHERE message_id = $1::uuid`, j.MessageID).Scan(&rev)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				err = ErrOutboxGone
			case err != nil:
			case rev == j.Revision:
				err = ErrOutboxNotDead
			default:
				err = ErrOutboxStale
			}
			return at(i, err)
		}
		if dry {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		err = nil
	}
	if !errors.Is(err, stepErr) {
		failed = -1
	}
	return failed, err
}
