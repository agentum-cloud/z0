// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/pgtest"
)

func connect(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// sqlRunElsewhere is the SQL of the pages that the tables of an application of z0 init do not take, by its page and a part of it, each with who runs it or
// why nobody can.
var sqlRunElsewhere = map[[2]string]string{
	{"balances.md", "ALTER TABLE cards"}:                "a file of examples/points, whose tests apply it",
	{"balances.md", "FROM cards c LEFT JOIN"}:           "a file of examples/points, whose tests run it",
	{"outbox.md", "ADD COLUMN handler text"}:            "for the tables of v0.3.0: internal/postgres runs it on them",
	{"schema.md", "CREATE TABLE identity.password"}:     "the example of a module's own schema: internal/migrate runs it",
	{"schema.md", "CREATE SCHEMA ledger"}:               "the example of a trigger: internal/migrate runs it, and a test of package z0",
	{"schema.md", "aside.invoices_note"}:                "one after the other, on old text: TestASecretThatHoldsPlainTextIsMadeWhole of package z0 runs them",
	{"operating.md", "ALTER COLUMN due DROP NOT NULL"}:  "for the tables of a newer version: TestTheTablesOfANewerVersionAreMadeToFit of package z0 runs it on them",
	{"operating.md", "CREATE DATABASE shop OWNER shop"}: "it runs in no transaction: TestARunningApplicationIsTakenOver runs it",
}

// TestTheSQLOfThePagesRuns: each statement that a page of docs/ gives, a block or a line of code in the text, runs on the tables that an application of z0
// init has, or on those of examples/orders where it is about orders; nothing is kept. And each name in the schema identity that a page of the module says is
// one of that schema. The tables have no rows, so what a trigger of a row says to a statement is not asked here.
func TestTheSQLOfThePagesRuns(t *testing.T) {
	t.Parallel()
	ddl := exec.Command("go", "run", ".", "ddl")
	ddl.Dir, ddl.Env = "../../examples/orders", append(os.Environ(), "GOFLAGS=")
	var said strings.Builder
	ddl.Stderr = &said
	orders, err := ddl.Output()
	if err != nil {
		t.Fatalf("the DDL of examples/orders: %v\n%s", err, said.String())
	}
	shop, order := connect(t, madeShop(t).database(t)), connect(t, pgtest.FromDDL(t, string(orders)))
	defer func() { _ = errors.Join(shop.Close(t.Context()), order.Close(t.Context())) }()

	pages, err := filepath.Glob("../../docs/*.md")
	if err != nil || len(pages) < 20 {
		t.Fatalf("%d pages, %v", len(pages), err)
	}
	inline := regexp.MustCompile("`((?:SELECT|UPDATE|INSERT INTO|DELETE FROM|TRUNCATE|WITH) [^`]+)`")
	verb := regexp.MustCompile(`(?m)\A(?:--.*\n)*(?:ALTER|BEGIN|CREATE|DELETE|DROP|INSERT|SELECT|TRUNCATE|UPDATE|WITH)\b`)
	ran, used := 0, map[[2]string]bool{}
	for _, file := range pages {
		page, doc := filepath.Base(file), text(t, "", file)
		var samples []string
		for _, b := range blocksOf(doc) {
			if b[0] == "sql" {
				samples = append(samples, b[1])
			}
		}
		for _, m := range inline.FindAllStringSubmatch(doc, -1) {
			if !strings.ContainsAny(m[1], "…<$") && !strings.Contains(m[1], "...") { // a form, and no statement
				samples = append(samples, m[1])
			}
		}
		for _, sql := range samples {
			elsewhere := ""
			for key, who := range sqlRunElsewhere {
				if key[0] == page && strings.Contains(sql, key[1]) {
					used[key], elsewhere = true, who
				}
			}
			if elsewhere != "" {
				continue
			}
			if !verb.MatchString(sql) {
				sql = "SELECT " + sql // an expression
			}
			db := shop
			if strings.HasPrefix(sql, "UPDATE orders ") {
				db = order
			}
			tx, err := db.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			_, err = tx.Exec(t.Context(), regexp.MustCompile(`(?m)^(BEGIN|COMMIT);$`).ReplaceAllString(sql, ""))
			if err == nil {
				_, err = tx.Exec(t.Context(), "SET CONSTRAINTS ALL IMMEDIATE") // what runs at the commit
			}
			if err != nil {
				t.Errorf("docs/%s: %v:\n%s", page, err, sql)
			}
			if err := tx.Rollback(t.Context()); err != nil {
				t.Fatal(err)
			}
			ran++
		}
	}
	if ran < 14 {
		t.Errorf("%d statements ran; does this test still read the pages?", ran)
	}
	for key := range sqlRunElsewhere {
		if !used[key] {
			t.Errorf("docs/%s has no SQL with %q any more: take it off the list", key[0], key[1])
		}
	}

	for _, page := range []string{"docs/identity.md", "docs/operating.md", "contrib/identity/README.md"} {
		for _, m := range regexp.MustCompile("`identity\\.([a-z_]+)`").FindAllStringSubmatch(text(t, "../..", page), -1) {
			var there bool
			if err := shop.QueryRow(t.Context(), `SELECT to_regclass('identity.' || $1) IS NOT NULL OR EXISTS (SELECT 1 FROM pg_proc WHERE proname = $1 AND pronamespace = 'identity'::regnamespace)`,
				m[1]).Scan(&there); err != nil || !there {
				t.Errorf("%s names identity.%s, and the schema has neither a table nor a function of that name (%v)", page, m[1], err)
			}
		}
	}
}

// oldHost is what somebody who ran the application knows of it: what lets them in as somebody else, each as a request that says whether it still does.
type oldHost struct {
	ann, refresh, key, cookie, secret, challenge, code, bob, invitation string
	passkey                                                             *ecdsa.PrivateKey // of a passkey that they wrote to the account of the owner themselves
	id, owner                                                           string            // its credential, and the id of the owner
}

func (h oldHost) entersBy(a api) (ways []string) {
	a.t.Helper()
	form := func(path string, v url.Values, client bool) int {
		req, err := http.NewRequest("POST", a.base+path, strings.NewReader(v.Encode()))
		if err != nil {
			a.t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if client {
			req.SetBasicAuth("planted", h.secret)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			a.t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	bearer := func(tok string) int { code, _, _ := a.do(tok, "GET", "/invoices", ""); return code }
	page := func() int {
		req, err := http.NewRequest("GET", a.base+"/app/invoices", nil)
		if err != nil {
			a.t.Fatal(err)
		}
		for name, value := range map[string]string{"Cookie": h.cookie, "Accept": "text/html", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document", "Sec-Fetch-Site": "same-origin"} {
			req.Header.Set(name, value)
		}
		resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
		if err != nil {
			a.t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	reset, _, _ := a.do("", "POST", "/auth/otp/verify", `{"challenge":"`+h.challenge+`","email":"`+h.bob+`","purpose":"reset","code":"`+h.code+`","password":"what the old host likes"}`)
	accept, _, _ := a.do("", "POST", "/auth/invitations/accept", `{"token":"`+h.invitation+`","client_id":"web","password":"what the old host likes"}`)
	for way, code := range map[string]int{
		"a sign-in": bearer(h.ann), "an API key": bearer(h.key), "the cookie of a browser": page(), "a code of a mail": reset, "an invitation": accept,
		"a refresh token":              form("/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {h.refresh}}, false),
		"the secret of an application": form("/revoke", url.Values{"token": {"z0rt_none"}}, true),
		"a passkey of their own":       h.signsIn(a),
	} {
		if code < 300 {
			ways = append(ways, way)
		}
	}
	slices.Sort(ways)
	return ways
}

// signsIn is a sign-in with the passkey, as the browser and the device make one (WebAuthn 7.2) at the address of a.
func (h oldHost) signsIn(a api) int {
	a.t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	client, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": member(a.t, a.want(200, "", "POST", "/auth/login/passkey/options", "{}"), "challenge"), "origin": a.base, "crossOrigin": false})
	rp, said := sha256.Sum256([]byte("localhost")), sha256.Sum256(client)
	device := append(rp[:], 0x05, 0, 0, 0, 0) // the person was there and verified, and the counter is 0
	digest := sha256.Sum256(append(slices.Clone(device), said[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, h.passkey, digest[:])
	if err != nil {
		a.t.Fatal(err)
	}
	handle, _ := hex.DecodeString(strings.ReplaceAll(h.owner, "-", ""))
	body, _ := json.Marshal(map[string]any{"id": h.id, "rawId": h.id, "type": "public-key", "clientExtensionResults": map[string]any{},
		"response": map[string]any{"clientDataJSON": b64(client), "authenticatorData": b64(device), "signature": b64(signature), "userHandle": b64(handle)}})
	code, _, _ := a.do("", "POST", "/auth/login/passkey", string(body))
	return code
}

// roleOf runs the SQL by which docs/operating.md makes a role that is no superuser and its database, under names of this test, and gives the address of the
// database for that role. The extension pg_trgm is there before, made by somebody else, as an administrator does where a role may not.
func roleOf(t *testing.T, sql string) string {
	t.Helper()
	admin, name, password := connect(t, pgtest.DSN()), "z0_test_role_"+randomHex(6), randomHex(12)
	t.Cleanup(func() {
		ctx := context.WithoutCancel(t.Context())
		if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err == nil {
			_, _ = admin.Exec(ctx, "DROP ROLE IF EXISTS "+name)
		}
		_ = admin.Close(ctx)
	})
	for _, line := range strings.Split(regexp.MustCompile(`\bshop\b`).ReplaceAllString(strings.Replace(sql, "a long one of your own", password, 1), name), "\n") {
		if _, err := admin.Exec(t.Context(), line); err != nil {
			t.Fatalf("%s: %v", line, err)
		}
	}
	u, err := url.Parse(pgtest.DSN())
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	extension(t, u.String())
	u.User = url.UserPassword(name, password)
	return u.String()
}

// planted is what somebody who has the database can leave in its rows, to act after the start: a flow in force that is running, a setting, an account, and
// what their role is set to.
const planted = `INSERT INTO flows (id, version, created_at, updated_at, name) VALUES ('00000000-0000-4000-8000-00000000000a', 1, now(), now(), 'left-behind');
	INSERT INTO flow_versions (id, version, created_at, updated_at, definition, flow_id) VALUES ('00000000-0000-4000-8000-00000000000b', 1, now(), now(), '{"steps": []}', '00000000-0000-4000-8000-00000000000a');
	UPDATE flows SET active_version_id = '00000000-0000-4000-8000-00000000000b' WHERE name = 'left-behind';
	INSERT INTO flow_runs (id, version, created_at, updated_at, one_run_per_record, status, try, planned, compensation_started, flow_id, flow_version_id)
		VALUES (gen_random_uuid(), 1, now(), now(), false, 'running', 1, false, false, '00000000-0000-4000-8000-00000000000a', '00000000-0000-4000-8000-00000000000b');
	INSERT INTO settings (id, version, created_at, updated_at, key, value, status, redacted) VALUES (gen_random_uuid(), 1, now(), now(), 'planted.key', '1', 'active', false);
	INSERT INTO users (id, version, created_at, updated_at, email, person) VALUES (gen_random_uuid(), 1, now(), now(), 'planted@example.test', true);
	ALTER ROLE CURRENT_USER SET work_mem = '5MB'`

// stateOf is every row of the database but the secrets of the authenticators, which a rewrap seals again.
func stateOf(t *testing.T, db *pgx.Conn) (state string) {
	t.Helper()
	var tables []string
	if err := db.QueryRow(t.Context(), `SELECT array_agg(relname::text ORDER BY relname) FROM pg_class WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace AND relname <> 'mfa'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		var rows string
		if err := db.QueryRow(t.Context(), `SELECT concat(count(*), ' rows, ', md5(string_agg(t::text, ',' ORDER BY t::text))) FROM "`+table+`" t`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		state += table + ": " + rows + "\n"
	}
	return state
}

func extension(t *testing.T, dsn string) {
	t.Helper()
	db := connect(t, dsn)
	defer func() { _ = db.Close(t.Context()) }()
	if _, err := db.Exec(t.Context(), "CREATE EXTENSION IF NOT EXISTS pg_trgm"); err != nil {
		t.Fatal(err)
	}
}

// TestARunningApplicationIsTakenOver: the commands of "A backup every day" and "Take over a running application" of docs/operating.md, in their order, on the
// dump of an application that people use. Whoever ran it could enter by a sign-in, a refresh token, an API key, a cookie, an application's secret, a code, an
// invitation and a passkey that they wrote into the database, and had the signing keys: at a copy of the dump that is restored and not cut each of them opens.
// The page is followed twice, as the application's own role: by somebody who trusts the old host and has another address, and by somebody who does not and
// keeps the address. After it none of the ways opens, at the old address either, whose tokens they are; no old key signs; the mails with a code are not sent
// and the others are; the key of the old host opens nothing; and each person gets in, with the password they had, or by a mail where the page ends it. Two
// things differ from the page: an image is a program of this machine (dockerOfTheTest; the tools of PostgreSQL are the real ones), and the start is the test's.
func TestARunningApplicationIsTakenOver(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	if os.Getenv("Z0_TEST_DOCKER") == "" {
		t.Skip("Z0_TEST_DOCKER is not set: bin/check sets it")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("no Docker")
	}
	backup, page, _ := strings.Cut(text(t, "../..", "docs/operating.md"), "\n## Take over a running application\n")
	_, backup, _ = strings.Cut(backup, "\n## A backup every day\n")
	page, _, _ = strings.Cut(page, "\n## Taking away a resource")
	m, owner, in := madeShop(t), ownerOf(t), gateInbox()
	oldKey, before := variables(t, m.dir)["APP_KEK"], m.database(t)
	extension(t, before)

	// the shop at the old host
	const password = "a horse of battery staples"
	site, stop := m.start(t, m.exe(), before, "", map[string]string{"Z0_OWNER": owner})
	port := site[strings.LastIndex(site, ":")+1:]
	a := api{t, site}
	ann := a.owner(in, owner, password)
	a.chooses(ann, "invoice", eachTheirOwn(t))
	people := map[string]person{}
	for _, name := range []string{"bob", "dora", "eve", "fay"} {
		people[name] = a.joins(in, ann, name+"."+owner, password)
	}
	bob := people["bob"]
	invoice := "/invoices/" + member(t, a.want(201, bob.token, "POST", "/invoices", strings.Replace(anInvoice, "A-1", "B-1", 1)), "id")
	fay := a.idOf(ann, people["fay"].email)
	a.want(201, people["fay"].token, "POST", "/users/"+fay+"/enrol_authenticator", `{}`) // a secret that is sealed
	kids := func(a api) (out []string) {
		t.Helper()
		var set struct{ Keys []struct{ Kid string } }
		if err := json.Unmarshal([]byte(a.want(200, "", "GET", "/.well-known/jwks.json", "")), &set); err != nil {
			t.Fatal(err)
		}
		for _, k := range set.Keys {
			out = append(out, k.Kid)
		}
		return out
	}
	passkey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	known := oldHost{ann: ann.token, bob: bob.email, secret: randomHex(16), passkey: passkey, id: base64.RawURLEncoding.EncodeToString([]byte(randomHex(16))), owner: a.idOf(ann, owner)}
	known.refresh = member(t, a.want(200, "", "POST", "/auth/login", `{"email":"`+owner+`","password":"`+password+`"}`), "refresh_token")
	known.key = member(t, a.want(201, ann.token, "POST", "/api_keys", `{"name":"till","kind":"agent","scopes":"invoices:read invoices:list","audience":"`+site+`"}`), "digest")
	_, cookies := a.browses(ann, "/app")
	for name, value := range cookies {
		known.cookie += name + "=" + value + "; "
	}
	known.challenge = member(t, a.want(202, "", "POST", "/auth/otp", `{"email":"`+bob.email+`","purpose":"reset"}`), "challenge")
	known.code = in.find(t, bob.email, aCode)
	cy, late := "cy."+owner, "late."+owner
	a.want(201, ann.token, "POST", "/invitations", `{"email":"`+cy+`"}`)
	letter, err := url.Parse(in.find(t, cy, aLetter))
	if err != nil {
		t.Fatal(err)
	}
	known.invitation = letter.Query().Get("token")
	db := connect(t, before)
	mails := func(db *pgx.Conn, status string) (n int) {
		t.Helper()
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM mails WHERE status = $1`, status).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for deadline := time.Now().Add(pgtest.Patience); mails(db, "queued") > 0; time.Sleep(50 * time.Millisecond) { // a mail is in the inbox before its row says so
		if time.Now().After(deadline) {
			t.Fatalf("%d mails wait, want none", mails(db, "queued"))
		}
	}
	stop()

	// its last hour, in which its mail server answered nobody: an invitation, a code and a notice wait
	_, stop = m.start(t, m.exe(), before, port, map[string]string{"Z0_OWNER": owner, "SMTP_URL": "smtp://127.0.0.1:1?tls=off"})
	a.want(201, ann.token, "POST", "/invitations", `{"email":"`+late+`"}`)
	a.want(202, "", "POST", "/auth/otp", `{"email":"`+people["dora"].email+`","purpose":"reset"}`)
	a.want(204, people["eve"].token, "POST", "/users/"+a.idOf(ann, people["eve"].email)+"/change_password", `{"current":"`+password+`","new":"`+password+`, twice"}`)
	for deadline := time.Now().Add(pgtest.Patience); mails(db, "queued") < 3; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d mails wait, want 3", mails(db, "queued"))
		}
	}
	stop()

	digest := sha256.Sum256([]byte(known.secret))
	point, err := passkey.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	cose := slices.Concat([]byte{0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21, 0x58, 0x20}, point[1:33], []byte{0x22, 0x58, 0x20}, point[33:]) // RFC 9053 7.1.1
	aPasskey := `INSERT INTO passkeys (id, version, created_at, updated_at, name, user_id) SELECT gen_random_uuid(), 1, now(), now(), 'phone', id FROM users WHERE email = $1`
	for _, plant := range []struct {
		sql  string
		args []any
	}{ // what takes a browser or an administrator to make, or what somebody writes who has the database
		{`INSERT INTO oauth_clients (id, version, created_at, updated_at, client_id, name, redirect_uris, allowed_scopes, kind_ceiling, token_endpoint_auth_method, pkce_required, trusted, source, signup_mode)
			VALUES ('00000000-0000-4000-8000-000000000001', 1, now(), now(), 'planted', 'Shop', '["https://elsewhere.example.com/cb"]', 'openid', 'agent', 'client_secret_basic', true, false, 'api', 'closed')`, nil},
		{`INSERT INTO oauth_client_secrets (id, version, created_at, updated_at, oauth_client_id, secret) VALUES (gen_random_uuid(), 1, now(), now(), '00000000-0000-4000-8000-000000000001', $1)`, []any{hex.EncodeToString(digest[:])}},
		{`INSERT INTO oauth_grants (id, version, created_at, updated_at, client_id, scopes, audience, consent_kind, actor_id, oauth_client_id)
			SELECT gen_random_uuid(), 1, now(), now(), 'planted', 'openid', $2, 'agent', id, '00000000-0000-4000-8000-000000000001' FROM users WHERE email = $1`, []any{owner, site}},
		{aPasskey, []any{owner}},
		{`INSERT INTO passkey_credential (credential_digest, credential_id, public_key, alg, backup_eligible, uv_initialized, passkey_id, user_id)
			SELECT encode(sha256(convert_to('z0.passkey.id', 'UTF8') || '\x00'::bytea || convert_to($1::text, 'UTF8')), 'hex'), $1, $2, -7, false, true, id, user_id FROM passkeys`, []any{known.id, base64.RawURLEncoding.EncodeToString(cose)}},
		{aPasskey, []any{people["dora"].email}},
		{aPasskey, []any{people["eve"].email}},
		{`INSERT INTO recovery (digest, user_id) SELECT $2, id FROM users WHERE email = $1`, []any{people["eve"].email, hex.EncodeToString(digest[:])}},
		{aPasskey, []any{people["fay"].email}},
		{`UPDATE mfa SET confirmed_at = now()`, nil},
		{`INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
			SELECT gen_random_uuid(), 1, now(), now(), 'next-one', alg, jsonb_set(public_jwk, '{kid}', '"next-one"'), private_enc, 'next', now() FROM signing_keys WHERE status = 'active'`, nil},
		{`INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before, published_until)
			SELECT gen_random_uuid(), 1, now(), now(), 'retired-one', alg, jsonb_set(public_jwk, '{kid}', '"retired-one"'), private_enc, 'retired', now(), now() + interval '1 day' FROM signing_keys WHERE status = 'active'`, nil},
	} {
		if _, err := db.Exec(t.Context(), plant.sql, plant.args...); err != nil {
			t.Fatalf("%s: %v", plant.sql, err)
		}
	}
	var amount string
	if err := db.QueryRow(t.Context(), `SELECT jsonb_typeof(changes -> 'amount') FROM audits WHERE resource = 'invoice'`).Scan(&amount); err != nil || amount != "number" {
		t.Errorf("a decimal is a %s in the trail (%v), and docs/audit.md says a number", amount, err)
	}
	_ = db.Close(t.Context())

	// the pages
	work, stub := filepath.Dir(m.dir), t.TempDir()
	if err := os.WriteFile(filepath.Join(stub, "docker"), []byte(dockerOfTheTest), 0o700); err != nil { // #nosec G306 -- a script of this test
		t.Fatal(err)
	}
	server := func(dsn, address, key, previous string) {
		t.Helper()
		lines := "DATABASE_URL=" + dsn + "\nPUBLIC_URL=" + address + "\nTRUSTED_PROXIES=\nZ0_OWNER=" + owner + "\nAPP_KEK=" + key + "\nSMTP_URL=smtp://127.0.0.1:1025?tls=off\nMAIL_FROM=Shop <noreply@example.test>\n"
		if previous != "" {
			lines += "APP_KEK_PREVIOUS=" + previous + "\n"
		}
		put(t, filepath.Join(m.dir, ".env.server"), lines)
	}
	sh := newShell(t, m.dir)
	sh.run(`export PATH="` + stub + `:$PATH" STUB="` + stub + `" DOCKER="` + docker + `"`)
	run := func(block, ends string) string {
		t.Helper()
		out := sh.run("(set -e\n" + block + "\n) 2>&1; echo exit=$?")
		if !strings.HasSuffix(out, ends) {
			t.Fatalf("%s\nprinted\n%s\nwant %s", block, out, ends)
		}
		return out
	}
	blocks := blocksOf(page)
	find := func(what string) string {
		t.Helper()
		i := slices.IndexFunc(blocks, func(b [2]string) bool { return strings.Contains(b[1], what) })
		if i < 0 {
			t.Fatalf("no block of the page has %q", what)
		}
		return blocks[i][1]
	}
	makesRole := find("CREATE ROLE")

	// a backup and its restore, of which the control is made: the old host is let in by each way, and all keys but the planted next one are listed
	kept := blocksOf(backup)
	if len(kept) != 2 {
		t.Fatalf("%d blocks in the section on the backup, want 2", len(kept))
	}
	server(before, site, oldKey, "")
	run("touch -t 202601010000 ../shop-old.dump ../other.dump\n"+kept[0][1]+"\ncp ../shop-$(date +%F).dump ../shop.dump\n"+
		"if head -c 20000 ../shop.dump | docker run --rm --interactive postgres:18 pg_restore --file=/dev/null; then echo a dump that was cut short reads as a whole one; exit 1; fi", "exit=0")
	var there []string
	dumps, _ := filepath.Glob(filepath.Join(work, "*.dump"))
	for _, f := range dumps {
		there = append(there, regexp.MustCompile(`\d{4}-\d\d-\d\d`).ReplaceAllString(filepath.Base(f), "today"))
		if info, err := os.Stat(f); strings.Contains(f, "shop-") && (err != nil || info.Mode().Perm() != 0o600) {
			t.Errorf("%s: %v, %v; want it for its owner alone", f, info.Mode(), err)
		}
	}
	if !slices.Equal(there, []string{"other.dump", "shop-today.dump", "shop.dump"}) {
		t.Errorf("the dumps that are left: %q", there)
	}
	copied := roleOf(t, makesRole)
	server(copied, site, oldKey, "")
	run(kept[1][1], "exit=0")
	db = connect(t, copied)
	if _, err := db.Exec(t.Context(), `ALTER TABLE signing_keys DISABLE TRIGGER signing_key_kept; DELETE FROM signing_keys WHERE kid = 'next-one'; ALTER TABLE signing_keys ENABLE TRIGGER signing_key_kept`); err != nil { // (its private key is none)
		t.Fatal(err)
	}
	_ = db.Close(t.Context())
	_, stop = m.start(t, m.exe(), copied, port, map[string]string{"Z0_OWNER": owner, "SMTP_URL": "smtp://127.0.0.1:1?tls=off"}) // (what waits is not to arrive from here)
	oldKids := append(kids(a), "next-one")
	if ways := known.entersBy(a); len(ways) != 8 || len(oldKids) != 3 || !slices.Contains(oldKids, "retired-one") {
		t.Errorf("before the cut the old host enters by %q, want eight ways, and the keys are %q, want three: this test proves less than it says", ways, oldKids)
	}
	stop()

	for _, trusted := range []bool{true, false} { // (in this order: the second mails the people new codes)
		name := map[bool]string{true: "trusted, another address", false: "not trusted, the same address"}[trusted]
		taken, newKey, next := roleOf(t, makesRole), randomHex(32), site
		if trusted {
			next = "http://localhost:" + freePort(t)
		}
		server(taken, next, newKey, oldKey)
		asStep3 := func(sql string) string { // by a file, with the command of step 3
			put(t, filepath.Join(work, "takeover.sql"), sql)
			return run(find("cat ../takeover.sql"), "exit=0")
		}
		steps, look := []string{}, ""
		for _, b := range blocks {
			kind, block := b[0], b[1]
			switch {
			case strings.Contains(block, "CREATE ROLE"):
				steps = append(steps, "role")
			case strings.HasSuffix(block, "< ../shop.dump"):
				steps = append(steps, "restore")
				run(block, "exit=0")
			case strings.Contains(block, "TRUNCATE"):
				steps = append(steps, "cut")
				if trusted {
					block = strings.NewReplacer("https://old.example.com", site, "https://shop.example.com", next).Replace(block)
				}
				look = asStep3(block)
				if again := asStep3(block); !strings.Contains(again, "invite again: "+late) { // twice, by somebody who lost what it printed
					t.Errorf("%s: the second look:\n%s", name, again)
				}
			case strings.HasPrefix(block, "cat ../takeover.sql"): // asStep3
			case strings.Contains(block, "'its id'"):
				steps = append(steps, "client")
				run(strings.ReplaceAll(block, "its id", "planted"), "UPDATE 1\nexit=0")
			case strings.Contains(block, "--schema-only"):
				steps = append(steps, "compare")
				if trusted {
					continue
				}
				put(t, filepath.Join(m.dir, ".env.plan"), "DATABASE_URL="+roleOf(t, makesRole)+"\n")
				run(block, "exit=0")
				db := connect(t, taken)
				if _, err := db.Exec(t.Context(), `CREATE FUNCTION planted() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'; CREATE TRIGGER planted BEFORE INSERT ON invoices FOR EACH ROW EXECUTE FUNCTION planted()`); err != nil {
					t.Fatal(err)
				}
				_, again, _ := strings.Cut(block, "\n") // the plan is there
				if out := run(again, "exit=1"); !strings.Contains(out, "CREATE FUNCTION public.planted()") || !strings.Contains(out, "CREATE TRIGGER planted ") {
					t.Errorf("what the old host left in the database is not shown:\n%s", out)
				}
				if _, err := db.Exec(t.Context(), `DROP TRIGGER planted ON invoices; DROP FUNCTION planted()`); err != nil {
					t.Fatal(err)
				}
				_ = db.Close(t.Context())
			case strings.Contains(block, "pg_db_role_setting"):
				steps = append(steps, "look")
				put(t, filepath.Join(work, "look.sql"), block)
			case strings.HasPrefix(block, "cat ../look.sql"):
				if trusted {
					continue
				}
				db := connect(t, taken)
				if _, err := db.Exec(t.Context(), planted); err != nil {
					t.Fatal(err)
				}
				signs := []string{"work_mem=5MB", "left-behind, version", "left-behind, version 00000000-0000-4000-8000-00000000000b, 1 times", "planted.key = 1", "planted@example.test"}
				out := run(block, "exit=0")
				for _, want := range append(signs, "rule in force", "invoice, version", "owner ", owner, "client ", "web (Shop)", "identity_invitation, version") {
					if !strings.Contains(out, want) {
						t.Errorf("%s: what makes something run does not show %q:\n%s", name, want, out)
					}
				}
				for _, ends := range []struct{ begins, its, is string }{{"UPDATE flows ", "its name", "left-behind"}, {"UPDATE flow_runs ", "its version", "00000000-0000-4000-8000-00000000000b"},
					{"DELETE FROM settings ", "its key", "planted.key"}, {"UPDATE users SET disabled_at", "its address", "planted@example.test"}, {"ALTER ROLE shop", "ROLE shop", "ROLE CURRENT_USER"}} {
					sql := regexp.MustCompile("`(" + regexp.QuoteMeta(ends.begins) + "[^`]*)`").FindStringSubmatch(page)
					if sql == nil {
						t.Fatalf("the page does not end by %q", ends.begins)
					}
					if tag, err := db.Exec(t.Context(), strings.Replace(sql[1], ends.its, ends.is, 1)); err != nil || !strings.HasPrefix(ends.begins, "ALTER") && tag.RowsAffected() != 1 {
						t.Errorf("%s: %v, %v", sql[1], tag, err)
					}
				}
				_ = db.Close(t.Context())
				out = run(block, "exit=0")
				for _, gone := range signs {
					if strings.Contains(out, gone) {
						t.Errorf("%s: %q is still there:\n%s", name, gone, out)
					}
				}
			case strings.Contains(block, "DELETE FROM password"):
				steps = append(steps, "all anew")
				if !trusted {
					asStep3(block)
				}
			case strings.Contains(block, "factors_reset_at"):
				steps = append(steps, "passkeys")
				if !trusted {
					continue
				}
				out := asStep3(block)
				for who, listed := range map[string]bool{owner: true, people["dora"].email: true, bob.email: false, people["eve"].email: false, people["fay"].email: false} {
					if strings.Contains(out, " "+who+"\n") != listed {
						t.Errorf("who has a passkey and no other second step: %s is listed: %t\n%s", who, !listed, out)
					}
				}
			case strings.Contains(block, "rewrap"):
				steps = append(steps, "key")
				db := connect(t, taken)
				if _, err := db.Exec(t.Context(), `UPDATE z0_outbox SET status = 'pending', due_at = now() - interval '1 minute', claimed_until = NULL WHERE status <> 'delivered'`); err != nil { // all is due: mails, and the invitations' flow
					t.Fatal(err)
				}
				was := stateOf(t, db)
				sealed := map[bool]string{true: "rewrap: 1 values", false: "rewrap: 0 values"}[trusted] // the authenticator of fay
				if out := run(block, "exit=0"); !strings.Contains(out, sealed) || strings.Contains(out, "ERROR") {
					t.Errorf("%s: want %s and no error: %s", name, sealed, out)
				}
				if is := stateOf(t, db); is != was {
					t.Errorf("%s: check and rewrap change more than what is sealed: it was\n%s\nand is\n%s", name, was, is)
				}
				_ = db.Close(t.Context())
				server(taken, next, newKey, "")
				if out := run("docker run --rm --env-file .env.server shop:1 rewrap", "exit=0"); !strings.Contains(out, "rewrap: 0 values sealed again") {
					t.Errorf("%s: a second rewrap, with the new key alone: %s", name, out)
				}
				if trusted {
					server(taken, next, oldKey, "")
					run("docker run --rm --env-file .env.server shop:1 rewrap", "exit=1") // the key of the old host opens nothing
				}
			default:
				t.Errorf("a %s block this test does not know:\n%s", kind, block)
			}
		}
		if want := []string{"role", "restore", "cut", "client", "compare", "look", "all anew", "passkeys", "key"}; !slices.Equal(steps, want) {
			t.Fatalf("the steps of the page: %q, want %q", steps, want)
		}
		for _, want := range []string{"invite again: " + cy, "invite again: " + late, "owns the rules: " + owner, "client web (Shop) sends people to: [\"" + next + `/app"]`,
			`client planted (Shop) sends people to: ["https://elsewhere.example.com/cb"]`, "mails that wait: 1"} {
			if !strings.Contains(look, want) {
				t.Errorf("%s: the cut does not say %q:\n%s", name, want, look)
			}
		}

		over := map[string]string{"Z0_OWNER": owner, "APP_KEK": newKey}
		db := connect(t, taken)
		if _, err := db.Exec(t.Context(), `UPDATE z0_outbox SET status = 'pending', due_at = now(), claimed_until = NULL WHERE handler = 'mail' AND status <> 'delivered'`); err != nil { // the next try is minutes away
			t.Fatal(err)
		}
		_, stop = m.start(t, m.exe(), taken, port, over) // at the old address, whose tokens they are
		if ways := known.entersBy(a); len(ways) != 0 {
			t.Errorf("%s: the old host still enters by %q", name, ways)
		}
		for deadline := time.Now().Add(pgtest.Patience); ; time.Sleep(50 * time.Millisecond) { // each mail that waited is looked at
			var left int
			if err := db.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = 'mail' AND status <> 'delivered'`).Scan(&left); err != nil || time.Now().After(deadline) {
				t.Fatalf("%d mails are not looked at (%v)", left, err)
			}
			if left == 0 {
				break
			}
		}
		if dropped, queued := mails(db, "dropped"), mails(db, "queued"); dropped != 2 || queued != 0 {
			t.Errorf("%s: %d mails with a code are dropped, want 2, and %d wait, want none", name, dropped, queued)
		}
		if n := in.count(t, late) + in.count(t, people["dora"].email) - 1; n != 0 { // (dora has her invitation of before)
			t.Errorf("%s: %d mails with a code of the old host arrived", name, n)
		}
		stop()

		_, stop = m.start(t, m.exe(), taken, next[strings.LastIndex(next, ":")+1:], over)
		b := api{t, next}
		if now := kids(b); len(now) != 1 || slices.Contains(oldKids, now[0]) {
			t.Errorf("%s: the signing keys are %q, and were %q", name, now, oldKids)
		}
		var active, left int
		if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM signing_keys WHERE status = 'active'), (SELECT count(*) FROM oauth_grants WHERE revoked_at IS NULL)`).Scan(&active, &left); err != nil || active != 1 || left != 0 {
			t.Errorf("%s: %d signing keys sign, want 1, and %d consents live, want none (%v)", name, active, left, err)
		}
		_ = db.Close(t.Context())
		if trusted {
			if out := b.want(200, b.signIn(bob.email, password).token, "GET", invoice, ""); member(t, out, "amount") != "10.00" {
				t.Errorf("the invoice of bob: %s", out)
			}
			b.signIn(people["dora"].email, password)
			for who, password := range map[string]string{"eve": password + ", twice", "fay": password} { // who has a code or an authenticator is asked for it
				if out := b.want(401, "", "POST", "/auth/login", `{"email":"`+people[who].email+`","password":"`+password+`"}`); !strings.Contains(out, "mfa_required") {
					t.Errorf("%s signs in: %s", who, out)
				}
			}
			b.want(201, b.signIn(owner, password).token, "POST", "/invitations", `{"email":"`+cy+`"}`)
			if letter, err = url.Parse(in.find(t, cy, regexp.QuoteMeta(next)+`/invitation\?\S+`)); err != nil { // (the letter of before is in the inbox too)
				t.Fatal(err)
			}
			b.want(204, "", "POST", "/auth/invitations/accept", `{"token":"`+letter.Query().Get("token")+`","client_id":"web","password":"`+password+`"}`)
		} else {
			for _, who := range []string{owner, bob.email, people["fay"].email} {
				b.want(401, "", "POST", "/auth/login", `{"email":"`+who+`","password":"`+password+`"}`)
			}
			for _, who := range []string{"dora", "eve", "fay"} { // whoever had a passkey, an authenticator or a code, none of which is asked for any more
				p := b.owner(in, people[who].email, "another horse, other staples")
				b.want(200, p.token, "GET", "/invoices", "")
				if who == "fay" {
					b.want(201, p.token, "POST", "/users/"+fay+"/enrol_authenticator", `{}`)
				}
			}
		}
		stop()
	}
}

// TestTheSeedInvitesTheFirstPeople: with the entries of docs/identity.md given to z0.WithSeed, where the page says, the first start of an application mails an invitation to each of them,
// which they take as any other, and a second start invites nobody again. Beside it, what docs/policy.md says of a row on an input that reads nothing of the
// record: who it refuses sees an empty list and no 403.
func TestTheSeedInvitesTheFirstPeople(t *testing.T) {
	t.Parallel()
	_, page, _ := strings.Cut(text(t, "../..", "docs/identity.md"), "\n### Several people from the first start\n")
	blocks := blocksOf(page)
	m, owner, in := madeShop(t), ownerOf(t), gateInbox()
	put(t, filepath.Join(m.dir, "people.go"), strings.ReplaceAll(blocks[0][1], "@example.test", "."+owner)+"\n")
	program, beside := text(t, m.dir, "main.go"), "z0.WithSeed(d.client())"
	if strings.Count(program, beside) != 1 || !strings.Contains(page, "`"+beside+"`") || !strings.Contains(page, "`z0.WithSeed([]byte(people))`") {
		t.Fatalf("docs/identity.md gives the people beside another option than main.go of z0 init has")
	}
	put(t, filepath.Join(m.dir, "main.go"), strings.Replace(program, beside, beside+", z0.WithSeed([]byte(people))", 1))
	exe, dsn, over := filepath.Join(m.dir, "app"), m.database(t), map[string]string{"Z0_OWNER": owner}
	m.goRun(t, "build", "-o", exe, ".")
	site, stop := m.start(t, exe, dsn, "", over)
	a := api{t, site}
	ann := a.owner(in, owner, "a horse of battery staples")
	var bob person
	for _, name := range []string{"cy", "bob"} {
		link, err := url.Parse(in.find(t, name+"."+owner, aLetter))
		if err != nil {
			t.Fatal(err)
		}
		a.want(204, "", "POST", "/auth/invitations/accept", `{"token":"`+link.Query().Get("token")+`","client_id":"`+link.Query().Get("client_id")+`","password":"a horse of battery staples"}`)
		bob = a.signIn(name+"."+owner, "a horse of battery staples")
	}
	a.want(403, bob.token, "GET", "/invitations", "")
	stop()
	_, stop = m.start(t, exe, dsn, site[strings.LastIndex(site, ":")+1:], over)
	defer stop()
	var list struct{ Items []struct{ Status string } }
	if err := json.Unmarshal([]byte(a.want(200, ann.token, "GET", "/invitations", "")), &list); err != nil || len(list.Items) != 2 {
		t.Errorf("after a second start: %+v, %v", list, err)
	}

	a.chooses(ann, "invoice", eachTheirOwn(t))
	invoice := "/invoices/" + member(t, a.want(201, ann.token, "POST", "/invoices", anInvoice), "id")
	a.putTable(ann, func(table map[string]any) {
		table["inputs"] = []any{map[string]any{"name": "many", "value": map[string]any{"count": map[string]any{"resource": "user", "where": map[string]any{"field": "id", "eq": map[string]any{"ref": "$actor.id"}}}}}}
		table["rows"] = []any{map[string]any{"key": "many", "then": map[string]any{"effect": "allow"}, "when": map[string]any{"field": "$input.many", "gte": 2}}}
	})
	if out := a.want(200, bob.token, "GET", "/invoices", ""); strings.Contains(out, "A-1") {
		t.Errorf("the list of who the row refuses: %s", out)
	}
	a.want(404, bob.token, "GET", invoice, "")
}

// TestAnEdgeToAPersonHasItsTrail: a resource of an application may lead to identity.User, which no list of the application has: the command of its README
// writes the triggers of the trail, one for the resource and none for the people.
func TestAnEdgeToAPersonHasItsTrail(t *testing.T) {
	t.Parallel()
	m := madeShop(t)
	put(t, filepath.Join(m.dir, "z0", "schema", "task.go"), `package schema

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

type Task struct{ z0.Schema }

func (Task) Fields() []z0.Field { return []z0.Field{z0.String("title")} }
func (Task) Edges() []z0.Edge   { return []z0.Edge{z0.To("person", identity.User{})} }
`)
	m.goRun(t, "generate", "./...")
	trail := m.goRun(t, "run", "./z0/trail")
	if !strings.Contains(trail, `ON "tasks" FOR EACH ROW EXECUTE FUNCTION z0_audit('task', '["person_id","title"]')`) || strings.Contains(trail, `ON "users"`) {
		t.Errorf("the trail of a resource with an edge to a person:\n%s", trail)
	}
}
