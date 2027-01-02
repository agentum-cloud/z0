// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/examples/erp/internal/erptest"
	"github.com/agentum-cloud/z0/pgtest"
)

// The old ERP brought its tables, flows and three clients at the first install.
// With the same owners the declaration of the new binary preserves every old row. Only a new
// flow_version draft is added. A declaration runs no worker.
func TestAnApplicationOfV0100KeepsItsRules(t *testing.T) {
	t.Parallel()
	const tag = "v0.10.0"
	if err := exec.Command("git", "rev-parse", "--verify", "--quiet", tag+"^{commit}").Run(); err != nil {
		t.Skipf("no git history with %s: %v", tag, err)
	}
	pgtest.Own(t)
	old, dir := t.TempDir(), t.TempDir()
	before, after := filepath.Join(dir, "before"), filepath.Join(dir, "after")
	var url string
	dev := pgtest.Scratch(t, "")
	run := func(where string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
		cmd.Dir = where
		cmd.Env = append(os.Environ(), "OLD="+old, "APP_KEK="+strings.Repeat("5a", 32),
			"DATABASE_URL="+url, "Z0_RESOURCE="+erptest.Resource, "Z0_DEV_DATABASE_URL="+dev)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("../..", "sh", "-ec", `git archive v0.10.0 | tar -x -C "$OLD"`)
	run(filepath.Join(old, "examples/erp"), "go", "build", "-o", before, ".")
	run(".", "go", "build", "-o", after, ".")
	migrations := filepath.Join(dir, "migrations")
	files := func(bin, name string) []string {
		t.Helper()
		run(dir, bin, "migrate", "diff", "-dir", migrations, name)
		fs, err := filepath.Glob(filepath.Join(migrations, "*_"+name+"*.sql"))
		if err != nil || len(fs) == 0 {
			t.Fatalf("%s: %v, files %v", name, err, fs)
		}
		var sql []string
		for _, f := range fs {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			sql = append(sql, string(b))
		}
		return sql
	}
	url = pgtest.FromDDL(t, files(before, "base")...)
	run(dir, before, "init", "--owner", erptest.OwnerMail)
	db, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(t.Context(), `INSERT INTO products(id, version, created_at, updated_at, sku, name, price, active)
		VALUES (gen_random_uuid(), 1, now(), now(), 'P1', 'Pen', 2.50, true)`); err != nil {
		t.Fatal(err)
	}
	rows := func(pool *pgxpool.Pool, query string, args ...any) []string {
		t.Helper()
		rs, err := pool.Query(t.Context(), query, args...)
		if err != nil {
			t.Fatal(err)
		}
		all, err := pgx.CollectRows(rs, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	was := map[string][]string{}
	for _, table := range rows(db, `SELECT quote_ident(tablename) FROM pg_tables WHERE schemaname='public'`) {
		row := "to_jsonb(r)"
		if table == "decision_versions" {
			row = `(to_jsonb(r) || '{"template":null}'::jsonb)` // the migration adds this optional column
		}
		was[table] = rows(db, "SELECT "+row+"::text FROM "+table+" r ORDER BY 1")
	}
	if len(was["decisions"]) != 89 || len(was["flows"]) != 30 || len(was["oauth_clients"]) != 3 || len(was["z0_outbox"]) == 0 {
		t.Fatalf("before upgrade: %d decisions, %d flows, %d clients, %d events", len(was["decisions"]), len(was["flows"]), len(was["oauth_clients"]), len(was["z0_outbox"]))
	}
	// The UI registers one new unstored resource, with no decision in force.
	was["z0_known"] = append(was["z0_known"], `{"resource": "mcp_activity"}`)
	slices.Sort(was["z0_known"])
	for _, migration := range files(after, "week") {
		if _, err := db.Exec(t.Context(), migration); err != nil {
			t.Fatalf("upgrade: %v\n%s", err, migration)
		}
	}
	for range 2 {
		out := run(dir, after, "init", "--owner", erptest.OwnerMail)
		for table, prior := range was {
			now := rows(db, "SELECT to_jsonb(r)::text FROM "+table+" r ORDER BY 1")
			if table == "decision_versions" {
				drafts := rows(db, `SELECT to_jsonb(v)::text FROM decision_versions v JOIN decisions d ON d.id=v.decision_id WHERE d.resource='flow_version' AND v.id<>d.active_version_id`)
				if len(drafts) != 1 || !strings.Contains(drafts[0], `"requirements"`) {
					t.Fatalf("unexpected drafts %d", len(drafts))
				}
				now = slices.DeleteFunc(now, func(row string) bool { return row == drafts[0] })
			}
			if !slices.Equal(now, prior) {
				t.Errorf("%s changed from %d rows to %d: %s", table, len(prior), len(now), out)
			}
		}
	}
	// Compare the whole tables of the cases with those of the release.
	// A flow's id and a client's id are local to their database. The weekly
	// run no longer needs the due row, as the upgrade in the README says.
	// Remove only the new assistant lookup and the three read actions of a flow's version from
	// the comparison with fresh defaults. The old rows above must be identical.
	w := erptest.New(t)
	rules := func(pool *pgxpool.Pool) []string {
		names := []string{}
		for _, line := range rows(pool, `SELECT id::text || ':' || name FROM flows`) {
			id, name, _ := strings.Cut(line, ":")
			names = append(names, id, name)
		}
		rewrite := strings.NewReplacer(names...)
		got := rows(pool, `SELECT d.resource || ':' || (CASE WHEN $1 AND d.resource='vendor_bill' THEN
			jsonb_set(v."table", '{rows}', (SELECT jsonb_agg(r ORDER BY n)
				FROM jsonb_array_elements(v."table"->'rows') WITH ORDINALITY item(r,n) WHERE r->>'key'<>'due'))
			WHEN NOT $1 AND d.resource='oauth_client' AND v."table"#>>'{inputs,0,name}'='live_client'
				AND jsonb_array_length(v."table"->'inputs')=1 THEN
			jsonb_set(v."table" - 'inputs', '{rows}', (SELECT jsonb_agg(r ORDER BY n)
				FROM jsonb_array_elements(v."table"->'rows') WITH ORDINALITY item(r,n) WHERE r->>'key'<>'people-find-assistants'))
			WHEN NOT $1 AND d.resource='flow_version' AND v."table"#>>'{rows,0,when,all,0,in,4}'='requirements' THEN v."table" #- '{rows,0,when,all,0,in,6}' #- '{rows,0,when,all,0,in,5}' #- '{rows,0,when,all,0,in,4}'
			ELSE v."table" END)::text
			FROM decisions d JOIN decision_versions v ON d.active_version_id=v.id
			UNION ALL SELECT 'flow ' || f.name || ':' || v.definition::text
			FROM flows f JOIN flow_versions v ON f.active_version_id=v.id
			WHERE f.name <> 'ap-weekly-run' AND NOT ($1 AND f.name='ap-due') ORDER BY 1`, pool == db)
		for i, line := range got {
			got[i] = rewrite.Replace(line)
		}
		return got
	}
	a, b := rules(db), rules(w.Pool)
	if len(a) != 89+28 || len(b) != 89+28 {
		t.Fatalf("active versions before %d after %d, want 89 tables and 28 unchanged flows", len(a), len(b))
	}
	for i, old := range a {
		if now := strings.NewReplacer(w.Assistant, "erp-assistant", w.Shop, "erp-shop").Replace(b[i]); old != now {
			r, _, _ := strings.Cut(old, ":")
			t.Errorf("different version for %s", r)
		}
	}
}
