// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// W6-IL 2b: the module writes the cache of the client metadata documents through core, as its handler (z0.Do(AsHandler)): the fetch is a create, the
// refresh an update, the prune a delete. Each is judged by the rows of client_metadata for $request.handler = identity and leaves its outbox row.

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

// The prune deletes, as the module, a row past its use that nothing stands on (a soft delete with its outbox row: core's retention erases it), and keeps
// the row a consent stands on.
func TestThePruneDeletesADocumentNothingStandsOnThroughCore(t *testing.T) {
	t.Parallel()
	r, _, _ := evictRigWith(t, docsHeard(), evictorRow)
	other := r.other("unconsented")
	_, chal := pkce()
	if w := get(r.m, authz(cfx{id: other}, chal)); w.Code != http.StatusSeeOther {
		t.Fatalf("the second document: %d", w.Code)
	}
	r.expire(t, true)
	if _, err := r.m.Prune(appCtx(r.m)); err != nil {
		t.Fatal(err)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NOT NULL", other); n != 1 {
		t.Errorf("%d soft-deleted rows of the document nothing stands on, want 1", n)
	}
	if n := r.docsOutbox(t, "delete"); n != 1 {
		t.Errorf("%d outbox rows of the prune's delete, want 1", n)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NULL", r.id); n != 1 {
		t.Error("the prune deleted the row a consent stands on")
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
