// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The cache of the client metadata documents is the resource client_metadata (G7 P3): the API reads a row and a delete evicts it (a soft delete). The
// module writes the cache through core as its handler (W6-IL 2b), and every write but the delete is its alone, so the row an eviction leaves is the
// record of the last accepted document.

const (
	evictorRow = `{"key":"person-evicts","when":{"all":[{"field":"$request.action","in":["get","list","delete"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`
	creatorRow = `{"key":"person-creates","when":{"all":[{"field":"$request.action","in":["create","update","patch"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`
)

// evictRig is a docRig whose app's table of client_metadata is rows (a person reads and evicts a cache row, and with more rows writes it) beside the
// module's shipped rows, with the consents of the first step.
func evictRig(t *testing.T, rows ...string) (*docRig, string, string) {
	t.Helper()
	return evictRigWith(t, nil, rows...)
}

// evictRigWith is evictRig with more options of the app (heard: a handler of the cache's writes).
func evictRigWith(t *testing.T, heard []z0.Option, rows ...string) (*docRig, string, string) {
	t.Helper()
	seed := ShippedSeed(nil, nil, map[string][]func([]Row) []Row{"oauth_grant": ownConsent(personCreates, personPatches), "client_metadata": {Drop("admin-reads-and-evicts-documents"), Before(rows...)}})
	app := []func(string) z0.Option{func(string) z0.Option { return z0.WithSeed([]byte(seed)) }, func(string) z0.Option { return grantsHeard() }}
	for _, o := range heard {
		app = append(app, func(string) z0.Option { return o })
	}
	r, _ := newDocRig(t, true, app...)
	uid := signed(t, r.m, "ann@example.com", goodPassword, true)
	access := issued(t, r.m, r.client(), "ann@example.com")["access_token"].(string)
	return r, uid, access
}

func (r *docRig) rowID(t *testing.T) string {
	t.Helper()
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM client_metadata WHERE url = $1`, r.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// liveRowID reads the id of the live row of the document of the rig.
func (r *docRig) liveRowID(t *testing.T) string {
	t.Helper()
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM client_metadata WHERE url = $1 AND deleted_at IS NULL`, r.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func asPerson(uid string) z0.Authority { return z0.As(z0.Principal{Actor: uid, Kind: z0.KindPerson}) }

// Go test: a delete evicts: the answer shows no requester (a Digest the module sets: the hex SHA-256 of the key of the address, no address in clear),
// the row stays soft-deleted, and the next /authorize fetches the document again as a NEW row (W6-IL, option A): the evicted one stays deleted beside
// it, the new one is live with its requester, and url is unique among the live rows, so a second live row of the address is refused.
// Law: Sealed.dump_opens_nothing
func TestAnEvictedDocumentIsFetchedAgainAsANewRow(t *testing.T) {
	t.Parallel()
	r, uid, _ := evictRig(t, evictorRow)
	if r.hits.Load() != 1 || r.cached(t) != 1 {
		t.Fatalf("after the first use: %d fetches, %d rows", r.hits.Load(), r.cached(t))
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND requester ~ '^[0-9a-f]{64}$' AND requester NOT LIKE '%192.0.2%'", r.id); n != 1 {
		t.Errorf("the requester is not the digest of the key of the address: %d rows", n)
	}
	first := r.rowID(t)
	var answer map[string]any
	err := z0.Do(appCtx(r.m), asPerson(uid), func(tx z0.Tx) (e error) {
		answer, e = tx.Delete("client_metadata", first)
		return e
	})
	if err != nil {
		t.Fatalf("the eviction: %v", err)
	}
	if v, has := answer["requester"]; has {
		t.Errorf("the answer of the eviction shows the requester: %v", v)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NOT NULL", r.id); n != 1 {
		t.Fatalf("%d evicted rows, want the row soft-deleted", n)
	}
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code >= 500 {
		t.Fatalf("authorize after the eviction: %d %s", w.Code, w.Body)
	}
	if r.hits.Load() != 2 {
		t.Errorf("%d fetches after the eviction, want the document fetched again (2)", r.hits.Load())
	}
	if n := countWhere(t, r.pool, "client_metadata", "id = $1 AND deleted_at IS NOT NULL", first); n != 1 {
		t.Error("the evicted row came back: it stays deleted as the record of what was last accepted")
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND id <> $2 AND deleted_at IS NULL AND deleted_by IS NULL AND requester ~ '^[0-9a-f]{64}$'", r.id, first); n != 1 {
		t.Errorf("%d new live rows of the address with their requester, want 1", n)
	}
	if _, err := r.pool.Exec(context.Background(), `INSERT INTO client_metadata (id, version, created_at, updated_at, url, name, redirect_uris, post_logout_redirect_uris,
		scopes, fetched_at, expires_at, stale_until, requester) SELECT gen_random_uuid(), 1, now(), now(), url, name, redirect_uris, post_logout_redirect_uris, scopes,
		fetched_at, expires_at, stale_until, requester FROM client_metadata WHERE id = $1`, first); err == nil {
		t.Error("a second live row of the address was stored")
	}
}

// Go test: a document that returns after an eviction is compared, in the transaction that creates its new row, with the newest row of the address
// (deleted or not): another redirect ends the consents (the grants and their tokens) in that transaction, as at every refetch; after a second
// eviction the document that returns as it was last accepted keeps the consent given to it, so the comparison read the newest evicted row, not
// the first.
func TestAnEvictedDocumentThatReturnsChangedEndsTheConsents(t *testing.T) {
	t.Parallel()
	r, uid, access := evictRigWith(t, docsHeard(), evictorRow)
	evict := func() {
		t.Helper()
		if err := z0.Do(appCtx(r.m), asPerson(uid), func(tx z0.Tx) error { _, e := tx.Delete("client_metadata", r.liveRowID(t)); return e }); err != nil {
			t.Fatal(err)
		}
	}
	evict()
	r.set(metaDoc(r.id, map[string]any{"redirect_uris": []string{cb, "https://app.example.com/other"}}), 200, "")
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code >= 500 {
		t.Fatalf("authorize with the changed document: %d %s", w.Code, w.Body)
	}
	if _, err := r.m.Verify(context.Background(), access); err == nil {
		t.Error("the token of the old consent still verifies")
	}
	if n := countWhere(t, r.pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", r.id); n != 0 {
		t.Errorf("%d live grants after the changed document returned", n)
	}
	one := `SELECT count(*) FROM z0_outbox o WHERE o.resource = 'client_metadata' AND o.op = 'create' AND o.handler = 'docs'
		AND o.request_id IN (SELECT request_id FROM z0_outbox WHERE resource = 'oauth_grant' AND op = 'delete' AND handler = 'grants')`
	if n := countRows(t, r.pool, one); n != 1 {
		t.Errorf("%d creates of the cache in the request that ended the grant, want the new row's", n)
	}
	again := issued(t, r.m, r.client(), "ann@example.com")["access_token"].(string)
	evict()
	if w := get(r.m, authz(r.client(), chal)); w.Code >= 500 {
		t.Fatalf("authorize with the document as last accepted: %d %s", w.Code, w.Body)
	}
	if _, err := r.m.Verify(context.Background(), again); err != nil {
		t.Errorf("the consent to the document as last accepted ended: %v", err)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NOT NULL", r.id); n != 2 {
		t.Errorf("%d evicted rows, want the two", n)
	}
}

// Go test: a row that refuses the eviction gives 403 and the cache row stays live and usable: the next authorize fetches nothing.
func TestARowThatRefusesTheEvictionLeavesTheDocumentUsable(t *testing.T) {
	t.Parallel()
	r, uid, _ := evictRig(t, `{"key":"person-reads","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`)
	err := z0.Do(appCtx(r.m), asPerson(uid), func(tx z0.Tx) error { _, e := tx.Delete("client_metadata", r.rowID(t)); return e })
	if !errors.Is(err, z0.ErrForbidden) {
		t.Fatalf("the eviction with no row for it: %v, want a refusal", err)
	}
	if n := countWhere(t, r.pool, "client_metadata", "url = $1 AND deleted_at IS NULL", r.id); n != 1 {
		t.Error("a refused eviction changed the row")
	}
	_, chal := pkce()
	if w := get(r.m, authz(r.client(), chal)); w.Code >= http.StatusInternalServerError || r.hits.Load() != 1 {
		t.Errorf("authorize: %d with %d fetches, want the cached document served (1)", w.Code, r.hits.Load())
	}
}

// Go test: no write but the eviction reaches the cache through the API, whatever the rows admit: the create, the update, the patch, the restore and the
// erase are the module's handler's alone (metadataOnly), so a row of the app that admits them (creatorRow) admits none, for a Do as well, and the row
// is as it was.
func TestTheCacheIsNeverWrittenThroughTheAPI(t *testing.T) {
	t.Parallel()
	r, uid, _ := evictRig(t, evictorRow, creatorRow)
	id := r.rowID(t)
	for name, write := range map[string]func(tx z0.Tx) error{
		"patch": func(tx z0.Tx) error {
			_, e := tx.Patch("client_metadata", id, map[string]any{"name": "Hijacked"})
			return e
		},
		"replace": func(tx z0.Tx) error {
			_, e := tx.Update("client_metadata", id, map[string]any{"name": "Hijacked"})
			return e
		},
		"create": func(tx z0.Tx) error {
			_, e := tx.Create("client_metadata", map[string]any{"url": "https://other.example/c", "name": "x", "scopes": "", "requester": "x"})
			return e
		},
	} {
		if err := z0.Do(appCtx(r.m), asPerson(uid), write); err == nil {
			t.Errorf("%s: the write of the cache succeeded", name)
		}
	}
	if err := z0.Do(appCtx(r.m), asPerson(uid), func(tx z0.Tx) error { _, e := tx.Delete("client_metadata", id); return e }); err != nil {
		t.Fatal(err)
	}
	if err := z0.Do(appCtx(r.m), asPerson(uid), func(tx z0.Tx) error { _, e := tx.Restore("client_metadata", id); return e }); err == nil {
		t.Error("a restore brought an evicted row back")
	}
	if n := countWhere(t, r.pool, "client_metadata", "name = 'Hijacked' OR url = 'https://other.example/c'"); n != 0 {
		t.Errorf("%d rows written through the API", n)
	}
}

// Go test (W6-IL 2b, which turns G7 review L5): the module's refresh is an update and its failure a patch through core, so the catalogue holds them
// (the resource is no longer Immutable); each is claimed by the module's handler (metadataOnly), with the create and the erase, and the delete alone is
// left to the rows. No row comes back (NoRestore): the catalogue has no restore.
func TestTheCatalogueHoldsTheModulesWritesOfTheCacheAndTheyAreClaimed(t *testing.T) {
	t.Parallel()
	scopes, err := z0.Scopes([]z0.Interface{ClientMetadata{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"client_metadata:read", "client_metadata:list", "client_metadata:delete", "client_metadata:create", "client_metadata:update", "client_metadata:patch"} {
		if !slices.Contains(scopes, want) {
			t.Errorf("the scope %s is not in the catalogue", want)
		}
	}
	if slices.Contains(scopes, "client_metadata:restore") {
		t.Error("the catalogue has a restore of the cache")
	}
	claimed := map[z0.Op]bool{}
	for _, n := range metadataOnly {
		claimed[n.Op] = n.Resource == "client_metadata"
	}
	for _, op := range []z0.Op{z0.OpCreate, z0.OpUpdate, z0.OpPatch, z0.OpErase} {
		if !claimed[op] {
			t.Errorf("the %s of a cache row is not claimed by the module's handler", op)
		}
	}
	if claimed[z0.OpDelete] {
		t.Error("the eviction is claimed: it is the rows'")
	}
}

// Go test (G7 review L6): the cache's own writes to a row (a failed fetch, a document gone bad) raise its version and updated_at, as every write of a
// resource does, so the ETag an API client holds does not outlive the change.
func TestTheCachesOwnUpdatesRaiseTheVersionOfTheRow(t *testing.T) {
	t.Parallel()
	r, _, _ := evictRig(t, evictorRow)
	state := func() (version int, moved bool) {
		if err := r.pool.QueryRow(context.Background(), `SELECT version, updated_at > created_at FROM client_metadata WHERE url = $1`, r.id).Scan(&version, &moved); err != nil {
			t.Fatal(err)
		}
		return version, moved
	}
	v0, _ := state()
	if err := r.m.staleOr(appCtx(r.m), r.id, true, errors.New("the server of the document is down")); err != nil {
		t.Fatal(err)
	}
	if v, moved := state(); v != v0+1 || !moved {
		t.Errorf("after a failed fetch: version %d (was %d), updated_at moved %v", v, v0, moved)
	}
	if err := r.m.dropDocument(appCtx(r.m), r.id, errors.New("the document is bad"), false); err == nil {
		t.Fatal("dropDocument did not give back the failure")
	}
	if v, _ := state(); v != v0+2 {
		t.Errorf("after the document went bad: version %d, want %d", v, v0+2)
	}
}
