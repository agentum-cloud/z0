// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

// ASVS V4.2.5, CIMD 6.1 and 6.2: a stranger who caches documents of his own while his host is fast, and then makes it slow, does not hold the reserved
// slots: only a document whose last fetch succeeded may use them. The first refresh of each document fails (the host answers 503), is written
// (failed_at) and is not repeated before min_ttl; after that the stranger's documents use the ordinary slots only, and the refresh of the victim's
// cached document goes through, so a changed redirect list ends the old consent.
func TestStrangersCannotHoldTheReservedSlotsWithTheirOwnCachedDocuments_Spec_CIMD26(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	signed(t, r.m, "ann@example.com", goodPassword, true)
	access := issued(t, r.m, r.client(), "ann@example.com")["access_token"].(string)
	_, chal := pkce()
	n := cap(r.m.cimdSlots)
	if n != 8 || cap(r.m.mailSlots) != 64 { // docs/identity.md: eight fetches at once, at most 64 writes of a code in flight
		t.Fatalf("%d fetch slots and %d mail slots, want the 8 and the 64 docs/identity.md names", n, cap(r.m.mailSlots))
	}
	open := n - int(r.m.reg.cimdReserved.Get(context.Background()))
	urls := make([]string, n)
	for i := range n { // the stranger caches documents of his own while they answer fast
		urls[i] = fmt.Sprintf("https://slow.example.com:%s/c%d.json", r.m.fetch.port, i)
		if w := getFrom(r.m, authz(cfx{id: urls[i]}, chal), fmt.Sprintf("[2001:db8:0:%x::1]", i)); w.Code != http.StatusSeeOther {
			t.Fatalf("caching %d: %d", i, w.Code)
		}
	}
	r.expire(t, false) // every row usable, none fresh
	r.set("", 503, "") // the host fails: the first refresh of each document is the one that is allowed the reserved slots
	for i := range n {
		if w := getFrom(r.m, authz(cfx{id: urls[i]}, chal), fmt.Sprintf("[2001:db8:1:%x::1]", i)); w.Code != http.StatusSeeOther {
			t.Fatalf("the stale document of %d: %d", i, w.Code)
		}
	}
	if got := countWhere(t, r.pool, "client_metadata", "failed_at IS NOT NULL"); got != n {
		t.Fatalf("%d failures written, want %d", got, n)
	}
	before := r.hits.Load() // the negative cache: no new fetch before min_ttl
	if w := getFrom(r.m, authz(cfx{id: urls[0]}, chal), "[2001:db8:2:0::1]"); w.Code != http.StatusSeeOther || r.hits.Load() != before {
		t.Errorf("inside min_ttl: %d, %d fetches", w.Code, r.hits.Load()-before)
	}
	exec(t, r.pool, `UPDATE client_metadata SET failed_at = now() - interval '1 hour' WHERE url <> $1`, r.id) // min_ttl has passed
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{cb, "https://app.example.com/cb2"}}), 200, "")
	release, waiting := slowHostRig(r)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			getFrom(r.m, authz(cfx{id: urls[i]}, chal), fmt.Sprintf("[2001:db8:3:%x::1]", i))
		}()
	}
	for end := time.Now().Add(pgtest.Patience); int(waiting.Load()) < open && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // the ones past the open slots have had their chance
	if int(waiting.Load()) != open {
		t.Errorf("%d refreshes of the stranger's documents are waiting, %d slots are open to them", waiting.Load(), open)
	}
	if w := getWithin(t, r.m, authz(r.client(), chal), "198.51.100.77"); w.Code != http.StatusSeeOther {
		t.Errorf("the victim: %d", w.Code)
	}
	if _, err := r.m.Verify(context.Background(), access); err == nil {
		t.Error("the refresh was not made: the consent for the old redirects stands")
	}
	close(release)
	wg.Wait()
}

// CIMD 6.1: a document whose refresh succeeds is no longer marked as failing: it is eligible for the reserved slots again, and a failure is not
// remembered past it. Spec CIMD-26.
func TestASuccessfulRefreshEndsTheMarkOfAFailure_Spec_CIMD26(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	_, chal := pkce()
	get(r.m, authz(r.client(), chal))
	r.expire(t, false)
	r.set("", 503, "")
	get(r.m, authz(r.client(), chal))
	if countWhere(t, r.pool, "client_metadata", "failed_at IS NOT NULL") != 1 {
		t.Fatal("the failure was not written")
	}
	exec(t, r.pool, `UPDATE client_metadata SET failed_at = now() - interval '1 hour'`)
	r.set(metaDoc(r.id, nil), 200, "")
	if w := get(r.m, authz(r.client(), chal)); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if countWhere(t, r.pool, "client_metadata", "failed_at IS NOT NULL") != 0 {
		t.Error("a fetch that succeeded left the mark of the failure")
	}
}

// CIMD-27, RFC 9700 4.14.2: a document a GRANT stands on is never dropped, also when no live token does (the normal state once the access token has
// expired and no refresh token was asked for): the row is what a changed document is compared with, so a changed redirect list ends the consent.
func TestAGrantAloneKeepsTheRowOfItsDocument_Spec_CIMD27(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	const limit = 3
	r.m.reg.cimdMaxDocs.Default = limit
	r.m.reg.cimdRate.Default = 1000
	signed(t, r.m, "ann@example.com", goodPassword, true)
	_, chal := pkce()
	issued(t, r.m, r.client(), "ann@example.com") // the oldest row, by a long way
	exec(t, r.pool, `UPDATE identity.token SET revoked_at = now() WHERE client_id = $1`, r.id)
	if countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL", r.id) != 1 {
		t.Fatal("the grant is gone")
	}
	for i := range 3 * limit {
		if w := get(r.m, authz(cfx{id: r.other(fmt.Sprintf("flood%d", i))}, chal)); w.Code != http.StatusSeeOther {
			t.Fatalf("flood %d: %d", i, w.Code)
		}
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1", r.id); n != 1 {
		t.Fatalf("the row of the client a grant stands on: %d", n)
	}
	r.expire(t, false)
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{cb, "https://app.example.com/cb2"}}), 200, "")
	get(r.m, authz(r.client(), chal))
	if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL", r.id); n != 0 {
		t.Errorf("a changed redirect list left %d grants", n)
	}
}

// ASVS V4.2.5: the stale_limit bound holds when the refresh BUDGET of the address is what forbids the fetch, as when the slots do: past it the answer is
// a 503. Spec CIMD-26, 6.2.
func TestStaleServedOnTheRefreshBudgetIsBoundedByStaleLimit_Spec_CIMD26(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	_, chal := pkce()
	if w := getFrom(r.m, authz(r.client(), chal), "198.51.100.9"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	r.m.reg.cimdRate.Default = 1
	r.expire(t, false)
	if w := getFrom(r.m, authz(r.client(), chal), "198.51.100.9"); w.Code != http.StatusSeeOther { // the one refresh the budget allows
		t.Fatal(w.Code)
	}
	before := r.hits.Load()
	r.expire(t, false) // inside stale_limit: the budget is used up, the stale document is served
	if w := getFrom(r.m, authz(r.client(), chal), "198.51.100.9"); w.Code != http.StatusSeeOther || r.hits.Load() != before {
		t.Errorf("inside the bound: %d, %d fetches", w.Code, r.hits.Load()-before)
	}
	exec(t, r.pool, `UPDATE client_metadata SET expires_at = now() - interval '2 hours'`) // past stale_limit, inside stale_until
	if w := getFrom(r.m, authz(r.client(), chal), "198.51.100.9"); w.Code != http.StatusServiceUnavailable || r.hits.Load() != before {
		t.Errorf("past stale_limit: %d, %d fetches", w.Code, r.hits.Load()-before)
	}
}
