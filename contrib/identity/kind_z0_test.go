// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

func mintBodyOf(kind string) string {
	k := ""
	if kind != "-" {
		k = `"kind":"` + kind + `",`
	}
	return `{"name":"k",` + k + `"scopes":"notes:read notes:list notes:write notes:create","audience":"` + resource + `"}`
}

// The kind of a token, end to end on PostgreSQL: a login is a person; a key is the agent or the service its minter said, an agent key
// names itself as the one behind the person (Via); a key minted before the kind existed (kind NULL) is unknown and a Rule that asks
// for a person refuses it, as it refuses a re-minted key of kind agent; only a person's token mints, and a key says its kind.
func TestKindOfAToken(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	id, tk := r.user(t, "kind@example.com")
	acc := s(tk, "access_token")

	want := func(name, kind, via string) {
		t.Helper()
		got, _ := seen.Load(name)
		if got != kind+"|"+via+"|"+id {
			t.Errorf("note %s: the Rule saw %v, want %s|%s|%s", name, got, kind, via, id)
		}
	}
	// a login: person, no Via, and it may approve
	if c, out, _ := r.do(t, "POST", "/notes", acc, `{"name":"approve-login"}`); c != 201 {
		t.Fatalf("a login approves: %d %v", c, out)
	}
	want("approve-login", "person", "")

	// an agent key: Via is the key id, the actor stays the person, it cannot approve
	agent := r.mint(t, acc, mintBodyOf("agent"), 201)
	if agent["kind"] != "agent" {
		t.Errorf("the answer lacks the kind: %v", agent)
	}
	if c, out, _ := r.do(t, "POST", "/notes", s(agent, "key"), `{"name":"agent-note"}`); c != 201 {
		t.Fatalf("an agent key writes: %d %v", c, out)
	}
	want("agent-note", "agent", s(agent, "id"))
	if c, _, _ := r.do(t, "POST", "/notes", s(agent, "key"), `{"name":"approve-agent"}`); c != 403 {
		t.Errorf("an agent key approves: %d", c)
	}

	// a service key: no Via, cannot approve
	svc := r.mint(t, acc, mintBodyOf("service"), 201)
	if c, _, _ := r.do(t, "POST", "/notes", s(svc, "key"), `{"name":"svc-note"}`); c != 201 {
		t.Fatalf("a service key writes: %d", c)
	}
	want("svc-note", "service", "")
	if c, _, _ := r.do(t, "POST", "/notes", s(svc, "key"), `{"name":"approve-svc"}`); c != 403 {
		t.Errorf("a service key approves: %d", c)
	}

	// a key as the release before the kind made it: kind NULL is unknown, it still reads and writes, it never approves
	old := r.mint(t, acc, mintBodyOf("agent"), 201)
	if _, err := r.pool.Exec(ctx, `UPDATE api_keys SET kind = NULL WHERE id = $1::uuid`, s(old, "id")); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := r.do(t, "POST", "/notes", s(old, "key"), `{"name":"old-note"}`); c != 201 {
		t.Fatalf("an old key writes: %d", c)
	}
	want("old-note", "", "")
	if c, _, _ := r.do(t, "POST", "/notes", s(old, "key"), `{"name":"approve-old"}`); c != 403 {
		t.Errorf("an old key approves: %d", c)
	}
	// minted again as an agent it is an agent, and an agent does not approve either: only a login does
	again := r.mint(t, acc, mintBodyOf("agent"), 201)
	if c, _, _ := r.do(t, "POST", "/notes", s(again, "key"), `{"name":"approve-again"}`); c != 403 {
		t.Errorf("a re-minted agent key approves: %d", c)
	}
	if c, _, _ := r.do(t, "POST", "/notes", acc, `{"name":"approve-login2"}`); c != 201 {
		t.Errorf("a login approves again: %d", c)
	}

	// a key says its kind: never person, never missing, never another word; the body names the member
	for _, k := range []string{"person", "system", "robot", ""} { // the Enum of the field: 400 before the rows
		out := r.mint(t, acc, mintBodyOf(k), 400)
		if out["code"] != "invalid_record" || !strings.Contains(s(out, "detail"), "kind") {
			t.Errorf("kind %q: %v", k, out)
		}
	}
	// no kind at all (Optional for old rows): the Hook refuses a create with none, 422 naming /kind
	if out := r.mint(t, acc, mintBodyOf("-"), 422); out["code"] != "hook_refused" || !strings.Contains(s(out, "detail"), "kind") || !strings.Contains(fmt.Sprint(out["errors"]), "field:/kind") {
		t.Errorf("no kind: %v, want a 422 field error naming /kind", out)
	}
	// only a person mints: an agent key, a service key and an old key all get 403, and no key row is made
	var before int
	_ = r.pool.QueryRow(ctx, `SELECT count(*) FROM api_keys`).Scan(&before)
	for _, key := range []string{s(agent, "key"), s(svc, "key"), s(old, "key")} {
		r.mint(t, key, mintBodyOf("agent"), 403)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != before {
		t.Errorf("a key made a key: %d, was %d", n, before)
	}
	// (the column kind of a key is a z0 field now, with no CHECK: a stored word that is no kind reads as unknown, TestAStoredKindThatIsNotAKindIsUnknown)
}

// A Verifier that gives a login the kind person and no other: the zero value of the Principal is unknown.
func TestVerifyKind(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "v@example.com")
	p, err := r.m.Verify(context.Background(), s(tk, "access_token"))
	if err != nil || p.Kind != z0.KindPerson || p.Via != "" {
		t.Fatalf("login: %+v %v", p, err)
	}
	key := s(r.mint(t, s(tk, "access_token"), mintBodyOf("service"), 201), "key")
	if p, err = r.m.Verify(context.Background(), key); err != nil || p.Kind != z0.KindService || p.Via != "" {
		t.Fatalf("service key: %+v %v", p, err)
	}
}

// previousRelease puts the database back as the release before the token principal left it: the columns, the check and the index of the
// token row are gone.
func previousRelease(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	revertTokenPrincipal(t, pool)
}

// revertTokenPrincipal undoes the migration of the token principal alone.
func revertTokenPrincipal(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, q := range []string{
		`DROP TRIGGER token_session_settle ON identity.token`, // a later file's, which reads client_id
		`DROP INDEX identity.token_expires`,
		`ALTER TABLE identity.token DROP COLUMN principal_kind, DROP COLUMN via, DROP COLUMN client_id, DROP COLUMN grant_id`,
		`ALTER TABLE identity.token DROP CONSTRAINT token_kind_check, ADD CONSTRAINT token_kind_check CHECK (kind IN ('access', 'refresh'))`,
	} {
		if _, err := pool.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
}

// A database that lacks the newest migration is refused at New, with the file to apply, not at the first token.
func TestNewNeedsTheNewestMigration(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test puts an older schema back
	pool := identity.NewDB(t, nil)
	previousRelease(t, pool)
	_, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource})
	if err == nil || !strings.Contains(err.Error(), "20261231000000_identity_user_marks.sql") {
		t.Fatalf("New: %v", err)
	}
	// the second factor's files alone missing, or its validate, or the acr column: refused too
	for _, q := range []string{`ALTER TABLE identity.auth_request DROP COLUMN acr_mfa`, `DROP TABLE identity.recovery`, `ALTER TABLE identity.mfa DROP COLUMN failures`, `ALTER TABLE identity.token DROP CONSTRAINT token_kind_check, ADD CONSTRAINT token_kind_check CHECK (kind <> '') NOT VALID`, `DROP TRIGGER users_mfa_fields ON users; ALTER TABLE users DROP COLUMN mfa_confirmed_at`, `ALTER TABLE identity.mfa DROP COLUMN challenge`} {
		pool := identity.NewDB(t, nil)
		if _, err := pool.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
		if _, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource}); err == nil || !strings.Contains(err.Error(), "identity_user_marks.sql") {
			t.Fatalf("New after %s: %v", q, err)
		}
	}
}

// A provider whose database lacks the consent columns of oauth_grants is refused at New, with the file to apply, not at the first consent.
func TestNewNeedsTheGrantConsentColumns(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test drops columns
	for _, col := range []string{"consent_amr", "consent_auth_time"} {
		pool := identity.NewDB(t, nil)
		if _, err := pool.Exec(context.Background(), `ALTER TABLE oauth_grants DROP COLUMN `+col); err != nil {
			t.Fatal(err)
		}
		_, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "http://localhost"}, identity.WithKeyEncryptionKey(make([]byte, 32)))
		if err == nil || !strings.Contains(err.Error(), "20261229000000_identity_grant_consent_login.sql") {
			t.Errorf("New without %s: %v", col, err)
		}
	}
}

// A stored kind that is no key kind (the CHECK of the column dropped, as a hand-edited database could have) is read by z0.ParseKind: the
// system's word and any other are unknown, never passed on.
func TestAStoredKindThatIsNotAKindIsUnknown(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	ctx := context.Background()
	_, tk := r.user(t, "odd@example.com")
	key := r.mint(t, s(tk, "access_token"), mintBodyOf("agent"), 201)
	for _, k := range []string{"system", "person", "robot"} {
		if _, err := r.pool.Exec(ctx, `UPDATE api_keys SET kind = $1 WHERE id = $2::uuid`, k, s(key, "id")); err != nil {
			t.Fatal(err)
		}
		if p, err := r.m.Verify(ctx, s(key, "key")); err != nil || p.Kind != z0.KindUnknown {
			t.Errorf("stored %q: %+v %v", k, p, err)
		}
	}
}
