// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// registrationSettings are the switches and the bounds of the two ways a client makes itself known: a dynamic registration (RFC 7591) and a Client
// ID Metadata Document. Both are off by default: an operator who turns one on has chosen to let a stranger's software ask for a consent.
type registrationSettings struct {
	dcr, cimd                   *z0.Setting[bool]
	dcrRate, dcrMax, cimdRate   *z0.Setting[int]
	cimdMaxDocs, cimdPerIP      *z0.Setting[int]
	cimdReserved, dcrPerIP      *z0.Setting[int]
	dcrUnused, cimdMin, cimdMax *z0.Setting[time.Duration]
	cimdStaleTTL                *z0.Setting[time.Duration]
}

func newRegistrationSettings() registrationSettings {
	return registrationSettings{
		dcr:          on("identity.registration.enabled", "Careful: on, programs that nobody here knows can add themselves to the applications people may connect, when the access rules let them too. Each person is still asked before such a program gets anything. AI assistants often connect in this way. Off: no program can add itself.", false),
		cimd:         on("identity.client_metadata.enabled", "Careful: on, any program can ask people to connect it by giving a web address that describes it, and this server fetches that address. Each person is still asked before such a program gets anything. Off: such a program is unknown here.", false),
		dcrRate:      num("identity.registration.rate", "How many programs may add themselves from one network address within the counting period before it has to wait. Higher: a stranger can fill the list faster.", 10, 1, 10000),
		dcrMax:       num("identity.registration.max_clients", "How many programs that added themselves are kept. When the list is full, a new one takes the place of the oldest that nobody agreed to; when people agreed to every one, a new program is refused.", 10000, 1, 10000000),
		cimdRate:     num("identity.client_metadata.fetch_rate", "How many descriptions of programs one network address may make this server fetch within the counting period before it has to wait. Higher: a stranger can make the server fetch more.", 30, 1, 10000),
		cimdMaxDocs:  num("identity.client_metadata.max_documents", "How many descriptions of programs are kept. When the store is full, a new one takes the place of the one fetched longest ago that nobody agreed to; when people agreed to every one, a new program is refused.", 10000, 1, 10000000),
		cimdPerIP:    num("identity.client_metadata.max_per_ip", "How many descriptions of programs one network address may have here. At the limit a new one takes the place of its own oldest that nobody agreed to. Higher: one stranger can take more of the store.", 100, 1, 10000000),
		cimdReserved: num("identity.client_metadata.reserved_slots", "The server fetches at most 8 descriptions of programs at the same time; this many of the 8 are kept for programs it knows already. Higher: known programs keep working while strangers send many new ones; a new program is told to try again more often.", 2, 1, 7),
		dcrPerIP:     num("identity.registration.max_per_ip", "How many programs that added themselves one network address may have here. At the limit a new one takes the place of its own oldest that nobody agreed to. Higher: one stranger can take more of the list.", 100, 1, 10000000),
		dcrUnused:    dur("identity.registration.unused_ttl", "How long a program that added itself is kept while nobody agrees to it. After that it is removed, and has to add itself again.", 7*day, time.Hour, 365*day),
		cimdMin:      dur("identity.client_metadata.min_ttl", "The shortest time a description of a program is used before the server fetches it again, whatever the site it comes from says. Shorter: a change is seen sooner, and the server fetches more often.", 5*time.Minute, 10*time.Second, time.Hour),
		cimdStaleTTL: dur("identity.client_metadata.stale_ttl", "How much longer an old description of a program is used when the limits of this server do not let it fetch a new one. Longer: known programs keep working through a flood of requests, and a change is seen later. It never outlasts the longest time a description is used.", time.Hour, time.Minute, day),
		cimdMax:      dur("identity.client_metadata.max_ttl", "The longest time a description of a program is used, whatever the site it comes from says, also while that site does not answer. Longer: a program keeps working while its site is down, and a change is seen later.", day, time.Minute, 7*day),
	}
}

func (s registrationSettings) all() []z0.AnySetting {
	return []z0.AnySetting{s.dcr, s.cimd, s.dcrRate, s.dcrMax, s.cimdRate, s.cimdMaxDocs, s.cimdPerIP, s.cimdReserved, s.dcrPerIP, s.dcrUnused, s.cimdMin, s.cimdMax, s.cimdStaleTTL}
}

func (m *Identity) cimdOn(ctx context.Context) bool { return m.reg.cimd.Get(ctx) }

// isClientURL says id is read as a Client Identifier URL (CIMD 3). A generated client id never starts this way (CIMD 9.1), and no other
// spelling (HTTPS://, a space first) is one: it is looked up as an id and is unknown.
func isClientURL(id string) bool { return strings.HasPrefix(id, "https://") }

// ownIdentifier says id is an identifier of this server (CIMD 10.1): its issuer, its resource, or an audience, with or without a final slash.
func (m *Identity) ownIdentifier(id string) bool {
	own := append([]string{m.cfg.Issuer}, m.audiences()...) // the audiences are the resource and its /mcp
	return slices.ContainsFunc(own, func(o string) bool { return o != "" && strings.TrimSuffix(o, "/") == strings.TrimSuffix(id, "/") })
}

// client reads the client with this id: a row of oauth_clients, or, for a Client Identifier URL, the cached document (never the network: the
// fetch is refreshClient, which the two entries /authorize and /token call BEFORE, outside any transaction).
func (m *Identity) client(ctx context.Context, q queryer, id string) (client, bool, error) {
	if !isClientURL(id) {
		return readClient(ctx, q, id)
	}
	if !m.cimdOn(ctx) {
		return client{}, false, nil
	}
	c := client{id: id, ceiling: string(z0.KindAgent), method: authNone, pkce: true, source: sourceCIMD}
	var redirects, postLogout []byte
	var scopes string
	err := q.QueryRow(ctx, `SELECT name, redirect_uris, scopes, post_logout_redirect_uris FROM client_metadata WHERE url = $1 AND stale_until > now() AND deleted_at IS NULL`, id).Scan(&c.name, &redirects, &scopes, &postLogout)
	if errors.Is(err, pgx.ErrNoRows) {
		return client{}, false, nil
	}
	if err != nil {
		return client{}, false, err
	}
	if err := json.Unmarshal(redirects, &c.redirects); err != nil {
		return client{}, false, nil
	}
	if json.Unmarshal(postLogout, &c.postLogout) != nil {
		c.postLogout = nil
	}
	c.scopes = strings.Fields(scopes)
	return c, true, nil
}

// transient and the like make the errors of refreshClient: a *fetchError that is terminal means the client is unknown (invalid_client, a page at
// /authorize), a transient one that the answer is not known now (503, a page that says try again), any other error is the database's.
func transientErr(why string) error { return &fetchError{transient: true, why: why} }

// refreshClient makes sure the cache holds a fresh document for id when id is a Client Identifier URL: the one place of the provider that
// fetches. Not in a transaction. It returns nil when a document usable now is cached (fresh, or stale inside max_ttl when the server of the
// document cannot be reached, or our own limits forbid a fetch: CIMD 6.1 asks that a transient failure does not discard the cache, and serving what
// was valid grants nothing new and is bounded by stale_until, whereas an error for every client of a document would be a cheap attack).
func (m *Identity) refreshClient(ctx context.Context, r *http.Request, id string) error {
	if !isClientURL(id) {
		return nil
	}
	if !m.cimdOn(ctx) {
		return terminal("client metadata documents are not enabled")
	}
	if err := checkClientURL(id, m.fetch.port); err != nil {
		return err
	}
	if m.ownIdentifier(id) {
		return terminal("a client identifier is not an identifier of this server")
	}
	var fresh, usable, inBound, failing, backoff bool
	// only the live row of the address is cache: an evicted one (deleted_at) is not, so with none the document is fetched again (an evicted row stays as
	// the record of the last accepted redirects)
	switch err := m.pool.QueryRow(ctx, `SELECT expires_at > now(), stale_until > now(), expires_at + make_interval(secs => $2) > now(), failed_at IS NOT NULL,
		coalesce(failed_at + make_interval(secs => $3) > now(), false) FROM client_metadata WHERE url = $1 AND deleted_at IS NULL`,
		id, m.reg.cimdStaleTTL.Get(ctx).Seconds(), m.reg.cimdMin.Get(ctx).Seconds()).Scan(&fresh, &usable, &inBound, &failing, &backoff); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return err
	case fresh, usable && backoff: // a document whose fetch failed a moment ago is not fetched again before min_ttl: the cached one stands in (a negative cache)
		return nil
	}
	// the limits: what a stranger can make the server fetch is bounded per address and in rows. The key is the requester's address alone: a key of the
	// document address would be charged by every requester, a throttled one too, and so let a stranger use up the budget of another client's document
	// (a throttle writes its attempt on every key it is given). The refresh of a document that is usable (cached, inside stale_until) has its own key and
	// its own reserved slots, which a fetch of a new document never uses or charges: a stranger who fetches new documents, however many, cannot keep a
	// cached client from being refreshed. When a limit of ours still forbids the refresh, the cached document is served as the last resort (what was valid,
	// grants nothing new, a fetch that does not happen cannot be an SSRF) but only until stale_until and stale_ttl past its expiry, and each time it is
	// logged. A document that was dropped (invalid, another client_id) or is past stale_until is not usable, and a no-store one is never kept past its lifetime.
	// ponytail: many addresses may each fetch one document address in a window; a negative cache per document if a document server asks for it.
	refresh := usable && !failing
	who := keyOf("cimd", m.addr(r))
	if refresh {
		who = keyOf("cimd-refresh", m.addr(r))
	}
	n, w := int(m.reg.cimdRate.Get(ctx)), m.thrSet.window.Get(ctx)
	ok, _, err := m.thr.pass(ctx, keyed{who, rule{n, w}})
	if err != nil {
		return err
	}
	if !ok {
		return m.staleForOurLimit(id, usable && inBound, "rate", transientErr("too many fetches"))
	}
	if !refresh { // a new document may use only the slots that are not reserved; the count is exact (add, then check)
		if m.cimdNew.Add(1) > int64(cap(m.cimdSlots)-int(m.reg.cimdReserved.Get(ctx))) {
			m.cimdNew.Add(-1)
			return m.staleForOurLimit(id, usable && inBound, "slots", transientErr("too many fetches are running"))
		}
		defer m.cimdNew.Add(-1)
	}
	select { // the slots come before the count, so the rows a burst of requests adds past the limit are at most the slots
	case m.cimdSlots <- struct{}{}:
		defer func() { <-m.cimdSlots }()
	default:
		return m.staleForOurLimit(id, usable && inBound, "slots", transientErr("too many fetches are running"))
	}
	if !usable {
		if err := m.makeRoom(ctx, who); err != nil {
			return err
		}
	}
	body, cd, err := m.fetch.get(ctx, id)
	if err != nil {
		if isTransient(err) {
			return m.staleOr(ctx, id, usable, err)
		}
		return m.dropDocument(ctx, id, err, false)
	}
	var doc map[string]any
	if json.Unmarshal(body, &doc) != nil || doc == nil {
		return m.dropDocument(ctx, id, terminal("the document is not a JSON object"), false)
	}
	if cid, _ := doc["client_id"].(string); cid != id { // CIMD 4: by simple string comparison; a terminal failure that ends the client's refresh tokens (CIMD 6.1)
		return m.dropDocument(ctx, id, terminal("the client_id of the document is not the address it was fetched from"), true)
	}
	rm, merr := m.checkMeta(doc, true)
	if merr != nil {
		return m.dropDocument(ctx, id, terminal("%s", merr.desc), false)
	}
	lo, hi := m.reg.cimdMin.Get(ctx), m.reg.cimdMax.Get(ctx)
	ttl := lo
	if cd.hasAge && !cd.noStore {
		ttl = min(max(cd.maxAge, lo), hi)
	}
	stale := hi
	if cd.noStore { // a document served with no-store is never used past its lifetime, whatever the server does
		stale = ttl
	}
	rj, _ := json.Marshal(rm.redirects)
	scopes := strings.Join(rm.scopes, " ")
	// where a logout may return (post_logout_redirect_uris), or is told, is no part of what a consent was given to: a change revokes nothing
	changed := func(tx pgx.Tx) (bool, error) { // what the client may do changed: the consents were given to another document
		var oldRedirects []byte
		var oldScopes string
		// the last accepted document is the newest row of the address, deleted or not: the live one, else the one evicted last (a row is made only
		// while the address has no live one, so the one deleted last is the newest)
		switch err := tx.QueryRow(ctx, `SELECT redirect_uris, scopes FROM client_metadata WHERE url = $1 ORDER BY deleted_at DESC NULLS FIRST LIMIT 1`, id).Scan(&oldRedirects, &oldScopes); {
		case errors.Is(err, pgx.ErrNoRows):
			return false, nil
		case err != nil:
			return false, err
		}
		return !sameJSON(oldRedirects, rj) || oldScopes != scopes, nil
	}
	return m.storeDocument(context.WithValue(ctx, requesterKey{}, who), id, changed, func(tx z0.Tx) error {
		// the row of the address is written through core as the module, in the transaction of the comparison and of any revocation: with no live row
		// (a new address, or one evicted: a deleted row never comes back, it stays as the record of what was last accepted until retention erases it) a
		// create of a new row, whose requester the Hook sets; a live one is an update (a PUT: failed_at goes, requester stays)
		row, now, err := docOf(tx, id)
		if err != nil {
			return err
		}
		rec := map[string]any{"url": id, "name": rm.name, "redirect_uris": anyList(rm.redirects), "post_logout_redirect_uris": anyList(rm.postLogout), "scopes": scopes,
			"fetched_at": rfc3339(now), "expires_at": rfc3339(now.Add(ttl)), "stale_until": rfc3339(now.Add(stale)), "failed_at": nil, "backchannel_logout_uri": orNull(rm.logoutURI)}
		if row == "" {
			_, err = tx.Create("client_metadata", rec)
		} else {
			_, err = tx.Update("client_metadata", row, rec)
		}
		return err
	})
}

// docOf reads, in tx, the live row of the document id ("" for none) and the database's clock, which every instant the handler writes into the row is
// counted from: expires_at, stale_until and failed_at are compared with now(), and one clock orders them.
func docOf(tx z0.Tx, id string) (row string, now time.Time, err error) {
	err = tx.SQL().QueryRow(tx.Context(), `SELECT now(), coalesce((SELECT id::text FROM client_metadata WHERE url = $1 AND deleted_at IS NULL), '')`, id).Scan(&now, &row)
	return row, now, err
}

// patchLive patches, in tx, the live row of the document id with what patch makes of the database's clock (a failure, a document gone bad); with no
// live row it writes nothing.
func patchLive(tx z0.Tx, id string, patch func(now time.Time) map[string]any) error {
	row, now, err := docOf(tx, id)
	if err != nil || row == "" {
		return err
	}
	_, err = tx.Patch("client_metadata", row, patch(now))
	return err
}

// rfc3339 is an instant of the database's clock as a Time member of a record.
func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// anyList is a list of strings as a JSON member of a record, never null.
func anyList(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

// makeRoom makes room for a document that is not cached, or refuses (a transient failure: the answer is not known now). Rows past their use are no part
// of the count, but they are not left to pile up between two prunes: at the limit the ones no consent stands on are erased (deadDocuments), so the table
// holds at most max_documents rows that are not deleted plus the dead ones a consent stands on, beside the rows a person evicted. At the limit of LIVE
// rows, or of the rows one requester made, the document fetched longest ago that no live grant and no live token stands on is dropped (a cache entry: its
// client fetches it again at its next request; fetched_at stands for the last use, because a document in use is fetched again whenever it expires), so a
// stranger who fills the table cannot keep a new client out; a row a consent stands on is never dropped. Only when every row has a consent is the new
// document refused. Each drop and each prune is an erase at once (a DELETE, the module's own: the erase is claimed by its handler, metadataOnly), never
// a soft delete that waits for retention: the bounds count the rows that are not deleted, so a deleted row left for retention would let a stranger who
// cycles fetches grow the table without bound.
// ponytail: a requester is its /64 or IPv4 address, so an owner of a /48 holds 65536 of them: the drop of the oldest row, not the per-address limit, is what
// keeps the table open to others.
func (m *Identity) makeRoom(ctx context.Context, who string) error {
	limit, perAddr := int(m.reg.cimdMaxDocs.Get(ctx)), int(m.reg.cimdPerIP.Get(ctx))
	var live, all, mine int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE stale_until > now()), count(*), count(*) FILTER (WHERE stale_until > now() AND requester = $1)
		FROM client_metadata WHERE deleted_at IS NULL`, who).Scan(&live, &all, &mine); err != nil {
		return err
	}
	if all >= limit && all > live {
		if _, err := m.pruneRows(ctx, deadDocuments); err != nil {
			return err
		}
	}
	for _, drop := range []struct {
		full bool
		of   string // the requester whose row goes, "" for any
	}{{mine >= perAddr, who}, {live >= limit, ""}} {
		if !drop.full {
			continue
		}
		var dropped int64
		if err := m.serializable(ctx, false, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, oldestDocument, drop.of)
			dropped = tag.RowsAffected()
			return err
		}); err != nil {
			return err
		}
		if dropped == 0 {
			return transientErr("the server keeps as many documents as it may, and each has a consent")
		}
		if drop.of != "" {
			live-- // a row of this requester that went was a live row of the table too
		}
	}
	return nil
}

// staleForOurLimit is nil when the cached document may be served although a limit of ours forbids the fetch (usable and inside stale_ttl), and logs
// the serve: a flood of them is how an operator sees an attack on the limits.
func (m *Identity) staleForOurLimit(id string, ok bool, limit string, err error) error {
	if !ok {
		return err
	}
	slog.Warn("identity: a client metadata document is served stale because a limit forbids fetching it", "client_id", id, "limit", limit)
	return nil
}

// staleOr is nil when a cached document is still usable, else err: only a real failure of the document server (the network, a time limit, a 5xx) is
// answered with the stale document. The failure is written (failed_at): until min_ttl has passed the document is not fetched again, and it no longer
// uses the reserved slots and the refresh budget.
func (m *Identity) staleOr(ctx context.Context, id string, usable bool, err error) error {
	if !usable {
		return err
	}
	return z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		return patchLive(tx, id, func(now time.Time) map[string]any { return map[string]any{"failed_at": rfc3339(now)} })
	})
}

// dropDocument ends the use of what the cache holds for id after a terminal failure (a document that is invalid is not cached, and one that was
// valid is no longer served) and returns the failure; with revoke it also withdraws every grant and token of the client (CIMD 6.1: a mismatch).
// The row stays, no longer served, as the record of the last accepted redirect addresses and scopes: the grants stand on them, and the document
// that returns is compared with them like any refetch (a client whose document went bad and came back changed does not keep its consents). The
// prune erases such a row only when the client holds no live grant or token.
func (m *Identity) dropDocument(ctx context.Context, id string, failure error, revoke bool) error {
	if err := m.storeDocument(ctx, id, func(pgx.Tx) (bool, error) { return revoke, nil }, func(tx z0.Tx) error {
		return patchLive(tx, id, func(now time.Time) map[string]any {
			return map[string]any{"expires_at": rfc3339(now), "stale_until": rfc3339(now)}
		})
	}); err != nil {
		return err
	}
	return failure
}

// deadDocuments erases the client metadata rows past their use that no grant and no live token stands on: the cache's garbage, removed at once by the
// prune and by a full cache (makeRoom). An evicted row (a person's delete, through core) is not garbage: it is the record of what was last accepted, and
// stays until core's retention erases it (erase_after@client_metadata, while no live grant stands on it: identity-erases-documents).
// A chunk of pruneRows: at most $1 rows.
const deadDocuments = `DELETE FROM client_metadata WHERE ctid = ANY (ARRAY (SELECT c.ctid FROM client_metadata c WHERE c.deleted_at IS NULL AND c.stale_until <= now()
	AND NOT EXISTS (SELECT 1 FROM public.oauth_grants g WHERE g.client_id = c.url AND g.revoked_at IS NULL AND g.deleted_at IS NULL)
	AND NOT EXISTS (SELECT 1 FROM token t WHERE t.client_id = c.url AND t.deleted_at IS NULL AND t.expires_at > now()) LIMIT $1))`

// oldestDocument erases the live document fetched longest ago (of the requester $1 when it is not empty) that no live grant and no live token stands on,
// by its id: the evicted rows of the same address stay.
const oldestDocument = `DELETE FROM client_metadata WHERE id = (SELECT c.id FROM client_metadata c WHERE c.stale_until > now() AND c.deleted_at IS NULL AND ($1 = '' OR c.requester = $1)
	AND NOT EXISTS (SELECT 1 FROM public.oauth_grants g WHERE g.client_id = c.url AND g.revoked_at IS NULL AND g.deleted_at IS NULL)
	AND NOT EXISTS (SELECT 1 FROM token t WHERE t.client_id = c.url AND t.deleted_at IS NULL AND t.expires_at > now())
	ORDER BY c.fetched_at LIMIT 1 FOR UPDATE SKIP LOCKED)`

// storeDocument runs, as the handler itself (z0.AsHandler), the change of a client's cache row: changed says whether the consents given to the
// client end. The first transaction (SERIALIZABLE, ONE z0.Do) raises the client's mark (raiseMark), so every grant of it is dead for every reader
// (grantStale) from its commit on, revokes every token that carries its client_id, and store writes the row through core; it ends no grant. A
// refusal of the rows of the cache row's write, or a cache row they hide, is an ERROR (it matches z0.ErrForbidden or z0.ErrNotFound) and is logged:
// nothing is written, the mark is not raised, and the grants and their tokens are still live. After its commit the grants at or below the mark are
// ended a chunk at a time (endMarked).
// Law: ClientMark.marked_needs_new_consent
// The controls, the tokens left to the chunks and a reader that does not read the mark: ClientMark.tokens_by_chunk_live, ClientMark.unread_mark_keeps_code.
func (m *Identity) storeDocument(ctx context.Context, id string, changed func(pgx.Tx) (bool, error), store func(z0.Tx) error) error {
	var marked bool
	err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		revoke, err := changed(tx.SQL())
		if marked = revoke; err != nil {
			return err
		}
		if revoke {
			if _, err = tx.SQL().Exec(ctx, raiseMark, id); err != nil {
				return err
			}
			// a document client has no row for an edge to cascade from: every token that carries its client_id ends here, a code a grant did not carry too
			// Law: ClientMark.old_tokens_ended
			if _, err = tx.SQL().Exec(ctx, `UPDATE token SET `+endStamp+` WHERE client_id = $1 AND deleted_at IS NULL`, id); err != nil {
				return err
			}
		}
		return store(tx)
	}, z0.RetryFor(startupBudget)) // the revocation of many tokens takes seconds on a loaded machine, and core's 2 s lets one clash end it: a bound, not a wait
	switch {
	case errors.Is(err, z0.ErrNotFound): // z0 logs a refusal; a row that hides the cache row the transaction writes from the module is told here
		slog.Error("identity: the rows hide from the module the client's cache row (client_metadata), so nothing was written", "module", handlerName, "client_id", id, "error", err) //mutant:equivalent drop-call a log line only: the fetch fails with the same wrapped error either way, which its endpoint logs
		fallthrough
	case errors.Is(err, z0.ErrForbidden):
		return fmt.Errorf("identity: the client's document was NOT stored, and its consents, if it changed, were NOT ended: they and their tokens are still live: %w", err)
	case err == nil && marked:
		if _, e := m.endMarked(ctx, id); e != nil {
			slog.Error("identity: the pass that ends the grants of a client whose document changed stopped; the grants left are refused by every reader and the hourly prune resumes it",
				"module", handlerName, "resource", "oauth_grant", "client_id", id, "error", e)
		}
	}
	return err
}

// raiseMark raises the mark of the client $1 to the greatest of the mark it had, the database's now() and the latest stamp of a grant of the client
// plus a microsecond, the aggregate read in the raising transaction: a grant stamped by an instance whose clock leads the database's is at or below
// the mark too (the floor). It never lowers it. The cost of the floor: when a leading clock stamped a grant, the mark is ahead of now(), and every
// consent to the client is refused (errAtMark) until the clocks pass it (liveness only, bounded by the clock skew).
// Law: ClientMark.mark_step
// The control, the mark with no floor: ClientMark.mark_without_floor_keeps.
const raiseMark = `INSERT INTO identity.client_marks AS m (client_id, consents_after)
	SELECT $1, greatest(now(), max(g.updated_at) + interval '1 microsecond') FROM oauth_grants g WHERE g.client_id = $1
	ON CONFLICT (client_id) DO UPDATE SET consents_after = greatest(m.consents_after, EXCLUDED.consents_after)`

// markedGrants picks the live grants at or below the mark of their client: the pass after a document's change (endMarked, the client named by $1)
// and its resume by the prune (resumeMarked, which reads the clients with no parameter and runs endMarked for each) end them. It is a step of its own, never a disjunct of grantsToPrune.
// Law: ClientMark.pick_steady
const markedGrants = `revoked_at IS NULL AND updated_at <= identity.client_mark(oauth_grants.client_id)`

// deadMarks deletes the marks that judge no grant: past (consents_after < now()), with no grant of the client that is not ended at or below it. Its
// tokens were ended by the raise and a later grant is above it, so no reader's answer changes; a consent stamped at or below it is refused while it
// stands, so none adds a live grant under it, and the transaction (SERIALIZABLE, pruneRows) reads the grants a racing consent writes. Without it a
// stranger who cycles documents of their own (fetched, changed, evicted) would grow the table by one mark each time. A chunk of pruneRows: at most $1.
// Law: ClientMark.marked_needs_new_consent
const deadMarks = `DELETE FROM identity.client_marks WHERE ctid = ANY (ARRAY (SELECT k.ctid FROM identity.client_marks k WHERE k.consents_after < now()
	AND NOT EXISTS (SELECT 1 FROM public.oauth_grants g WHERE g.client_id = k.client_id AND g.revoked_at IS NULL AND g.deleted_at IS NULL
	  AND g.updated_at <= k.consents_after) LIMIT $1))`

// endMarked runs the pass that ends the grants of the client id at or below its mark, a chunk at a time, each chunk its own transaction (pruneLive:
// the engine's set delete as the module, the cascade to the tokens of each), and returns how many. A chunk the rows refuse (or a grant they hide) stops
// the pass with its error: the grants left are dead for every reader (grantStale) and off the account page, and the hourly prune resumes the pass.
// Law: ClientMark.chunk_pick
func (m *Identity) endMarked(ctx context.Context, id string) (int64, error) {
	// Law: ClientMark.pass_converges
	return m.pruneLive(ctx, "oauth_grants", "oauth_grant", markedGrants+` AND client_id = $1`, id)
}

// resumeMarked is the prune's resume of the passes a chunk stopped or a crash cut: one pass (endMarked) for each client with a live grant at or below
// its mark, so a client whose chunk a row refuses for good stops its own pass alone, never another client's. The errors are joined, each with its client.
func (m *Identity) resumeMarked(ctx context.Context) (n int64, err error) {
	rows, err := m.pool.Query(ctx, `SELECT DISTINCT client_id FROM oauth_grants WHERE deleted_at IS NULL AND `+markedGrants)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, id := range ids {
		k, e := m.endMarked(ctx, id)
		if n += k; e != nil {
			err = errors.Join(err, fmt.Errorf("client %s: %w", id, e))
		}
	}
	return n, err
}

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && jsonEqual(x, y)
}

func jsonEqual(x, y any) bool {
	a, _ := json.Marshal(x)
	b, _ := json.Marshal(y)
	return string(a) == string(b)
}
