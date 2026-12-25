// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The limits of a password route: a pair (email, address) identity.throttle.attempts within identity.throttle.window (5 in 15 minutes), an
// address ten times that, an account twenty times that within an hour. A successful login is not counted: it takes its own rows back.
func (m *Identity) limits(ctx context.Context) (pair, addr, acct rule) {
	n, w := int(m.thrSet.attempts.Get(ctx)), m.thrSet.window.Get(ctx)
	return rule{n, w}, rule{10 * n, w}, rule{20 * n, time.Hour}
}

type rule struct {
	n      int
	window time.Duration
}

// keyed is a rule applied to one key.
type keyed struct {
	key string
	rule
}

// throttle limits what a stranger can try. An attempt is two steps on the primary: a blind INSERT of one row per key, one statement at
// READ COMMITTED, committed (no read, a fresh UUID v4 id: nothing to conflict with, [throttle.insertAttempts]), and then a read-only count of the rows of each key in the window
// `at >= now() - window` (closed: an attempt exactly one window old still counts). The attempt is admitted iff every count is at most
// the limit; a count that fails refuses (fail closed). The caller verifies a password only after an admission, so at most the limit
// are verified under any interleaving: the k-th row to commit is counted by every count that starts after it, its own included. A
// success takes back only the rows its own attempt inserted, by their ids, after its verification ([throttle.forgive]); a failure never
// takes a row back, so at most the limit of attempts that no forgive took back are admitted.
// Law: Throttle.unforgiven_at_most_L
type throttle struct{ m *Identity }

// countAttempts reads the newest limit+1 rows of a key inside the window, newest first, with the seconds each has left. The window is
// closed: a row exactly one window old still counts.
const countAttempts = `SELECT extract(epoch FROM at + make_interval(secs => $2) - now())::float8
	FROM attempt WHERE key = $1 AND at >= now() - make_interval(secs => $2) ORDER BY at DESC LIMIT $3`

// pass reports whether the attempt on the keys is admitted. When it is not, retry says when the first of the full keys admits
// again. An error means no decision: the caller must refuse.
func (t *throttle) pass(ctx context.Context, ks ...keyed) (ok bool, retry time.Duration, err error) {
	ok, retry, _, err = t.passIDs(ctx, ks...)
	return ok, retry, err
}

// passIDs is pass that also returns the ids of the rows it wrote, for [throttle.forgive].
func (t *throttle) passIDs(ctx context.Context, ks ...keyed) (ok bool, retry time.Duration, ids []string, err error) {
	keys := make([]string, len(ks))
	for i, k := range ks {
		keys[i] = k.key
	}
	ids, err = t.insertAttempts(ctx, keys) // it returns after the COMMIT: the count below begins after the insert is committed
	if err != nil {
		return false, 0, nil, err
	}
	ok = true
	err = t.m.serializable(ctx, true, func(tx pgx.Tx) error {
		ok, retry = true, 0
		for _, k := range ks {
			rows, e := tx.Query(ctx, countAttempts, k.key, k.window.Seconds(), k.n+1)
			if e != nil {
				return e
			}
			var n int
			var left float64
			for rows.Next() {
				if e := rows.Scan(&left); e != nil {
					return e
				}
				n++
			}
			if e := rows.Err(); e != nil {
				return e
			}
			if n > k.n { // the oldest of the k.n+1 newest rows leaves the window: then the key admits again
				ok = false
				retry = max(retry, time.Duration(left*float64(time.Second)), time.Second)
			}
		}
		return nil
	})
	if err != nil {
		return false, 0, nil, err
	}
	return ok, retry, ids, nil
}

// The three writes of the table attempt, the only statements that touch it (TestOnlyTheThrottleNamesTheAttempts): each runs alone in a transaction
// of its own at READ COMMITTED, named explicitly as z0_outbox's claim does (Store.ReadCommitted): a pool's implicit transaction would take the
// database's default_transaction_isolation, and on a database whose default is serializable the write would be SERIALIZABLE again with no retry.
// The insert reads nothing, so no read-then-write anomaly exists to rule out (there is no SSI pivot, no 40001), and the two deletes (forgive,
// prune) read only the rows they delete. No SERIALIZABLE transaction reads attempt (TestNoSerializableTransactionReadsTheAttempts; core refuses a
// Reader's, a Hook's, a Do's and a rule's read of a Private table), and the count is REPEATABLE READ READ ONLY, which takes no predicate locks:
// the table is fenced from SERIALIZABLE the way z0_outbox is. A flood of these writes aborted unrelated SERIALIZABLE writes as pivots (SQLSTATE
// 40001, measured 1,131 in 36 runs, 5 failed) while any long transaction was open. Each function holds its own constant statement and is in
// txonly's allowedFuncs by name, so no other write can borrow the level. A lost answer is an error, and every caller
// refuses on an error.
const (
	// insertAttemptsSQL: one row per key ($1). synchronous_commit is on for these rows: with it off a crash can drop acknowledged attempts and
	// grant the limit again. The set_config rides the INSERT as a cross join (its LOCAL effect lasts to the commit of the transaction, so the
	// COMMIT is synchronous).
	insertAttemptsSQL = `INSERT INTO attempt (id, key, at)
		SELECT gen_random_uuid(), k, now() FROM unnest($1::text[]) AS k, (SELECT set_config('synchronous_commit', 'on', true)) s RETURNING id::text`
	forgiveAttemptsSQL = `DELETE FROM attempt WHERE id = ANY($1::uuid[])`
	pruneAttemptsSQL   = `DELETE FROM attempt WHERE at < now() - make_interval(secs => $1)`
)

// attemptTx is the level of the three writes: READ COMMITTED, said in the BEGIN itself.
var attemptTx = pgx.TxOptions{IsoLevel: pgx.ReadCommitted, BeginQuery: "BEGIN ISOLATION LEVEL READ COMMITTED"}

// insertAttempts writes one row per key and returns their ids, after the COMMIT answered.
func (t *throttle) insertAttempts(ctx context.Context, keys []string) (ids []string, err error) {
	err = pgx.BeginTxFunc(ctx, t.m.pool, attemptTx, func(tx pgx.Tx) error {
		rows, e := tx.Query(ctx, insertAttemptsSQL, keys)
		if e != nil {
			return e
		}
		ids, e = pgx.CollectRows(rows, pgx.RowTo[string])
		return e
	})
	return ids, err
}

// forgiveAttempts deletes the rows of the ids.
func (t *throttle) forgiveAttempts(ctx context.Context, ids []string) error {
	return pgx.BeginTxFunc(ctx, t.m.pool, attemptTx, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, forgiveAttemptsSQL, ids)
		return e
	})
}

// kept is how long a row is kept: the longer of two hours and the period in force (identity.throttle.window, up to a day) plus an hour. The windows of
// the other rules are an hour at most, and the hour on top is for a count that began before the delete.
func (t *throttle) kept(ctx context.Context) time.Duration {
	return max(2*time.Hour, t.m.thrSet.window.Get(ctx)+time.Hour)
}

// pruneAttempts deletes the rows no window counts any more ([throttle.kept]), and none before an app has started: its settings say the period in
// force, and without them a day would be taken for the default.
func (t *throttle) pruneAttempts(ctx context.Context) error {
	app := t.m.app.Load()
	if app == nil {
		return nil
	}
	kept := t.kept(*app).Seconds()
	return pgx.BeginTxFunc(ctx, t.m.pool, attemptTx, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, pruneAttemptsSQL, kept)
		return e
	})
}

// forgive deletes the rows of an attempt that turned out to be a success: a login that proved the password is not a failure to count. A
// failure to delete is logged and leaves the rows, which only counts the success against its owner.
func (t *throttle) forgive(ctx context.Context, ids []string) {
	if len(ids) == 0 {
		return
	}
	// READ COMMITTED, one statement: the rows are this attempt's own (ids it just inserted) and nothing reads them to decide a write, so no
	// read-then-write anomaly exists; a prune that deletes one of them first leaves this statement nothing to do.
	if err := t.forgiveAttempts(context.WithoutCancel(ctx), ids); err != nil {
		slog.Warn("identity: a successful login's attempts were not taken back", "error", err)
	}
}

// attempt is what a password route calls: the pair and the address first; the account key only for an attempt that passed them, so
// a stranger who is already refused cannot spend the account's budget (which would stop its owner's password).
func (t *throttle) attempt(ctx context.Context, kind, emailKey, addr string, account bool) (ok bool, retry time.Duration, ids []string, err error) {
	pairLimit, addrLimit, acctLimit := t.m.limits(ctx)
	ok, retry, ids, err = t.passIDs(ctx, keyed{keyOf(kind, "pair", emailKey, addr), pairLimit}, keyed{keyOf(kind, "addr", addr), addrLimit})
	if err != nil || !ok || !account {
		return ok, retry, ids, err
	}
	var more []string
	ok, retry, more, err = t.passIDs(ctx, keyed{keyOf(kind, "acct", emailKey), acctLimit})
	return ok, retry, append(ids, more...), err
}

// keyOf is a fixed-size key whatever the client sent: the hash of the parts, so a long or odd email cannot grow the index.
func keyOf(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:])
}

// prune deletes the rows that no window counts any more ([throttle.kept]). It runs every period until ctx ends, one statement at READ COMMITTED each time: it deletes only rows no
// count looks at and no SERIALIZABLE transaction reads, so there is no read-then-write anomaly to rule out, and a 40P01 against another
// replica's prune is logged and the next tick runs it again.
func (t *throttle) prune(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			err := t.pruneAttempts(ctx)
			if err != nil && ctx.Err() == nil {
				slog.Warn("identity: pruning the attempts failed", "error", err)
			}
		}
	}
}

// addr is the address key of a request: the client address, an IPv4 as is, an IPv6 cut to its /64 (a host owns a whole /64, so
// one address per request would be no limit). It is RemoteAddr, or, when that is one of the trusted proxies, the first address of
// X-Forwarded-For from the right that is not a proxy. A header that cannot be read is ignored: RemoteAddr stays.
func (m *Identity) addr(r *http.Request) string {
	ip, err := netip.ParseAddrPort(r.RemoteAddr)
	a := ip.Addr().Unmap()
	if err != nil {
		if a, err = netip.ParseAddr(r.RemoteAddr); err != nil {
			return "unknown"
		}
		a = a.Unmap()
	}
	trusted := func(a netip.Addr) bool {
		for _, p := range m.cfg.TrustedProxies {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	if trusted(a) {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(hops) - 1; i >= 0; i-- {
			h, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break
			}
			if h = h.Unmap(); !trusted(h) {
				a = h
				break
			}
		}
	}
	if a.Is6() {
		return netip.PrefixFrom(a.WithZone(""), 64).Masked().String()
	}
	return a.String()
}
