// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"testing"
)

// An app whose version in force names an older template version keeps working after the upgrade: every resource is judged by it, not closed;
// and a new version that names the old one is refused at save, with the current version in the message.
func TestEngineAVersionInForceThatNamesAnOlderTemplateVersionIsReadAndNoNewOneIsSaved(t *testing.T) {
	raw, err := os.ReadFile("testdata/seed-settings-approval-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any // the document of the previous release, with the table that lets everyone read and propose
	var own map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || json.Unmarshal([]byte(settingsDoc(metaSettingsOne)), &own) != nil {
		t.Fatal(err)
	}
	m["tables"] = append(m["tables"].([]any)[:1], own["tables"].([]any)...) // its approval table; the reveal table names scopes this app does not declare
	old, _ := json.Marshal(m)
	a := newSettingsApp(t, settingsDoc(metaSettingsOne))
	ctx := context.Background()
	// what the previous release stored: the same head, a document that names version 1 (a version past draft is never rewritten through the API)
	for _, q := range []string{`ALTER TABLE policy_versions DISABLE TRIGGER USER`, `UPDATE policy_versions SET document = '` + strings.ReplaceAll(string(old), "'", "''") + `'::jsonb`, `ALTER TABLE policy_versions ENABLE TRIGGER USER`} {
		if _, err := a.db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	p := a.propose("ann") // closed (a document that does not parse) would refuse it
	if c := a.confirm("bob", p); c != 200 {
		t.Fatalf("a confirm under the document of version 1: %d", c)
	}
	code, m := a.call("ann", "POST", "/policy_versions", `{"title":"v","reason":"why","document":`+string(old)+`}`)
	if code == 201 {
		t.Fatalf("a new draft of version 1 was saved: %v", m)
	}
	if _, out, _ := send(t, "ann", "POST", a.url+"/policy_versions", `{"title":"v","reason":"why","document":`+string(old)+`}`); !strings.Contains(out, "at version 2 in this release, not 1") {
		t.Errorf("the refusal does not name the current version: %s", out)
	}
}

// The first document of an app is a new save too: a seed that names an older template version is refused and says which one is current.
func TestSeedRefusesAnOlderTemplateVersion(t *testing.T) {
	old, err := os.ReadFile("testdata/seed-settings-approval-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	a := newSettingsApp(t, "")
	ctx := context.Background()
	tx, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := Seed(seedCtx(ctx), tx, old, "the first policy"); err == nil || !strings.Contains(err.Error(), "at version 2 in this release, not 1") {
		t.Fatalf("a seed of version 1: %v", err)
	}
}
