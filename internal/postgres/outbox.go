// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

// The statements of the outbox are built from model.OutboxTable and name every column they use (see keys.go). Every time of a row is
// a parameter, never now(), so a test controls the clock (the liveness of an instance is the exception: its heartbeat and the claim's fence are
// PostgreSQL's now() alone); message_id is its default gen_random_uuid(): the key of a row for an operator's retry or discard (outbox_admin.go).
// The insert never names it (model.OutboxTable.Defaults).
var (
	outboxName = `"` + model.OutboxTable.Name + `"`
	outboxSel  = selectList(model.OutboxTable)
)

// outboxInsAll writes all the rows of one write with one statement: a message is written pending, with no attempt and due when it was
// written; the claim columns and the error stay NULL. The arrays are the columns of the rows in order, a tag list is a JSON array of
// text (NULL for none).
var outboxInsAll = insertSelect(model.OutboxTable, map[string]string{"id": "m.id::uuid", "handler": "m.handler", "resource": "m.resource", "record_id": "m.record_id::uuid",
	"op": "m.op", "version": "m.version", "actor": "m.actor", "created_at": "m.at", "status": "'pending'", "attempts": "0", "due_at": "m.at", "action": "m.action",
	"request_id": "m.request_id", "tags": "CASE WHEN m.tags IS NULL THEN NULL ELSE ARRAY(SELECT jsonb_array_elements_text(m.tags::jsonb)) END", "internal_by": "m.internal_by", "kind": "m.kind", "via": "m.via"},
	`unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::bigint[], $7::text[], $8::timestamptz[], $9::text[], $10::text[], $11::text[], $12::text[], $13::text[], $14::text[])
	AS m(id, handler, resource, record_id, op, version, actor, at, action, request_id, tags, internal_by, kind, via)`)

func scanMessage(row pgx.Row) (model.Message, error) {
	var (
		m                                model.Message
		actor, by, lerr, action, rid, ib *string
		kind, via                        *string
		until                            *time.Time
	)
	err := row.Scan(receivers(model.OutboxTable, map[string]any{"id": &m.ID, "handler": &m.Handler, "resource": &m.Resource, "record_id": &m.RecordID, "op": &m.Op,
		"version": &m.Version, "actor": &actor, "created_at": &m.At, "status": &m.Status, "attempts": &m.Attempts, "due_at": &m.Due,
		"claimed_by": &by, "claimed_until": &until, "last_error": &lerr, "action": &action, "request_id": &rid, "tags": &m.Tags, "internal_by": &ib, "kind": &kind, "via": &via})...)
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
		m.Action = *action
	}
	if rid != nil {
		m.RequestID = *rid
	}
	if ib != nil {
		m.InternalBy = *ib
	}
	if kind != nil {
		m.Kind = model.Kind(*kind)
	}
	if via != nil {
		m.Via = *via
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

// EnqueueAll writes every row of ms in one statement, which is issued for none as well (a write through z0.Do: what a write costs does not tell
// how many handlers it selected).
// Law: Outbox.outbox_atomic_all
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
		kinds, vias                         = make([]*string, n), make([]*string, n)
	)
	for i, m := range ms {
		if err := model.CheckTags(m.Tags); err != nil {
			return err
		}
		ids[i], handlers[i], resources[i], recs[i], ops[i], versions[i], ats[i] = m.ID, m.Handler, m.Resource, m.RecordID, string(m.Op), m.Version, m.At
		actors[i], actions[i], rids[i], ibs[i] = nullable(m.Actor), nullable(m.Action), nullable(m.RequestID), nullable(m.InternalBy)
		kinds[i], vias[i] = nullable(string(m.Kind)), nullable(m.Via)
		if len(m.Tags) > 0 {
			b, err := json.Marshal(m.Tags)
			if err != nil {
				return err
			}
			tags[i] = nullable(string(b))
		}
	}
	_, err := tx.q.Exec(tx.ctx, tx.platformSQL(outboxInsAll), ids, handlers, resources, recs, ops, versions, actors, ats, actions, rids, tags, ibs, kinds, vias)
	return err
}

// instancesName is the registry of the instances (model.OutboxInstancesTable).
var instancesName = `"` + model.OutboxInstancesTable.Name + `"`

// liveSince is the oldest heartbeat that keeps an instance live: B before PostgreSQL's now(), never a Go time.
var liveSince = fmt.Sprintf(`now() - interval '%d seconds'`, int(model.InstanceLive/time.Second))

// claimSQL takes the first rows of one handler to deliver, as many as $1 has claim ids, and gives each row its own: the row whose id is at
// position i of the array c gathered is claimed by $1[i]. Its inner WHERE and ORDER BY are the column list of the index of the rows still to
// deliver (model.OutboxTable): when they differ the database sorts every due row of the handler for each claim. The rows are locked once, in
// the MATERIALIZED c (a sub-select under IN may run again), and the UPDATE finds them by the key through an InitPlan array, so even a generic
// plan reads the primary key, never the table (a join with c makes it hash the whole table). The fence ($5, the Store's instance) takes a row
// only while that instance is live and runs the handler: an instance whose heartbeat stopped claims nothing, so no lease outlives its last beat
// by more than B + L. It is the one statement that writes a claimed_until in the future (Instances must 10).
// Law: Outbox.batch_is_fold
var claimSQL = `WITH c AS MATERIALIZED (SELECT array_agg(id) AS ids FROM (SELECT id FROM ` + outboxName + `
		WHERE handler = $4 AND ((status = 'pending' AND due_at <= $3) OR (status = 'claimed' AND claimed_until <= $3))
			AND EXISTS (SELECT 1 FROM ` + instancesName + ` WHERE id = $5::uuid AND $4 = ANY(handlers) AND beat_at >= ` + liveSince + `)
			ORDER BY due_at, id LIMIT cardinality($1::text[]) FOR UPDATE SKIP LOCKED) due)
	UPDATE ` + outboxName + ` SET status = 'claimed', claimed_by = ($1::text[])[array_position((SELECT ids FROM c), id)], claimed_until = $2, attempts = attempts + 1
	WHERE handler = $4 AND id = ANY((SELECT ids FROM c)::uuid[])
	RETURNING ` + outboxSel

// Claim takes up to len(claims) rows of handler in one indexed statement (the index of the rows still to deliver, ordered by due time), each
// under its own claim id: FOR UPDATE SKIP LOCKED makes two claims at once take different rows. It never reads the rest of the table, so
// under SERIALIZABLE it takes no lock that the writes of the app would conflict with. It is fenced by the Store's instance (claimSQL).
// Law: Outbox.claim_exclusive
func (tx *pgTx) Claim(claims []string, handler string, now time.Time, lease time.Duration) ([]model.Message, error) {
	switch {
	case !tx.write:
		return nil, model.ErrReadOnly
	case len(claims) == 0: // a NULL array would be LIMIT NULL, no limit
		return nil, nil
	}
	// the fence: the Store's own instance, live and running handler
	// Law: Instances.dead_claim_released
	rows, err := tx.q.Query(tx.ctx, claimSQL, claims, now.Add(lease), now, handler, tx.s.instance)
	if err != nil { //mutant:equivalent drop-cond tx.q is a pgx transaction, whose Rows carry the error of Query, which CollectRows answers
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Message, error) { return scanMessage(row) })
}

// finish runs an UPDATE that only the claim that holds the row (id, handler) may make.
func (tx *pgTx) finish(set, id, handler, claim string, args ...any) (bool, error) {
	if !tx.write {
		return false, model.ErrReadOnly
	}
	n := len(args)
	tag, err := tx.q.Exec(tx.ctx, `UPDATE `+outboxName+` SET `+set+`, claimed_by = NULL, claimed_until = NULL WHERE id = $`+strconv.Itoa(n+1)+
		` AND handler = $`+strconv.Itoa(n+2)+` AND status = 'claimed' AND claimed_by = $`+strconv.Itoa(n+3), append(args, id, handler, claim)...)
	return tag.RowsAffected() == 1, err
}

// Done delivers the row whoever holds it, unless it is delivered already: a handler that succeeded after its lease ended
// has done the effect, so the success counts (pending, claimed by another runner and dead alike). Fail, Wait and Bury keep
// the holder guard of finish: a stale failure must not undo the claim of the runner that holds the row now.
func (tx *pgTx) Done(id, handler, _ string) (bool, error) {
	if !tx.write {
		return false, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, `UPDATE `+outboxName+` SET status = 'delivered', claimed_by = NULL, claimed_until = NULL WHERE id = $1 AND handler = $2 AND status <> 'delivered'`, id, handler)
	return tag.RowsAffected() == 1, err
}

func (tx *pgTx) Fail(id, handler, claim string, due time.Time, lastErr string) (bool, error) {
	return tx.finish(`status = 'pending', due_at = $1, last_error = $2`, id, handler, claim, due, lastErr)
}

// Wait gives the attempt of the claim back: the handler asked to be called again at due, which is no failure.
func (tx *pgTx) Wait(id, handler, claim string, due time.Time) (bool, error) {
	return tx.finish(`status = 'pending', due_at = $1, attempts = attempts - 1`, id, handler, claim, due)
}

func (tx *pgTx) Bury(id, handler, claim, lastErr string) (bool, error) {
	return tx.finish(`status = 'dead', last_error = $1`, id, handler, claim, lastErr)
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

// PurgeOutbox deletes at most model.PurgeBatch delivered rows, so one transaction holds a bounded number of row locks and a bounded WAL record;
// the caller asks again while it deletes that many. It scans the table: the partial index holds only the rows still to deliver.
// ponytail: an index on created_at where delivered if the scan of a big table shows in the hourly purge.
func (tx *pgTx) PurgeOutbox(before time.Time) (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, `DELETE FROM `+outboxName+` WHERE (id, handler) IN (SELECT id, handler FROM `+outboxName+
		` WHERE status = 'delivered' AND created_at < $1 LIMIT $2)`, before, model.PurgeBatch)
	return int(tag.RowsAffected()), err
}

// PruneInstances deletes the registry entries whose heartbeat is older than K (model.InstanceKeep >= B), by PostgreSQL's clock: one
// statement, which changes no liveness, since an entry that old is live for no instant from now on.
// Law: Instances.purge_keeps_live
func (tx *pgTx) PruneInstances() (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	tag, err := tx.q.Exec(tx.ctx, `DELETE FROM `+instancesName+` WHERE beat_at < now() - interval '`+strconv.Itoa(int(model.InstanceKeep/time.Second))+` seconds'`)
	return int(tag.RowsAffected()), err
}

// Beat writes the heartbeat of this Store's instance: its id, the names of the handlers it runs, and PostgreSQL's now(), never a Go time. One
// statement at READ COMMITTED (the registry is the outbox's: no SERIALIZABLE transaction reads it). The start of an app beats once before its
// first write and its first runner, then every model.InstanceBeat.
// Law: Instances.live_instance_keeps_row
func (s *Store) Beat(ctx context.Context, handlers []string) error {
	return s.runWith(ctx, RunOptions{ReadCommitted: true}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+instancesName+` (id, handlers, beat_at) VALUES ($1::uuid, $2::text[], now())
			ON CONFLICT (id) DO UPDATE SET handlers = EXCLUDED.handlers, beat_at = now()`, s.instance, append([]string{}, handlers...))
		return err
	})
}

// Leave deletes the entry of this Store's instance, so its handlers are no longer live through it at once: a graceful stop, after its runners,
// its server and its heartbeat have stopped (a beat after it would put the entry back). One statement at READ COMMITTED.
// Law: Instances.restart_changed_set
func (s *Store) Leave(ctx context.Context) error {
	return s.runWith(ctx, RunOptions{ReadCommitted: true}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM `+instancesName+` WHERE id = $1::uuid`, s.instance)
		return err
	})
}
