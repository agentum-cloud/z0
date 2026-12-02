// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"strings"
	"testing"
)

// An activation is one transaction whose writes come in the order the store checks them: the version's status, the trail row, the head.
func TestLifecycleAnActivationWritesStatusThenTrailThenHead(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	ctx := context.Background()
	for _, q := range []string{
		`CREATE TABLE ord_log (n serial, what text)`,
		`CREATE FUNCTION ord_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO ord_log (what) VALUES (TG_TABLE_NAME || ':' || TG_OP); RETURN NULL; END $$`,
		`CREATE TRIGGER ord_v AFTER UPDATE ON policy_versions FOR EACH ROW WHEN (NEW.status = 'active') EXECUTE FUNCTION ord_note()`,
		`CREATE TRIGGER ord_a AFTER INSERT ON policy_activations FOR EACH ROW EXECUTE FUNCTION ord_note()`,
		`CREATE TRIGGER ord_h AFTER UPDATE ON policy_head FOR EACH ROW EXECUTE FUNCTION ord_note()`,
	} {
		if _, err := l.db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, code := l.ship("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`), "ann"); code != 200 {
		t.Fatalf("activate: %d", code)
	}
	rows, err := l.db.Query(ctx, `SELECT what FROM ord_log ORDER BY n`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 || got[len(got)-1] != s { // the trail row's own trigger writes the head too: one write of the head counts
			got = append(got, s)
		}
	}
	if want := "policy_versions:UPDATE policy_activations:INSERT policy_head:UPDATE"; strings.Join(got, " ") != want {
		t.Fatalf("the writes of an activation: %v", got)
	}
}

// Only the writer of a draft edits it; an agent may draft; the kind of an approval is the token's, never a field of the request.
func TestLifecycleADraftIsTheWritersAndAnApprovalsKindIsTheTokens(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	v := l.propose("ann", docOf(metaOne, `[`+rowA+`,`+rowB+`]`))
	_, _, etag := l.get("ann", "/policy_versions/"+v)
	if code, _ := l.do("bob", "PATCH", "/policy_versions/"+v, `{"title":"mine now"}`, "If-Match", etag); code == 200 {
		t.Fatal("a person who is not the writer edited the draft")
	}
	if code, out := l.do("ann", "PATCH", "/policy_versions/"+v, `{"title":"better"}`, "If-Match", etag); code != 200 {
		t.Fatalf("the writer edited the draft: %d %s", code, out)
	}
	if code, out := l.move("ann", v, "check"); code != 200 {
		t.Fatalf("check: %d %s", code, out)
	}
	code, _ := l.do("bot", "POST", "/policy_approvals", `{"policy_version_id":"`+v+`","reason":"r","actor_kind":"person"}`)
	var kind string
	err := l.db.QueryRow(context.Background(), `SELECT actor_kind FROM policy_approvals WHERE created_by = 'bot'`).Scan(&kind)
	if code == 201 && (err != nil || kind != "agent") {
		t.Fatalf("an approval by an agent holds the kind %q (%v)", kind, err)
	}
	if code != 201 && code/100 != 4 {
		t.Fatalf("approval: %d", code)
	}
	if err == nil && kind == "person" {
		t.Fatal("the request chose the kind of its approval")
	}
}

// A document of a schema the engine does not know is no seed: nothing is in force under it.
func TestLifecycleASeedOfAnUnknownSchemaIsRefused(t *testing.T) {
	l := newLC(t, "")
	tx, err := l.db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := Seed(seedCtx(context.Background()), tx, []byte(strings.Replace(docOf(metaOne, `[`+rowA+`]`), `"schema":1`, `"schema":2`, 1)), "first"); err == nil {
		t.Fatal("a seed of schema 2")
	}
	l.want(403, "ann", "GET", "/policy_versions", "")
}
