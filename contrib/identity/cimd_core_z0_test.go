// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
)

// W6-IL 2b: the module writes the cache of the client metadata documents through core, as its handler (z0.Do(AsHandler)): the fetch is a create, the
// refresh an update. Each is judged by the rows of client_metadata for $request.handler = identity and leaves its outbox row. The cache's garbage is
// the module's own erase, at once (the ruling on the security finding).

// docsHeard is a handler that hears every write of the cache.
func docsHeard() []z0.Option { return []z0.Option{heard("docs", "client_metadata")} }

// docsOutbox counts the outbox rows of the handler docs of op on the cache that no actor made (the module's own writes).
func (r *docRig) docsOutbox(t *testing.T, op string) int {
	t.Helper()
	return countRows(t, r.pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'client_metadata' AND handler = 'docs' AND op = $1 AND (actor IS NULL OR actor = '')`, op)
}

// A refresh through core writes an outbox row (op update, no actor), as the fetch that made the row wrote one (op create).
func TestARefreshOfTheCacheThroughCoreLeavesAnOutboxRow(t *testing.T) {
	t.Parallel()
	r, _, _ := evictRigWith(t, docsHeard(), evictorRow)
	if n := r.docsOutbox(t, "create"); n != 1 {
		t.Fatalf("%d outbox rows of the fetch, want the create's", n)
	}
	r.expire(t, false)
	r.set(metaDoc(r.id, map[string]any{"client_name": "Renamed"}), 200, "")
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Fatalf("the refresh: %d %s", w.Code, w.Body)
	}
	if n := r.docsOutbox(t, "update"); n != 1 {
		t.Errorf("%d outbox rows of the refresh, want the update's", n)
	}
	var name string
	var live, failed, requester bool
	if err := r.pool.QueryRow(context.Background(), `SELECT name, deleted_at IS NULL, failed_at IS NOT NULL, coalesce(requester ~ '^[0-9a-f]{64}$', false) FROM client_metadata WHERE url = $1`, r.id).
		Scan(&name, &live, &failed, &requester); err != nil || name != "Renamed" || !live || failed || !requester {
		t.Errorf("the refresh stored name %q, live %v, failed %v, a requester %v (%v): want the new name, live, no failure and the requester kept", name, live, failed, requester, err)
	}
}

// The rows judge the module's refresh: a deny row for its update of the client's row (the start's probe has no url, so the row does not refuse it)
// fails the refresh loudly (503) and nothing is stored, the consents included.
func TestTheRowsJudgeTheModulesRefreshOfTheCache(t *testing.T) {
	t.Parallel()
	deny := `{"key":"no-refresh","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"update"},{"field":"url","ne":null}]},"then":{"effect":"deny"}}`
	r, _, access := evictRigWith(t, docsHeard(), evictorRow, deny)
	r.expire(t, false)
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{cb, "https://app.example.com/other"}}), 200, "")
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusServiceUnavailable {
		t.Errorf("a refused refresh answered %d, want 503", w.Code)
	}
	if n := r.docsOutbox(t, "update"); n != 0 {
		t.Errorf("%d outbox rows of a refused refresh", n)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND redirect_uris = $2::jsonb", r.id, `["`+cb+`"]`); n != 1 {
		t.Error("a refused refresh changed the stored document")
	}
	if _, err := r.m.Verify(appCtx(r.m), access); err != nil {
		t.Errorf("the consent of the first document after a refused refresh: %v", err)
	}
}

// A refetch with other redirect addresses ends the consents and stores the document in ONE transaction: the delete of the grant and the update of the
// cache row are one request.
func TestARefetchWithOtherRedirectsRevokesInTheTransactionOfItsWrite(t *testing.T) {
	t.Parallel()
	r, _, access := evictRigWith(t, docsHeard(), evictorRow)
	r.expire(t, false)
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{cb, "https://app.example.com/other"}}), 200, "")
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code >= 500 {
		t.Fatalf("the changed document: %d %s", w.Code, w.Body)
	}
	if _, err := r.m.Verify(appCtx(r.m), access); err == nil {
		t.Error("the token of the old consent still verifies")
	}
	one := `SELECT count(*), count(DISTINCT request_id) FROM z0_outbox WHERE (resource = 'oauth_grant' AND op = 'delete' AND handler = 'grants') OR (resource = 'client_metadata' AND op = 'update' AND handler = 'docs')`
	var rows, requests int
	if err := r.pool.QueryRow(context.Background(), one).Scan(&rows, &requests); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || requests != 1 {
		t.Errorf("%d outbox rows of the grant's delete and the cache's update in %d requests, want 2 in one", rows, requests)
	}
}

// The prune erases at once a row past its use that nothing stands on (the cache's garbage: a DELETE of the module's, no soft delete left for retention
// and no outbox row), keeps the row a consent stands on, and keeps an evicted row, a person's delete through core, even when nothing stands on it any
// more: it is the record of what was last accepted, which core's retention alone erases.
func TestThePruneErasesGarbageAtOnceAndKeepsAnEvictedRow(t *testing.T) {
	t.Parallel()
	r, uid, _ := evictRigWith(t, docsHeard(), evictorRow)
	garbage, evicted, held := r.other("unconsented"), r.other("evicted"), r.other("held")
	_, chal := pkce()
	for _, u := range []string{garbage, evicted} {
		if w := get(r.m, authz(cfx{id: u}, chal)); w.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d", u, w.Code)
		}
	}
	if w := get(r.m, authz(cfx{id: held}, chal)); w.Code != http.StatusSeeOther {
		t.Fatalf("%s: %d", held, w.Code)
	}
	issued(t, r.m, cfx{id: held}, "ann@example.com") // a consent stands on held
	var row string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM client_metadata WHERE url = $1`, evicted).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if err := z0.Do(appCtx(r.m), asPerson(uid), func(tx z0.Tx) error { _, e := tx.Delete("client_metadata", row); return e }); err != nil {
		t.Fatalf("the eviction: %v", err)
	}
	r.expire(t, true)
	if _, err := r.m.Prune(appCtx(r.m)); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1", garbage); n != 0 {
		t.Errorf("%d rows of the document nothing stands on after the prune, want it erased at once", n)
	}
	if n := r.docsOutbox(t, "delete"); n != 0 {
		t.Errorf("%d outbox rows of a module's delete: the garbage went through core", n)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NULL", held); n != 1 {
		t.Error("the prune erased the row a consent stands on")
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NOT NULL", evicted); n != 1 {
		t.Error("the prune erased an evicted row: only core's retention does")
	}
}

// The bound of the cache (the W6-IL security finding): under a loop of fetches of new documents from several addresses, each dropping the oldest row
// at the limit, with every row aged out now and then (makeRoom's prune of the garbage), the table, deleted rows included, never holds more than
// max_documents rows plus the one a consent stands on, and no deleted row is left behind for retention.
func TestTheCacheStaysBoundedUnderALoopOfFetches(t *testing.T) {
	t.Parallel()
	r, _, _ := evictRig(t, evictorRow) // a consent stands on r.id
	const limit = 3
	r.m.reg.cimdMaxDocs.Default = limit
	r.m.reg.cimdRate.Default = 1000
	_, chal := pkce()
	for i := range 30 {
		if w := getFrom(r.m, authz(cfx{id: r.other(fmt.Sprintf("cycle%d", i))}, chal), fmt.Sprintf("198.51.100.%d", i%4+1)); w.Code != http.StatusSeeOther {
			t.Fatalf("fetch %d: %d", i, w.Code)
		}
		if i%5 == 4 {
			r.expire(t, true) // every row past its use: garbage but the one a consent stands on
		}
		if n := countWhere(t, r.pool, "client_metadata", "true"); n > limit+1 {
			t.Fatalf("after %d fetches the table holds %d rows, the bound is %d", i+1, n, limit+1)
		}
	}
	if n := countWhere(t, r.pool, "client_metadata", "deleted_at IS NOT NULL"); n != 0 {
		t.Errorf("%d deleted rows left for retention", n)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1", r.id); n != 1 {
		t.Errorf("%d rows of the document a consent stands on, want it kept", n)
	}
}

// The input consents of the shipped table counts the live grants of a row's document: the row identity-erases-documents lets core's retention erase a
// deleted row only at 0, so a row a consent stands on stays. The pass is a seam of the root's tests (TestThePassIsJudgedByRows), so the input is read
// here by a person's eviction row that asks the same: refused while the grant stands, allowed once it is revoked.
func TestTheConsentsInputHoldsARowAConsentStandsOn(t *testing.T) {
	t.Parallel()
	reads := `{"key":"person-reads","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`
	gated := `{"key":"person-evicts-unconsented","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"},{"field":"$input.consents","eq":0}]},"then":{"effect":"allow"}}`
	r, uid, _ := evictRig(t, reads, gated)
	evict := func() error {
		return z0.Do(appCtx(r.m), asPerson(uid), func(tx z0.Tx) error { _, e := tx.Delete("client_metadata", r.rowID(t)); return e })
	}
	if err := evict(); !errors.Is(err, z0.ErrForbidden) {
		t.Fatalf("a row a consent stands on: %v, want a refusal", err)
	}
	exec(t, r.pool, `UPDATE oauth_grants SET revoked_at = now() WHERE client_id = $1`, r.id)
	if err := evict(); err != nil {
		t.Errorf("a row no consent stands on: %v", err)
	}
	if !strings.Contains(ShippedRow("client_metadata", "identity-erases-documents"), `{"field":"$input.consents","eq":0}`) {
		t.Error("the shipped erase of the module is not held by the input consents")
	}
}

// manyScopes are n declared names, more than 4000 bytes joined for n = 400: past the 2000 the cache and a client's row were bounded by, and past
// listMax's floor, so only a bound sized from the declared list holds them.
func manyScopes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("res%03d:read", i)
	}
	return out
}

// W6-IL review M2: a client that asks no scope holds every declared one (checkMeta), so the rows that store them are bounded by the declared list, as a
// token's are. A document with no scope under a list of more than 4000 bytes is stored and reaches the login page; a registration with none is stored.
// A request of either that asks no scope is consented to, its grant holds the whole list, and its code is redeemed.
func TestAClientThatAsksNoScopeIsStoredUnderALongDeclaredList(t *testing.T) {
	t.Parallel()
	declared := manyScopes(400)
	if n := len(strings.Join(declared, " ")); n <= 4000 {
		t.Fatalf("the declared list is %d bytes, want more than 4000", n)
	}
	consented := func(t *testing.T, m *Identity, pool *pgxpool.Pool, c cfx) {
		t.Helper()
		signed(t, m, "ann@example.com", goodPassword, true)
		issued(t, m, c, "ann@example.com", "scope", "") // no scope asked: every one the client holds
		if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL AND length(scopes) > 4000", c.id); n != 1 {
			t.Errorf("%d live grants of the client holding the declared list, want 1", n)
		}
	}
	t.Run("document", func(t *testing.T) {
		t.Parallel()
		m, pool, _ := pmWith(t, declared...)
		r := docRigOf(t, m, pool, true)
		_, chal := pkce()
		w := get(r.m, authz(r.client(), chal, "scope", declared[0]))
		if w.Code != http.StatusSeeOther || reqID(w) == "" {
			t.Fatalf("/authorize of a document with no scope: %d %s", w.Code, w.Body)
		}
		if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NULL AND length(scopes) > 4000", r.id); n != 1 {
			t.Errorf("%d live rows of the document holding the declared list, want 1", n)
		}
		if w = get(r.m, w.Header().Get("Location")); w.Code != http.StatusOK {
			t.Errorf("the login page: %d", w.Code)
		}
		consented(t, r.m, r.pool, r.client())
	})
	t.Run("registration", func(t *testing.T) {
		t.Parallel()
		m, pool, _ := pmWith(t, declared...)
		registrationOpen(m)
		c := dynamicClient(t, m, "Notes", cb)
		if n := countWhere(t, pool, "oauth_clients", "client_id = $1 AND length(allowed_scopes) > 4000", c.id); n != 1 {
			t.Errorf("%d rows of the registered client holding the declared list, want 1", n)
		}
		consented(t, m, pool, c)
	})
}

// W6-IL review M3: the consent to a document client and the cache's drop of its row (oldestDocument, the erase of a row no grant stands on) race in
// two SERIALIZABLE transactions. The consent reads the live row (check A), the drop reads the grants (check B), so whichever commits first, the other
// fails and runs again: the drop first, the consent finds no client and writes nothing; the consent first, the drop finds a grant and keeps the row.
// Never a live grant without its document's row.
// Law: Reference.write_skew_breaks_inv
func TestAConsentRacingTheDropOfItsDocumentLeavesNoGrantWithoutItsRow(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*docRig, bsession, client) {
		t.Helper()
		r, _ := newDocRig(t, true)
		signed(t, r.m, "ann@example.com", goodPassword, true)
		a := browse(t, r.m)
		_, chal := pkce()
		w := a.do("GET", authz(r.client(), chal), nil)
		if w = a.login(reqID(w), "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
			t.Fatalf("the login: %d", w.Code)
		}
		cl, ok, err := r.m.client(t.Context(), r.pool, r.id)
		if err != nil || !ok {
			t.Fatalf("the document client: %v %v", ok, err)
		}
		return r, a.bs(), cl
	}
	drop := func(r *docRig, tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(context.Background(), oldestDocument, "")
		return tag.RowsAffected(), err
	}
	orphans := func(t *testing.T, r *docRig) int {
		return countWhere(t, r.pool, "oauth_grants", clientLiveGrants+" AND NOT EXISTS (SELECT 1 FROM client_metadata c WHERE c.url = oauth_grants.client_id AND c.deleted_at IS NULL)", r.id)
	}
	t.Run("the drop commits first", func(t *testing.T) {
		t.Parallel()
		r, bs, cl := setup(t)
		var once sync.Once
		var dropped int64
		var derr error
		r.m.Spy(func(z0.Request, z0.Principal) { // inside the consent's transaction, after its reads: the drop commits beside it
			once.Do(func() {
				derr = r.m.serializable(context.Background(), false, func(tx pgx.Tx) (e error) { dropped, e = drop(r, tx); return e })
			})
		})
		err := r.m.writeGrant(appCtx(r.m), bs, cl, []string{"notes:read"}, []string{apiRes})
		if derr != nil || dropped != 1 {
			t.Fatalf("the drop: %d rows, %v", dropped, derr)
		}
		if !errors.Is(err, errNotAllowed) {
			t.Errorf("the consent after its document was dropped: %v, want errNotAllowed", err)
		}
		if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1", r.id); n != 0 {
			t.Errorf("%d grants written for a dropped document", n)
		}
		if n := orphans(t, r); n != 0 {
			t.Errorf("%d live grants without their document's row", n)
		}
	})
	t.Run("the consent commits first", func(t *testing.T) {
		t.Parallel()
		r, bs, cl := setup(t)
		deleted, release := make(chan struct{}), make(chan struct{})
		var tries int
		var dropped int64
		done := make(chan error, 1)
		go func() {
			done <- r.m.serializable(context.Background(), false, func(tx pgx.Tx) (e error) {
				tries++
				if dropped, e = drop(r, tx); e != nil || tries > 1 {
					return e
				}
				close(deleted) // the row is deleted, not committed: the consent runs now
				<-release
				return nil
			})
		}()
		select {
		case <-deleted:
		case <-time.After(pgtest.Patience):
			t.Fatal("the drop never ran")
		}
		err := r.m.writeGrant(appCtx(r.m), bs, cl, []string{"notes:read"}, []string{apiRes})
		close(release)
		var derr error
		select {
		case derr = <-done:
		case <-time.After(pgtest.Patience):
			t.Fatal("the drop never ended")
		}
		if err != nil {
			t.Fatalf("the consent that commits first: %v", err)
		}
		if derr != nil || tries != 2 || dropped != 0 {
			t.Errorf("the drop: %d tries, %d rows at the last, %v; want its first try refused and the second to find the grant", tries, dropped, derr)
		}
		if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NULL", r.id); n != 1 {
			t.Errorf("%d live rows of the document a consent stands on, want 1", n)
		}
		if n := orphans(t, r); n != 0 {
			t.Errorf("%d live grants without their document's row", n)
		}
	})
}
