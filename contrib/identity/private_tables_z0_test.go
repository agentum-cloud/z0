// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

// The cases of the law (z0-laws IdentityPredicates, "Revoke ≡ soft delete, and the cascades into token"): the module's tables are Private
// resources of core, a token's end is its soft delete, and its parents' cascades end it. The tests that need the module's internals are private_tables_test.go.

// endedAt says the token row of the digest of tok is ended (deleted_at set).
func (r *tokRig) endedAt(t *testing.T, tok string) bool {
	t.Helper()
	return r.count(t, `SELECT count(*) FROM token WHERE digest = '`+z0.DigestOf(tok)+`' AND deleted_at IS NOT NULL`) == 1
}

// The table token has no revoked_at; a rotation's use (used_at kept as the reason), a revoke, the cut of a mark and the hourly prune of
// an expired row each end the row by its soft delete.
// Law: IdentityPredicates.cascade_is_revoke
func TestEveryEndOfATokenIsItsSoftDelete(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	if n := r.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'token' AND column_name = 'revoked_at'`); n != 0 {
		t.Error("the table token has a column revoked_at")
	}
	id, tk := r.user(t, "ann@example.com")
	used := s(tk, "refresh_token")
	next := r.rotate(t, used)
	if next == nil {
		t.Fatal("the rotation was refused")
	}
	if !r.endedAt(t, used) || r.count(t, `SELECT count(*) FROM token WHERE digest = '`+z0.DigestOf(used)+`' AND used_at IS NOT NULL`) != 1 {
		t.Error("the rotation's use did not end the presented row with its reason")
	}
	if c, _, _ := r.do(t, "POST", "/auth/revoke", "", "token="+s(next, "refresh_token")); c != 200 {
		t.Fatalf("the revoke: %d", c)
	}
	if !r.endedAt(t, s(next, "refresh_token")) || !r.endedAt(t, s(next, "access_token")) {
		t.Error("the revoke did not end the family")
	}
	_, second := r.do2(t, "ann@example.com")
	r.sql(t, `UPDATE users SET sessions_valid_after = now() WHERE id = $1`, id)
	if !r.endedAt(t, second) {
		t.Error("the cut of a mark did not end the login")
	}
	_, third := r.do2(t, "ann@example.com")
	r.sql(t, `UPDATE token SET expires_at = now() - interval '1 second' WHERE digest = $1`, z0.DigestOf(third))
	if _, err := r.m.Prune(r.app.Context(context.Background())); err != nil {
		t.Fatal(err)
	}
	if !r.endedAt(t, third) || r.count(t, `SELECT count(*) FROM token WHERE digest = '`+z0.DigestOf(third)+`'`) != 1 {
		t.Error("the prune did not end the expired row, or removed it")
	}
}

// A row ended by its soft delete is refused at every site that reads a token: an access token at the verifier, a refresh token at
// the rotation, the challenge of the second step and the one of an enrolment.
func TestAnEndedTokenIsRefusedAtEverySite(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	acc, ref := s(tk, "access_token"), s(tk, "refresh_token")
	r.sql(t, `UPDATE token SET deleted_at = now() WHERE digest = $1`, z0.DigestOf(acc))
	if _, err := r.m.Verify(context.Background(), acc); err == nil {
		t.Error("an ended access token verifies")
	}
	r.sql(t, `UPDATE token SET deleted_at = now() WHERE digest = $1`, z0.DigestOf(ref))
	if r.rotate(t, ref) != nil {
		t.Error("an ended refresh token rotates")
	}
	e := enrolledUser(t)
	ch := e.password(t)
	e.sql(t, `UPDATE token SET deleted_at = now() WHERE kind = 'mfa'`)
	e.midStep(t)
	e.second(t, ch, "code", e.code(t, e.secret, 0), 401)
	f := forcedRig(t)
	f.midStep(t)
	enrol := f.forced(t, enrolPW)
	f.sql(t, `UPDATE token SET deleted_at = now() WHERE kind = 'enrol'`)
	f.call(t, "POST", "/auth/login/mfa/enrol", "", `{"challenge":"`+enrol+`"}`, 401, "invalid_code")
}

// session_settle follows every write of deleted_at of a login's token, whoever writes it: the end of the family's last live row by a
// statement of its own ends the session record in that commit, and the list of the person's sessions no longer shows it.
// Law: IdentityPredicates.cascade_is_revoke
func TestTheEndOfAFamilysLastRowEndsItsRecord(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	_, other := r.do2(t, "ann@example.com")
	fam := r.family(t, other)
	r.sql(t, `UPDATE token SET deleted_at = now() WHERE family = $1 AND deleted_at IS NULL`, fam)
	if n := r.count(t, `SELECT count(*) FROM sessions WHERE id = '`+fam+`' AND deleted_at IS NOT NULL`); n != 1 {
		t.Error("the record of a family with no live row is not ended")
	}
	if slicesHas(ids(r.sessions(t, s(tk, "access_token"))), fam) {
		t.Error("the list shows the record of an ended family")
	}
}

// The hypothesis hex of Tokens.erase_window_keeps_reuse, the row has an expiry: a refresh token ends at its idle limit, or at the latest its
// family's absolute lifetime after the login, whichever comes first, at the login and at every rotation. The erase window needs no check against
// these settings: core's retention keeps a Private row until its expires_at (TestAPrivateRowIsKeptUntilItsExpiresAt in the root).
// Law: Tokens.erase_window_keeps_reuse
func TestARefreshTokenEndsByItsFamilysAbsoluteLifetime(t *testing.T) {
	t.Parallel()
	r := newTokRig(t, identity.WithRefreshTTL(48*time.Hour, 96*time.Hour))
	_, tk := r.user(t, "ann@example.com")
	capped := `SELECT count(*) FROM token WHERE kind = 'refresh' AND deleted_at IS NULL AND expires_at <= auth_time + interval '96 hours' + interval '1 second'`
	if n := r.count(t, capped); n != 1 {
		t.Fatal("the login's refresh token outlives the absolute lifetime")
	}
	r.sql(t, `UPDATE token SET auth_time = now() - interval '95 hours'`) // the login was 95 hours ago: an hour is left of its family
	next := r.rotate(t, s(tk, "refresh_token"))
	if next == nil {
		t.Fatal("the rotation was refused")
	}
	if n := r.count(t, capped+` AND expires_at < now() + interval '2 hours'`); n != 1 {
		t.Error("the rotated refresh token's expiry is not capped by the family's absolute lifetime")
	}
}

// The module's half of Tokens.erase_window_keeps_reuse: a refresh token that was used (a rotation ended it) and whose erase window
// (erase_after@token, counted from its use) has passed, but whose expires_at is still ahead, is still read by its digest, and its replay revokes
// the whole family. The other half, that core's retention pass keeps such a row until its expires_at, is TestAPrivateRowIsKeptUntilItsExpiresAt in
// the root: the pass is run there (a module's test cannot call it: its interval is a seam of the root's tests), so the window is passed here by
// the age of the row.
// Law: Tokens.erase_window_keeps_reuse
func TestAUsedRefreshTokenRevokesItsFamilyAfterItsEraseWindow(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	used := s(tk, "refresh_token")
	next := r.rotate(t, used)
	if next == nil {
		t.Fatal("the rotation was refused")
	}
	digest := z0.DigestOf(used)
	r.sql(t, `UPDATE token SET used_at = now() - interval '30 days', deleted_at = now() - interval '30 days' WHERE digest = $1 AND expires_at > now()`, digest) // past any erase window, still unexpired
	if n := r.count(t, `SELECT count(*) FROM token WHERE digest = '`+digest+`' AND expires_at > now() AND deleted_at < now() - interval '9 days'`); n != 1 {
		t.Fatalf("the used row is not past an erase window and ahead of its expiry (%d rows)", n)
	}
	live := `SELECT count(*) FROM token WHERE family = (SELECT family FROM token WHERE digest = '` + digest + `') AND deleted_at IS NULL`
	if r.count(t, live) < 2 {
		t.Fatalf("the family is not live before the replay: %d rows", r.count(t, live))
	}
	if r.rotate(t, used) != nil {
		t.Error("the replay of a used refresh token rotated")
	}
	if n := r.count(t, live); n != 0 {
		t.Errorf("%d rows of the family live after the replay: it revokes the family", n)
	}
	if !r.endedAt(t, s(next, "refresh_token")) || !r.endedAt(t, s(next, "access_token")) {
		t.Error("the rotated pair was not ended by the replay")
	}
}

// TokenPointer names a token: no edge may target a Private resource.
type TokenPointer struct{ z0.Schema }

func (TokenPointer) Fields() []z0.Field { return []z0.Field{z0.String("label").MaxLen(40).Optional()} }
func (TokenPointer) Edges() []z0.Edge   { return []z0.Edge{z0.To("token", identity.Token{}).Optional()} }

// Token is a leaf: an app's edge to it is refused at start, so no record can make a module's revoke, use, cut or prune refusable.
// (A key whose minting token is ended is refused at its mint: TestMintReadsTheMinterInItsTransaction.)
// Law: Reference.leaf_delete_preserves
func TestAnEdgeToATokenIsRefused(t *testing.T) {
	t.Parallel()
	pool := identity.NewDB(t, nil)
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource})
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, m.Close)
	if _, err := identity.NewApp(append(m.Resources(), TokenPointer{}), m.Plugin(), z0.WithPool(pool)); err == nil || !strings.Contains(err.Error(), "Private") {
		t.Errorf("an edge to token: %v, want a refusal that names a Private resource", err)
	}
}

// requestBudget is the time a write of a request gets (core's retry budget, 2 s: internal/postgres.RetryBudget). Under the race detector
// the test allows RaceScale times it: the merge gate, without it, holds the delete to the budget itself.
const requestBudget = 2 * time.Second

// tokenEnds counts the statements of the log that are core's cascade into token (Tx.DeleteNaming: the stamps of a delete on every live row
// that names the parent), the engine's quotes taken off; the module's own ends of a token, which a handler may run meanwhile, have another shape.
func (l *stmtLog) tokenEnds() (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.seq {
		if strings.HasPrefix(strings.TrimSpace(strings.NewReplacer(`"`, "", "public.", "").Replace(s.sql)), "UPDATE token SET version = version + 1, deleted_at = $2, deleted_by = $3 WHERE") {
			n++
		}
	}
	return n
}

// The cascade of a user's delete into its tokens is one judgement and one statement for each parent, never one for each token: a user with
// 36,000 live tokens (the law's number) is
// deleted in one request that ends every token in its commit by one UPDATE of token for each parent the cascade reaches (the user, her two
// sessions and her grant: 4), whatever the number of tokens, with no outbox row of a token (the time of the delete is held to the request budget
// as well); a version of the table of token that refuses the delete makes the user's delete 409 with no UPDATE of token and nothing written.
// Law: SetWrite.const_set_once
//
//testhygiene:serial as every test that records the statements
func TestAUsersDeleteEndsItsTokensInOneStatement(t *testing.T) {
	for _, refused := range []bool{true, false} {
		log := &stmtLog{}
		w := newTracedDeleteWorld(t, log)
		l := w.l
		l.r.sql(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at)
			SELECT encode(sha256(('bulk' || g)::bytea), 'hex'), 'access', gen_random_uuid()::text, $1::uuid, '', '', now(), 'pwd', now() + interval '1 day'
			FROM generate_series(1, 36000) g`, l.ann)
		live := func() int {
			return l.r.count(t, `SELECT count(*) FROM token WHERE actor_id = '`+l.ann+`' AND deleted_at IS NULL`)
		}
		before := live()
		if refused {
			setTable(t, l.r.srv.URL, "token", rowsTable("", `{"key":"keep","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"deny"}}`))
		}
		log.reset()
		start := time.Now()
		c := l.del(t, l.bobTok, "/users/"+l.ann)
		took := time.Since(start)
		ends := log.tokenEnds()
		switch {
		case refused && (c != http.StatusConflict || live() != before || ends != 0):
			t.Errorf("under a row that refuses the delete of a token: %d, %d live of %d, %d UPDATEs of token", c, live(), before, ends)
		case !refused && (c != http.StatusNoContent || live() != 0):
			t.Errorf("the delete of a user of %d tokens: %d, %d live", before, c, live())
		case !refused && ends != 4:
			t.Errorf("the delete of a user of %d tokens ended them by %d UPDATEs of token, want 4: one for each parent", before, ends)
		case !refused && took > requestBudget*identity.RaceScale: // a backstop: the count above is the claim
			t.Errorf("the delete of a user of %d tokens took %v, the request budget is %v (x%d under -race)", before, took, requestBudget, identity.RaceScale)
		}
		if n := l.r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'token'`); n != 0 {
			t.Errorf("%d outbox rows of a token", n)
		}
	}
}

// The keys of the moved tables hold in the database: a second factor of a user is a 23505, a digest that is not the lowercase hex of
// z0.DigestOf (the bytes of a digest, an upper case one) is refused by its CHECK, a kind outside the enum too, and a list column is NOT NULL.
func TestTheKeysOfTheModulesTablesHold(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, _ := r.user(t, "ann@example.com")
	ctx := context.Background()
	code := func(q string, args ...any) string {
		_, err := r.pool.Exec(ctx, q, args...)
		if pe, ok := errors.AsType[*pgconn.PgError](err); ok {
			return pe.Code
		}
		if err != nil {
			return err.Error()
		}
		return ""
	}
	r.sql(t, `INSERT INTO mfa (user_id, secret) VALUES ($1, '`+identity.AnySeal+`')`, id)
	if got := code(`INSERT INTO mfa (user_id, secret) VALUES ($1, '`+identity.AnySeal+`')`, id); got != "23505" {
		t.Errorf("a second factor of one user: %s, want 23505", got)
	}
	tok := `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at) VALUES ($1, $2, 'f', $3::uuid, $4, '', now(), '', now())`
	d := z0.DigestOf("a token")
	for name, c := range map[string]struct {
		args []any
		want string
	}{
		"the bytes of a digest": {[]any{"\\x" + d, "access", id, ""}, "23514"},
		"an upper case digest":  {[]any{strings.ToUpper(d), "access", id, ""}, "23514"},
		"a kind of no enum":     {[]any{d, "magic", id, ""}, "23514"},
		"a NULL list":           {[]any{d, "access", id, nil}, "23502"},
		"the control":           {[]any{d, "access", id, ""}, ""},
	} {
		if got := code(tok, c.args...); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// The start compares the database with the module's SQL file: a dropped trigger of identity.sql, a disabled one, one
// that fires for replicas only, one made again with other events, and an edited function (its body, its attributes) each refuse the start of the
// app, naming it. The re-made api_keys_minter_check is the only ceiling on a key's scopes and audience.
func TestADroppedOrEditedRuleOfTheModuleRefusesTheStart(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test changes the schema
	for edit, name := range map[string]string{
		`DROP TRIGGER users_cut_tokens ON users`:                            "users_cut_tokens",
		`ALTER TABLE token DISABLE TRIGGER token_session_settle`:            "token_session_settle",
		`ALTER TABLE api_keys ENABLE REPLICA TRIGGER api_keys_minter_check`: "api_keys_minter_check",
		`CREATE OR REPLACE TRIGGER api_keys_minter_check BEFORE DELETE ON public.api_keys FOR EACH ROW EXECUTE FUNCTION identity.key_minter_check()`:                             "api_keys_minter_check",
		`DROP TRIGGER users_marks ON users; CREATE TRIGGER users_marks AFTER UPDATE OF sessions_valid_after ON public.users FOR EACH ROW EXECUTE FUNCTION identity.mark_floor()`: "users_marks",
		`ALTER FUNCTION identity.can_act(uuid) SECURITY DEFINER`:                                                         "identity.can_act",
		`ALTER FUNCTION identity.can_act(uuid) SET search_path = pg_catalog`:                                             "identity.can_act",
		`CREATE OR REPLACE FUNCTION identity.can_act(uid uuid) RETURNS boolean LANGUAGE sql STABLE AS $$ SELECT true $$`: "identity.can_act",
	} {
		pool := identity.NewDB(t, nil)
		if _, err := pool.Exec(context.Background(), edit); err != nil {
			t.Fatal(err)
		}
		m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource})
		if err != nil {
			t.Fatal(err)
		}
		identity.AtEnd(t, m.Close)
		app, err := identity.NewApp(m.Resources(), m.Plugin(), z0.WithPool(pool), z0.WithAuth(resource, m.Verify, m.Issuer()), platformtest.Fixture([]byte(identity.RigSeed(m, nil))))
		if err == nil {
			app.Close()
		}
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("after %q: %v, want a refusal naming %s", edit, err, name)
		}
	}
}
