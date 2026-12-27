// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// A ratchet on the SIRead locks of a request. PostgreSQL keeps the SIRead locks of a committed SERIALIZABLE transaction while a transaction that
// overlapped it is still open, in a shared table of max_connections * max_pred_locks_per_transaction targets: a request that holds many of them,
// run by many clients at once, ends in SQLSTATE 53200 ("out of shared memory") and a 503. So what a request holds is a measured bound that may
// only go down: a change that makes a login, a refresh or a user's delete hold more fails here, whatever the size of the server.
//
// A bound is the count of the locks of the test's database, measured by siReadOf while one SERIALIZABLE transaction of the test stays open (it
// makes PostgreSQL keep the locks of every transaction the request commits). The tables are tiny, so the planner reads them by a scan (a lock
// of the relation, or of its pages): the count is a proxy that is the same on every run, not the number of an app with data. When a change
// lowers a count by half or more, lower its bound. Measured, the same on four
// runs: login 16, refresh 13, user delete 27 (the cascade into the Private children reads their rows).
//
// The refresh's bound rose by five, once, on purpose: its question is read in the refresh's own SERIALIZABLE transaction (z0.AllowedIn,
// SessionAsk.lean), so the reads of the judge (the decisions list, the version, the rows' counts) leave SIRead locks, which they did not when they
// ran in a snapshot of a second connection (13 then 17). Those locks are what make the writer that takes the allowance away conflict with the
// issue; without them the question is read stale. A login's question was in its Do's transaction before, so its count is as it was.
//
// The passkeys raised the user delete's bound twice, on purpose. First by two (the bound 30 then 32, measured 31): the cascade of a user reaches the
// tables of the passkeys and of their credentials. Then by one (the bound 33, measured 33), when the test gave the deleted user a passkey
// of their own: the cascade now deletes it, and its Hook reads the user's row.
//
// The table of client_metadata raised it by two (the bound 35, measured 35, from 33), on purpose and with no new read: the rig's table of
// client_metadata grew (the module's rows identity-writes-documents and identity-erases-documents, its input consents), so the rows of
// decision_versions the judge reads lie on other pages, and on decision_versions two page locks and one tuple lock become one page lock and
// four tuple locks (the same reads; every other relation keeps its locks, lock for lock; measured by relation).
//
// The set of owners raised it by one (the bound 36, measured 36), on purpose: the User Hook reads the owner set in force (the newest
// row of z0_owner, a scan of the small table: one relation lock), the read that makes a declaration racing the delete a conflict of it
// (Accounts.handover_disable_race).
//
// The recovery codes of a person with passkeys raised it by one (the bound 37, measured 37), on purpose: the cascade ends the passkey, the last factor, and
// identity.mfa_summary then looks for the codes that end with it. A person with an authenticator had this read before.
//
// The counts hold at max_pred_locks_per_transaction = measuredPredLocks (the gate's server); on another server the test is skipped.
var siReadBound = map[string]int{
	"login":       18,
	"refresh":     20,
	"user delete": 37,
}

// measuredPredLocks is the max_pred_locks_per_transaction the bounds were measured at.
const measuredPredLocks = "1024"

// siReadOf runs request while a SERIALIZABLE transaction is open on pool, and returns the SIRead locks of the database that the request's
// transactions left: by lock type, and in all.
func siReadOf(t *testing.T, pool *pgxpool.Pool, request func()) (total int, by map[string]int) {
	t.Helper()
	ctx := context.Background()
	// held is the SIRead locks of the database now, each as its type and its identity (a lock of a committed transaction is kept under the
	// transaction's name): the locks of other tests' transactions end by themselves, so a count taken twice is not a difference; the set is.
	held := func() map[string]string {
		out := map[string]string{}
		rows, err := pool.Query(ctx, `SELECT locktype, locktype || ' ' || coalesce(relation::text, '') || ' ' || coalesce(page::text, '') || ' ' || coalesce(tuple::text, '') || ' ' || coalesce(virtualtransaction, '') FROM pg_locks
			WHERE mode = 'SIReadLock' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var kind, id string
			if err := rows.Scan(&kind, &id); err != nil {
				t.Fatal(err)
			}
			out[id] = kind
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	settle, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable}) // its end clears the locks of the setup's committed transactions
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settle.Exec(ctx, `SELECT 1`); err != nil {
		t.Fatal(err)
	}
	if err := settle.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	keeper, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = keeper.Rollback(ctx) }()
	if _, err := keeper.Exec(ctx, `SELECT 1`); err != nil { // the snapshot, which makes it overlap what runs next
		t.Fatal(err)
	}
	before := held()
	request()
	by = map[string]int{}
	for id, kind := range held() {
		if _, old := before[id]; !old {
			by[kind]++
			total++
		}
	}
	return total, by
}

func TestASessionsRequestsHoldFewSIReadLocks(t *testing.T) {
	t.Parallel()
	const deletesUsers = `{"key":"test-deletes-users","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`
	cases := map[string]func(t *testing.T, m *Identity, pool *pgxpool.Pool) (request func()){
		"login": func(t *testing.T, m *Identity, _ *pgxpool.Pool) func() {
			signed(t, m, "ann@example.com", goodPassword, true)
			return func() {
				if c, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); c != 200 {
					t.Errorf("the login: %d %s", c, body)
				}
			}
		},
		"refresh": func(t *testing.T, m *Identity, pool *pgxpool.Pool) func() {
			uid := signed(t, m, "ann@example.com", goodPassword, true)
			c := confidential(t, pool)
			rt, _ := seedFamily(t, m, pool, uid, c)
			return func() {
				if st, out := refreshAs(t, m, &c, rt); st != 200 {
					t.Errorf("the refresh: %d %v", st, out)
				}
			}
		},
		"user delete": func(t *testing.T, m *Identity, pool *pgxpool.Pool) func() {
			uid := signed(t, m, "ann@example.com", goodPassword, true)
			for i := range 2 { // two sessions, each with its record and its tokens
				if c, body, _ := post(m, "/auth/login", fmt.Sprintf("192.0.2.%d:1", i+1), cr("ann@example.com", goodPassword)); c != 200 {
					t.Fatalf("the login: %d %s", c, body)
				}
			}
			seedFamily(t, m, pool, uid, confidential(t, pool))                          // a grant and a family of a client
			passkeyOf(t, m, uid, webauthntest.New(webauthntest.ES256, userHandle(uid))) // a passkey, which the cascade deletes with its credential
			return func() {
				err := z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) error { _, e := tx.Delete("user", uid); return e })
				if err != nil {
					t.Errorf("the delete: %v", err)
				}
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, pool, _ := pm(t)
			// the bounds were measured at the gate's max_pred_locks_per_transaction (compose.yaml): PostgreSQL promotes a
			// transaction's locks to coarser ones by that setting, so another server (Z0_TEST_PG) counts differently and proves nothing here
			var perTx string
			if err := pool.QueryRow(context.Background(), `SELECT current_setting('max_pred_locks_per_transaction')`).Scan(&perTx); err != nil {
				t.Fatal(err)
			}
			if perTx != measuredPredLocks {
				t.Skipf("max_pred_locks_per_transaction is %s; the bounds were measured at %s", perTx, measuredPredLocks)
			}
			servedWith(m, rigFor(m, map[string][]func([]Row) []Row{"user": {After(deletesUsers)}}))
			request := setup(t, m, pool)
			n, by := siReadOf(t, pool, request)
			t.Logf("SIREAD %s: %d locks %v", name, n, by)
			bound := siReadBound[name]
			if n > bound {
				t.Errorf("a %s holds %d SIRead locks (%v), above its bound %d: a request that holds more ends in 53200 under load", name, n, by, bound)
			}
			if n*2 < bound {
				t.Errorf("a %s holds %d SIRead locks, half its bound %d or less: lower the bound (it only goes down)", name, n, bound)
			}
		})
	}
}
