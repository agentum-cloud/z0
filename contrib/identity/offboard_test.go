// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// Offboard L-c (z0-laws Offboard.lean): an issue that races a disable aborts, is refused, or its row is revoked. The issue runs in a transaction whose
// snapshot is older than the disable's commit, so it sees the user active: only the read of the user inside the issuing statement (canActSQL) makes
// the two a cycle of SERIALIZABLE, and one of them aborts. Without the read the issue commits a live token of a disabled user.
func racingDisable(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string, issue issueRun) {
	t.Helper()
	err := issue(context.Background(), func(ctx context.Context) { // the disable commits: the user, then every token of the user
		if err := m.serializable(ctx, false, func(d pgx.Tx) error {
			if _, e := d.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid); e != nil {
				return e
			}
			_, e := d.Exec(ctx, `UPDATE token SET deleted_at = now() WHERE actor_id = $1 AND deleted_at IS NULL`, uid)
			return e
		}); err != nil {
			t.Fatal(err)
		}
	})
	if err == nil {
		t.Error("the issue committed after the disable")
	}
	if n := countWhere(t, pool, "token", "actor_id = $1::uuid AND deleted_at IS NULL", uid); n != 0 {
		t.Errorf("%d live tokens of a disabled user", n)
	}
}

// issueRun runs one issue in a transaction at SERIALIZABLE whose snapshot is taken before between runs (the rival, which commits in a
// transaction of its own), and returns how the issue ended: an error when it was refused or aborted, nil when it committed. It is never run
// again after an abort: a second run would see the rival's commit and issue as it should.
type issueRun func(ctx context.Context, between func(context.Context)) error

// held is an issue whose body runs in a transaction the test holds (the statements of the module that take a pgx.Tx).
func held(t *testing.T, pool *pgxpool.Pool, body func(context.Context, pgx.Tx) error) issueRun {
	return func(ctx context.Context, between func(context.Context)) error {
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, `SELECT 1`); err != nil { // the snapshot
			t.Fatal(err)
		}
		between(ctx)
		if err = body(ctx, tx); err == nil {
			err = tx.Commit(ctx)
		}
		return err
	}
}

// issuePaths are the statements that issue a credential of a user, each as an issue that races a rival.
var issuePaths = map[string]func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) issueRun{
	"login pair, refresh, exchange (insertPair)": func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) issueRun {
		// the pair names a live session record: a login's, made before the race; the race is on the user
		first, err := m.loginPair(appCtx(m), uid, storedHash(t, pool, uid), "pwd")
		if err != nil {
			t.Fatal(err)
		}
		var session string
		if err = pool.QueryRow(context.Background(), `SELECT session_id::text FROM token WHERE digest = $1`, z0.DigestOf(first.access)).Scan(&session); err != nil {
			t.Fatal(err)
		}
		return held(t, pool, func(ctx context.Context, tx pgx.Tx) error {
			g := grant{family: session, session: session, actor: uid, scopes: m.opt.scopes, aud: m.audiences(), amr: []string{"pwd"}, kind: string(z0.KindPerson)}
			_, e := m.insertPair(ctx, tx, g, g.aud)
			return e
		})
	},
	"browser session": func(t *testing.T, m *Identity, _ *pgxpool.Pool, uid string) issueRun { // a Do: its run again after the abort is the abort seen
		write, _ := m.newBrowser(httptest.NewRequest("GET", "/", nil))
		return func(_ context.Context, between func(context.Context)) error {
			ctx, runs := appCtx(m), 0
			return z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error {
				if runs++; runs > 1 {
					return errAborted
				}
				if _, e := platform.SQL(dtx).Exec(dtx.Context(), `SELECT 1`); e != nil { // the snapshot
					return e
				}
				between(ctx)
				return write(dtx, uid, []string{"pwd"})
			})
		}
	},
	"pending second step": func(t *testing.T, m *Identity, pool *pgxpool.Pool, uid string) issueRun {
		factorOf(t, m, pool, uid, true)
		return held(t, pool, func(ctx context.Context, tx pgx.Tx) error {
			_, e := m.pendingStep(ctx, tx, uid, []string{"pwd"}, "", time.Minute)
			return e
		})
	},
}

// errAborted is what the issue of a Do returns when the Do ran it a second time: the first run was aborted by the cycle.
var errAborted = errors.New("the issue was aborted and run again")

func TestAnIssueRacingADisableIsRefusedOrRevoked(t *testing.T) {
	t.Parallel()
	for name, path := range issuePaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			uid := signed(t, m, "ann@example.com", goodPassword, true)
			racingDisable(t, m, pool, uid, path(t, m, pool, uid))
		})
	}
}

// Go test 9 (Lean L-c, the floor): an issue that read the user before a mark committed (its snapshot is older) is refused, or what it issued is under the
// mark. The mark is asked for by a replica whose clock lags (an hour behind): only the trigger of the marks, which reads every row issued and raises the
// mark above it, makes the two a cycle of SERIALIZABLE. Mutation: the trigger without identity.issued_max, and the issue commits a token above the mark.
func TestAnIssueRacingAMarkIsRefusedOrDead(t *testing.T) {
	t.Parallel()
	for _, mark := range []string{"sessions_valid_after", "factors_reset_at"} {
		for name, path := range issuePaths {
			t.Run(mark+"/"+name, func(t *testing.T) {
				t.Parallel()
				m, pool, _ := pm(t)
				uid := signed(t, m, "ann@example.com", goodPassword, true)
				err := path(t, m, pool, uid)(context.Background(), func(ctx context.Context) {
					if err := m.serializable(ctx, false, func(d pgx.Tx) error {
						_, e := d.Exec(ctx, `UPDATE users SET `+mark+` = now() - interval '1 hour' WHERE id = $1`, uid)
						return e
					}); err != nil {
						t.Fatal(err)
					}
				})
				if n := countWhere(t, pool, "token", "actor_id = $1::uuid AND deleted_at IS NULL AND created_at > identity.cut('S', $1::uuid)", uid); n != 0 {
					t.Errorf("%d tokens live above the mark (the issue: %v)", n, err)
				}
			})
		}
	}
}

// A disabled user is refused by every issuing statement, with the error that says so and no row.
func TestAnIssueForADisabledUserWritesNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid)
	if _, err := m.loginPair(appCtx(m), uid, storedHash(t, pool, uid), "pwd"); err == nil {
		t.Error("a pair for a disabled user")
	}
	write, _ := m.newBrowser(httptest.NewRequest("GET", "/", nil))
	if err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(dtx z0.Tx) error { return write(dtx, uid, []string{"pwd"}) }); err == nil {
		t.Error("a browser session for a disabled user")
	}
	if n := countWhere(t, pool, "token", "actor_id = $1::uuid", uid); n != 0 {
		t.Errorf("%d tokens written for a disabled user", n)
	}
}

// The stamp is after the Do's instant and after the last write of every live grant, even one made after it (a clock that is ahead); a grant
// last written at or before the stamp is read as no grant, one written after it is live again.
func TestAGrantMadeBeforeAStampIsRefusedAtUse(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	aud := []string{m.cfg.Resource}
	exec(t, pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
		VALUES (gen_random_uuid(), 1, now(), now() + interval '1 hour', $1, $2, 'notes:read', $3, 'person')`, uid, c.id, m.cfg.Resource)
	covered := func() bool {
		ok, err := covers(ctx, pool, uid, c.id, []string{"notes:read"}, aud, z0.KindPerson)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !covered() {
		t.Fatal("a live grant covers its scope")
	}
	stamp, err := m.credentialsStamp(ctx, pool, uid)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := time.Parse(time.RFC3339Nano, stamp)
	var written time.Time
	if err = pool.QueryRow(ctx, `SELECT updated_at FROM oauth_grants WHERE actor_id = $1`, uid).Scan(&written); err != nil || !at.After(written) {
		t.Fatalf("the stamp %v is not after the last write of the grant %v: %v", at, written, err)
	}
	exec(t, pool, `UPDATE users SET credentials_changed_at = $2 WHERE id = $1`, uid, at)
	if covered() {
		t.Error("a grant written before the stamp covers a scope")
	}
	exec(t, pool, `UPDATE oauth_grants SET updated_at = $2 WHERE actor_id = $1`, uid, at.Add(time.Second)) // a consent after the stamp, as the widen writes it
	if !covered() {
		t.Error("a grant written after the stamp does not cover")
	}
}

// The enrolment challenge is an issue too: a disabled user gets no row from it, whatever the rows of session say (a direct call: the login that
// reaches it has read the user before, so only the fragment of the INSERT refuses here).
func TestAnEnrolForADisabledUserWritesNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := appCtx(m) // the issue asks the rows of session: the context of the app, as the module's code has it
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid)
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		_, e := m.enrolStep(ctx, tx, uid, []string{"pwd"}, "", errSessionRefused, time.Minute)
		return e
	})
	if !errors.Is(err, errCannotAct) {
		t.Errorf("an enrolment for a disabled user: %v", err)
	}
	if n := countWhere(t, pool, "token", "actor_id = $1::uuid AND kind = 'enrol'", uid); n != 0 {
		t.Errorf("%d enrol rows for a disabled user", n)
	}
}

// Offboard R-3 (grant_widen_witness): a reset deletes the grant in its own transaction; the person consents again and that re-consent
// makes a NEW grant (never a widen of the deleted row, and the unique key leaves deleted rows out: no 23505), with the scopes of this consent alone.
func TestAReConsentAfterAResetMakesANewGrant(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	// the client's scopes hold both: recordScopes keeps only what the client may still have, so a client with none would hide a stale grant's old
	// scope whether or not the widen resets it
	cl, aud := client{id: c.id, ceiling: "person", scopes: []string{"notes:read", "notes:write"}}, []string{apiRes}
	bs := liveSession(t, m, uid)
	covered := func(scope string) bool {
		ok, err := covers(ctx, pool, uid, c.id, []string{scope}, aud, z0.KindPerson)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if err := m.writeGrant(appCtx(m), bs, cl, []string{"notes:read"}, aud); err != nil {
		t.Fatal(err)
	}
	if !covered("notes:read") {
		t.Fatal("a fresh grant covers its scope")
	}
	resetOf(t, m, uid) // the stamp and the cut's deletes, in one Do
	if covered("notes:read") {
		t.Fatal("a grant of before the reset covers a scope")
	}
	if got := grants(t, pool, uid); len(got) != 0 {
		t.Fatalf("the grants at the commit of the reset: %q, want none", got)
	}
	bs = liveSession(t, m, uid) // the reset ended the session of before: the person signs in again
	if err := m.writeGrant(appCtx(m), bs, cl, []string{"notes:write"}, aud); err != nil {
		t.Fatalf("the re-consent: %v", err)
	}
	if !covered("notes:write") {
		t.Error("the re-consent made no live grant")
	}
	if covered("notes:read") {
		t.Error("a scope the grant held before the reset came back")
	}
	if got, gone := grants(t, pool, uid), countWhere(t, pool, "oauth_grants", "actor_id = $1 AND deleted_at IS NOT NULL", uid); len(got) != 1 || gone != 1 {
		t.Errorf("the grants: %q live and %d deleted, want one new row beside the deleted one", got, gone)
	}
}

// Offboard R-2 (cut_inv under SERIALIZABLE) and cut_other_user_witness: a consent that read the user's cut in its transaction, and writes its grant
// after a cut that deleted the user's grants committed, cannot commit (40001: the cut read the grants of the user, the consent read the user the
// cut wrote); another user's grant outlives the cut. The cut is a password reset's and an administrator's factor reset's.
func TestAConsentRacingTheCutAbortsOneOfTheTwo(t *testing.T) {
	t.Parallel()
	for name, cut := range map[string]func(*testing.T, *Identity, string){"a reset": resetOf, "a factor reset": factorResetOf} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			ctx := context.Background()
			uid := signed(t, m, "ann@example.com", goodPassword, true)
			bob := signed(t, m, "bob@example.com", goodPassword, true)
			c := newClient(t, pool, nil)
			cl, aud := client{id: c.id, ceiling: "person", scopes: []string{"notes:read"}}, []string{apiRes}
			if err := m.writeGrant(appCtx(m), liveSession(t, m, bob), cl, []string{"notes:read"}, aud); err != nil {
				t.Fatal(err)
			}
			consent, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = consent.Rollback(ctx) }()
			var dead bool
			if err := consent.QueryRow(ctx, linkDead, time.Now(), uid).Scan(&dead); err != nil || dead { // the consent's read of the cut (refuseAtCut)
				t.Fatalf("the read of the cut: %v %v", dead, err)
			}
			cut(t, m, uid)
			_, err = consent.Exec(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind)
				VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'notes:read', $3, 'person')`, uid, c.id, apiRes)
			if err == nil {
				err = consent.Commit(ctx)
			}
			if pg, ok := errors.AsType[*pgconn.PgError](err); !ok || pg.Code != "40001" {
				t.Errorf("a consent that read the user before the cut and wrote after it: %v, want a serialization failure", err)
			}
			if got := grants(t, pool, bob); len(got) != 1 {
				t.Errorf("another user's grants after the cut: %q, want the one", got)
			}
		})
	}
}

// Offboard create_at_cut_breaks: a consent (a create, and a widen of a live grant) stamped at or below the user's cut is refused in its own
// transaction and writes nothing: the cut is read from the user row there, so a consent of a replica whose clock lags never lives below it.
func TestAConsentAtOrBelowTheCutIsRefused(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	cl, aud := client{id: c.id, ceiling: "person", scopes: []string{"notes:read", "notes:write"}}, []string{apiRes}
	bs := liveSession(t, m, uid) // a cut K leaves it live: the refusals below are the cut's
	if err := m.writeGrant(appCtx(m), bs, cl, []string{"notes:read"}, aud); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE users SET credentials_changed_at = now() + interval '1 hour' WHERE id = $1`, uid) // a cut above the instant of the next consents
	if err := m.writeGrant(appCtx(m), bs, cl, []string{"notes:write"}, aud); !errors.Is(err, errNotAllowed) {
		t.Errorf("a widen at or below the cut: %v, want refused", err)
	}
	if n := countWhere(t, pool, "oauth_grants", "actor_id = $1 AND deleted_at IS NULL AND scopes LIKE '%notes:write%'", uid); n != 0 {
		t.Error("a widen at or below the cut was written")
	}
	exec(t, pool, `UPDATE oauth_grants SET deleted_at = now() WHERE actor_id = $1`, uid)
	if err := m.writeGrant(appCtx(m), bs, cl, []string{"notes:read"}, aud); !errors.Is(err, errNotAllowed) {
		t.Errorf("a create at or below the cut: %v, want refused", err)
	}
	if got := grants(t, pool, uid); len(got) != 0 {
		t.Errorf("a create at or below the cut was written: %q", got)
	}
}

// A factor reset whose request carries no principal (an app whose own middleware let it through with none) answers 401 and writes nothing.
func TestAFactorResetWithNoPrincipalIs401(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	w := httptest.NewRecorder()
	m.resetFactors(w, httptest.NewRequest("POST", "/users/x/reset_factors", nil))
	if w.Code != 401 {
		t.Errorf("a factor reset with no principal: %d, want 401", w.Code)
	}
}

// Go test 5 (Lean grant_widen_witness): a factor reset (factors_reset_at, not the credential stamp) deletes the grant in its own
// transaction; a disable refuses it while it lasts and the enable gives it back; the consent after the reset is a NEW row that gives back only its
// own scopes. Mutation: the disabled_at branch dropped from the readers of a grant (the disable no longer reads).
func TestAConsentAfterAFactorResetGivesBackOnlyTheConsent(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	cl, aud := client{id: c.id, ceiling: "person", scopes: []string{"notes:read", "notes:write"}}, []string{apiRes}
	bs := liveSession(t, m, uid)
	covered := func(scope string) bool {
		ok, err := covers(ctx, pool, uid, c.id, []string{scope}, aud, z0.KindPerson)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if err := m.writeGrant(appCtx(m), bs, cl, []string{"notes:read"}, aud); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid)
	if covered("notes:read") {
		t.Fatal("a grant of a disabled user covers a scope")
	}
	exec(t, pool, `UPDATE users SET disabled_at = NULL WHERE id = $1`, uid)
	if !covered("notes:read") {
		t.Fatal("the enable did not give the grant back")
	}
	factorResetOf(t, m, uid)
	if covered("notes:read") {
		t.Fatal("a grant older than the factor reset covers a scope")
	}
	if got := grants(t, pool, uid); len(got) != 0 {
		t.Fatalf("the grants at the commit of the factor reset: %q, want none", got)
	}
	bs = liveSession(t, m, uid) // the factor reset's mark ended the session of before: the person signs in again
	if err := m.writeGrant(appCtx(m), bs, cl, []string{"notes:write"}, aud); err != nil {
		t.Fatalf("the consent after the reset: %v", err)
	}
	if !covered("notes:write") {
		t.Error("the consent after the reset did not make a live grant")
	}
	if covered("notes:read") {
		t.Error("a scope the grant held before the reset came back")
	}
	if got := grants(t, pool, uid); len(got) != 1 {
		t.Errorf("the grants: %q", got)
	}
}
