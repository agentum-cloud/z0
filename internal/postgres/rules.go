// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"fmt"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/wirejson"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// tablesOfZ0 finds the tables of z0: those with its prefix wherever they are, for a role that may not use a schema still sees that they are there,
// and in public any of the names given. A database that has one and not the one that is needed is never taken for a new one.
const tablesOfZ0 = `SELECT coalesce(bool_or(n.nspname = 'public' AND c.relname = 'decisions'), false), coalesce(bool_or(n.nspname = 'public' AND c.relname = 'z0_known'), false),
	coalesce(min(format('%I.%I', n.nspname, c.relname)), '')
	FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND n.nspname !~ '^pg_' AND (c.relname ~ '^z0_' OR n.nspname = 'public' AND c.relname::text = ANY($1))`

// ReadRules reads what the database of pool holds of the rules and the flows. tables are the names of the tables the program declares. It runs REPEATABLE READ
// READ ONLY ([RunOptions].ReadOnly): one snapshot, no write, and no lock but the one of any SELECT, which no write waits for. What it cannot read
// is an error and never an empty list: a right that is missing, a column that is missing, and a policy of row level security that would hide a row.
func ReadRules(ctx context.Context, pool *pgxpool.Pool, tables []string) (s model.StoredRules, err error) {
	err = Run(ctx, pool, RunOptions{ReadOnly: true}, func(tx pgx.Tx) error {
		s = model.StoredRules{Versions: map[string]model.Record{}, Flows: map[string]string{}} // (a transaction that runs again reads anew)
		if _, err := tx.Exec(ctx, `SET LOCAL row_security = off`); err != nil {                // off: a query that a policy would filter fails
			return err
		}
		var decisions, known bool
		var one string
		switch err := tx.QueryRow(ctx, tablesOfZ0, tables).Scan(&decisions, &known, &one); {
		case err != nil:
			return err
		case one == "":
			s.New = true
			return nil
		case !decisions:
			return fmt.Errorf("the database is not new, for it has the table %s, and it has no table public.decisions", one)
		}
		return readRules(ctx, tx, &s, known)
	})
	return s, err
}

// each scans every row of sql into dest and calls fn after each.
func each(ctx context.Context, tx pgx.Tx, sql string, args []any, fn func() error, dest ...any) error {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	_, err = pgx.ForEachRow(rows, dest, fn)
	return err
}

func readRules(ctx context.Context, tx pgx.Tx, s *model.StoredRules, known bool) error {
	var id, name, of, active, text, by, kind, reason string
	var deleted any
	if err := each(ctx, tx, `SELECT id::text, name, coalesce(resource, ''), coalesce(active_version_id::text, ''), deleted_at
		FROM public.decisions ORDER BY created_at, id`, nil, func() error {
		s.Decisions = append(s.Decisions, model.Record{"id": id, "name": name, "resource": of, "active_version_id": active, "deleted_at": deleted})
		return nil
	}, &id, &name, &of, &active, &deleted); err != nil {
		return err
	}
	if err := each(ctx, tx, `SELECT v.id::text, v.decision_id::text, v."table"::text, coalesce(v.created_by, ''), coalesce(v.created_kind, ''), coalesce(v.reason, '') FROM public.decision_versions v
		JOIN public.decisions d ON d.id = v.decision_id AND d.active_version_id = v.id WHERE d.`+model.LiveSQL+` AND v.`+model.LiveSQL, nil, func() error {
		v := model.Record{"id": id, "decision_id": of, "created_by": by, "created_kind": kind, "reason": reason}
		s.Versions[id] = v
		return stored(text, "the version "+id+" of a decision", func(table any) { v["table"] = table })
	}, &id, &of, &text, &by, &kind, &reason); err != nil {
		return err
	}
	if err := each(ctx, tx, `SELECT id::text, name FROM public.flows WHERE `+model.LiveSQL, nil, func() error { s.Flows[name] = id; return nil }, &id, &name); err != nil {
		return err
	}
	var f model.StoredFlow
	if err := each(ctx, tx, `SELECT v.id::text, f.name, v.definition::text, v.created_at, f.`+model.LiveSQL+` AND coalesce(f.active_version_id = v.id, false), coalesce(r.runs, 0), coalesce(v.created_by, ''), coalesce(v.created_kind, '')
		FROM public.flow_versions v JOIN public.flows f ON f.id = v.flow_id
		LEFT JOIN (SELECT flow_version_id, count(*) AS runs FROM public.flow_runs WHERE `+model.LiveSQL+` AND status = ANY($1) GROUP BY flow_version_id) r ON r.flow_version_id = v.id
		WHERE v.`+model.LiveSQL+` AND (r.runs > 0 OR f.`+model.LiveSQL+` AND f.active_version_id = v.id) ORDER BY f.name, v.created_at, v.id`, []any{model.LiveRun}, func() error {
		err := stored(text, "the version "+f.ID+" of a flow", func(def any) { f.Definition = def })
		s.FlowVersions = append(s.FlowVersions, f)
		return err
	}, &f.ID, &f.Flow, &text, &f.Saved, &f.InForce, &f.Runs, &f.By, &f.Kind); err != nil {
		return err
	}
	if known {
		if err := each(ctx, tx, `SELECT resource FROM public.z0_known`, nil, func() error { s.Known = append(s.Known, name); return nil }, &name); err != nil {
			return err
		}
	}
	return each(ctx, tx, `SELECT owners_key FROM public.z0_owner`, nil, func() error { s.OwnersKeys = append(s.OwnersKeys, name); return nil }, &name)
}

// stored gives put the value of a jsonb column, its numbers as they are written.
func stored(text, what string, put func(any)) error {
	var v any
	if err := wirejson.Unmarshal([]byte(text), &v); err != nil {
		return fmt.Errorf("%s cannot be read: %w", what, err)
	}
	put(v)
	return nil
}
