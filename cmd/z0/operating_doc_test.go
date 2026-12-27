// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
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
	{"balances.md", "ALTER TABLE cards"}:                 "a file of examples/points, whose tests apply it",
	{"balances.md", "FROM cards c LEFT JOIN"}:            "a file of examples/points, whose tests run it",
	{"outbox.md", "ADD COLUMN handler text"}:             "for the tables of v0.3.0: internal/postgres runs it on them",
	{"schema.md", "CREATE TABLE identity.password"}:      "the example of a module's own schema: internal/migrate runs it",
	{"schema.md", "CREATE SCHEMA ledger"}:                "the example of a trigger: internal/migrate runs it, and a test of package z0",
	{"policy-reference.md", "UPDATE orders SET z0_wri"}:  "", // on the tables of examples/orders, below
	{"identity.md", "TRUNCATE signing_keys"}:             "", // and here, as the rest
	{"operating.md", "UPDATE users SET factors_reset_a"}: "",
}

// TestTheSQLOfThePagesRuns: each statement that a page of docs/ gives, a block or a line of code in the text, runs on the tables that an application of z0
// init has, or on those of examples/orders where it is about orders; nothing is kept. And each name in the schema identity that a page of the module says is
// one of that schema.
func TestTheSQLOfThePagesRuns(t *testing.T) {
	t.Parallel()
	ddl := exec.Command("go", "run", ".", "ddl")
	ddl.Dir, ddl.Env = "../../examples/orders", append(os.Environ(), "GOFLAGS=", "GOPROXY=off")
	orders, err := ddl.Output()
	if err != nil {
		t.Fatalf("the DDL of examples/orders: %v", err)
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
type oldHost struct{ ann, refresh, key, cookie, secret, challenge, code, bob, invitation string }

func (h oldHost) entersBy(a api) (ways []string) {
	a.t.Helper()
	form := func(path string, v url.Values, client bool) int {
		req, err := http.NewRequest("POST", a.base+path, strings.NewReader(v.Encode()))
		if err != nil {
			a.t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if client {
			req.SetBasicAuth("till", h.secret)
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
	} {
		if code < 300 {
			ways = append(ways, way)
		}
	}
	slices.Sort(ways)
	return ways
}

// TestARunningApplicationIsTakenOver: the commands of "A backup every day" and "Take over a running application" of docs/operating.md, in their order, on the
// dump of an application that people use. Whoever ran it could enter by a sign-in, a refresh token, an API key, a cookie, an application's secret, a code and
// an invitation, and had the signing key: at a second copy of the dump, restored and not cut, each of them opens, and after the page none does, at the old
// address either, whose tokens they are. The people have their passwords and their records, the key of the old host opens nothing, the application's own client
// has the new address, who had only a passkey gets in, and by the last block nobody has a password but by a mail. Two things differ from the page: an image is
// a program of this machine (dockerOfTheTest; the tools of PostgreSQL are the real ones), and the start is the test's.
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
	_, page, _ := strings.Cut(text(t, "../..", "docs/operating.md"), "\n## A backup every day\n")
	page, _, _ = strings.Cut(page, "\n## Taking away a resource")
	m, owner, in := madeShop(t), ownerOf(t), gateInbox()
	oldKey, newKey, before := variables(t, m.dir)["APP_KEK"], randomHex(32), m.database(t)
	over := map[string]string{"Z0_OWNER": owner}

	// the shop at the old host
	const password = "a horse of battery staples"
	site, stop := m.start(t, m.exe(), before, "", over)
	port := site[strings.LastIndex(site, ":")+1:]
	a := api{t, site}
	ann := a.owner(in, owner, password)
	people := map[string]person{}
	for _, name := range []string{"bob", "dora", "eve"} {
		people[name] = a.joins(in, ann, name+"."+owner, password)
	}
	bob := people["bob"]
	invoice := "/invoices/" + member(t, a.want(201, bob.token, "POST", "/invoices", strings.Replace(anInvoice, "A-1", "B-1", 1)), "id")
	a.want(201, bob.token, "POST", "/users/"+a.idOf(ann, bob.email)+"/enrol_authenticator", `{}`) // a secret that is sealed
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
	oldKids := kids(a)
	known := oldHost{ann: ann.token, bob: bob.email, secret: randomHex(16)}
	known.refresh = member(t, a.want(200, "", "POST", "/auth/login", `{"email":"`+owner+`","password":"`+password+`"}`), "refresh_token")
	known.key = member(t, a.want(201, ann.token, "POST", "/api_keys", `{"name":"till","kind":"service","scopes":"invoices:read invoices:list","audience":"`+site+`"}`), "digest")
	_, cookies := a.browses(ann, "/app")
	for name, value := range cookies {
		known.cookie += name + "=" + value + "; "
	}
	known.challenge = member(t, a.want(202, "", "POST", "/auth/otp", `{"email":"`+bob.email+`","purpose":"reset"}`), "challenge")
	known.code = in.find(t, bob.email, aCode)
	cy := "cy." + owner
	a.want(201, ann.token, "POST", "/invitations", `{"email":"`+cy+`"}`)
	letter, err := url.Parse(in.find(t, cy, aLetter))
	if err != nil {
		t.Fatal(err)
	}
	known.invitation = letter.Query().Get("token")
	stop()
	db := connect(t, before)
	digest := sha256.Sum256([]byte(known.secret))
	jwk, _ := json.Marshal(map[string]string{"kty": "RSA", "kid": "planted", "n": base64.RawURLEncoding.EncodeToString(digest[:]), "e": "AQAB"})
	for _, plant := range []struct {
		sql  string
		args []any
	}{ // what takes a browser or an administrator to make: an application with a secret and a consent, passkeys, and a next signing key
		{`INSERT INTO oauth_clients (id, version, created_at, updated_at, client_id, name, redirect_uris, allowed_scopes, kind_ceiling, token_endpoint_auth_method, pkce_required, trusted, source, signup_mode)
			VALUES ('00000000-0000-4000-8000-000000000001', 1, now(), now(), 'till', 'Till', '["https://till.example.com/cb"]', 'openid', 'agent', 'client_secret_basic', true, false, 'api', 'closed')`, nil},
		{`INSERT INTO oauth_client_secrets (id, version, created_at, updated_at, oauth_client_id, secret) VALUES (gen_random_uuid(), 1, now(), now(), '00000000-0000-4000-8000-000000000001', $1)`, []any{hex.EncodeToString(digest[:])}},
		{`INSERT INTO oauth_grants (id, version, created_at, updated_at, client_id, scopes, audience, consent_kind, actor_id, oauth_client_id)
			SELECT gen_random_uuid(), 1, now(), now(), 'till', 'openid', $2, 'agent', id, '00000000-0000-4000-8000-000000000001' FROM users WHERE email = $1`, []any{owner, site}},
		{`INSERT INTO passkeys (id, version, created_at, updated_at, name, user_id) SELECT gen_random_uuid(), 1, now(), now(), 'phone', id FROM users WHERE email = $1`, []any{people["dora"].email}},
		{`INSERT INTO passkeys (id, version, created_at, updated_at, name, user_id) SELECT gen_random_uuid(), 1, now(), now(), 'phone', id FROM users WHERE email = $1`, []any{people["eve"].email}},
		{`INSERT INTO recovery (digest, user_id) SELECT $2, id FROM users WHERE email = $1`, []any{people["eve"].email, hex.EncodeToString(digest[:])}},
		{`INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
			SELECT gen_random_uuid(), 1, now(), now(), 'planted', alg, $1::jsonb, private_enc, 'next', now() FROM signing_keys WHERE status = 'active'`, []any{string(jwk)}},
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

	// the page
	work, stub, taken := filepath.Dir(m.dir), t.TempDir(), pgtest.Scratch(t, "")
	if err := os.WriteFile(filepath.Join(stub, "docker"), []byte(dockerOfTheTest), 0o700); err != nil { // #nosec G306 -- a script of this test
		t.Fatal(err)
	}
	next := "http://localhost:" + freePort(t)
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
	const psql = `docker run --rm --interactive --env-file .env.server postgres:18 sh -c 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -1'`
	addresses := strings.NewReplacer("https://old.example.com", site, "https://shop.example.com", next)
	distrust, steps := "", []string{}
	server(before, site, oldKey, "")
	for _, b := range blocksOf(page) {
		kind, block := b[0], b[1]
		switch {
		case strings.Contains(block, "pg_dump"):
			steps = append(steps, "dump")
			run(block+"\ncp ../shop-$(date +%F).dump ../shop.dump\nif head -c 20000 ../shop.dump | docker run --rm --interactive postgres:18 pg_restore --file=/dev/null; then echo a dump that was cut short reads as a whole one; exit 1; fi", "exit=0")
		case strings.HasSuffix(block, "< ../shop-$(date +%F).dump"):
			steps = append(steps, "restore")
			copied := pgtest.Scratch(t, "")
			server(copied, site, oldKey, "")
			run(block, "exit=0")
			c := connect(t, copied)
			if _, err := c.Exec(t.Context(), `ALTER TABLE signing_keys DISABLE TRIGGER signing_key_kept; DELETE FROM signing_keys WHERE kid = 'planted'; ALTER TABLE signing_keys ENABLE TRIGGER signing_key_kept`); err != nil { // (its private key is none)
				t.Fatal(err)
			}
			_ = c.Close(t.Context())
			_, stop := m.start(t, m.exe(), copied, port, over)
			if ways := known.entersBy(a); len(ways) != 7 {
				t.Errorf("what the old host knows opens %q before the cut, want all seven: this test proves less than it says", ways)
			}
			stop()
			server(taken, next, newKey, oldKey)
		case strings.HasSuffix(block, "< ../shop.dump"):
			steps = append(steps, "take")
			run(block, "exit=0")
		case strings.Contains(block, "TRUNCATE"):
			steps = append(steps, "cut")
			put(t, filepath.Join(work, "takeover.sql"), addresses.Replace(block))
		case strings.HasPrefix(block, "cat ../takeover.sql"):
			steps = append(steps, "run")
			out := run(block, "exit=0")
			for _, want := range []string{"invite again: " + cy, `sends people to: Shop ["` + next + `/app"]`, `sends people to: Till ["https://till.example.com/cb"]`} {
				if !strings.Contains(out, want) {
					t.Errorf("the cut does not say %q:\n%s", want, out)
				}
			}
		case strings.Contains(block, "rewrap"):
			steps = append(steps, "key")
			if out := run(block, "exit=0"); !strings.Contains(out, "rewrap: 1 values sealed again") {
				t.Errorf("rewrap: %s", out)
			}
			server(taken, next, newKey, "")
			if out := run("docker run --rm --env-file .env.server shop:1 rewrap", "exit=0"); !strings.Contains(out, "rewrap: 0 values sealed again") {
				t.Errorf("a second rewrap, with the new key alone: %s", out)
			}
			server(taken, next, oldKey, "")
			run("docker run --rm --env-file .env.server shop:1 rewrap", "exit=1") // the key of the old host opens nothing
			server(taken, next, newKey, "")
		case kind == "sql" && strings.Contains(block, "factors_reset_at"):
			steps = append(steps, "passkeys")
			put(t, filepath.Join(work, "passkeys.sql"), block)
			if out := run("cat ../passkeys.sql | "+psql, "exit=0"); !strings.Contains(out, people["dora"].email) || strings.Contains(out, people["eve"].email) || strings.Contains(out, bob.email) {
				t.Errorf("who had a passkey and no code is dora alone:\n%s", out)
			}
		case kind == "sql":
			distrust = block
		default:
			t.Errorf("a block this test does not know:\n%s", block)
		}
	}
	if want := []string{"dump", "restore", "take", "cut", "run", "key", "passkeys"}; !slices.Equal(steps, want) || distrust == "" {
		t.Fatalf("the steps of the page: %q, want %q and what ends the passwords", steps, want)
	}

	over["APP_KEK"] = newKey
	_, stop = m.start(t, m.exe(), taken, port, over) // at the old address, whose tokens they are
	if ways := known.entersBy(a); len(ways) != 0 {
		t.Errorf("the old host still enters by %q", ways)
	}
	stop()
	_, stop = m.start(t, m.exe(), taken, next[strings.LastIndex(next, ":")+1:], over)
	b := api{t, next}
	if now := kids(b); len(now) != 1 || slices.Contains(oldKids, now[0]) || now[0] == "planted" {
		t.Errorf("the signing keys are %q, and were %q", now, oldKids)
	}
	bob = b.signIn(bob.email, password)
	if out := b.want(200, bob.token, "GET", invoice, ""); member(t, out, "amount") != "10.00" {
		t.Errorf("the invoice of bob: %s", out)
	}
	b.signIn(people["dora"].email, password)
	if out := b.want(401, "", "POST", "/auth/login", `{"email":"`+people["eve"].email+`","password":"`+password+`"}`); !strings.Contains(out, "mfa_required") {
		t.Errorf("eve, who has a recovery code, is asked for it: %s", out)
	}
	b.want(201, b.signIn(owner, password).token, "POST", "/invitations", `{"email":"`+cy+`"}`)
	if letter, err = url.Parse(in.find(t, cy, regexp.QuoteMeta(next)+`/invitation\?\S+`)); err != nil { // (the letter of before is in the inbox too)
		t.Fatal(err)
	}
	b.want(204, "", "POST", "/auth/invitations/accept", `{"token":"`+letter.Query().Get("token")+`","client_id":"web","password":"`+password+`"}`)
	stop()

	db = connect(t, taken)
	defer func() { _ = db.Close(t.Context()) }()
	var active, left int
	if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM signing_keys WHERE status = 'active'), (SELECT count(*) FROM oauth_grants WHERE revoked_at IS NULL)`).Scan(&active, &left); err != nil || active != 1 || left != 0 {
		t.Errorf("%d signing keys sign, want 1, and %d consents live, want none (%v)", active, left, err)
	}
	if _, err := db.Exec(t.Context(), distrust); err != nil {
		t.Fatal(err)
	}
	_, stop = m.start(t, m.exe(), taken, next[strings.LastIndex(next, ":")+1:], over)
	defer stop()
	b.want(401, "", "POST", "/auth/login", `{"email":"`+owner+`","password":"`+password+`"}`)
	b.want(200, b.owner(in, people["dora"].email, "another horse, other staples").token, "GET", "/invoices", "") // by a mail, as an owner the first time
}

// TestTheSeedInvitesTheFirstPeople: with the entries of docs/identity.md in its seed the first start of an application mails an invitation to each of them,
// which they take as any other, and a second start invites nobody again. Beside it, what docs/policy.md says of a row on an input that reads nothing of the
// record: who it refuses sees an empty list and no 403.
func TestTheSeedInvitesTheFirstPeople(t *testing.T) {
	t.Parallel()
	_, page, _ := strings.Cut(text(t, "../..", "docs/identity.md"), "\n### Several people from the first start\n")
	blocks := blocksOf(page)
	m, owner, in := madeShop(t), ownerOf(t), gateInbox()
	seed := strings.TrimSuffix(strings.TrimSpace(text(t, m.dir, "policy/seed.json")), "]") + "," + strings.TrimPrefix(blocks[0][1], "[")
	put(t, filepath.Join(m.dir, "policy", "seed.json"), strings.ReplaceAll(seed, "@example.test", "."+owner))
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
