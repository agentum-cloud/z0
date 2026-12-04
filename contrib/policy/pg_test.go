// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// Regenerate testdata/schema.sql with `go run ./testdata/ddl ddl > testdata/schema.sql` after a change of a field or an edge.
// newPG makes a database of its own with the four tables (testdata/schema.sql: what "ddl" prints for Schemas) and the module's SQL.
func newPG(t *testing.T) *pgx.Conn {
	t.Helper()
	d := emptyPG(t, "testdata/schema.sql")
	ctx := context.Background()
	files, _ := fs.Glob(Migrations(), "*.sql")
	if len(files) == 0 {
		t.Fatal("no module SQL")
	}
	for _, f := range files {
		b, _ := fs.ReadFile(Migrations(), f)
		if _, err := d.Exec(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	return d
}

// emptyPG is a new database with the tables of the file ddl, which the apps of the test open.
func emptyPG(t *testing.T, ddl string) *pgx.Conn {
	t.Helper()
	admin := "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		admin = u
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	name := fmt.Sprintf("policy_%d", time.Now().UnixNano())
	if _, err := c.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); _ = c.Close(ctx) })
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	d, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(ctx) })
	schema, err := os.ReadFile(ddl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_STORE", "")
	t.Setenv("DATABASE_URL", u.String())
	return d
}

func refusedBy(t *testing.T, c *pgx.Conn, what, sql string, args ...any) {
	t.Helper()
	if _, err := c.Exec(context.Background(), sql, args...); err == nil {
		t.Fatalf("%s: the database let it through", what)
	}
}

func okBy(t *testing.T, c *pgx.Conn, what, sql string, args ...any) {
	t.Helper()
	if _, err := c.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

const vIns = `INSERT INTO policy_versions (id, version, created_at, updated_at, title, reason, document, status)
 VALUES (gen_random_uuid(), 1, now(), now(), 'v', 'r', $1::jsonb, 'draft') RETURNING id::text`

// draft writes a draft with the document, and moves it to status by the edges of its life.
func draft(t *testing.T, c *pgx.Conn, doc string, path ...string) string {
	t.Helper()
	var id string
	if err := c.QueryRow(context.Background(), vIns, doc).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, s := range path {
		if s == "checked" { // a check writes its report
			okBy(t, c, "check", `UPDATE policy_versions SET status = 'checked', report = '{"findings":[]}', catalogue_hash = 'c1' WHERE id = $1`, id)
			continue
		}
		okBy(t, c, "to "+s, `UPDATE policy_versions SET status = $2 WHERE id = $1`, id, s)
	}
	return id
}

func TestDocumentTriggersNumberAndDigest(t *testing.T) {
	c := newPG(t)
	ctx := context.Background()
	id1, id2 := draft(t, c, `{"schema":1}`), draft(t, c, `{"schema":1,"tables":[]}`)
	var n1, n2, n3 int
	var d1, d2, d3 string
	_ = c.QueryRow(ctx, `SELECT number, digest FROM policy_versions WHERE id = $1`, id1).Scan(&n1, &d1)
	_ = c.QueryRow(ctx, `SELECT number, digest FROM policy_versions WHERE id = $1`, id2).Scan(&n2, &d2)
	if n1 != 1 || n2 != 2 || len(d1) != 64 || d1 == d2 {
		t.Fatalf("number and digest are made by the database: %d %d %q %q", n1, n2, d1, d2)
	}
	okBy(t, c, "a draft's document", `UPDATE policy_versions SET document = '{"schema":1,"x":2}', number = 99 WHERE id = $1`, id1)
	_ = c.QueryRow(ctx, `SELECT number, digest FROM policy_versions WHERE id = $1`, id1).Scan(&n3, &d3)
	if d3 == d1 || n3 != 1 {
		t.Fatalf("the digest follows a draft and the number stays: %d %q", n3, d3)
	}
	okBy(t, c, "a draft goes", `DELETE FROM policy_versions WHERE id = $1`, id2)
}

// A version is written as a draft, goes forward by the edges of its life and never back, and what a check and the approvals were bound to
// never changes once it is past draft.
func TestDocumentTriggersKeepAVersionPastDraft(t *testing.T) {
	c := newPG(t)
	ctx := context.Background()
	for _, s := range []string{"checked", "active", "retired", "discarded"} {
		refusedBy(t, c, "an insert as "+s, `INSERT INTO policy_versions (id, version, created_at, updated_at, title, reason, document, status)
		  VALUES (gen_random_uuid(), 1, now(), now(), 'v', 'r', '{"schema":1}', $1)`, s)
	}
	id := draft(t, c, `{"schema":1}`)
	okBy(t, c, "the check writes its report", `UPDATE policy_versions SET status = 'checked', report = '{"findings":[]}', catalogue_hash = 'abc' WHERE id = $1`, id)
	for what, q := range map[string]string{
		"checked to draft":                `UPDATE policy_versions SET status = 'draft' WHERE id = $1`,
		"checked to retired":              `UPDATE policy_versions SET status = 'retired' WHERE id = $1`,
		"a checked document":              `UPDATE policy_versions SET document = '{"schema":1,"evil":true}' WHERE id = $1`,
		"a checked title":                 `UPDATE policy_versions SET title = 'other' WHERE id = $1`,
		"a checked reason":                `UPDATE policy_versions SET reason = 'other' WHERE id = $1`,
		"a soft delete":                   `UPDATE policy_versions SET deleted_at = now() WHERE id = $1`,
		"a hard delete":                   `DELETE FROM policy_versions WHERE id = $1`,
		"checked, draft, edited, checked": `UPDATE policy_versions SET status = 'draft', document = '{"evil":true}' WHERE id = $1`,
	} {
		refusedBy(t, c, what, q, id)
	}
	var doc string
	_ = c.QueryRow(ctx, `SELECT document::text FROM policy_versions WHERE id = $1`, id).Scan(&doc)
	if doc != `{"schema": 1}` {
		t.Fatalf("the document changed: %s", doc)
	}
	okBy(t, c, "a re-check replaces the report of a checked version", `UPDATE policy_versions SET report = '{"findings":["none"]}', catalogue_hash = 'c2' WHERE id = $1`, id)
	okBy(t, c, "checked to active", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, id)
	refusedBy(t, c, "the report of an active version", `UPDATE policy_versions SET report = '{"findings":[]}' WHERE id = $1`, id)
	refusedBy(t, c, "the catalogue hash of an active version", `UPDATE policy_versions SET catalogue_hash = 'other' WHERE id = $1`, id)
	refusedBy(t, c, "active to checked", `UPDATE policy_versions SET status = 'checked' WHERE id = $1`, id)
	refusedBy(t, c, "active to discarded", `UPDATE policy_versions SET status = 'discarded' WHERE id = $1`, id)
	okBy(t, c, "active to retired", `UPDATE policy_versions SET status = 'retired' WHERE id = $1`, id)
	okBy(t, c, "a re-check of a retired version replaces its report", `UPDATE policy_versions SET report = '{"findings":["new"]}' WHERE id = $1`, id)
	okBy(t, c, "a rollback candidate: retired to checked", `UPDATE policy_versions SET status = 'checked', report = '{"findings":["newer"]}' WHERE id = $1`, id)
	refusedBy(t, c, "a re-check with another document", `UPDATE policy_versions SET document = '{"schema":1,"evil":true}', report = '{"x":1}' WHERE id = $1`, id)
	okBy(t, c, "the rollback: checked to active", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, id)
	okBy(t, c, "retired again", `UPDATE policy_versions SET status = 'retired' WHERE id = $1`, id)
	okBy(t, c, "a plain rollback: retired to active", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, id)
	gone := draft(t, c, `{"schema":1}`, "discarded")
	refusedBy(t, c, "discarded to draft", `UPDATE policy_versions SET status = 'draft' WHERE id = $1`, gone)
	refusedBy(t, c, "discarded to active", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, gone)
}

func TestDocumentTriggersApprovalsAndTrailAreAppendOnly(t *testing.T) {
	c := newPG(t)
	ctx := context.Background()
	id := draft(t, c, `{"schema":1}`, "checked")
	ins := `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), $1, 'ok', $2)`
	okBy(t, c, "an approval", ins, "ann", id)
	var dig, ad string
	_ = c.QueryRow(ctx, `SELECT report_digest FROM policy_versions WHERE id = $1`, id).Scan(&dig)
	_ = c.QueryRow(ctx, `SELECT report_digest FROM policy_approvals LIMIT 1`).Scan(&ad)
	if dig == "" || ad != dig {
		t.Fatalf("an approval is bound to the report digest of its version by the database: %q %q", ad, dig)
	}
	refusedBy(t, c, "a second approval by the same person", ins, "ann", id)
	okBy(t, c, "another person approves", ins, "bob", id)
	refusedBy(t, c, "an approval by no one", ins, nil, id)
	refusedBy(t, c, "an approval of nothing", ins, "cy", "00000000-0000-4000-8000-000000000009")
	refusedBy(t, c, "an edit of an approval", `UPDATE policy_approvals SET reason = 'changed'`)
	refusedBy(t, c, "a soft delete of an approval", `UPDATE policy_approvals SET deleted_at = now()`)
	refusedBy(t, c, "a delete of an approval", `DELETE FROM policy_approvals`)
	okBy(t, c, "activate", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, id)
	for range 2 {
		okBy(t, c, "a trail row", `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, created_by, policy_version_id)
		  VALUES (gen_random_uuid(), 1, now(), now(), 'activate', 'r', 'ann', $1)`, id)
	}
	// a forged hash, prev_hash and digest in the INSERT are overwritten: the chain is the database's
	okBy(t, c, "a forged row", `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, created_by, policy_version_id, hash, prev_hash, report_digest)
	  VALUES (gen_random_uuid(), 1, now(), now(), 'rollback', 'r', 'ann', $1, 'forged', 'forged', 'forged')`, id)
	rows, _ := c.Query(ctx, `SELECT seq, coalesce(prev_hash, ''), hash, report_digest FROM policy_activations ORDER BY seq`)
	var prev string
	for n := 1; rows.Next(); n++ {
		var seq int
		var ph, h, rd string
		_ = rows.Scan(&seq, &ph, &h, &rd)
		if ph != prev || len(h) != 64 || h == "forged" || rd != dig || seq != n {
			t.Fatalf("row %d: seq %d prev_hash %q (want %q) hash %q report_digest %q", n, seq, ph, prev, h, rd)
		}
		prev = h
	}
	rows.Close()
	refusedBy(t, c, "an edit of the trail", `UPDATE policy_activations SET reason = 'changed'`)
	refusedBy(t, c, "a delete of the trail", `DELETE FROM policy_activations`)
	refusedBy(t, c, "a soft delete of the trail", `UPDATE policy_activations SET deleted_at = now()`)
}

func TestDocumentTriggersTheHeadIsOneRowAtAVersionThatWasChecked(t *testing.T) {
	c := newPG(t)
	ins := `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1)`
	refusedBy(t, c, "the head at a draft", ins, draft(t, c, `{"schema":1}`))
	refusedBy(t, c, "the head at a discarded version", ins, draft(t, c, `{"schema":1}`, "discarded"))
	checked := draft(t, c, `{"schema":1}`, "checked")
	okBy(t, c, "the head at a checked version", ins, checked)
	refusedBy(t, c, "a second head row", ins, checked)
	refusedBy(t, c, "the head moved to a draft", `UPDATE policy_head SET active_id = $1`, draft(t, c, `{"schema":1}`))
}

// Nothing empties a table of the module, whatever the caller holds on it (the test connects as the role the app uses, the owner).
func TestDocumentTriggersNoTableIsEmptied(t *testing.T) {
	c := newPG(t)
	id := draft(t, c, `{"schema":1}`, "checked")
	okBy(t, c, "an approval", `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'ann', 'ok', $1)`, id)
	okBy(t, c, "activate", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, id)
	okBy(t, c, "a trail row", `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, created_by, policy_version_id)
	  VALUES (gen_random_uuid(), 1, now(), now(), 'activate', 'r', 'ann', $1)`, id)
	okBy(t, c, "a head", `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1)`, id)
	for _, tbl := range []string{"policy_versions", "policy_head", "policy_approvals", "policy_activations"} {
		refusedBy(t, c, "truncate "+tbl, `TRUNCATE `+tbl)
		refusedBy(t, c, "truncate cascade "+tbl, `TRUNCATE `+tbl+` CASCADE`)
	}
	var n int
	_ = c.QueryRow(context.Background(), `SELECT count(*) FROM policy_activations`).Scan(&n)
	if n != 1 {
		t.Fatalf("the trail has %d rows", n)
	}
}

// Over PostgreSQL, with rows that exist: nobody reaches the four resources through the API while no meta document is in force, and no row changes.
func TestDocumentWithNoActiveMetaEveryRequestIsRefusedOverPostgreSQL(t *testing.T) {
	c := newPG(t)
	ctx := context.Background()
	id := draft(t, c, goldenDoc, "checked")
	var ap, ac, hd string
	okBy(t, c, "approval", `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'ann', 'ok', $1)`, id)
	okBy(t, c, "activate", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, id)
	okBy(t, c, "trail", `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, created_by, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'activate', 'r', 'ann', $1)`, id)
	okBy(t, c, "retire", `UPDATE policy_versions SET status = 'retired' WHERE id = $1`, id) // the head names a version that is not in force: nothing is
	okBy(t, c, "head", `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1)`, id)
	_ = c.QueryRow(ctx, `SELECT id::text FROM policy_approvals`).Scan(&ap)
	_ = c.QueryRow(ctx, `SELECT id::text FROM policy_activations`).Scan(&ac)
	_ = c.QueryRow(ctx, `SELECT id::text FROM policy_head`).Scan(&hd)
	snap := func() string {
		var s string
		_ = c.QueryRow(ctx, `SELECT (SELECT coalesce(string_agg(t::text, ''), '') FROM policy_versions t) || (SELECT coalesce(string_agg(t::text, ''), '') FROM policy_head t)
		  || (SELECT coalesce(string_agg(t::text, ''), '') FROM policy_approvals t) || (SELECT coalesce(string_agg(t::text, ''), '') FROM policy_activations t)`).Scan(&s)
		return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
	}
	before := snap()
	resetCatalogue()
	t.Cleanup(resetCatalogue)
	schemas, err := Schemas(nil)
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	closedMatrix(t, ts.URL, map[string]string{"policy_versions": id, "policy_head": hd, "policy_approvals": ap, "policy_activations": ac})
	if after := snap(); after != before {
		t.Fatal("a row changed")
	}
}

// appRole makes a role that is not the owner, with the rights an app's role holds (DML, TRUNCATE, the sequences), and returns its name: a
// statement run after SET ROLE meets the same triggers.
func appRole(t *testing.T, c *pgx.Conn) string {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("policy_app_%d", time.Now().UnixNano())
	for _, q := range []string{`CREATE ROLE ` + name, `GRANT ALL ON ALL TABLES IN SCHEMA public TO ` + name, `GRANT ALL ON ALL SEQUENCES IN SCHEMA public TO ` + name} {
		if _, err := c.Exec(ctx, q); err != nil {
			t.Skipf("cannot make a role: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = c.Exec(ctx, `RESET ROLE`)
		_, _ = c.Exec(ctx, `DROP OWNED BY `+name)
		_, _ = c.Exec(ctx, `DROP ROLE `+name)
	})
	return name
}

// The head is never removed or pointed at what was not checked, a version it points at is never discarded, a version past draft keeps its
// writers, its author and its description, and an approval or a trail row names a version in the state that belongs to it: as the owner and as
// an app role, which the triggers do not tell apart.
func TestDocumentTriggersTheHistoryIsKept(t *testing.T) {
	for _, role := range []string{"owner", "app"} {
		t.Run(role, func(t *testing.T) {
			c := newPG(t)
			ctx := context.Background()
			v0 := draft(t, c, `{"schema":1,"v":0}`, "checked", "active", "retired")
			v1 := draft(t, c, `{"schema":1,"v":1}`, "checked", "active")
			v2 := draft(t, c, `{"schema":1,"v":2}`)
			v3 := draft(t, c, `{"schema":1,"v":3}`)
			gone := draft(t, c, `{"schema":1,"v":4}`, "discarded")
			v4 := draft(t, c, `{"schema":1,"v":5}`)
			okBy(t, c, "to checked with no report", `UPDATE policy_versions SET status = 'checked' WHERE id = $1`, v4)
			okBy(t, c, "the head", `INSERT INTO policy_head (id, version, created_at, updated_at, active_id, previous_id) VALUES (gen_random_uuid(), 1, now(), now(), $1, $2)`, v1, v0)
			okBy(t, c, "writers on a draft", `UPDATE policy_versions SET z0_writers = '[{"actor":"a"}]', description = 'd', tags = '["t"]', status = 'checked', report = '{"findings":[]}', catalogue_hash = 'c1' WHERE id = $1`, v2)
			if role == "app" {
				okBy(t, c, "the app role", `SET ROLE `+appRole(t, c))
				t.Cleanup(func() { _, _ = c.Exec(ctx, `RESET ROLE`) })
				refusedBy(t, c, "the app role is not the owner", `ALTER TABLE policy_head DISABLE TRIGGER policy_head_once`)
			}
			// the head
			refusedBy(t, c, "delete the head", `DELETE FROM policy_head`)
			refusedBy(t, c, "soft delete the head", `UPDATE policy_head SET deleted_at = now()`)
			refusedBy(t, c, "previous at a draft", `UPDATE policy_head SET previous_id = $1`, v3)
			refusedBy(t, c, "previous at a discarded version", `UPDATE policy_head SET previous_id = $1`, gone)
			refusedBy(t, c, "active at a draft", `UPDATE policy_head SET active_id = $1`, v3)
			okBy(t, c, "previous at a retired version", `UPDATE policy_head SET previous_id = $1`, v0)
			// a version the head points at is never discarded
			okBy(t, c, "the head at a checked version", `UPDATE policy_head SET active_id = $1`, v2)
			refusedBy(t, c, "discard the head's version", `UPDATE policy_versions SET status = 'discarded' WHERE id = $1`, v2)
			refusedBy(t, c, "soft delete the head's version", `UPDATE policy_versions SET deleted_at = now() WHERE id = $1`, v2)
			// past draft
			for what, q := range map[string]string{
				"created_by":       `UPDATE policy_versions SET created_by = 'mallory' WHERE id = $1`,
				"description":      `UPDATE policy_versions SET description = 'other' WHERE id = $1`,
				"tags":             `UPDATE policy_versions SET tags = '["other"]' WHERE id = $1`,
				"writers removed":  `UPDATE policy_versions SET z0_writers = '[]' WHERE id = $1`,
				"writers replaced": `UPDATE policy_versions SET z0_writers = '[{"actor":"b"}]' WHERE id = $1`,
				"writers nulled":   `UPDATE policy_versions SET z0_writers = NULL WHERE id = $1`,
			} {
				refusedBy(t, c, what, q, v2)
			}
			okBy(t, c, "a writer is added", `UPDATE policy_versions SET z0_writers = '[{"actor":"a"},{"actor":"b"}]' WHERE id = $1`, v2)
			// approvals and the trail
			ap := `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), $1, 'ok', $2)`
			refusedBy(t, c, "an approval of a version with no report", ap, "ann", v4)
			refusedBy(t, c, "an approval by nobody (empty)", ap, "", v2)
			refusedBy(t, c, "an approval by blanks", ap, "  ", v2)
			refusedBy(t, c, "an approval of a draft", ap, "ann", v3)
			refusedBy(t, c, "an approval of an active version", ap, "ann", v1)
			okBy(t, c, "an approval of a retired version (a rollback candidate)", ap, "ann", v0)
			okBy(t, c, "an approval of a checked version", ap, "ann", v2)
			tr := `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, created_by, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'activate', 'r', 'ann', $1)`
			refusedBy(t, c, "a trail row of a draft", tr, v3)
			refusedBy(t, c, "a trail row of a checked version", tr, v2)
			refusedBy(t, c, "a trail row of a discarded version", tr, gone)
			okBy(t, c, "a trail row of an active version", tr, v1)
			okBy(t, c, "a trail row of a retired version", tr, v0)
			var n int
			_ = c.QueryRow(ctx, `SELECT count(*) FROM policy_head WHERE deleted_at IS NULL`).Scan(&n)
			if n != 1 {
				t.Fatalf("the head has %d rows", n)
			}
		})
	}
}

// The rollback of two persons: v1 and v2 are each approved by Mona and activated; v1 is re-checked against v2 (a new report, so a new report
// digest); Mona's approval of the old report no longer matches the version and counts for nothing; she approves the new one, twice is refused,
// a second person approves too, and the rollback is accepted. The same under the owner and under an app role.
func TestDocumentTriggersRollbackTwoPersons(t *testing.T) {
	for _, role := range []string{"owner", "app"} {
		t.Run(role, func(t *testing.T) {
			c := newPG(t)
			ctx := context.Background()
			if role == "app" {
				okBy(t, c, "the app role", `SET ROLE `+appRole(t, c))
				t.Cleanup(func() { _, _ = c.Exec(ctx, `RESET ROLE`) })
			}
			rd := func(id string) string {
				var d string
				_ = c.QueryRow(ctx, `SELECT coalesce(report_digest, '') FROM policy_versions WHERE id = $1`, id).Scan(&d)
				return d
			}
			count := func(q string, args ...any) int {
				var n int
				if err := c.QueryRow(ctx, q, args...).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			approve := func(id, who string) error {
				_, err := c.Exec(ctx, `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), $1, 'ok', $2)`, who, id)
				return err
			}
			trail := func(id, kind string) {
				okBy(t, c, "trail "+kind, `INSERT INTO policy_activations (id, version, created_at, updated_at, kind, reason, created_by, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), $2, 'r', 'mona', $1)`, id, kind)
			}
			v1 := draft(t, c, `{"schema":1,"v":1}`, "checked")
			if err := approve(v1, "mona"); err != nil {
				t.Fatal(err)
			}
			okBy(t, c, "activate v1", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, v1)
			trail(v1, "activate")
			okBy(t, c, "the head", `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1)`, v1)
			v2 := draft(t, c, `{"schema":1,"v":2}`)
			okBy(t, c, "v2 is checked", `UPDATE policy_versions SET status = 'checked', report = '{"findings":["r2"]}', catalogue_hash = 'c1' WHERE id = $1`, v2)
			if err := approve(v2, "mona"); err != nil {
				t.Fatal(err)
			}
			okBy(t, c, "v1 retires", `UPDATE policy_versions SET status = 'retired' WHERE id = $1`, v1)
			okBy(t, c, "activate v2", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, v2)
			trail(v2, "activate")
			okBy(t, c, "the head moves", `UPDATE policy_head SET active_id = $1, previous_id = $2`, v2, v1)
			oldDigest := rd(v1)
			// v1 is re-checked against v2: a new report and catalogue hash, so a new report digest; its document is the one it was
			refusedBy(t, c, "a re-check with another document", `UPDATE policy_versions SET status = 'checked', document = '{"schema":1,"evil":true}', report = '{"findings":["r3"]}' WHERE id = $1`, v1)
			okBy(t, c, "the re-check", `UPDATE policy_versions SET status = 'checked', report = '{"findings":["r3 against v2"]}', catalogue_hash = 'c2' WHERE id = $1`, v1)
			newDigest := rd(v1)
			if oldDigest == "" || newDigest == "" || newDigest == oldDigest {
				t.Fatalf("a re-check makes a new report digest: %q %q", oldDigest, newDigest)
			}
			if n := count(`SELECT count(*) FROM policy_approvals WHERE policy_version_id = $1 AND report_digest = $2`, v1, newDigest); n != 0 {
				t.Fatalf("Mona's old approval counts for the new report: %d", n)
			}
			if n := count(`SELECT count(*) FROM policy_approvals WHERE policy_version_id = $1 AND report_digest = $2 AND created_by = 'mona'`, v1, oldDigest); n != 1 {
				t.Fatalf("the old approval is kept as it was: %d", n)
			}
			// she approves the new report; an old digest in the INSERT is overwritten with the current one
			okBy(t, c, "Mona approves the new report, naming the old digest", `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id, report_digest)
			  VALUES (gen_random_uuid(), 1, now(), now(), 'mona', 'again', $1, $2)`, v1, oldDigest)
			if n := count(`SELECT count(*) FROM policy_approvals WHERE policy_version_id = $1 AND report_digest = $2 AND created_by = 'mona'`, v1, newDigest); n != 1 {
				t.Fatalf("the approval is bound to the current report digest, whatever the INSERT said: %d", n)
			}
			if err := approve(v1, "mona"); err == nil {
				t.Fatal("an approval twice for one report digest")
			}
			if err := approve(v1, "ana"); err != nil {
				t.Fatalf("a second person approves the same report: %v", err)
			}
			// the rollback
			okBy(t, c, "v2 retires", `UPDATE policy_versions SET status = 'retired' WHERE id = $1`, v2)
			okBy(t, c, "v1 is active again", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, v1)
			trail(v1, "rollback")
			okBy(t, c, "the head moves back", `UPDATE policy_head SET active_id = $1, previous_id = $2`, v1, v2)
			var last string
			_ = c.QueryRow(ctx, `SELECT report_digest FROM policy_activations ORDER BY seq DESC LIMIT 1`).Scan(&last)
			if last != newDigest {
				t.Fatalf("the rollback's trail row names the report digest it was approved on: %q, want %q", last, newDigest)
			}
			// and what holds for every caller still holds
			refusedBy(t, c, "a report change while active", `UPDATE policy_versions SET report = '{"x":2}' WHERE id = $1`, v1)
			refusedBy(t, c, "an approval of an active version", `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'cy', 'ok', $1)`, v1)
			refusedBy(t, c, "active to checked (no re-check of an active version)", `UPDATE policy_versions SET status = 'checked', report = '{"x":3}' WHERE id = $1`, v1)
		})
	}
}

// A re-check after the version in force changed has a new report digest even when the report text is the same (the stub of a check that finds
// nothing yet): the approvals of the earlier digest match nothing. A re-check with nothing changed has the same digest. Owner and app role.
func TestDocumentTriggersAReCheckAfterTheActiveVersionChangedHasANewDigest(t *testing.T) {
	for _, role := range []string{"owner", "app"} {
		t.Run(role, func(t *testing.T) {
			c := newPG(t)
			ctx := context.Background()
			if role == "app" {
				okBy(t, c, "the app role", `SET ROLE `+appRole(t, c))
				t.Cleanup(func() { _, _ = c.Exec(ctx, `RESET ROLE`) })
			}
			rd := func(id string) string {
				var d string
				_ = c.QueryRow(ctx, `SELECT coalesce(report_digest, '') FROM policy_versions WHERE id = $1`, id).Scan(&d)
				return d
			}
			recheck := func(id string) {
				okBy(t, c, "re-check", `UPDATE policy_versions SET status = 'checked', report = '{}', catalogue_hash = 'c1' WHERE id = $1`, id) // the same stub every time
			}
			va := draft(t, c, `{"schema":1,"v":"a"}`)
			recheck(va)
			okBy(t, c, "a is active", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, va)
			okBy(t, c, "the head", `INSERT INTO policy_head (id, version, created_at, updated_at, active_id) VALUES (gen_random_uuid(), 1, now(), now(), $1)`, va)
			vb := draft(t, c, `{"schema":1,"v":"b"}`)
			recheck(vb)
			d1 := rd(vb)
			vx := draft(t, c, `{"schema":1,"v":"x"}`)
			recheck(vx)
			if rd(vx) == d1 {
				t.Fatal("the digest covers the document: two documents, one report, one version in force, one digest")
			}
			okBy(t, c, "Mona approves b", `INSERT INTO policy_approvals (id, version, created_at, updated_at, created_by, reason, policy_version_id) VALUES (gen_random_uuid(), 1, now(), now(), 'mona', 'ok', $1)`, vb)
			recheck(vb)
			if rd(vb) != d1 {
				t.Fatal("a re-check with nothing changed has the digest it had")
			}
			// the version in force changes: c is activated, a retires, the head moves
			vc := draft(t, c, `{"schema":1,"v":"c"}`)
			recheck(vc)
			okBy(t, c, "c is active", `UPDATE policy_versions SET status = 'active' WHERE id = $1`, vc)
			okBy(t, c, "a retires", `UPDATE policy_versions SET status = 'retired' WHERE id = $1`, va)
			okBy(t, c, "the head moves", `UPDATE policy_head SET active_id = $1, previous_id = $2`, vc, va)
			if rd(vb) != d1 {
				t.Fatal("a write of another version leaves the digest of b as it was")
			}
			recheck(vb) // the same report text, a changed version in force
			d2 := rd(vb)
			if d2 == "" || d2 == d1 {
				t.Fatalf("the re-check against another version in force has the same digest: %q %q", d1, d2)
			}
			var n int
			_ = c.QueryRow(ctx, `SELECT count(*) FROM policy_approvals WHERE policy_version_id = $1 AND report_digest = $2`, vb, d2).Scan(&n)
			if n != 0 {
				t.Fatalf("Mona's approval of the old digest counts for the new one: %d", n)
			}
			// the catalogue hash and a retired version's new report are part of it too, and the same inputs give the same digest
			okBy(t, c, "another catalogue", `UPDATE policy_versions SET catalogue_hash = 'c2' WHERE id = $1`, vb)
			if rd(vb) == d2 {
				t.Fatal("the digest covers the catalogue hash")
			}
			okBy(t, c, "the catalogue as it was", `UPDATE policy_versions SET catalogue_hash = 'c1' WHERE id = $1`, vb)
			if rd(vb) != d2 {
				t.Fatal("the same inputs, the same digest")
			}
			before := rd(va)
			okBy(t, c, "a retired version is re-checked in place", `UPDATE policy_versions SET report = '{"findings":["x"]}' WHERE id = $1`, va)
			if rd(va) == before || rd(va) == "" {
				t.Fatal("a new report of a retired version has a new digest")
			}
			// the digest is the database's: an activation keeps it, a client value is overwritten
			okBy(t, c, "b is active", `UPDATE policy_versions SET status = 'active', report_digest = 'forged' WHERE id = $1`, vb)
			if rd(vb) != d2 {
				t.Fatalf("the digest of an activated version: %q, want %q", rd(vb), d2)
			}
		})
	}
}
