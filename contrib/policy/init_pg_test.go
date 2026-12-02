// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The warning at start, with no version in force and no seed, names the absolute path of the seed and says to restart: the operator's
// command cannot help on a fresh install (no version exists to force).
func TestSeedWarningNamesTheAbsolutePathAndNotForceActivate(t *testing.T) {
	l := newLC(t, "")
	dir := t.TempDir()
	t.Chdir(dir)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	ctx := context.Background()
	tx, err := l.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := newEngine().start(ctx, tx); err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(seedFile)
	if got := logs.String(); !strings.Contains(got, "put a seed at "+abs+" and restart") || strings.Contains(got, "force-activate") {
		t.Fatalf("the warning: %s", got)
	}
}

// A request with no user that the rows let in is logged with the keys of the rows, never a value: what an app with no sign-in is told at
// its start.
func TestSeedALetInNoUserNamesTheRows(t *testing.T) {
	doc, err := Expand([]Provenance{prov("public-read", map[string]any{"resources": names("order")}), prov("person-only", nil)})
	if err != nil {
		t.Fatal(err)
	}
	newLC(t, string(doc))
	schemas, err := Schemas([]z0.Interface{Order{}, Tag{}, Membership{}})
	if err != nil {
		t.Fatal(err)
	}
	app, err := z0.New(schemas, theEngine.options()...) // no sign-in: a request with no user reaches the rules
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1/orders", nil))
	if got := logs.String(); rec.Code != 200 || !strings.Contains(got, "a request with no user is let in") || !strings.Contains(got, "allow=[anyone-reads]") {
		t.Fatalf("status %d %s, log %q", rec.Code, rec.Body.String(), got)
	}
}

// An import is an ordinary draft: each shipped template, expanded with each meta template, is created as a draft and checked, and the
// version in force does not change.
func TestImportEachExpansionIsADraftAndNeverActive(t *testing.T) {
	l := newLC(t, docOf(metaOne, `[`+rowA+`]`))
	headBefore := l.head()
	for _, table := range []string{"closed", "owner-only", "public-read"} {
		for _, meta := range []string{"person-only", "four-eyes", "policy-admin"} {
			doc, err := Expand([]Provenance{prov(table, map[string]any{"resources": names("order")}), prov(meta, nil)})
			if err != nil {
				t.Fatalf("%s+%s: %v", table, meta, err)
			}
			body, _ := json.Marshal(map[string]any{"title": table + "+" + meta, "reason": "an import", "document": json.RawMessage(doc)})
			code, out := l.do("ann", "POST", "/policy_versions", string(body))
			var v struct{ ID, Status string }
			if err := json.Unmarshal([]byte(out), &v); code != 201 || err != nil || v.Status != "draft" {
				t.Fatalf("%s+%s: %d %s", table, meta, code, out)
			}
			_, _, etag := l.get("ann", "/policy_versions/"+v.ID)
			if c, o := l.do("ann", "POST", "/policy_versions/"+v.ID+"/check", `{}`, "If-Match", etag); c != 200 {
				t.Fatalf("%s+%s: check %d %s", table, meta, c, o)
			}
		}
	}
	if l.head() != headBefore {
		t.Fatal("an import moved the head")
	}
	if _, err := os.Stat("seed.json"); err == nil {
		t.Fatal("an import wrote a file")
	}
}
