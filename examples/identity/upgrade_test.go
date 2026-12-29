// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/internal/ownertest"
	"github.com/agentum-cloud/z0/pgtest"
)

// upgraded is a pool on the database that this example left at v0.7.0 (testdata/v0.7.0), with the migrations of today applied.
func upgraded(t *testing.T) *pgxpool.Pool {
	t.Helper()
	files, _ := filepath.Glob("z0/migrations/*.sql")
	slices.Sort(files)
	read := func(f string) string {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var tag, since []string
	for _, f := range files {
		if filepath.Base(f) < "20261226085447" { // the first migration after the tag
			tag = append(tag, read(f))
		} else {
			since = append(since, read(f))
		}
	}
	pgtest.Own(t) // the migration makes a table
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, tag...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), read("testdata/v0.7.0/data.sql"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range since {
		if _, err := pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

// An application of v0.7.0, whose program had its own copies of the tables of the modules, is upgraded to this one, which brings none, and started twice: the tables
// in force are the versions that were, to the last one, and what the modules bring beside them waits for the owner. So nobody may do what they might not before, and
// ann, who was signed in, goes on, with her notes and her key. The tables of the sign-in did not change from v0.7.0 to v0.8.0, so it is the upgrade of v0.8.0 too.
func TestAnApplicationOfV070UpgradesAndNothingOpens(t *testing.T) {
	t.Parallel()
	waits := []string{"api_key", "client_metadata", "flow_version", "mail", "oauth_client", "oauth_client_secret", "oauth_grant", "signing_key", "user"} // whose newest version is not in force
	pool := upgraded(t)
	inForce := func() (out string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT string_agg(resource || ' ' || coalesce(active_version_id::text, 'none'), ', ' ORDER BY resource) FROM decisions WHERE resource IS NOT NULL`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	was := inForce()
	const base = "http://localhost:8080"
	id, err := users(base, "notes")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(id.Close)
	sent := make(chan mail.Message, 16)
	_, mails := mail.New(func(_ context.Context, m mail.Message) error { sent <- m; return nil })
	var owner string
	if err := pool.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email = $1`, ownerMail).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	verify := func(ctx context.Context, token string) (z0.Principal, error) {
		if token == "owner" { // in person, a moment ago
			return z0.Principal{Actor: owner, Kind: z0.KindPerson, Audience: []string{base}, Claims: map[string]any{"token_kind": "access", "auth_time": time.Now().Unix(), "amr": []string{"pwd"}}}, nil
		}
		return id.Verify(ctx, token)
	}
	pages, err := screens(id)
	if err != nil {
		t.Fatal(err)
	}
	var app *z0.App
	for range 2 {
		if app != nil {
			app.Close()
		}
		if app, err = z0.New(types, id.Plugin(), mails, pages, z0.WithPool(pool), z0.WithAuth(base, verify, id.Issuer()), z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32))); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(app.Close)
	if now := strings.Replace(inForce(), "oauth_client_secret none, ", "", 1); now != was {
		t.Errorf("the tables in force after the upgrade:\n%s\nwant\n%s", now, was)
	}
	rows, err := pool.Query(t.Context(), `SELECT d.resource FROM decisions d WHERE d.resource IS NOT NULL AND d.active_version_id IS DISTINCT FROM
		(SELECT v.id FROM decision_versions v WHERE v.decision_id = d.id ORDER BY v.created_at DESC LIMIT 1) ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	if drafts, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || !slices.Equal(drafts, waits) {
		t.Errorf("%v wait for the owner, want %v (%v)", drafts, waits, err)
	}
	// ann's login of before: its token is nobody's to know, so the test gives the row another
	const token = "z0at_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if n, err := pool.Exec(t.Context(), `UPDATE token SET digest = $1, expires_at = now() + interval '1 hour' WHERE kind = 'access'`, z0.DigestOf(token)); err != nil || n.RowsAffected() != 1 {
		t.Fatal(n, err)
	}
	call := func(token, method, path, body, etag string) (int, map[string]any, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "localhost"
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		if etag != "" {
			r.Header.Set("If-Match", etag)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out, w.Header().Get("ETag")
	}
	get := func(path string) (int, map[string]any) {
		c, out, _ := call(token, http.MethodGet, path, "", "")
		return c, out
	}
	if c, out := get("/notes"); c != 200 || !strings.Contains(fmt.Sprint(out), "buy milk") {
		t.Errorf("ann lists her notes: %d %v", c, out)
	}
	if c, out := get("/api_keys"); c != 200 || len(out["items"].([]any)) != 1 {
		t.Errorf("ann lists her keys: %d %v", c, out)
	}
	// Her token is of a release that stored no mark of a whole login, so it is held to the list of its row: what a release has added since is refused
	// until she refreshes, and from then on the rows alone judge her. The list here is of a release that had no create of a note.
	if _, err := pool.Exec(t.Context(), `UPDATE token SET scopes = replace(scopes, 'notes:create ', '')`); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := call(token, http.MethodPost, "/notes", `{"text":"buy bread"}`, ""); c != 403 || out["code"] != "insufficient_scope" {
		t.Errorf("ann does what her list does not name: %d %v, want 403 insufficient_scope", c, out)
	}
	const refresh = "z0rt_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if n, err := pool.Exec(t.Context(), `UPDATE token SET digest = $1, auth_time = now(), created_at = now(), expires_at = now() + interval '1 hour' WHERE kind = 'refresh'`, z0.DigestOf(refresh)); err != nil || n.RowsAffected() != 1 {
		t.Fatal(n, err)
	}
	form := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader("grant_type=refresh_token&refresh_token="+refresh))
	form.Host = "localhost"
	form.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, form)
	var pair struct {
		Access string `json:"access_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pair); err != nil || w.Code != 200 {
		t.Fatalf("ann's refresh: %d %s %v", w.Code, w.Body, err)
	}
	if c, out, _ := call(pair.Access, http.MethodPost, "/notes", `{"text":"buy bread"}`, ""); c != 201 {
		t.Errorf("ann writes a note after her refresh: %d %v", c, out)
	}
	for _, path := range []string{"/users", "/invitations", "/mails", "/oauth_client_secrets", "/signing_keys"} {
		if c, out := get(path); c != 403 {
			t.Errorf("ann lists %s: %d %v, want 403", path, c, out)
		}
	}

	// An invitation is mailed once and stops no run: by the flow that was in force, before the owner does anything, and by the module once the owner has put
	// the newer table of invitation and the newer flow in force together. Its event is done with either way.
	invite := func(who string) {
		t.Helper()
		if c, out, _ := call("owner", http.MethodPost, "/invitations", `{"email":"`+who+`"}`, ""); c != 201 {
			t.Fatalf("the owner invites %s: %d %v", who, c, out)
		}
		select {
		case m := <-sent:
			if m.To != who || m.Purpose != identity.PurposeInvite || len(m.Code) != 43 {
				t.Errorf("the mail to %s: %+v", who, m)
			}
		case <-time.After(pgtest.Patience):
			t.Fatalf("no mail to %s", who)
		}
		var open, stopped, all, waiting int
		for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM z0_outbox WHERE handler IN ('identity', 'mail') AND status NOT IN ('delivered', 'discarded')), (SELECT count(*) FROM flow_runs WHERE status = 'incident'),
				(SELECT count(*) FROM mails WHERE "to" = $1), (SELECT count(*) FROM flow_waits WHERE status = 'waiting')`, who).Scan(&open, &stopped, &all, &waiting); err != nil {
				t.Fatal(err)
			}
			if open == 0 && waiting > 0 {
				break
			}
		}
		if open != 0 || stopped != 0 || all != 1 || waiting == 0 {
			t.Errorf("after the invitation of %s: %d events open, %d runs stopped, %d mails, %d runs waiting", who, open, stopped, all, waiting)
		}
	}
	invite("before@example.com")
	// The old invitation table carries two added rows. The start offers no plain table over it.
	// The test owner takes the current one from a fresh install, with the id of the flow here.
	var versions int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id
		WHERE d.resource = 'invitation'`).Scan(&versions); err != nil || versions != 1 {
		t.Fatalf("the invitation table has %d versions, want only the original: %v", versions, err)
	}
	c, out, _ := call("owner", http.MethodGet, "/flows?name=identity_invitation", "", "")
	if c != 200 {
		t.Fatalf("the owner lists the invitation flow: %d %v", c, out)
	}
	flow := out["items"].([]any)[0].(map[string]any)["id"].(string)
	var newest string
	if err := pool.QueryRow(t.Context(), `SELECT id::text FROM flow_versions WHERE flow_id = $1 ORDER BY created_at DESC LIMIT 1`, flow).Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if err := ownertest.PutInForce(app, ownertest.Bearer("owner"), invitationTable(t, flow)); err != nil {
		t.Fatal(err)
	}
	_, _, etag := call("owner", http.MethodGet, "/flows/"+flow, "", "")
	if c, out, _ := call("owner", http.MethodPost, "/flows/"+flow+"/activate", `{"active_version_id":"`+newest+`"}`, etag); c != 200 {
		t.Fatalf("the owner puts the newer invitation flow in force: %d %v", c, out)
	}
	invite("after@example.com")
}

func invitationTable(t *testing.T, flow string) []byte {
	t.Helper()
	const base = "http://localhost:8080"
	id, err := users(base, "")
	if err != nil {
		t.Fatal(err)
	}
	defer id.Close()
	pool := migrated(t)
	_, mails := mail.New(func(context.Context, mail.Message) error { return nil })
	app, err := z0.New(types, id.Plugin(), mails, z0.WithPool(pool), z0.WithAuth(base, id.Verify, id.Issuer()), z0.WithKeyEncryptionKey(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	var table, fresh string
	if err := pool.QueryRow(t.Context(), `SELECT v."table"::text, f.id::text FROM decisions d JOIN decision_versions v ON d.active_version_id = v.id
		CROSS JOIN flows f WHERE d.resource = 'invitation' AND f.name = 'identity_invitation'`).Scan(&table, &fresh); err != nil {
		t.Fatal(err)
	}
	return []byte(`[{"resource":"invitation","table":` + strings.ReplaceAll(table, fresh, flow) + `}]`)
}

// What v0.10.0 sealed (a signing key, the key of a second factor, the code of a mail, the digests of an approval) takes the migration of this release as it is:
// without it the start is refused and names each check, after it no value is touched, the app starts, and every value opens. (`migrate diff` then writes nothing:
// TestTheExampleMigrationsHaveNoDrift.)
func TestTheSealsOfV0100TakeTheMigration(t *testing.T) {
	t.Parallel()
	pool, kek := upgraded(t), bytes.Repeat([]byte{7}, 32)
	start := func() (*z0.App, error) {
		const base = "http://localhost:8080"
		id, err := users(base, "notes")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(id.Close)
		_, mails := mail.New(func(context.Context, mail.Message) error { return nil })
		pages, err := screens(id)
		if err != nil {
			t.Fatal(err)
		}
		app, err := z0.New(types, id.Plugin(), mails, pages, z0.WithPool(pool), z0.WithAuth(base, id.Verify, id.Issuer()), z0.WithKeyEncryptionKey(kek))
		if err == nil {
			t.Cleanup(app.Close)
		}
		return app, err
	}
	app, err := start() // which makes a signing key
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatalf("%.80s: %v", sql, err)
		}
	}
	const rec = "6f1c2b0e-8d2a-4c41-9b7e-1f0a2d3c4b5a"
	seal := func(resource, field, plain string) string { // as v0.10.0 did it
		block, _ := aes.NewCipher(kek)
		g, err := cipher.NewGCM(block)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]byte, 1+g.NonceSize())
		_, _ = rand.Read(out[1:])
		out[0] = 1
		return base64.StdEncoding.EncodeToString(g.Seal(out, out[1:], []byte(plain), []byte(resource+"\x00"+field+"\x00"+rec)))
	}
	run(`INSERT INTO mfa (id, user_id, secret, confirmed_at) SELECT $1, id, $2, now() FROM users WHERE email = 'ann@example.com'`, rec, seal("mfa", "secret", `"b3duZXIga2V5"`))
	run(`INSERT INTO mails (id, version, created_at, updated_at, purpose, "to", status, code) VALUES ($1, 1, now(), now(), 'verify', 'ann@example.com', 'queued', $2)`, rec, seal("mail", "code", `""`))
	run(`INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, input, secrets, authors, expires_at, status)
		VALUES ($1, 1, now(), now(), 'create', 'note', '{}', $2, '[]', now() + interval '1 day', 'open')`, rec, seal("approval_request", "secrets", `{"pin":"digest"}`))

	files, _ := filepath.Glob("z0/migrations/*_sealed_columns.sql")
	if len(files) != 1 {
		t.Fatalf("the migration of this release: %q", files)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	checks := regexp.MustCompile(`ALTER TABLE ("[a-z_]+") ADD CONSTRAINT "([a-z_]+)"`).FindAllStringSubmatch(string(b), -1)
	if len(checks) != 4 {
		t.Fatalf("the checks of the migration: %q", checks)
	}
	for _, c := range checks { // the tables of v0.10.0
		run(`ALTER TABLE ` + c[1] + ` DROP CONSTRAINT "` + c[2] + `"`)
	}
	_, err = start()
	for _, c := range checks {
		if err == nil || !strings.Contains(err.Error(), `the check "`+c[2]+`"`) {
			t.Errorf("the start before the migration does not name %s: %v", c[2], err)
		}
	}
	if err != nil && strings.Count(err.Error(), "docs/schema.md") != 1 {
		t.Errorf("what to do is said more than once, or not: %v", err)
	}
	rows := func() (out string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT concat_ws(E'\n', (SELECT string_agg(xmin || x::text, ' ' ORDER BY id) FROM signing_keys x), (SELECT string_agg(xmin || x::text, ' ') FROM mfa x),
			(SELECT string_agg(xmin || x::text, ' ' ORDER BY id) FROM mails x), (SELECT string_agg(xmin || x::text, ' ') FROM approval_requests x))`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	was := rows()
	run(string(b))
	if now := rows(); now != was || strings.Count(now, "\n") != 3 {
		t.Errorf("the migration touched a value:\n%s\nwas\n%s", now, was)
	}
	if app, err = start(); err != nil {
		t.Fatalf("the start after the migration: %v", err)
	}
	if n, err := app.Rewrap(t.Context()); n != 0 || err != nil { // it opens every value, and none needs another key
		t.Errorf("a value does not open: %d, %v", n, err)
	}
}
