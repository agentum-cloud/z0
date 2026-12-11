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
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// Offboard L-c (z0-laws Offboard.lean): an issue that races a disable aborts, is refused, or its row is revoked. The issue runs in a transaction whose
// snapshot is older than the disable's commit, so it sees the user active: only the read of the user inside the issuing statement (canActSQL) makes
// the two a cycle of SERIALIZABLE, and one of them aborts. Without the read the issue commits a live token of a disabled user.
func racingDisable(t *testing.T, m *Module, pool *pgxpool.Pool, uid string, issue func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT 1`); err != nil { // the snapshot
		t.Fatal(err)
	}
	if err = m.serializable(ctx, false, func(d pgx.Tx) error { // the disable commits: the user, then every token of the user
		if _, e := d.Exec(ctx, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid); e != nil {
			return e
		}
		_, e := d.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE actor = $1 AND revoked_at IS NULL`, uid)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	err = issue(ctx, tx)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err == nil {
		t.Error("the issue committed after the disable")
	}
	if n := countWhere(t, pool, "identity.token", "actor = $1::uuid AND revoked_at IS NULL", uid); n != 0 {
		t.Errorf("%d live tokens of a disabled user", n)
	}
}

// issuePaths are the statements that issue a credential of a user, each as the body of an issue in a transaction a test holds.
var issuePaths = map[string]func(t *testing.T, m *Module, pool *pgxpool.Pool, uid string) func(ctx context.Context, tx pgx.Tx) error{
	"login pair, refresh, exchange (insertPair)": func(t *testing.T, m *Module, _ *pgxpool.Pool, uid string) func(context.Context, pgx.Tx) error {
		return func(ctx context.Context, tx pgx.Tx) error {
			g := grant{family: newUUID(), actor: uid, scopes: m.opt.scopes, aud: m.audiences(), amr: []string{"pwd"}, kind: string(z0.KindPerson)}
			_, e := m.insertPair(ctx, tx, g, g.aud)
			return e
		}
	},
	"browser session": func(t *testing.T, m *Module, _ *pgxpool.Pool, uid string) func(context.Context, pgx.Tx) error {
		write, _ := m.newBrowser(httptest.NewRequest("GET", "/", nil))
		return func(ctx context.Context, tx pgx.Tx) error { return write(ctx, tx, uid, []string{"pwd"}) }
	},
	"pending second step": func(t *testing.T, m *Module, pool *pgxpool.Pool, uid string) func(context.Context, pgx.Tx) error {
		factorOf(t, m, pool, uid, true)
		return func(ctx context.Context, tx pgx.Tx) error {
			_, e := m.pendingStep(ctx, tx, uid, []string{"pwd"})
			return e
		}
	},
}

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
				ctx := context.Background()
				tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback(ctx) }()
				if _, err = tx.Exec(ctx, `SELECT 1`); err != nil { // the snapshot
					t.Fatal(err)
				}
				if err = m.serializable(ctx, false, func(d pgx.Tx) error {
					_, e := d.Exec(ctx, `UPDATE users SET `+mark+` = now() - interval '1 hour' WHERE id = $1`, uid)
					return e
				}); err != nil {
					t.Fatal(err)
				}
				err = path(t, m, pool, uid)(ctx, tx)
				if err == nil {
					err = tx.Commit(ctx)
				}
				if n := countWhere(t, pool, "identity.token", "actor = $1::uuid AND revoked_at IS NULL AND created_at > "+cutS("$1::uuid"), uid); n != 0 {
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
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid)
	if _, err := m.loginPair(ctx, uid, "pwd"); err == nil {
		t.Error("a pair for a disabled user")
	}
	write, _ := m.newBrowser(httptest.NewRequest("GET", "/", nil))
	if err := m.serializable(ctx, false, func(tx pgx.Tx) error { return write(ctx, tx, uid, []string{"pwd"}) }); err == nil {
		t.Error("a browser session for a disabled user")
	}
	if n := countWhere(t, pool, "identity.token", "actor = $1::uuid", uid); n != 0 {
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
	exec(t, pool, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor, client_id, scopes, audience, consent_kind)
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
	if err = pool.QueryRow(ctx, `SELECT updated_at FROM oauth_grants WHERE actor = $1`, uid).Scan(&written); err != nil || !at.After(written) {
		t.Fatalf("the stamp %v is not after the last write of the grant %v: %v", at, written, err)
	}
	exec(t, pool, `UPDATE users SET credentials_changed_at = $2 WHERE id = $1`, uid, at)
	if covered() {
		t.Error("a grant written before the stamp covers a scope")
	}
	exec(t, pool, `UPDATE oauth_grants SET updated_at = $2 WHERE actor = $1`, uid, at.Add(time.Second)) // a consent after the stamp, as the widen writes it
	if !covered() {
		t.Error("a grant written after the stamp does not cover")
	}
}

// The enrolment challenge is an issue too: a disabled user gets no row from it, whatever the rows of session say (a direct call: the login that
// reaches it has read the user before, so only the fragment of the INSERT refuses here).
func TestAnEnrolForADisabledUserWritesNothing(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	m.opt.kek = make([]byte, 32)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1`, uid)
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		_, e := m.enrolStep(ctx, tx, uid, []string{"pwd"}, errSessionRefused)
		return e
	})
	if !errors.Is(err, errCannotAct) {
		t.Errorf("an enrolment for a disabled user: %v", err)
	}
	if n := countWhere(t, pool, "identity.token", "actor = $1::uuid AND kind = 'enrol'", uid); n != 0 {
		t.Errorf("%d enrol rows for a disabled user", n)
	}
}

// A reset makes a grant stale (it is read as none); the person consents again and that re-consent is a widen that stamps updated_at after the
// stamp: the grant works again, with the scopes of this consent alone (what it held before the reset is not given back).
func TestAReConsentAfterAResetMakesTheGrantWorkAgain(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	// the client's scopes hold both: recordScopes keeps only what the client may still have, so a client with none would hide a stale grant's old
	// scope whether or not the widen resets it
	cl, aud := client{id: c.id, ceiling: "person", scopes: []string{"notes:read", "notes:write"}}, []string{apiRes}
	bs := bsession{actor: uid, kind: z0.KindPerson}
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
	stamp, err := m.credentialsStamp(ctx, pool, uid) // what the Do of a reset writes
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE users SET credentials_changed_at = $2::timestamptz WHERE id = $1`, uid, stamp)
	if covered("notes:read") {
		t.Fatal("a grant older than the stamp covers a scope")
	}
	if err = m.writeGrant(appCtx(m), bs, cl, []string{"notes:write"}, aud); err != nil {
		t.Fatalf("the re-consent: %v", err)
	}
	if !covered("notes:write") {
		t.Error("the re-consent did not make the grant live again")
	}
	if covered("notes:read") {
		t.Error("a scope the grant held before the reset came back")
	}
	if got := grants(t, pool, uid); len(got) != 1 {
		t.Errorf("the grants: %q", got)
	}
}

// Go test 5 (Lean M2, grant_widen_witness): a factor reset (factors_reset_at, not the credential stamp) makes a grant stale as well; a disable
// refuses it while it lasts and the enable gives it back; the consent after the reset is a widen of the SAME row that gives back only its own
// scopes. Mutation: cutK dropped from grantStale (the reset no longer reads) or the disabled_at branch dropped (the disable no longer reads).
func TestAConsentAfterAFactorResetGivesBackOnlyTheConsent(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	ctx := context.Background()
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	cl, aud := client{id: c.id, ceiling: "person", scopes: []string{"notes:read", "notes:write"}}, []string{apiRes}
	bs := bsession{actor: uid, kind: z0.KindPerson}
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
	stamp, err := m.credentialsStamp(ctx, pool, uid) // what the floor of the mark writes: above the last write of every grant
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE users SET factors_reset_at = $2::timestamptz WHERE id = $1`, uid, stamp)
	if covered("notes:read") {
		t.Fatal("a grant older than the factor reset covers a scope")
	}
	if err = m.writeGrant(appCtx(m), bs, cl, []string{"notes:write"}, aud); err != nil {
		t.Fatalf("the consent after the reset: %v", err)
	}
	if !covered("notes:write") {
		t.Error("the consent after the reset did not make the grant live")
	}
	if covered("notes:read") {
		t.Error("a scope the grant held before the reset came back")
	}
	if got := grants(t, pool, uid); len(got) != 1 {
		t.Errorf("the grants: %q", got)
	}
}
