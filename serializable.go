// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrContention is what a transaction returns when PostgreSQL kept refusing to serialize the transaction for the whole time it may be
	// run again. PostgreSQL's own error is inside it. When the time ran out inside the first run, the error is also a
	// timeout (the API answers 503 timeout), and still an ErrContention.
	ErrContention = model.ErrContention
	// ErrTimeout is what a run of a transaction is also (with [ErrContention]) when the time ran out inside its first run: the
	// work was slow, not contended, and the API answers 503 timeout, not 409 contention.
	ErrTimeout = model.ErrTimeout
	// ErrOutcomeUnknown is what a transaction returns when the answer to COMMIT was lost, so the transaction may or may not have been
	// written. It is never run again: that could write twice.
	ErrOutcomeUnknown = model.ErrOutcomeUnknown
)

// A TxOption changes how [Do] retries its function. See [RetryFor].
type TxOption struct{ apply func(*postgres.RunOptions) }

// readOnlyTx runs the function as REPEATABLE READ READ ONLY: one snapshot for every read of it, no predicate locks, no abort, and a write in
// it fails in the database. Without it the transaction is SERIALIZABLE.
func readOnlyTx() TxOption { return TxOption{func(o *postgres.RunOptions) { o.ReadOnly = true }} }

// readCommittedTx runs the function at READ COMMITTED, begun so by name whatever the database's default: for a write that reads
// nothing it decides by, such as a blind insert of a fresh key or one conditional statement on a row it names, whose WHERE PostgreSQL checks
// again on the row's latest version. Its caller names the anomaly it rules out and has a test, and a table it writes that a SERIALIZABLE
// transaction must not read by a predicate is fenced by a test. A deadlock (40P01) is run again as at SERIALIZABLE; PostgreSQL gives no 40001
// at this level. It is for a transaction only: a judged write is SERIALIZABLE, so [Do] refuses it, and identity refuses a question
// in such a transaction (a question read at READ COMMITTED could decide a write that a concurrent writer has made stale).
func readCommittedTx() TxOption {
	return TxOption{func(o *postgres.RunOptions) { o.ReadCommitted = true }}
}

// RetryFor is how long a transaction PostgreSQL cannot serialize (40001, 40P01) is run again, counted from its first run (default: the
// budget the context carries, a minute for the writes of the app's start, else 2 s, the time a write of a request gets; a deadlock is
// reported only after deadlock_timeout, 1 s, so a write reached outside the start that must outlast several uses more). The deadline of the
// context cuts it. A time of zero or less is the default.
func RetryFor(d time.Duration) TxOption {
	return TxOption{func(o *postgres.RunOptions) { o.Budget = d }}
}

// serializable runs fn in one transaction of pool the way z0 runs a write that decides by reading across rows (PostgreSQL only): at
// SERIALIZABLE (a write that reads nothing it decides by, or a page that writes nothing, chooses its own level: [readCommittedTx] and [readOnlyTx];
// the module names the anomaly each choice rules out), again from the start after a serialization failure or a deadlock (SQLSTATE 40001, 40P01) with
// a short random pause while [RetryFor] lasts,
// then [ErrContention]; once after a unique or exclusion violation (23505, 23P01), so that the run sees the row the other writer made, and
// then PostgreSQL's own error; and never again when the answer to COMMIT was lost ([ErrOutcomeUnknown]). Whatever fn writes is in the
// transaction. When ctx carries an actor (a request of the app that was authenticated), the transaction sets the setting z0.actor to its id,
// local to the transaction, as core's writes do, for a trigger or a row-level security policy of the app; a context with no actor sets none.
// Every run also sets, local to its transaction, idle_in_transaction_session_timeout (5 s, or [WithIdleInTransactionTimeout]) and
// transaction_timeout (the time left to the deadline of ctx; ten minutes for the app's own background work; none for a context with neither): past the second the server ends the session and the run is
// [ErrTimeout] with [ErrContention] (the API's 503 timeout).
//
// fn can run many times: it must not hash, sleep, send a message or keep a result outside itself that a run again would not reset. For a
// module that writes with its own SQL; a module that writes core's resources does so through [Do], so that a run again leaves the outbox rows once. An attempt is judged by the latest error PostgreSQL gave that is not 25P02, as seen through Exec, Query and QueryRow, whatever fn did with it.
func serializable(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error, opts ...TxOption) error {
	var o postgres.RunOptions
	if a, _ := ctx.Value(appKey{}).(*App); a != nil { // the idle bound the app was given
		if st, ok := a.store.(*postgres.Store); ok {
			o.Idle = st.IdleTimeout
		}
	}
	for _, opt := range opts {
		if opt.apply != nil { // the zero TxOption changes nothing
			opt.apply(&o)
		}
	}
	return postgres.Refusal(postgres.Run(ctx, pool, o, fn))
}

// Only packages in this tree can import platform. Keep the database handles
// off the method sets of Tx and Host, including their pointer types.
func init() {
	platform.SQL = func(tx any) pgx.Tx { return tx.(Tx).raw }
	platform.Pool = func(host any) *pgxpool.Pool { return host.(Host).pool }
	platform.AllowedIn, platform.Serializable = allowedIn, serializable
	platform.ReadOnlyTx, platform.ReadCommittedTx = readOnlyTx, readCommittedTx
	platform.Seal = func(tx any, r, f, id, v string) (string, error) { return tx.(Tx).seal(r, f, id, v) }
	platform.Open = func(tx any, r, f, id, v string) (string, error) { return tx.(Tx).open(r, f, id, v) }
}
