// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The tests of 18.8-P1b (IdentityPredicates, "Revoke ≡ soft delete, and the cascades into token") that need the module's internals; the
// others are p1b_z0_test.go.

// Go-must 4: every row of a family carries the family's grant and its client's row, and a rotation copies them, so the cascade of either edge
// matches whole families: after two rotations every row of the family names the first row's grant and client. The grant's delete then ends
// every one of them in its commit (cascade_ends_family).
// Law: IdentityPredicates.cascade_is_revoke
func TestARotatedFamilyNamesItsGrantAndClient(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := confidential(t, pool)
	rt, gid := seedFamily(t, m, pool, uid, c)
	for range 2 {
		st, out := refreshAs(t, m, &c, rt)
		if st != 200 {
			t.Fatalf("a rotation: %d %v", st, out)
		}
		rt = s2(out["refresh_token"])
	}
	fam := `family = (SELECT family FROM token WHERE digest = $1)`
	var rows, grants, clients int
	if err := pool.QueryRow(context.Background(), `SELECT count(*), count(DISTINCT grant_id), count(DISTINCT oauth_client_id) FROM token WHERE `+fam+
		` AND grant_id = $2::uuid AND oauth_client_id = (SELECT id FROM oauth_clients WHERE client_id = $3)`, digestOf(rt), gid, c.id).Scan(&rows, &grants, &clients); err != nil {
		t.Fatal(err)
	}
	if all := countWhere(t, pool, "token", fam, digestOf(rt)); rows != all || rows < 4 || grants != 1 || clients != 1 {
		t.Fatalf("%d of the %d rows of the family name its grant and its client (%d grants, %d clients)", rows, all, grants, clients)
	}
	if found, err := m.RevokeGrant(appCtx(m), uid, c.id); err != nil || !found {
		t.Fatalf("the module's end of the grant: %v %v", found, err)
	}
	if n := countWhere(t, pool, "token", fam+` AND deleted_at IS NULL`, digestOf(rt)); n != 0 {
		t.Errorf("%d rows of the family live after its grant's delete", n)
	}
}

// Go-must 6 (H2) on token: a login's insert reads its session record live in its own statement, so it and the record's delete (its cascade into
// token) conflict under SERIALIZABLE. Interleaved both ways (the insert's snapshot before the delete's commit, its statement before or after
// it), the insert's transaction fails 40001 or writes nothing, and its retry writes nothing; no live token names the deleted record.
// Law: Reference.raw_put_preserves
func TestALoginInsertRacingItsRecordsDeleteLeavesNoOrphan(t *testing.T) {
	t.Parallel()
	for _, early := range []bool{true, false} {
		m, pool, _ := pm(t)
		uid := signed(t, m, "ann@example.com", goodPassword, true)
		first, err := m.loginPair(appCtx(m), uid, amrPassword)
		if err != nil {
			t.Fatal(err)
		}
		var session string
		if err := pool.QueryRow(context.Background(), `SELECT session_id::text FROM token WHERE digest = $1`, digestOf(first.access)).Scan(&session); err != nil {
			t.Fatal(err)
		}
		ctx := appCtx(m)
		insert := func(tx pgx.Tx) error {
			g := grant{family: session, session: session, actor: uid, scopes: m.opt.scopes, aud: m.audiences(), amr: []string{amrPassword}, kind: string(z0.KindPerson)}
			_, e := m.insertPair(ctx, tx, g, g.aud)
			return e
		}
		tx, err := pool.BeginTx(context.Background(), pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		if early {
			err = insert(tx)
		} else {
			_, err = tx.Exec(context.Background(), `SELECT 1 FROM sessions WHERE id = $1`, session) // the snapshot
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error { _, e := dtx.Delete("session", session); return e }); err != nil {
			t.Fatalf("the record's delete: %v", err)
		}
		if !early {
			err = insert(tx)
		}
		if err == nil {
			err = tx.Commit(context.Background())
		}
		_ = tx.Rollback(context.Background())
		var pe interface{ SQLState() string }
		if !errors.As(err, &pe) || pe.SQLState() != "40001" {
			if !errors.Is(err, errCannotAct) {
				t.Errorf("early %v: the insert that raced the delete ended with %v, want 40001 or no row", early, err)
			}
		}
		if err := m.serializable(context.Background(), false, insert); !errors.Is(err, errCannotAct) {
			t.Errorf("early %v: the retried insert: %v, want no row", early, err)
		}
		if n := countWhere(t, pool, "token t", `t.deleted_at IS NULL AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = t.session_id AND s.deleted_at IS NOT NULL)`); n != 0 {
			t.Errorf("early %v: %d live tokens name a deleted record", early, n)
		}
	}
}

// Go-must 6 on the user's children: the raw writes of mfa (enrol), recovery (regenerate) and password (set, change, reset) read can_act of the
// user in their own statement: after the user's delete none of them writes a row. (An otp that names a user is issued by signupSQL and otpSQL
// under the same read.)
// Law: Reference.raw_put_preserves
func TestAWriteOfAUsersChildAfterItsDeleteWritesNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `UPDATE users SET deleted_at = now() WHERE id = $1`, uid)
	before := countRows(t, pool, `SELECT (SELECT count(*) FROM mfa) + (SELECT count(*) FROM recovery) + (SELECT count(*) FROM password WHERE changed_at > now() - interval '1 second') + (SELECT count(*) FROM otp)`)
	ctx := appCtx(m)
	var applied bool
	err := z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) (e error) {
		applied, e = pendingFactor(dtx, uid, []byte("12345678901234567890"), "", z0.At(ctx), z0.At(ctx))
		return e
	})
	if err != nil || applied {
		t.Errorf("an enrolment of a deleted user: applied %v, %v", applied, err)
	}
	_, codes := newRecovery()
	if err := m.serializable(ctx, false, func(tx pgx.Tx) error { return replaceRecovery(ctx, tx, uid, codes) }); !errors.Is(err, errCannotAct) {
		t.Errorf("recovery codes of a deleted user: %v, want no row", err)
	}
	if err := m.serializable(ctx, false, func(tx pgx.Tx) error { return wrote(tx.Exec(ctx, setPassword, uid, "hash")) }); !errors.Is(err, errCannotAct) {
		t.Errorf("a password of a deleted user: %v, want no row", err)
	}
	after := countRows(t, pool, `SELECT (SELECT count(*) FROM mfa) + (SELECT count(*) FROM recovery) + (SELECT count(*) FROM password WHERE changed_at > now() - interval '1 second') + (SELECT count(*) FROM otp)`)
	if after != before {
		t.Errorf("%d rows of a deleted user's children were written", after-before)
	}
}

// Ruling 4: every rule of identity.sql raises an SQLSTATE of the class Z0 of its own, which the module reads by its code (ruleCode) and core
// answers as a refusal; the walk covers the whole list (ruleCodes).
func TestEveryRuleRaisesItsOwnCode(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	p, err := m.loginPair(appCtx(m), uid, amrPassword)
	if err != nil {
		t.Fatal(err)
	}
	var minter string
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM token WHERE digest = $1`, digestOf(p.access)).Scan(&minter); err != nil {
		t.Fatal(err)
	}
	key := func(minter, created string) string {
		return `INSERT INTO api_keys (id, version, created_at, updated_at, name, actor_id, prefix, scopes, audience, kind, status, digest, minted_by_token)
			VALUES (gen_random_uuid(), 1, ` + created + `, now(), 'k', '` + uid + `', 'z0k_ffffff', '', '', 'agent', 'active', encode(sha256(gen_random_uuid()::text::bytea), 'hex'), '` + minter + `')`
	}
	nextKey := `INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
		SELECT gen_random_uuid(), 1, now(), now(), 'k-' || gen_random_uuid(), alg, public_jwk, private_enc, 'next', now() FROM signing_keys WHERE status = 'active' LIMIT 1`
	cases := []struct{ code, setup, sql string }{
		{codeMinterGone, "", key("00000000-0000-4000-8000-000000000001", "now()")},
		{codeKeyAtCut, `UPDATE users SET credentials_changed_at = now() WHERE id = '` + uid + `'`, key(minter, "now() - interval '1 hour'")},
		{codeKeyDeleted, "", `DELETE FROM signing_keys WHERE status = 'active'`},
		{codeKeySoftDelete, "", `UPDATE signing_keys SET deleted_at = now() WHERE status = 'active'`},
		{codeKeyShape, "", `UPDATE signing_keys SET status = 'lost' WHERE status = 'active'`},
		{codeKeyFixed, "", `UPDATE signing_keys SET kid = kid || 'x' WHERE status = 'active'`},
		{codeKeyBack, "", `UPDATE signing_keys SET status = 'next' WHERE status = 'active'`},
		{codeNotPublished, `INSERT INTO signing_horizon (singleton, max_age_ms, horizon) VALUES ('one', 1000, now() + interval '1 hour')
			ON CONFLICT (singleton) DO UPDATE SET horizon = excluded.horizon; ` + nextKey, `UPDATE signing_keys SET status = 'active' WHERE status = 'next'`},
		{codeKeyRetireAt, `UPDATE signing_keys SET status = 'retired', retire_at = now() WHERE status = 'active'`, `UPDATE signing_keys SET retire_at = now() + interval '1 day' WHERE status = 'retired'`}, // last: it retires the active key
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if c.setup != "" {
			exec(t, pool, c.setup)
		}
		_, err := pool.Exec(context.Background(), c.sql)
		if code, msg := ruleCode(err); code != c.code || msg == "" || strings.Contains(msg, uid) {
			t.Errorf("%s: %v, want the code %s and its own words", c.sql, err, c.code)
		}
		seen[c.code] = true
	}
	for _, c := range ruleCodes {
		if !seen[c] {
			t.Errorf("the code %s has no case", c)
		}
	}
}

// restoreOfPrivate is a statement that sets deleted_at to NULL on a table of the module's Private resources.
var restoreOfPrivate = regexp.MustCompile(`update (?:public\.)?(?:token|otp|mfa|recovery|password|attempt|proof_used|auth_request|registration|signing_horizon)\b[^;` + "`" + `]*deleted_at ?= ?null`)

// Go-must 7: no SQL of the module brings a row of its Private tables back, a token above all: no statement sets their deleted_at to NULL (the
// literal, in every file of the module's SQL and Go). A token has no restore operation: it is Private.
// Law: Reference.deleted_stays_deleted
func TestNoSQLOfTheModuleRestoresARow(t *testing.T) {
	t.Parallel()
	files, _ := filepath.Glob("*.go")
	files = append(files, "identity.sql")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if s := strings.ToLower(strings.Join(strings.Fields(string(b)), " ")); restoreOfPrivate.MatchString(s) {
			t.Errorf("%s sets deleted_at of a Private table to NULL", f)
		}
	}
	if !restoreOfPrivate.MatchString("update token set deleted_at = null where id = $1") { // the control
		t.Error("the check misses a restore")
	}
}
