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

// With no table of the application the module's own is in force, which names the owners alone: the settings are closed to everybody else over every road, a token
// with every scope included.
//
//testhygiene:serial writes maxPage, package state other tests share
func TestWithNoPolicyTheSettingsAreClosed(t *testing.T) {
	db := newPG(t)
	app, err := z0.New([]z0.Interface{},
		append([]z0.Option{settings.Plugin()}, db.opt(t), kek, withSettings(maxPage), z0.WithAuth(aud, verifyAll, "https://idp.test"))...)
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
		{"PATCH", "/settings/" + id, `{"value":"60"}`},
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

// The same with an override of a high-impact key in the database (put there by the operator's command and SQL): with no rule of the application, a write,
// a delete and a restore are refused and the row stays. The control is an app whose own rule admits everyone: its write applies, so the
// refusals above are the kernel's closed default and not a missing row.
func TestWithNoRulesNothingChangesAnOverride(t *testing.T) {
	t.Parallel()
	db, control := newPG(t), newPG(t) // a table that comes after the first start is a draft: the control has a database of its own
	ctx := context.Background()
	c, err := pgx.Connect(ctx, db.url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	const row = `INSERT INTO settings (id, version, created_at, updated_at, key, value, status, base, redacted)
		VALUES ('5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11', 1, now(), now(), 'shop.api.rate', '50', 'active', 'shop.api.rate', false)`
	if _, err := c.Exec(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := control.pool(t).Exec(ctx, row); err != nil {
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
		"set":     {"PATCH", "/settings/" + id, `{"value":"70"}`},
		"delete":  {"DELETE", "/settings/" + id, ""},
		"restore": {"POST", "/settings/" + id + "/restore", ""},
	}
	for name, r := range roads {
		for _, tok := range []string{"ann", "bob", "agent7"} {
			if code, m := closed.call(tok, r[0], r[1], r[2], etag); code != 403 && code != 404 {
				t.Errorf("%s as %s with no rules: %d %v", name, tok, code, m)
			}
		}
	}
	var value string
	if err := c.QueryRow(ctx, `SELECT value FROM settings WHERE id = $1`, id).Scan(&value); err != nil || value != "50" {
		t.Fatalf("the row changed: %q %v", value, err)
	}
	open := newHIWith(t, control, settings.Setting{}, ungovernedOptions(), z0.WithRequestIDHeader())
	if code, m := open.call("ann", "PATCH", "/settings/"+id, roads["set"][2], etag); code != 200 {
		t.Fatalf("the control, a write under a rule that admits everyone: %d %v", code, m)
	}
}

// The table of the module: an owner reads the settings, by a program of theirs too, and changes one in person. A Redacted value is shown to nobody and changed
// by nobody, and so are the two keys that erase data for good.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheOwnersHaveTheSettings(t *testing.T) {
	t.Setenv("Z0_OWNER", "olga") //testhygiene:ok the owners come from Z0_OWNER alone, by design (the deploy declares them, no option)
	hidden := &z0.Setting[string]{Key: "shop.api.key", Default: "a", OneOf: []string{"a", "b"}, Live: true, Redacted: true}
	who := map[string]z0.Principal{
		"in-person": {Kind: z0.KindPerson, Claims: map[string]any{"token_kind": "access"}}, "agent": {Kind: z0.KindAgent, Via: "assistant", Claims: map[string]any{"token_kind": "oauth"}},
		"proxy": {Kind: z0.KindPerson, Via: "assistant", Claims: map[string]any{"token_kind": "access"}}, "key": {Kind: z0.KindAgent, Claims: map[string]any{"token_kind": "key"}},
	}
	verify := func(_ context.Context, tok string) (z0.Principal, error) {
		p, ok := who[tok]
		if p.Actor = "olga"; !ok { // somebody else
			p = z0.Principal{Kind: z0.KindPerson, Actor: tok, Claims: map[string]any{"token_kind": "access"}}
		}
		p.Audience = []string{aud}
		return p, nil
	}
	app, err := z0.New([]z0.Interface{}, append([]z0.Option{settings.Plugin()}, newPG(t).opt(t), kek, withSettings(&z0.Setting[int]{Key: "shop.api.size", Default: 5, Max: 100, Live: true}, hidden), z0.WithAuth(aud, verify, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	code, body := do(t, ts.URL, "in-person", "POST", "/settings", `{"key":"shop.api.size","value":"7"}`)
	if code != 201 {
		t.Fatalf("an owner changes a setting: %d %s", code, body)
	}
	for tok, want := range map[string]int{"in-person": 200, "agent": 200, "proxy": 200, "key": 200, "ann": 403} {
		if code, body := do(t, ts.URL, tok, "GET", "/settings", ""); code != want || (want == 200) != strings.Contains(body, "shop.api.size") {
			t.Errorf("%s lists the settings: %d %s, want %d", tok, code, body, want)
		}
		if tok != "in-person" {
			if code, body := do(t, ts.URL, tok, "POST", "/settings", `{"key":"shop.api.size@eu","value":"7"}`); code != 403 {
				t.Errorf("%s changes a setting: %d %s, want 403", tok, code, body)
			}
		}
	}
	for _, key := range []string{`"shop.api.key","value":"\"b\""`, `"z0.data.erase_after@setting","value":"1000"`, `"z0.data.keep_for@setting","value":"1000"`} {
		if code, body := do(t, ts.URL, "in-person", "POST", "/settings", `{"key":`+key+`}`); code != 403 {
			t.Errorf("an owner alone changes %s: %d %s, want 403", key, code, body)
		}
	}
}
