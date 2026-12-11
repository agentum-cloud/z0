// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/contrib/settings"
)

// The module has no rule of its own: with no policy the settings are closed over every road, a token with every scope included, so that
// who may read, propose, confirm or reveal is only ever the rows of a policy.
func TestWithNoPolicyTheSettingsAreClosed(t *testing.T) {
	db := newPG(t)
	app, err := z0.New([]z0.Interface{},
		append([]z0.Option{settings.Plugin()}, db.opt, z0.WithSettings(maxPage), z0.WithAuth(aud, verifyAll, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/settings", ""}, {"GET", "/settings/" + id, ""},
		{"POST", "/settings", `{"key":"shop.api.max_page","value":"60"}`},
		{"PATCH", "/settings/" + id, `{"proposal":"none","proposed_value":"60"}`}, // a confirm
		{"PATCH", "/settings/" + id, `{"proposal":"rejected"}`},                   // a reject
		{"DELETE", "/settings/" + id, ""},
		{"POST", "/batch", `{"operations":[{"resource":"settings","op":"create","body":{"key":"shop.api.max_page","value":"60"}}]}`},
	} {
		for _, tok := range []string{"admin", "reveal"} {
			if code, body := do(t, ts.URL, tok, c.method, c.path, c.body); code != 403 && code != 404 && code != 428 || strings.Contains(body, `"id":"`) {
				t.Errorf("%s %s as %s: %d %s, want a refusal (428: a write names an ETag first; no record can exist, the create is closed)", c.method, c.path, tok, code, body)
			}
		}
	}
	if get := maxPage.Get(t.Context()); get != 50 {
		t.Errorf("the setting is %d, want the default", get)
	}
}

// The same with an override and a pending proposal of a high-impact key in the database (put there by the operator's command and SQL): with no
// rules at all, confirm, reject, a direct write, a delete and a restore are refused and the row stays. The control is an app whose own rule
// admits everyone: its confirm applies, so the refusals above are the kernel's closed default and not a missing row.
func TestWithNoRulesNothingChangesAnOverrideOrItsProposal(t *testing.T) {
	db := newPG(t)
	ctx := context.Background()
	c, err := pgx.Connect(ctx, db.url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, `INSERT INTO settings (id, version, created_at, updated_at, key, value, status, proposal, proposed_value, base, redacted)
		VALUES (gen_random_uuid(), 1, now(), now(), 'shop.api.rate', '50', 'active', 'set', '60', 'shop.api.rate', false)`); err != nil {
		t.Fatal(err)
	}
	var id string
	var version int
	if err := c.QueryRow(ctx, `SELECT id, version FROM settings WHERE key = 'shop.api.rate'`).Scan(&id, &version); err != nil {
		t.Fatal(err)
	}
	etag := `"` + strconv.Itoa(version) + `.z0"`
	closed := newHIWith(t, db, settings.Setting{}, []z0.Option{settings.Plugin()}, z0.WithRequestIDHeader())
	roads := map[string][3]string{
		"confirm":    {"PATCH", "/settings/" + id, `{"proposal":"none","proposed_value":"60"}`},
		"reject":     {"PATCH", "/settings/" + id, `{"proposal":"rejected"}`},
		"direct set": {"PATCH", "/settings/" + id, `{"value":"70"}`},
		"delete":     {"DELETE", "/settings/" + id, ""},
		"restore":    {"POST", "/settings/" + id + "/restore", ""},
	}
	for name, r := range roads {
		for _, tok := range []string{"ann", "bob", "agent7"} {
			if code, m := closed.call(tok, r[0], r[1], r[2], etag); code != 403 && code != 404 {
				t.Errorf("%s as %s with no rules: %d %v", name, tok, code, m)
			}
		}
	}
	var value, proposal, proposed string
	if err := c.QueryRow(ctx, `SELECT value, proposal, proposed_value FROM settings WHERE id = $1`, id).Scan(&value, &proposal, &proposed); err != nil || value != "50" || proposal != "set" || proposed != "60" {
		t.Fatalf("the row changed: %q %q %q %v", value, proposal, proposed, err)
	}
	open := newHIWith(t, db, settings.Setting{}, ungovernedOptions(), z0.WithRequestIDHeader())
	if code, m := open.call("ann", "PATCH", "/settings/"+id, roads["confirm"][2], etag); code != 200 {
		t.Fatalf("the control, a confirm under a rule that admits everyone: %d %v", code, m)
	}
}

// The same for a pending RESET proposal (D63): with no rules the confirm, the reject, a direct write, a delete and a restore are refused and the
// override stays in force; the control is an app whose own rule admits everyone, whose confirm applies the reset (no override left).
func TestWithNoRulesAPendingResetStaysUnconfirmed(t *testing.T) {
	db := newPG(t)
	ctx := context.Background()
	c, err := pgx.Connect(ctx, db.url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	var id string
	var version int
	if err := c.QueryRow(ctx, `INSERT INTO settings (id, version, created_at, updated_at, key, value, status, proposal, proposed_value, base, redacted)
		VALUES (gen_random_uuid(), 1, now(), now(), 'shop.api.rate', '50', 'active', 'reset', NULL, 'shop.api.rate', false) RETURNING id, version`).Scan(&id, &version); err != nil {
		t.Fatal(err)
	}
	etag := `"` + strconv.Itoa(version) + `.z0"`
	closed := newHIWith(t, db, settings.Setting{}, []z0.Option{settings.Plugin()}, z0.WithRequestIDHeader())
	confirm := `{"proposal":"none"}`
	for name, r := range map[string][3]string{
		"confirm":    {"PATCH", "/settings/" + id, confirm},
		"reject":     {"PATCH", "/settings/" + id, `{"proposal":"rejected"}`},
		"direct set": {"PATCH", "/settings/" + id, `{"value":"70"}`},
		"delete":     {"DELETE", "/settings/" + id, ""},
		"restore":    {"POST", "/settings/" + id + "/restore", ""},
	} {
		for _, tok := range []string{"ann", "bob", "agent7"} {
			if code, m := closed.call(tok, r[0], r[1], r[2], etag); code != 403 && code != 404 {
				t.Errorf("%s as %s with no rules: %d %v", name, tok, code, m)
			}
		}
	}
	var value, status, proposal string
	if err := c.QueryRow(ctx, `SELECT value, status, proposal FROM settings WHERE id = $1`, id).Scan(&value, &status, &proposal); err != nil || value != "50" || status != "active" || proposal != "reset" {
		t.Fatalf("the row changed: %q %q %q %v", value, status, proposal, err)
	}
	open := newHIWith(t, db, settings.Setting{}, ungovernedOptions(), z0.WithRequestIDHeader())
	if code, m := open.call("ann", "PATCH", "/settings/"+id, confirm, etag); code != 200 {
		t.Fatalf("the control, a confirm of a reset under a rule that admits everyone: %d %v", code, m)
	}
	var v *string
	if err := c.QueryRow(ctx, `SELECT value, status FROM settings WHERE id = $1`, id).Scan(&v, &status); err != nil || v != nil || status != "inactive" {
		t.Errorf("the control's confirm left value %v status %q: %v, want no override", v, status, err)
	}
}
