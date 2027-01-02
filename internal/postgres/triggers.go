// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5"
)

func (tx *pgTx) TriggerDecided(key string) (bool, error) {
	var ok bool
	err := tx.q.QueryRow(tx.ctx, tx.platformSQL(`SELECT EXISTS (SELECT FROM "z0_flow_triggers" WHERE trigger_key=$1)`), key).Scan(&ok)
	return ok, err
}

// Use the predicate of the partial unique index verbatim.
// Law: FlowDelivery.one_start
func (tx *pgTx) LiveRun(fid, record string) (string, error) {
	var id string
	err := tx.q.QueryRow(tx.ctx, `SELECT id::text FROM `+tx.s.tables[model.ResFlowRun].name+` WHERE flow_id=$1 AND record_id=$2 AND `+model.LiveRunWhere(), fid, record).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// Never ON CONFLICT DO NOTHING: a losing create must roll back with this insert.
// Law: FlowDelivery.same_pair
func (tx *pgTx) DecideTrigger(key, result, version, record, run string) error {
	_, err := tx.q.Exec(tx.ctx, tx.platformSQL(`INSERT INTO "z0_flow_triggers" (trigger_key,result,decided_at,version_id,record_id,run_id)
 VALUES ($1,$2,CASE WHEN $4::uuid IS NOT NULL THEN now() END,CASE WHEN $4::uuid IS NOT NULL THEN $3::uuid END,$4::uuid,NULLIF($5,'')::uuid)`), key, result, version, nullableID(record), run)
	return err
}

func nullableID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

const recentTrigger = `decided_at > now() - interval '168 hours'`
const clearTrigger = `UPDATE "z0_flow_triggers" SET decided_at=NULL,version_id=NULL,record_id=NULL,run_id=NULL WHERE `

// DatePage returns only the ids whose current instant still needs a decision.
// The anti-join resumes a scan without storing a second copy of an erased
// record's id. Within a pass the primary key carries us past refused creates.
// Law: FlowDelivery.replay
func (tx *pgTx) DatePage(resource, field, flow, after string, from, to time.Time, offset time.Duration) ([]string, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, err
	}
	f, ok := t.r.Field(field)
	if !ok || f.Secret || !f.Filter || f.Type != model.Date && f.Type != model.Time {
		return nil, model.ErrNotFound
	}
	if err := tx.readable(t); err != nil {
		return nil, err
	}
	col := pgx.Identifier{"source", field}.Sanitize()
	// The offset as whole microseconds (floor) and remaining nanoseconds.
	delta := time.Unix(0, int64(offset))
	args := []any{from.Add(-offset).UTC(), to.Add(-offset).UTC(), "at:" + flow + ":", delta.UnixMicro(), ":" + strconv.Itoa(delta.Nanosecond()%1000), model.MaxLimit}
	next := ""
	if after != "" {
		next = " AND id > $7"
		args = append(args, after)
	}
	// extract(epoch) is exact numeric, in UTC also for a date at midnight.
	sql := `SELECT source.id::text FROM ` + t.name + ` AS source WHERE ` + model.LiveSQL + ` AND ` + col + ` > $1 AND ` + col + ` <= $2` + next +
		` AND NOT EXISTS (SELECT FROM "z0_flow_triggers" WHERE trigger_key =
 encode(sha256(convert_to($3::text || source.id::text || ':' || ((extract(epoch FROM ` + col + `)*1000000)::bigint + $4::bigint)::text || $5::text,'UTF8')),'hex'))
 ORDER BY source.id LIMIT $6`
	rows, err := tx.q.Query(tx.ctx, tx.platformSQL(sql), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Only negative decisions. A write's own delivery may already have decided
// a key since the scan listed it. There is no run to roll back here.
// Law: FlowDelivery.same_pair
func (tx *pgTx) SkipDates(version string, skips []model.DateSkip) ([]string, error) {
	keys, results, records := make([]string, len(skips)), make([]string, len(skips)), make([]string, len(skips))
	for i, s := range skips {
		keys[i], results[i], records[i] = s.Key, s.Reason, s.Record
	}
	rows, err := tx.q.Query(tx.ctx, tx.platformSQL(`WITH skipped AS (INSERT INTO "z0_flow_triggers" (trigger_key,result,decided_at,version_id,record_id)
 SELECT k,r,now(),$1,id::uuid FROM unnest($2::text[],$3::text[],$4::text[]) AS page(k,r,id)
 ON CONFLICT (trigger_key) DO NOTHING RETURNING result,record_id)
 SELECT record_id::text FROM skipped WHERE result='unread'`), version, keys, results, records)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (tx *pgTx) ExpireTriggers(after string, limit int) (next string, count int, err error) {
	err = tx.q.QueryRow(tx.ctx, tx.platformSQL(`WITH batch AS (
 SELECT trigger_key FROM "z0_flow_triggers" WHERE record_id IS NOT NULL AND NOT (`+recentTrigger+`)
 AND trigger_key > $1 ORDER BY trigger_key LIMIT $2 FOR UPDATE
 ), cleared AS (`+clearTrigger+`trigger_key IN (SELECT trigger_key FROM batch) RETURNING trigger_key)
 SELECT coalesce(max(trigger_key),''),count(*) FROM cleared`), after, limit).Scan(&next, &count)
	return
}

func (tx *pgTx) FlowSkips(version, flow, record string, scope []model.Where) ([]model.Skip, error) {
	t, err := tx.s.table(model.ResFlowRun)
	if err != nil {
		return nil, err
	}
	args := []any{record, version, flow}
	n := hoisting(tx.s.depth(tx.ctx), scope)
	n.tx = model.AskOnce(bounded{tx})
	parts, err := tx.s.conds(t, "", t, scope, params(&args), n, false)
	if err != nil {
		return nil, err
	}
	if err := tooMany(args); err != nil {
		return nil, err
	}
	where := append([]string{model.LiveSQL, "flow_id=$3", "record_id=$1::uuid::text"}, parts...)
	sql := n.with() + `SELECT s.decided_at,s.result FROM "z0_flow_triggers" s
 LEFT JOIN (SELECT id FROM ` + t.name + n.joins.String() + " WHERE " + strings.Join(where, " AND ") + `) visible ON s.run_id=visible.id
 WHERE s.record_id=$1 AND s.version_id=$2 AND ` + recentTrigger + `
 AND (s.result IN ('unread','not_matched') OR (s.result='live_run' AND visible.id IS NOT NULL))
 ORDER BY s.decided_at DESC,s.trigger_key LIMIT 100`
	rows, err := tx.q.Query(tx.ctx, tx.platformSQL(sql), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[model.Skip])
}
