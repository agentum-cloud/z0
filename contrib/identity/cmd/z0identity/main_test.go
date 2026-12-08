// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

func runCmd(args []string, stdin string, env map[string]string) (code int, out, errs string) {
	var o, e bytes.Buffer
	code = run(context.Background(), args, strings.NewReader(stdin), &o, &e, func(k string) string { return env[k] })
	return code, o.String(), e.String()
}

func TestAPasswordIsNeverAnArgumentAndNothingSecretIsPrinted(t *testing.T) {
	for name, args := range map[string][]string{
		"password flag":    {"user", "add", "--email", "a@example.com", "--password", "hunter2hunter2"},
		"no stdin flag":    {"user", "add", "--email", "a@example.com"},
		"no email":         {"user", "add", "--password-stdin"},
		"unknown command":  {"user", "remove"},
		"too few words":    {"user"},
		"key without kek":  {"key", "rotate"},
		"kek without kek":  {"kek", "rewrap"},
		"key bad alg flag": {"key", "rotate", "--alg"},
	} {
		code, out, errs := runCmd(args, "hunter2hunter2\n", map[string]string{"DATABASE_URL": "postgres://127.0.0.1:1/none"})
		if code == 0 || strings.Contains(out+errs, "hunter2hunter2") {
			t.Errorf("%s: exit %d, output %q %q", name, code, out, errs)
		}
	}
	if code, _, errs := runCmd([]string{"user", "add", "--email", "a@example.com", "--password-stdin"}, "x\n", nil); code != 1 || !strings.Contains(errs, "DATABASE_URL") {
		t.Errorf("no database: %d %q", code, errs)
	}
}

// cmdDB makes a database of its own for a test (skipped when no PostgreSQL answers), with the schema and the migrations of the module,
// and returns a connection to it and its address.
func cmdDB(t *testing.T) (db *pgx.Conn, url string) { return cmdDBRows(t, operatorRows) }

// cmdDBRows is cmdDB with the rows the application writes for the operator given (a resource's rows, as operatorRows has them).
func cmdDBRows(t *testing.T, rows map[string]string) (db *pgx.Conn, url string) {
	t.Helper()
	ctx := context.Background()
	base := os.Getenv("Z0_TEST_PG")
	if base == "" {
		base = "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	}
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Skipf("no PostgreSQL: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })
	name := fmt.Sprintf("z0_identity_cmd_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)") })
	cfg, _ := pgx.ParseConfig(base)
	cfg.Database = name
	db, err = pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	schema, err := os.ReadFile("../../testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	files, _ := fs.Glob(identity.Migrations(), "*.sql")
	for _, f := range files { // sorted by name: the order of the files
		sql, _ := fs.ReadFile(identity.Migrations(), f)
		if _, err := db.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	url = strings.Replace(base, "/postgres?", "/"+name+"?", 1)
	rowsInForce(t, url, strings.Repeat("ab", 32), rows)                    // the commands write through the engine: the rows the application writes judge them
	if _, err := db.Exec(ctx, `DELETE FROM z0_operator_log`); err != nil { // the rows' own start logged itself: the tests count what the commands log
		t.Fatal(err)
	}
	return db, url
}

// TestTheCommandsRunOnADatabase makes a database of its own (skipped when none answers), runs user add and the two key commands on it.
func TestTheCommandsRunOnADatabase(t *testing.T) {
	ctx := context.Background()
	db, url := cmdDB(t)
	env := map[string]string{"DATABASE_URL": url, "Z0_IDENTITY_KEK": strings.Repeat("ab", 32), "Z0_IDENTITY_ISSUER": "https://id.example.com"}
	step := func(args []string, stdin string, want int) string {
		t.Helper()
		code, out, errs := runCmd(args, stdin, env)
		if code != want || strings.Contains(out+errs, "hunter2hunter2") {
			t.Fatalf("%v: exit %d, %q %q", args, code, out, errs)
		}
		return out
	}
	if out := step([]string{"user", "add", "--email", "first@example.com", "--password-stdin"}, "hunter2hunter2\n", 0); !strings.HasPrefix(out, "created user ") {
		t.Errorf("%q", out)
	}
	step([]string{"user", "add", "--email", "first@example.com", "--password-stdin"}, "hunter2hunter2\n", 1) // taken
	// a person who lost the authenticator and the recovery codes
	step([]string{"mfa", "reset", "--email", "first@example.com"}, "", 1) // no factor
	if _, err := db.Exec(ctx, `INSERT INTO identity.mfa (user_id, sealed, confirmed_at) SELECT id, 'x', now() FROM users;
		INSERT INTO identity.recovery (user_id, digest) SELECT id, decode(repeat('00', 32), 'hex') FROM users`); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := runCmd([]string{"mfa", "reset", "--email", "First@example.com"}, "", env); code != 0 || !strings.HasPrefix(out, "mfa reset ok ") || !strings.Contains(errs, "operator=") {
		t.Errorf("mfa reset: %d %q %q", code, out, errs)
	}
	var left int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM identity.mfa) + (SELECT count(*) FROM identity.recovery)`).Scan(&left); err != nil || left != 0 {
		t.Errorf("after mfa reset: %d rows %v", left, err)
	}
	step([]string{"mfa", "reset"}, "", 1) // no address
	// an operator ends a person's sessions
	if _, err := db.Exec(ctx, `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at)
		SELECT decode(repeat('11', 32), 'hex'), gen_random_uuid(), 'access', gen_random_uuid(), id, '{}', '{}', now(), '{pwd}', now() + interval '1 hour' FROM users`); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := runCmd([]string{"session", "end", "--email", "First@example.com"}, "", env); code != 0 || !strings.HasPrefix(out, "session end ok ") || !strings.Contains(errs, "operator=") {
		t.Errorf("session end: %d %q %q", code, out, errs)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM identity.token WHERE revoked_at IS NULL`).Scan(&left); err != nil || left != 0 {
		t.Errorf("after session end: %d live %v", left, err)
	}
	step([]string{"session", "end", "--email", "nobody@example.com"}, "", 1)
	out := step([]string{"client", "add", "--name", "Console", "--redirect", "https://app.example.com/cb", "--scope", "notes:read notes:write", "--ceiling", "person", "--auth", "client_secret_basic", "--trusted", "--no-pkce", "--reason", "conformance client"}, "", 0)
	f := strings.Fields(out)
	if len(f) < 5 || f[0] != "created" || f[2] == "" || f[3] != "secret" || len(f[4]) < 32 {
		t.Fatalf("client add printed %q", out)
	}
	var trusted, pkce bool
	var by string
	if err := db.QueryRow(ctx, `SELECT trusted, pkce_required, trusted_set_by_kind FROM oauth_clients WHERE client_id = $1`, f[2]).Scan(&trusted, &pkce, &by); err != nil || !trusted || pkce || by != "operator" {
		t.Errorf("the client row: %v %v %v %v", trusted, pkce, by, err)
	}
	step([]string{"client", "set", "--id", f[2], "--trusted=false", "--ceiling", "agent"}, "", 0)
	if err := db.QueryRow(ctx, `SELECT trusted, pkce_required, kind_ceiling FROM oauth_clients WHERE client_id = $1`, f[2]).Scan(&trusted, &pkce, &by); err != nil || trusted || pkce || by != "agent" {
		t.Errorf("after set: %v %v %v %v", trusted, pkce, by, err)
	}
	step([]string{"client", "set", "--id", "unknown", "--trusted"}, "", 1)
	// a machine: --actor names a user; its secret is rotated
	var uid string
	if err := db.QueryRow(ctx, `SELECT id::text FROM users WHERE email = 'first@example.com'`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	machine := []string{"client", "add", "--name", "robot", "--scope", "notes:read", "--actor", uid}
	step(machine, "", 1) // no --confidential
	mf := strings.Fields(step(append(machine, "--confidential"), "", 0))
	step([]string{"client", "set", "--id", mf[2], "--ceiling", "person"}, "", 1)
	if out := step([]string{"client", "secret", "--id", mf[2], "--overlap", "0"}, "", 0); !strings.HasPrefix(out, "secret ") || strings.Fields(out)[1] == mf[4] {
		t.Errorf("client secret printed %q", out)
	}
	step([]string{"client", "secret", "--id", "unknown"}, "", 1)
	step([]string{"client", "set", "--id", f[2], "--resource", "https://rs.example.com"}, "", 0)
	step([]string{"client", "add", "--name", "x", "--scope", "a", "--redirect", "https://app.example.com/cb", "--resource", "https://rs2.example.com"}, "", 1) // no secret
	step([]string{"client", "add", "--name", "x", "--scope", "a", "--redirect", "https://app.example.com/cb", "--confidential", "--resource", "https://rs2.example.com"}, "", 0)
	if err := db.QueryRow(ctx, `SELECT count(*) = 2, true, '' FROM oauth_clients WHERE resource IN ('https://rs.example.com', 'https://rs2.example.com')`).Scan(&trusted, &pkce, &by); err != nil || !trusted {
		t.Errorf("--resource: %v %v", trusted, err)
	}
	step([]string{"client", "add", "--name", "x", "--scope", "a", "--redirect", "http://evil.example.com/cb"}, "", 1)
	step([]string{"key", "add-next"}, "", 1) // the application has not started: the command makes no first key
	var n0 int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM signing_keys`).Scan(&n0); err != nil || n0 != 0 {
		t.Fatalf("the command made %d keys, %v", n0, err)
	}
	// The key commands write as the module through the engine: the command builds an app of the module's resources (it serves nothing and makes no
	// key) and the rows in force in the database judge the module. The application is this one: its start puts the rows in force (the shipped
	// tables of the module) and makes the first key.
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	kek, _ := hex.DecodeString(env["Z0_IDENTITY_KEK"])
	app, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: "https://id.example.com", Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(kek))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	served, err := z0.New(app.Resources(), append(app.Options(), z0.WithPool(pool), z0.WithAuth("https://id.example.com", verify, app.Issuer()))...)
	if err != nil {
		t.Fatal(err)
	}
	defer served.Close()
	signedBefore, err := app.Sign(ctx, []byte(`{}`), "at+jwt")
	if err != nil {
		t.Fatal(err)
	}
	step([]string{"key", "add-next"}, "", 0)
	good := env["Z0_IDENTITY_KEK"]
	env["Z0_IDENTITY_KEK"] = strings.Repeat("cd", 32) // a mistyped key encryption key: refused, and no row is written
	step([]string{"key", "add-next"}, "", 1)
	env["Z0_IDENTITY_KEK"] = good
	step([]string{"key", "add-next", "--alg", "ES256"}, "", 1) // no ES256 key: the command makes none
	step([]string{"key", "add-next"}, "", 1)                   // one next key at a time
	step([]string{"key", "rotate"}, "", 1)                     // published for ten minutes first
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM signing_keys WHERE status IN ('active', 'next')`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d live keys, %v", n, err)
	}
	// A CI conformance run rotates while the application runs (OIDC-Core-10.1.1-1): add-next takes the application's publish time; the running
	// application then signs with the new key, and what the old one signed still verifies inside the retired window.
	drop := func() {
		t.Helper()
		if _, err := db.Exec(ctx, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET deleted_at = now() WHERE status = 'next'; ALTER TABLE signing_keys ENABLE TRIGGER USER`); err != nil {
			t.Fatal(err)
		}
	}
	// The application stored an hour for identity.keys.jwks_max_age: without the flag the command takes it (milliseconds, as stored).
	if _, err := db.Exec(ctx, `CREATE TABLE settings (key text, value text, status text, deleted_at timestamptz);
		INSERT INTO settings VALUES ('identity.keys.jwks_max_age', '3600000', 'active', NULL)`); err != nil {
		t.Fatal(err)
	}
	drop()
	step([]string{"key", "add-next"}, "", 0)
	var late bool
	if err := db.QueryRow(ctx, `SELECT not_before > now() + interval '59 minutes' FROM signing_keys WHERE status = 'next' AND deleted_at IS NULL`).Scan(&late); err != nil || !late {
		t.Errorf("the stored publish time is not taken: %v %v", late, err)
	}
	// The stored hour was a change of the setting: the horizon is an hour away, and no flag value but the operator's 0s frees a key before it.
	drop()
	step([]string{"key", "add-next", "--jwks-max-age", "1m"}, "", 0) // the flag, when given, wins ...
	if err := db.QueryRow(ctx, `SELECT not_before > now() + interval '55 minutes' FROM signing_keys WHERE status = 'next' AND deleted_at IS NULL`).Scan(&late); err != nil || !late {
		t.Errorf("a lowering to one minute freed the key before the horizon: %v %v", late, err)
	}
	step([]string{"key", "rotate"}, "", 1) // ... but the horizon holds
	drop()
	// 0s is the operator's override: it needs a reason, and with no z0_operator_log it writes nothing (it refuses before the command builds its app,
	// whose schema check wants the table).
	if _, err := db.Exec(ctx, `ALTER TABLE z0_operator_log RENAME TO z0_operator_log_kept`); err != nil {
		t.Fatal(err)
	}
	step([]string{"key", "add-next", "--jwks-max-age", "0s"}, "", 1)
	step([]string{"key", "add-next", "--jwks-max-age", "0s", "--reason", "conformance run"}, "", 1)
	var h0 bool
	if err := db.QueryRow(ctx, `SELECT horizon > now() + interval '55 minutes' AND max_age_ms = 60000 FROM identity.signing_horizon`).Scan(&h0); err != nil || !h0 {
		t.Errorf("a refused override touched the horizon: %v %v", h0, err)
	}
	if _, err := db.Exec(ctx, `ALTER TABLE z0_operator_log_kept RENAME TO z0_operator_log`); err != nil {
		t.Fatal(err)
	}
	if out := step([]string{"key", "add-next", "--jwks-max-age", "0s", "--reason", "conformance run"}, "", 0); !strings.Contains(out, "horizon reset") || !strings.Contains(out, "refetch") {
		t.Errorf("the override does not warn: %q", out)
	}
	var rows int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM z0_operator_log WHERE action = 'identity.horizon.reset' AND key = 'identity.keys.jwks_max_age' AND reason = 'conformance run' AND actor = 'operator' AND old_digest IS NULL AND new_digest IS NULL`).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("%d log rows, %v", rows, err)
	}
	if err := db.QueryRow(ctx, `SELECT max_age_ms = 0 AND (horizon IS NULL OR horizon <= now()) FROM identity.signing_horizon`).Scan(&h0); err != nil || !h0 {
		t.Errorf("the horizon is not reset: %v %v", h0, err)
	}
	step([]string{"key", "rotate"}, "", 0)
	signedAfter, err := app.Sign(ctx, []byte(`{}`), "at+jwt")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := app.Keys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set, err := jose.NewSet(keys...)
	if err != nil {
		t.Fatal(err)
	}
	h1, _, err1 := set.Verify(signedBefore, "RS256")
	h2, _, err2 := set.Verify(signedAfter, "RS256")
	if err1 != nil || err2 != nil || string(h1) == string(h2) {
		t.Errorf("after the rotation: %v %v %s %s", err1, err2, h1, h2)
	}
	step([]string{"client", "add", "--name", "x", "--scope", "openid", "--redirect", "https://a.example.com/cb", "--post-logout-redirect", "http://evil.example.com/out"}, "", 1)
	step([]string{"client", "add", "--name", "x", "--scope", "openid", "--redirect", "https://a.example.com/cb", "--post-logout-redirect", "https://a.example.com/out"}, "", 0)
	if err := db.QueryRow(ctx, `SELECT count(*) FROM oauth_clients WHERE post_logout_redirect_uris = '["https://a.example.com/out"]'::jsonb`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d clients with the address, %v", n, err)
	}
	// a change of the key encryption key: the key commands open with the previous one, rewrap seals every row with the new one
	env["Z0_IDENTITY_KEK"] = strings.Repeat("ef", 32)
	step([]string{"key", "add-next"}, "", 1) // the keys do not open
	step([]string{"kek", "rewrap"}, "", 1)   // nor can they be sealed again without the previous key
	env["Z0_IDENTITY_KEK_PREVIOUS"] = "abc"
	step([]string{"kek", "rewrap"}, "", 1)
	env["Z0_IDENTITY_KEK_PREVIOUS"] = strings.Repeat("cd", 32) + ", " + good
	step([]string{"key", "add-next"}, "", 0)
	if err := db.QueryRow(ctx, `SELECT count(*) - 1 FROM signing_keys WHERE deleted_at IS NULL`).Scan(&n); err != nil { // the new one is sealed with the new key already; a deleted key is left alone
		t.Fatal(err)
	}
	if out := step([]string{"kek", "rewrap"}, "", 0); out != fmt.Sprintf("kek rewrap: %d re-sealed, 0 open with no key given\n", n) {
		t.Errorf("rewrap printed %q, want %d rows", out, n)
	}
	delete(env, "Z0_IDENTITY_KEK_PREVIOUS")
	if out := step([]string{"kek", "rewrap"}, "", 0); out != "kek rewrap: 0 re-sealed, 0 open with no key given\n" {
		t.Errorf("the check printed %q", out)
	}
	if _, err := db.Exec(ctx, `INSERT INTO identity.mfa (user_id, sealed) VALUES ($1, 'x')`, uid); err != nil {
		t.Fatal(err)
	}
	if out := step([]string{"kek", "rewrap"}, "", 1); !strings.Contains(out, "identity.mfa user "+uid) || !strings.Contains(out, "1 open with no key given") {
		t.Errorf("a row that does not open: %q", out)
	}
	// An algorithm added to the running application: its start left the first key as `next`, waiting for the publication time. The command knows
	// the algorithm (it has a key) and the database holds the rotate until its time, so the command says that and not "no key".
	if _, err := db.Exec(ctx, `UPDATE identity.signing_horizon SET max_age_ms = 3600000, horizon = now() + interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	newKEK, _ := hex.DecodeString(env["Z0_IDENTITY_KEK"])
	added, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: "https://id.example.com", Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(newKEK), identity.WithSigningAlgorithms("RS256", "ES256"))
	if err != nil {
		t.Fatal(err)
	}
	defer added.Close()
	lateApp, err := z0.New(added.Resources(), append(added.Options(), z0.WithPool(pool), z0.WithAuth("https://id.example.com", verify, added.Issuer()))...)
	if err != nil {
		t.Fatalf("the application with an algorithm added later did not start: %v", err)
	}
	defer lateApp.Close()
	if err := db.QueryRow(ctx, `SELECT count(*) FROM signing_keys WHERE alg = 'ES256' AND status = 'next'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d next keys of the late algorithm, %v", n, err)
	}
	if code, out, errs := runCmd([]string{"key", "rotate", "--alg", "ES256"}, "", env); code != 1 || !strings.Contains(out+errs, "published long enough") {
		t.Errorf("rotate of the late algorithm before its time: %d %q %q", code, out, errs)
	}
	step([]string{"key", "add-next", "--alg", "ES256"}, "", 1) // one next key at a time
}

// rowsInForce puts the rows an application writes for the module and for the operator in force in the database of url (a seed is taken at the
// first start of a database), by a start of the module's app that makes no key. The commands judge by these rows; docs/identity.md
// "The rows the module needs" lists them.
// The operator's rows are given (rows, as operatorRows has them).
func rowsInForce(t *testing.T, url, kekHex string, rows map[string]string) {
	t.Helper()
	ctx := context.Background()
	moduleRow := func(resource, actions string) string { // the module's one row of a table
		return `{"name":"` + resource + `","resource":"` + resource + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
			`{"key":"module","when":{"all":[{"field":"$request.internal","eq":true},{"field":"$request.handler","eq":"z0_identity"},{"field":"$request.action","in":[` + actions + `]}]},"then":{"effect":"allow"}}` + rows[resource] + `]}}`
	}
	tables := []byte(`[` + moduleRow("oauth_grant", `"delete"`) + `,` + moduleRow("oauth_client", `"delete"`) + `,` + moduleRow("signing_key", `"create","rotate","retire","patch"`) + `,` + moduleRow("api_key", `"delete"`) + `,` + moduleRow("user", `"get"`) + `]`)
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	kek, _ := hex.DecodeString(kekHex)
	m, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: "https://id.example.com", Issuer: "https://id.example.com"}, identity.WithKeyEncryptionKey(kek), identity.WithoutFirstKey())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	app, err := z0.New(m.Resources(), append(m.Options(), z0.WithSeed(tables), z0.WithPool(pool), z0.WithAuth("https://id.example.com", verify, m.Issuer()))...)
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
}

// A patch the rows do not let the operator make reads "no such record" in the engine (a caller who may not read a record is not told it exists);
// the command line says the other cause too, and nothing is written.
func TestADeniedOperatorPatchSaysTheRowsMayBeTheCause(t *testing.T) {
	ctx := context.Background()
	db, url := cmdDBRows(t, map[string]string{
		"user":         operatorRows["user"][:strings.Index(operatorRows["user"], `,{"key":"operator-patches-user"`)], // a person creates a user: nobody patches one
		"oauth_client": `,{"key":"operator-creates-clients","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"cli"}]},"then":{"effect":"allow"}}`,
	})
	env := map[string]string{"DATABASE_URL": url}
	step := func(args []string, stdin string) string {
		t.Helper()
		code, out, errs := runCmd(args, stdin, env)
		if code != 0 {
			t.Fatalf("%v: exit %d, %q %q", args, code, out, errs)
		}
		return out
	}
	step([]string{"user", "add", "--email", "first@example.com", "--password-stdin"}, "hunter2hunter2\n")
	if _, err := db.Exec(ctx, `INSERT INTO identity.mfa (user_id, sealed, confirmed_at) SELECT id, 'x', now() FROM users; UPDATE users SET mfa_confirmed_at = now()`); err != nil {
		t.Fatal(err)
	}
	id := strings.Fields(step([]string{"client", "add", "--name", "c", "--redirect", "https://app.example.com/cb", "--scope", "a", "--confidential"}, ""))[2]
	const want = "not found, or the rows do not allow the operator"
	for name, args := range map[string][]string{
		"client set":    {"client", "set", "--id", id, "--trusted"},
		"client secret": {"client", "secret", "--id", id},
		"mfa reset":     {"mfa", "reset", "--email", "first@example.com"},
	} {
		if code, out, errs := runCmd(args, "", env); code != 1 || !strings.Contains(errs, want) || strings.Contains(errs, "z0: no such record") {
			t.Errorf("%s: exit %d, %q %q, want the line %q", name, code, out, errs, want)
		}
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM oauth_clients WHERE trusted OR version > 1) + (SELECT count(*) FROM users WHERE version > 1) + (SELECT count(*) FROM identity.mfa) - 1`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a refused command wrote: %d %v", n, err)
	}
}

// operatorRows are the rows the application writes for the operator (the principal of the command line: a person named cli), per resource:
// a person's create of a user, the operator's patch of a user (the reset of a second factor), the operator's create and patch of a client.
var operatorRows = map[string]string{
	"user": `,{"key":"person-creates-user","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}` +
		`,{"key":"person-patches-own-user","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.kind","eq":"person"},{"field":"id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow","fields":["email","email_key","email_verified_at","mfa_confirmed_at","credentials_changed_at"]}}` +
		`,{"key":"operator-patches-user","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"cli"}]},"then":{"effect":"allow"}}`,
	"oauth_client": `,{"key":"operator-writes-clients","when":{"all":[{"field":"$request.action","in":["create","patch"]},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"cli"}]},"then":{"effect":"allow"}}`,
}
