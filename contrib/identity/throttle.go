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
func (m *Module) limits(ctx context.Context) (pair, addr, acct rule) {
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

// throttle limits what a stranger can try. An attempt is two transactions on the primary: a blind INSERT of one row per key,
// committed (no read, a fresh UUID v4 id: nothing to conflict with), and then a read-only count of the rows of each key in the window
// `at >= now() - window` (closed: an attempt exactly one window old still counts). The attempt is admitted iff every count is at most
// the limit; a count that fails refuses (fail closed). The caller verifies a password only after an admission, so at most the limit
// are verified under any interleaving: the k-th row to commit is counted by every count that starts after it, its own included. The
// success of a login writes nothing here and reads nothing here.
type throttle struct{ m *Module }

// countAttempts reads the newest limit+1 rows of a key inside the window, newest first, with the seconds each has left. The window is
// closed: a row exactly one window old still counts.
const countAttempts = `SELECT extract(epoch FROM at + make_interval(secs => $2) - now())::float8
	FROM identity.attempt WHERE key = $1 AND at >= now() - make_interval(secs => $2) ORDER BY at DESC LIMIT $3`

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
	// synchronous_commit is on for these rows: with it off a crash can drop acknowledged attempts and grant the limit again. The
	// set_config rides the INSERT as a cross join, so it costs no round trip.
	err = t.m.serializable(ctx, false, func(tx pgx.Tx) error {
		ids = ids[:0]
		rows, e := tx.Query(ctx, `INSERT INTO identity.attempt (id, key, at)
			SELECT gen_random_uuid(), k, now() FROM unnest($1::text[]) AS k, (SELECT set_config('synchronous_commit', 'on', true)) s RETURNING id::text`, keys)
		if e != nil {
			return e
		}
		ids, e = pgx.CollectRows(rows, pgx.RowTo[string])
		return e
	})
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

// forgive deletes the rows of an attempt that turned out to be a success: a login that proved the password is not a failure to count. A
// failure to delete is logged and leaves the rows, which only counts the success against its owner.
func (t *throttle) forgive(ctx context.Context, ids []string) {
	if len(ids) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if err := t.m.serializable(ctx, false, func(tx pgx.Tx) error {
		_, e := tx.Exec(ctx, `DELETE FROM identity.attempt WHERE id = ANY($1::uuid[])`, ids)
		return e
	}); err != nil {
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

// prune deletes the rows that no window counts any more (the longest is an hour; the wait is two, so a count that began before
// the delete is not shortened). It runs every period until ctx ends, in SERIALIZABLE transactions of at most pruneBatch rows each, with
// a short pause after a full one.
func (t *throttle) prune(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for full := true; full; {
				var n int64
				err := t.m.serializable(ctx, false, func(tx pgx.Tx) error {
					tag, e := tx.Exec(ctx, `DELETE FROM identity.attempt WHERE id IN (SELECT id FROM identity.attempt WHERE at < now() - interval '2 hours' LIMIT $1)`, pruneBatch)
					n = tag.RowsAffected()
					return e
				})
				if err != nil {
					if ctx.Err() == nil {
						slog.Warn("identity: pruning the attempts failed", "error", err)
					}
					break
				}
				if full = n == pruneBatch; full {
					select {
					case <-ctx.Done():
						return
					case <-time.After(prunePause):
					}
				}
			}
		}
	}
}

// addr is the address key of a request: the client address, an IPv4 as is, an IPv6 cut to its /64 (a host owns a whole /64, so
// one address per request would be no limit). It is RemoteAddr, or, when that is one of the trusted proxies, the first address of
// X-Forwarded-For from the right that is not a proxy. A header that cannot be read is ignored: RemoteAddr stays.
func (m *Module) addr(r *http.Request) string {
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
