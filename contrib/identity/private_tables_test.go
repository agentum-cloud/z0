// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The tests of IdentityPredicates, "Revoke ≡ soft delete, and the cascades into token", that need the module's internals; the
// others are private_tables_z0_test.go.

// Every row of a family carries the family's grant and its client's row, and a rotation copies them, so the cascade of either edge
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
		` AND grant_id = $2::uuid AND oauth_client_id = (SELECT id FROM oauth_clients WHERE client_id = $3)`, z0.DigestOf(rt), gid, c.id).Scan(&rows, &grants, &clients); err != nil {
		t.Fatal(err)
	}
	if all := countWhere(t, pool, "token", fam, z0.DigestOf(rt)); rows != all || rows < 4 || grants != 1 || clients != 1 {
		t.Fatalf("%d of the %d rows of the family name its grant and its client (%d grants, %d clients)", rows, all, grants, clients)
	}
	if found, err := m.RevokeGrant(appCtx(m), uid, c.id); err != nil || !found {
		t.Fatalf("the module's end of the grant: %v %v", found, err)
	}
	if n := countWhere(t, pool, "token", fam+` AND deleted_at IS NULL`, z0.DigestOf(rt)); n != 0 {
		t.Errorf("%d rows of the family live after its grant's delete", n)
	}
}

// On token: a login's insert reads its session record live in its own statement, so it and the record's delete (its cascade into
// token) conflict under SERIALIZABLE. Interleaved both ways (the insert's snapshot before the delete's commit, its statement before or after
// it), the insert's transaction fails 40001 or writes nothing, and its retry writes nothing; no live token names the deleted record.
// Law: Reference.raw_put_preserves
func TestALoginInsertRacingItsRecordsDeleteLeavesNoOrphan(t *testing.T) {
	t.Parallel()
	for _, early := range []bool{true, false} {
		m, pool, _ := pm(t)
		uid := signed(t, m, "ann@example.com", goodPassword, true)
		first, err := m.loginPair(appCtx(m), uid, storedHash(t, pool, uid), amrPassword)
		if err != nil {
			t.Fatal(err)
		}
		var session string
		if err := pool.QueryRow(context.Background(), `SELECT session_id::text FROM token WHERE digest = $1`, z0.DigestOf(first.access)).Scan(&session); err != nil {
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

// execer is what a snapshot is read through: a pgx transaction, and the SQL of a z0.Tx.
type execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// raceGate parks the first attempt of a writer between the two commits of a race: the parent's delete runs while the writer waits, and the writer
// goes on after it. late parks it before its statement (its snapshot is taken first, the statement reads the parent after the delete's commit was
// made), early after its statement (it read the parent live, and commits after the delete). A second attempt is not parked.
type raceGate struct {
	late             bool
	attempts         int
	snapped, deleted chan struct{}
	once             sync.Once
}

// newRaceGate is a gate whose writer is released when the test ends, whatever stops it: a t.Fatal while the writer is parked would otherwise
// leave its transaction open, and the pool's cleanup would wait for that connection until the package's timeout.
func newRaceGate(t *testing.T, late bool) *raceGate {
	g := &raceGate{late: late, snapped: make(chan struct{}), deleted: make(chan struct{})}
	t.Cleanup(g.release)
	return g
}

// release lets the parked writer go on; once, from the test or from its cleanup.
func (g *raceGate) release() { g.once.Do(func() { close(g.deleted) }) }

func (g *raceGate) park() { close(g.snapped); <-g.deleted }

// before is called first in every attempt of a writer; in the late order it takes the snapshot and parks.
func (g *raceGate) before(ctx context.Context, tx execer) error {
	g.attempts++
	if !g.late || g.attempts > 1 {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT 1`); err != nil { // the snapshot of a SERIALIZABLE transaction is taken by its first statement
		return err
	}
	g.park()
	return nil
}

// after is called after the statement of an attempt; in the early order it parks before the commit.
func (g *raceGate) after() {
	if !g.late && g.attempts == 1 {
		g.park()
	}
}

// For every pair of a Private child and the parent it names: the child's insert reads the parent live in its own statement, so it
// and the parent's delete (its cascade into the child) conflict under SERIALIZABLE, in both orders (the delete's commit before the insert's
// statement, the insert's statement before the delete's commit). The writer's first attempt fails 40001 (it ran again: two attempts), the run again
// writes nothing (no row, or for an otp a challenge that names no user), and no live row names the deleted parent. A later edit that drops
// identity.can_act or the parent's read from one statement leaves a live orphan, or no conflict, and fails here.
// Law: Reference.raw_put_preserves
func TestAChildInsertRacingItsParentsDeleteLeavesNoOrphan(t *testing.T) {
	t.Parallel()
	type rig struct {
		write   func(context.Context, *raceGate) error
		del     func() error
		orphans func() int
		noRow   bool // the run again writes no row and says errCannotAct; else nil
	}
	const deletesUsers = `{"key":"test-deletes-users","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`
	userDel := func(m *Identity, uid string) func() error {
		servedWith(m, rigFor(m, map[string][]func([]Row) []Row{"user": {After(deletesUsers)}})) // the module's delete of a user is a row of the test
		return func() error {
			return z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) error { _, e := tx.Delete("user", uid); return e })
		}
	}
	ser := func(m *Identity, w func(context.Context, pgx.Tx) error) func(context.Context, *raceGate) error {
		return func(ctx context.Context, g *raceGate) error {
			return m.serializable(ctx, false, func(tx pgx.Tx) error {
				if e := g.before(ctx, tx); e != nil {
					return e
				}
				if e := w(ctx, tx); e != nil {
					return e
				}
				g.after()
				return nil
			})
		}
	}
	clientToken := func(c cfx, uid, grantID, clientRow string) func(context.Context, pgx.Tx) error {
		return func(ctx context.Context, tx pgx.Tx) error {
			_, digest := newToken(prefixAccess)
			return wrote(tx.Exec(ctx, insClientAccess, digest, newUUID(), uid, orNull(grantID), orNull(clientRow), "notes:read", apiRes, nil, "pwd", 60.0, "person", "", c.id, z0.At(ctx), ""))
		}
	}
	liveOf := func(t *testing.T, pool *pgxpool.Pool, table, col, id string) func() int {
		return func() int { return countWhere(t, pool, table, col+" = $1 AND deleted_at IS NULL", id) }
	}
	cases := map[string]func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) rig{
		"recovery under user": func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) rig {
			_, codes := newRecovery()
			exec(t, pool, `INSERT INTO mfa (user_id, secret, confirmed_at) VALUES ($1, '`+AnySeal+`', now())`, uid) // with no factor on the database keeps no code
			return rig{write: ser(m, func(ctx context.Context, tx pgx.Tx) error { _, e := replaceRecovery(ctx, tx, uid, codes); return e }), del: userDel(m, uid), orphans: liveOf(t, pool, "recovery", "user_id", uid), noRow: true}
		},
		"password under user": func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) rig {
			exec(t, pool, `DELETE FROM password WHERE user_id = $1`, uid) // the statement then inserts: an upsert of a live row would wait for the delete's lock
			return rig{write: ser(m, func(ctx context.Context, tx pgx.Tx) error { return wrote(tx.Exec(ctx, setPassword, uid, "hash")) }), del: userDel(m, uid), orphans: liveOf(t, pool, "password", "user_id", uid), noRow: true}
		},
		"otp under user": func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) rig {
			key, err := EmailKey("ann@example.com")
			if err != nil {
				t.Fatal(err)
			}
			return rig{write: ser(m, func(ctx context.Context, tx pgx.Tx) error {
				_, e := tx.Exec(ctx, otpSQL, idDigest("c"), codeDigest("c", "1"), key, PurposeReset, 600.0, z0.At(ctx))
				return e
			}), del: userDel(m, uid), orphans: liveOf(t, pool, "otp", "user_id", uid)}
		},
		"mfa under user": func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) rig {
			return rig{write: func(ctx context.Context, g *raceGate) error {
				return z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
					if e := g.before(ctx, platform.SQL(dtx)); e != nil {
						return e
					}
					applied, e := pendingFactor(dtx, uid, []byte("12345678901234567890"), "", z0.At(ctx), z0.At(ctx))
					if e != nil {
						return e
					}
					if !applied {
						return errCannotAct
					}
					g.after()
					return nil
				})
			}, del: userDel(m, uid), orphans: liveOf(t, pool, "mfa", "user_id", uid), noRow: true}
		},
		"token under grant": func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) rig {
			c := confidential(t, pool)
			_, gid := seedFamily(t, m, pool, uid, c)
			return rig{write: ser(m, clientToken(c, uid, gid, "")), del: func() error { _, e := m.revokeAs(appCtx(m), uid, c.id); return e }, orphans: liveOf(t, pool, "token", "grant_id", gid), noRow: true}
		},
		"token under oauth_client": func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) rig {
			c := confidential(t, pool)
			seedFamily(t, m, pool, uid, c)
			var row string
			if err := pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = $1`, c.id).Scan(&row); err != nil {
				t.Fatal(err)
			}
			exec(t, pool, `UPDATE oauth_client_secrets SET deleted_at = now() WHERE oauth_client_id = $1`, row) // the secret first: its edge is no Cascade
			return rig{write: ser(m, clientToken(c, uid, "", row)), del: func() error { return deleteClientAsModule(t, m, c.id) }, orphans: liveOf(t, pool, "token", "oauth_client_id", row), noRow: true}
		},
	}
	for name, mk := range cases {
		for _, late := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/late=%v", name, late), func(t *testing.T) {
				t.Parallel()
				m, pool, _ := pm(t)
				uid := signed(t, m, "ann@example.com", goodPassword, true)
				r := mk(t, m, pool, uid)
				g := newRaceGate(t, late)
				ctx := appCtx(m)
				done := make(chan error, 1)
				go func() { done <- r.write(ctx, g) }()
				select {
				case <-g.snapped:
				case err := <-done:
					t.Fatalf("the writer ended before the parent's delete: %v", err)
				case <-time.After(30 * time.Second):
					t.Fatal("the writer never reached the point of the race")
				}
				delDone := make(chan error, 1)
				go func() { delDone <- r.del() }()
				// Two cases wait: the writer of an mfa row and that of the recovery codes of a person with a factor on, parked after the statement, hold a
				// lock of the user's row (the triggers of both write it), and the user's delete waits for it (a lock wait seen in pg_stat_activity, not a timer); the writer commits first. In every other case the
				// delete cannot block on the writer (late: it holds no lock yet; the others touch no row the delete writes), and ends by itself.
				waits := !late && (strings.HasPrefix(name, "mfa ") || strings.HasPrefix(name, "recovery "))
				var delErr error
				if waits {
					for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
						var n int
						if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
							t.Fatal(err)
						}
						if n > 0 {
							break
						}
						select {
						case delErr = <-delDone:
							t.Fatalf("the delete of the user ended (%v) where it waits for the lock of the writer's row", delErr)
						default:
						}
						if time.Now().After(deadline) {
							t.Fatal("the delete never waited for a lock of the writer's row")
						}
					}
				} else {
					select {
					case delErr = <-delDone:
					case <-time.After(30 * time.Second):
						t.Fatal("the delete of the parent did not end")
					}
				}
				g.release()
				err := <-done
				if waits {
					delErr = <-delDone
				}
				if delErr != nil {
					t.Fatalf("the parent's delete: %v", delErr)
				}
				if !waits { // the two commits raced: the writer's fails 40001, it runs again and finds the parent gone
					if g.attempts != 2 {
						t.Errorf("the writer ran %d times, want 2 (the commit that raced the delete fails 40001 and runs again)", g.attempts)
					}
					if r.noRow && !errors.Is(err, errCannotAct) || !r.noRow && err != nil {
						t.Errorf("the run again ended with %v (no row: %v)", err, r.noRow)
					}
				} else if err != nil {
					t.Errorf("the writer that held the lock ended with %v", err)
				}
				if n := r.orphans(); n != 0 {
					t.Errorf("%d live rows name the deleted parent", n)
				}
			})
		}
	}
}

// On the user's children: the raw writes of mfa (enrol), recovery (regenerate) and password (set, change, reset) read can_act of the
// user in their own statement: after the user's delete none of them writes a row. (An otp that names a user is issued by signupSQL and otpSQL
// under the same read.)
// Law: Reference.raw_put_preserves
func TestAWriteOfAUsersChildAfterItsDeleteWritesNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `UPDATE users SET deleted_at = now() WHERE id = $1`, uid)
	children := `SELECT (SELECT count(*) FROM mfa WHERE user_id = $1) + (SELECT count(*) FROM recovery WHERE user_id = $1) + (SELECT count(*) FROM password WHERE user_id = $1 AND hash = 'hash')`
	before := countRows(t, pool, children, uid)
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
	if err := m.serializable(ctx, false, func(tx pgx.Tx) error { _, e := replaceRecovery(ctx, tx, uid, codes); return e }); !errors.Is(err, errCannotAct) {
		t.Errorf("recovery codes of a deleted user: %v, want no row", err)
	}
	if err := m.serializable(ctx, false, func(tx pgx.Tx) error { return wrote(tx.Exec(ctx, setPassword, uid, "hash")) }); !errors.Is(err, errCannotAct) {
		t.Errorf("a password of a deleted user: %v, want no row", err)
	}
	after := countRows(t, pool, children, uid)
	if after != before {
		t.Errorf("%d rows of a deleted user's children were written", after-before)
	}
}

// Every rule of identity.sql raises an SQLSTATE of the class Z0 of its own, which the module reads by its code (ruleCode) and core
// answers as a refusal; the walk covers the whole list (ruleCodes).
func TestEveryRuleRaisesItsOwnCode(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	p, err := m.loginPair(appCtx(m), uid, storedHash(t, pool, uid), amrPassword)
	if err != nil {
		t.Fatal(err)
	}
	var minter string
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM token WHERE digest = $1`, z0.DigestOf(p.access)).Scan(&minter); err != nil {
		t.Fatal(err)
	}
	key := func(minter, created string) string {
		return `INSERT INTO api_keys (id, version, created_at, updated_at, name, actor_id, prefix, scopes, audience, kind, status, digest, minted_by_token)
			VALUES (gen_random_uuid(), 1, ` + created + `, now(), 'k', '` + uid + `', 'z0k_ffffff', '', '', 'agent', 'active', encode(sha256(gen_random_uuid()::text::bytea), 'hex'), '` + minter + `')`
	}
	nextKey := `INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
		SELECT gen_random_uuid(), 1, now(), now(), 'k-' || gen_random_uuid(), alg, public_jwk, private_enc, 'next', now() FROM signing_keys WHERE status = 'active' LIMIT 1`
	cases := []struct{ code, setup, sql string }{
		{ruleMinterGone, "", key("00000000-0000-4000-8000-000000000001", "now()")},
		{ruleKeyAtCut, `UPDATE users SET credentials_changed_at = now() WHERE id = '` + uid + `'`, key(minter, "now() - interval '1 hour'")},
		{ruleLastSignIn, `INSERT INTO passkeys (id, version, created_at, updated_at, name, user_id) VALUES (gen_random_uuid(), 1, now(), now(), 'p', '` + uid + `');
			DELETE FROM password WHERE user_id = '` + uid + `'`, `UPDATE passkeys SET deleted_at = now() WHERE user_id = '` + uid + `'`},
		{ruleSessionKept, "", `DELETE FROM sessions WHERE user_id = '` + uid + `' AND deleted_at IS NULL`}, // the login's record, live
		{ruleSigningKeyDeleted, "", `DELETE FROM signing_keys WHERE status = 'active'`},
		{ruleSigningKeySoftDelete, "", `UPDATE signing_keys SET deleted_at = now() WHERE status = 'active'`},
		{ruleSigningKeyShape, "", `UPDATE signing_keys SET status = 'lost' WHERE status = 'active'`},
		{ruleSigningKeyFixed, "", `UPDATE signing_keys SET kid = kid || 'x' WHERE status = 'active'`},
		{ruleSigningKeyBack, "", `UPDATE signing_keys SET status = 'next' WHERE status = 'active'`},
		{ruleSigningKeyNotPublished, `INSERT INTO signing_horizon (singleton, max_age_ms, horizon) VALUES ('one', 1000, now() + interval '1 hour')
			ON CONFLICT (singleton) DO UPDATE SET horizon = excluded.horizon; ` + nextKey, `UPDATE signing_keys SET status = 'active' WHERE status = 'next'`},
		{ruleSigningKeyPublishedUntil, `UPDATE signing_keys SET status = 'retired', published_until = now() WHERE status = 'active'`, `UPDATE signing_keys SET published_until = now() + interval '1 day' WHERE status = 'retired'`}, // last: it retires the active key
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

// The stated bound of the column scopes of token and auth_request is never below the whole list of declared scopes, which a login stores
// (the example app has 187 names and 3,461 characters, with 40 more resources 12,789): it is sized from the list at New, and 4000 for a small one.
func TestTheBoundOfAStoredScopesListFollowsTheDeclaredScopes(t *testing.T) {
	t.Parallel()
	names := make([]string, 600)
	for i := range names {
		names[i] = fmt.Sprintf("resource%03d:read", i)
	}
	m := provider(t, newDB(t, nil), "https://id.example.com", WithScopes(names...))
	want := len(strings.Join(m.declaredScopes(), " "))
	if want <= 4000 {
		t.Fatalf("the list is %d characters: not a test of a list above the floor", want)
	}
	var seen int
	for _, r := range m.Resources() {
		switch v := r.(type) {
		case Token:
			seen++
			if v.scopeLen != want {
				t.Errorf("token is sized for %d characters, the list has %d", v.scopeLen, want)
			}
		case AuthRequest:
			seen++
			if v.scopeLen != want {
				t.Errorf("auth_request is sized for %d characters, the list has %d", v.scopeLen, want)
			}
		}
	}
	if seen != 2 || listMax(want) != want || listMax(10) != 4000 {
		t.Errorf("%d resources sized; listMax(%d) = %d, listMax(10) = %d", seen, want, listMax(want), listMax(10))
	}
}

// restoreOfPrivate is a statement that sets deleted_at to NULL on a table of the module's Private resources.
var restoreOfPrivate = regexp.MustCompile(`update (?:public\.)?(?:token|otp|mfa|recovery|password|attempt|proof_used|auth_request|registration|signing_horizon)\b[^;` + "`" + `]*deleted_at ?= ?null`)

// No SQL of the module brings a row of its Private tables back, a token above all: no statement sets their deleted_at to NULL (the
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
