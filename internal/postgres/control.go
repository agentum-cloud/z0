// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"strings"

	"github.com/agentum-cloud/z0/internal/duties"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Protect derives a catalogue with no application tables. A Match and every
// expression it asks for go through this same catalogue before planning.
// Law: Duties.builder_refused
func (s *Store) Protect(pool *pgxpool.Pool) {
	s.control = pool
	if pool == nil {
		return
	}
	for _, t := range s.tables {
		if !duties.Closed(t.r.Plural) {
			continue
		}
		qualified := `"public".` + t.name
		for _, q := range []*string{&t.sel, &t.selCut, &t.insertHead, &t.insert, &t.update} {
			*q = strings.Replace(*q, " "+t.name, " "+qualified, 1)
		}
		t.name = qualified
	}
}

func (tx *pgTx) ControlReader() bool { return tx.s.privileged }

// Law: Duties.vote_dependency
func controlRows(resource, prefix string) string {
	switch resource {
	case model.ResApprovalRequest:
		return prefix + "control"
	case model.ResApproval:
		return `EXISTS (SELECT FROM "public"."approval_requests" parent WHERE parent.control AND parent.id=` + prefix + `approval_request_id)`
	}
	return ""
}

func (s *Store) Protected() bool { return s.control != nil }
func (tx *pgTx) Protected() bool { return tx.s.Protected() }

// Control is a view of the engine's store for one operation, never a plugin host.
// Law: Duties.isolated
func (s *Store) Control() *Store {
	if !s.Protected() {
		return s
	}
	c := *s
	c.pool, c.privileged, c.tables = s.control, true, map[string]*table{}
	for k, t := range s.tables {
		if duties.Closed(t.r.Plural) {
			copy := *t
			copy.s = &c
			c.tables[k] = &copy
		}
	}
	return &c
}

func (s *Store) ControlWrite(ctx context.Context, fn func(model.Tx) error) error {
	return s.Control().Do(ctx, fn)
}

func (tx *pgTx) platformSQL(sql string) string {
	if !tx.Protected() {
		return sql
	}
	return strings.NewReplacer(`"z0_flow_triggers"`, `"public"."z0_flow_triggers"`, `"z0_known"`, `"public"."z0_known"`, `"z0_owner"`, `"public"."z0_owner"`, `"z0_idempotency"`, `"public"."z0_idempotency"`, `"z0_outbox"`, `"public"."z0_outbox"`).Replace(sql)
}

// Check liveness after picking the last binding. Restoring an earlier flow
// cannot give it back a slot that the start has since filled.
const platformFlowsSQL = `SELECT b.module,b.slot,b.flow_id::text FROM (
 SELECT DISTINCT ON (module,slot) module,slot,flow_id FROM "public"."z0_platform_flows"
 ORDER BY module,slot,generation DESC
 ) b JOIN "public"."flows" f ON f.id=b.flow_id WHERE f.` + model.LiveSQL

// Law: FirstRules.resolves
func (tx *pgTx) PlatformFlows() (map[string]string, error) {
	return PlatformFlows(tx.ctx, tx.q)
}

// PlatformFlows reads the same live bindings for check and for the start.
func PlatformFlows(ctx context.Context, q db) (map[string]string, error) {
	rows, err := q.Query(ctx, platformFlowsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var module, slot, id string
		if err := rows.Scan(&module, &slot, &id); err != nil {
			return nil, err
		}
		out[module+"/"+slot] = id
	}
	return out, rows.Err()
}

// Control can only append. Concurrent starts contend on the same generation.
// Law: FirstRules.installed
func (tx *pgTx) BindFlow(module, slot, id string) error {
	_, err := tx.q.Exec(tx.ctx, `INSERT INTO "public"."z0_platform_flows" (module,slot,generation,flow_id)
 SELECT $1,$2,coalesce(max(generation),0)+1,$3 FROM "public"."z0_platform_flows" WHERE module=$1 AND slot=$2`, module, slot, id)
	return err
}
