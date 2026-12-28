// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

// rules is what the owner of these tests says of the notes: they are of whoever made them.
//
//go:embed testdata/rules.json
var rules []byte

// ownerMail is the owner of this app in every test. The first start makes the account, with no password and an address nobody has proved.
const ownerMail = "owner@example.com"

// The deploy declares the owners of the app by Z0_OWNER, as every app does.
func init() {
	_ = os.Setenv("Z0_OWNER", ownerMail) // the environment of the deploy, set once before any test runs
}

// ownerPuts gives the owner of app a proved address and the password of these tests, signs them in at the API, and has them put each of these lists of rules in force.
func ownerPuts(t *testing.T, app http.Handler, pool *pgxpool.Pool, lists ...[]byte) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `WITH o AS (UPDATE users SET email_verified_at = now() WHERE email = $1 RETURNING id)
		INSERT INTO password (user_id, hash, changed_at) SELECT id, $2, now() FROM o`, ownerMail, userHash); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://localhost/auth/login", strings.NewReader(`{"email":"`+ownerMail+`","password":"`+userSecret+`"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	var login struct {
		Token string `json:"access_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &login); err != nil || w.Code != http.StatusOK {
		t.Fatalf("the owner signs in: %d %s", w.Code, w.Body)
	}
	for _, list := range lists {
		if err := ownertest.PutInForce(app, ownertest.Bearer(login.Token), list); err != nil {
			t.Fatal(err)
		}
	}
}

// migrated is a pool on a database of its own, which the migrations of this example made.
func migrated(t *testing.T) *pgxpool.Pool {
	t.Helper()
	files, _ := filepath.Glob("z0/migrations/*.sql")
	slices.Sort(files)
	var ddl []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		ddl = append(ddl, string(b))
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, ddl...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// The rows of the module let the owner in person, who signed in minutes ago, do what ends or opens somebody's way in. $actor.owner is true for an agent
// that acts for the owner and for a key of the owner's too: those read the accounts, and do none of it.
func TestOnlyTheOwnerInPersonChangesAnAccount(t *testing.T) {
	t.Parallel()
	pool := migrated(t)
	const base = "http://localhost:8080"
	id, err := users(base, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(id.Close)
	var owner, ann string
	now := time.Now()
	login := func(kind string, at time.Time) map[string]any {
		return map[string]any{"token_kind": kind, "auth_time": at.Unix(), "amr": []string{"pwd"}}
	}
	ways := map[string]z0.Principal{
		"in-person": {Kind: z0.KindPerson, Claims: login("access", now)},
		"old-login": {Kind: z0.KindPerson, Claims: login("access", now.Add(-10*time.Minute))},
		"agent":     {Kind: z0.KindAgent, Via: "assistant", Claims: login("oauth", now)},
		"proxy":     {Kind: z0.KindPerson, Via: "assistant", Claims: login("access", now)}, // the kind of a person, with somebody between
		"hired":     {Kind: z0.KindAgent, Via: "hr-assistant", Claims: login("oauth", now)},
		"key":       {Kind: z0.KindAgent, Claims: map[string]any{"token_kind": "key"}},
	}
	verify := func(_ context.Context, token string) (z0.Principal, error) {
		p, ok := ways[token]
		if !ok {
			return p, z0.ErrInvalidToken
		}
		p.Actor, p.Audience = owner, []string{base}
		return p, nil
	}
	codes := make(chan string, 16)
	_, mailPlugin := mail.New(func(_ context.Context, m mail.Message) error {
		if m.Purpose == identity.PurposeReset {
			codes <- m.Code
		}
		return nil
	})
	// an app that wants its AI to invite people adds this row (docs/identity.md, "The owner does it in person")
	assistant := []byte(`[{"name": "assistant", "resource": "invitation", "extend": true, "table": {"rows": [{"key": "assistant-invites", "when": {"all": [{"field": "$actor.owner", "eq": true}, {"field": "$request.action", "eq": "create"}, {"field": "$request.kind", "eq": "agent"}, {"field": "$actor.via", "has": "hr-assistant"}]}, "then": {"effect": "allow"}}]}}]`)
	app, err := z0.New(types, id.Plugin(), mailPlugin, z0.WithPool(pool), z0.WithAuth(base, verify, id.Issuer()),
		z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	u, err := id.CreateUser(app.Context(t.Context()), annMail, true)
	if err != nil {
		t.Fatal(err)
	}
	ann = u.ID

	call := func(way, method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer "+way)
		req.Header.Set("Content-Type", "application/json")
		if v := etagOf(t, pool, path); v != "" {
			req.Header.Set("If-Match", v)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	// the first start made the owner, with an address nobody has proved and no password: "Forgot your password?" is their way in
	c, out := call("", http.MethodPost, "/auth/otp", `{"email":"`+ownerMail+`","purpose":"reset"}`)
	if c != http.StatusAccepted {
		t.Fatalf("the owner asks for a code: %d %v", c, out)
	}
	proof, _ := json.Marshal(map[string]any{"challenge": out["challenge"], "email": ownerMail, "purpose": "reset", "code": <-codes, "password": userSecret})
	if c, out = call("", http.MethodPost, "/auth/otp/verify", string(proof)); c != http.StatusOK {
		t.Fatalf("the owner chooses a password: %d %v", c, out)
	}
	if err := pool.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email = $1 AND email_verified_at IS NOT NULL`, ownerMail).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := ownertest.PutInForce(app, ownertest.Bearer("in-person"), assistant); err != nil {
		t.Fatal(err)
	}
	disabled := func(on bool) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `UPDATE users SET disabled_at = CASE WHEN $2 THEN now() END WHERE id = $1`, ann, on); err != nil {
			t.Fatal(err)
		}
	}
	acts := []string{"end_sessions", "reset_factors", "disable", "enable"}
	for _, way := range []string{"agent", "proxy", "key", "old-login"} {
		for _, path := range []string{"/users/" + ann, "/users", "/invitations"} {
			if c, out := call(way, http.MethodGet, path, ""); c != http.StatusOK {
				t.Errorf("%s reads %s: %d %v", way, path, c, out)
			}
		}
		want := http.StatusForbidden
		if way == "old-login" { // it is asked for a newer one
			want = http.StatusUnauthorized
		}
		for _, act := range acts {
			if act == "enable" { // of a disabled account alone
				disabled(true)
			}
			if c, out := call(way, http.MethodPost, "/users/"+ann+"/"+act, `{}`); c != want {
				t.Errorf("%s does %s: %d %v, want %d", way, act, c, out, want)
			}
		}
		disabled(false)
		if c, out := call(way, http.MethodPost, "/invitations", `{"email":"new@example.com"}`); c != want {
			t.Errorf("%s invites: %d %v, want %d", way, c, out, want)
		}
	}
	if c, out := call("hired", http.MethodPost, "/invitations", `{"email":"another@example.com"}`); c != http.StatusCreated {
		t.Errorf("the agent a row names invites: %d %v", c, out)
	}
	var made map[string]any
	c, made = call("in-person", http.MethodPost, "/invitations", `{"email":"new@example.com"}`)
	if c != http.StatusCreated {
		t.Fatalf("the owner invites: %d %v", c, made)
	}
	revoke := "/invitations/" + made["id"].(string) + "/revoke"
	if c, out := call("agent", http.MethodPost, revoke, `{}`); c != http.StatusForbidden {
		t.Errorf("an agent of the owner takes an invitation back: %d %v, want 403", c, out)
	}
	if c, out := call("in-person", http.MethodPost, revoke, `{}`); c != http.StatusOK {
		t.Errorf("the owner takes an invitation back: %d %v", c, out)
	}
	for _, act := range acts {
		if c, out := call("in-person", http.MethodPost, "/users/"+ann+"/"+act, `{}`); c != http.StatusOK && c != http.StatusNoContent {
			t.Errorf("the owner does %s: %d %v", act, c, out)
		}
	}
}

// etagOf is the version of the record that path (/<table>/<id>/<action>) names, as a header If-Match says it.
func etagOf(t *testing.T, pool *pgxpool.Pool, path string) string {
	t.Helper()
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 || parts[0] == "auth" {
		return ""
	}
	var v string
	if err := pool.QueryRow(t.Context(), `SELECT version::text FROM `+parts[0]+` WHERE id = $1`, parts[1]).Scan(&v); err != nil { // (the table is one this file names)
		t.Fatal(err)
	}
	return `"` + v + `"`
}
