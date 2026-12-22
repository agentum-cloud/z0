// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	pathpkg "path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

func keyed(h http.Handler, method, path, body, key string) *httptest.ResponseRecorder {
	return send(h, method, path, body, "Idempotency-Key", key)
}

func countOrders(t *testing.T, h http.Handler) int {
	t.Helper()
	var p page
	unmarshal(t, do(h, "GET", "/orders?limit=200", "").Body.Bytes(), &p)
	return len(p.Items)
}

func TestIdempotentCreateReplays(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	first := keyed(h, "POST", "/orders", `{"number":"A","total":5}`, "key-1")
	again := keyed(h, "POST", "/orders", `{"number":"A","total":5}`, "key-1")
	if first.Code != 201 || again.Code != 201 {
		t.Fatalf("codes %d, %d", first.Code, again.Code)
	}
	if again.Body.String() != first.Body.String() {
		t.Errorf("the replay is not the first answer:\n%s\n%s", first.Body, again.Body)
	}
	for _, name := range []string{"ETag", "Location", "Content-Type"} {
		if again.Header().Get(name) != first.Header().Get(name) || first.Header().Get(name) == "" {
			t.Errorf("%s: first %q, replay %q", name, first.Header().Get(name), again.Header().Get(name))
		}
	}
	if first.Header().Get("Idempotent-Replayed") != "" || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("Idempotent-Replayed: first %q, replay %q", first.Header().Get("Idempotent-Replayed"), again.Header().Get("Idempotent-Replayed"))
	}
	if n := countOrders(t, h); n != 1 {
		t.Errorf("%d records after a replay, want 1", n)
	}
	// the same data in another order of keys and with other spacing is the same request
	if r := keyed(h, "POST", "/orders", ` { "total": 5, "number": "A" } `, "key-1"); r.Code != 201 || r.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("the same request written differently: %d %q", r.Code, r.Header().Get("Idempotent-Replayed"))
	}
	// the key may be sent quoted, as the draft writes it, or bare, as Stripe does
	if r := keyed(h, "POST", "/orders", `{"number":"A","total":5}`, `"key-1"`); r.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("a quoted key is another key: %d", r.Code)
	}
	if n := countOrders(t, h); n != 1 {
		t.Errorf("%d records, want 1", n)
	}
}

func TestIdempotencyKeyWithAnotherRequestIsRefused(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	first := keyed(h, "POST", "/orders", `{"number":"A"}`, "k")
	id := create(t, h, `{"number":"B"}`)
	for name, r := range map[string]*httptest.ResponseRecorder{
		"another body":   keyed(h, "POST", "/orders", `{"number":"A2"}`, "k"),
		"another path":   keyed(h, "POST", "/orders/"+id+"/restore", "", "k"),
		"another method": keyed(h, "PATCH", "/orders/"+id, `{"number":"A"}`, "k"),
	} {
		if r.Code != 422 || r.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	if first.Code != 201 || countOrders(t, h) != 2 {
		t.Errorf("a refused request changed something: %d records", countOrders(t, h))
	}
}

// TestKeyOfAFailedRequestCanBeUsedAgain: only an answer that was made is kept.
func TestKeyOfAFailedRequestCanBeUsedAgain(t *testing.T) {
	t.Parallel()
	h := productServer(t)
	body := func(sku string) string {
		return `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"` + sku + `"}`
	}
	if w := keyed(h, "POST", "/products", `{"name":1}`, "k"); w.Code != 400 { // refused before anything is written
		t.Fatalf("a bad body: %d", w.Code)
	}
	if w := do(h, "POST", "/products", body("A")); w.Code != 201 {
		t.Fatal(w.Code)
	}
	if w := keyed(h, "POST", "/products", body("A"), "k"); w.Code != 409 { // rolled back with its key
		t.Fatalf("a clash: %d", w.Code)
	}
	w := keyed(h, "POST", "/products", body("B"), "k")
	if w.Code != 201 || w.Header().Get("Idempotent-Replayed") != "" {
		t.Errorf("the same key, now with a request that works: %d replayed=%q %s", w.Code, w.Header().Get("Idempotent-Replayed"), w.Body)
	}
	if w := keyed(h, "POST", "/products", body("B"), "k"); w.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("and now it replays: %d", w.Code)
	}
}

func TestIdempotentPatchAndRestore(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	path := "/orders/" + id
	p1 := keyedAt(h, "PATCH", path, `{"total":5}`, "p", `"1"`)
	p2 := keyedAt(h, "PATCH", path, `{"total":5}`, "p", `"1"`)
	if p1.Code != 200 || p2.Body.String() != p1.Body.String() || p2.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("patch replay: %d %d %q", p1.Code, p2.Code, p2.Header().Get("Idempotent-Replayed"))
	}
	if g := do(h, "GET", path, ""); g.Header().Get("ETag") != `"2"` {
		t.Errorf("a replayed patch wrote again: ETag %q", g.Header().Get("ETag"))
	}
	if p3 := keyed(h, "PATCH", path, `{"total":6}`, "p2"); p3.Header().Get("ETag") != `"3"` {
		t.Errorf("a new key is a new write: %q", p3.Header().Get("ETag"))
	}

	// a replay is the answer that was, not the state now
	do(h, "DELETE", path, "")
	deleted := currentETag(h, path)
	r1 := keyedAt(h, "POST", path+"/restore", "", "r", deleted)
	do(h, "DELETE", path, "")
	r2 := keyedAt(h, "POST", path+"/restore", "", "r", deleted)
	if r1.Code != 200 || r2.Body.String() != r1.Body.String() || r2.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("restore replay: %d %d", r1.Code, r2.Code)
	}
	if g := do(h, "GET", path, ""); g.Code != 404 {
		t.Errorf("the replay did not restore the record again: GET %d", g.Code)
	}

	// PUT, DELETE and GET are idempotent already and take no key
	for _, c := range [][3]string{{"PUT", path, `{"number":"Z"}`}, {"GET", path, ""}} {
		keyed(h, c[0], c[1], c[2], "ignored")
	}
	r := keyed(h, "POST", path+"/restore", "", "r3")
	if r.Header().Get("Idempotent-Replayed") != "" {
		t.Errorf("a fresh key replayed: %q", r.Header().Get("Idempotent-Replayed"))
	}
}

func TestIdempotencyKeysBelongToTheActor(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	ann, bob := asActor(h, "ann"), asActor(h, "bob")
	a1 := keyed(ann, "POST", "/orders", `{"number":"A"}`, "k")
	b1 := keyed(bob, "POST", "/orders", `{"number":"A"}`, "k")
	a2 := keyed(ann, "POST", "/orders", `{"number":"A"}`, "k")
	if a1.Code != 201 || b1.Code != 201 || a1.Body.String() == b1.Body.String() {
		t.Fatalf("two actors, one key: %d %d", a1.Code, b1.Code)
	}
	if a2.Body.String() != a1.Body.String() || a2.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("ann's replay: %d", a2.Code)
	}
	if n := countOrders(t, h); n != 2 {
		t.Errorf("%d records, want 2", n)
	}
}

func TestIdempotencyKeyShape(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	for name, key := range map[string]string{
		"too long":  strings.Repeat("k", 256),
		"a space":   "two words",
		"not ASCII": "khóa",
		"empty":     `""`, // the quotes of the draft around nothing
	} {
		if w := keyed(h, "POST", "/orders", `{"number":"A"}`, key); w.Code != 400 {
			t.Errorf("%s: want 400, got %d", name, w.Code)
		}
	}
	if w := keyed(h, "POST", "/orders", `{"number":"A"}`, strings.Repeat("k", 255)); w.Code != 201 {
		t.Errorf("255 characters: %d", w.Code)
	}
	if w := keyed(h, "POST", "/orders", `{"number":"B"}`, ""); w.Code != 201 { // an empty header is no key
		t.Errorf("an empty key: %d", w.Code)
	}
}

func TestKeysAreForgottenAfterAPurge(t *testing.T) {
	t.Parallel()
	store := testdb.NewStore(t, order)
	h, _ := Handler([]model.Resource{order}, store)
	keyed(h, "POST", "/orders", `{"number":"A"}`, "k")
	if n, err := PurgeKeys(context.Background(), store, time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("a purge of what is not old: %d %v", n, err)
	}
	if n, err := PurgeKeys(context.Background(), store, time.Now().Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("a purge of everything: %d %v", n, err)
	}
	if w := keyed(h, "POST", "/orders", `{"number":"A"}`, "k"); w.Code != 201 || w.Header().Get("Idempotent-Replayed") != "" {
		t.Errorf("after the purge the key is new: %d", w.Code)
	}
	if n := countOrders(t, h); n != 2 {
		t.Errorf("%d records, want 2", n)
	}
}

// The purge forgets the keys a chunk at a time, each its own transaction, until a chunk forgets fewer: three keys in chunks of one are all forgotten.
func TestKeysArePurgedAChunkAtATime(t *testing.T) {
	t.Parallel()
	store := testdb.NewStore(t, order)
	h, _ := Handler([]model.Resource{order}, store)
	for _, k := range []string{"a", "b", "c"} {
		keyed(h, "POST", "/orders", `{"number":"`+k+`"}`, k)
	}
	if n, err := purgeKeys(context.Background(), store, time.Now().Add(time.Hour), 1); err != nil || n != 3 {
		t.Fatalf("a purge in chunks of one: %d %v, want 3", n, err)
	}
	if n, err := purgeKeys(context.Background(), store, time.Now().Add(time.Hour), 1); err != nil || n != 0 {
		t.Errorf("a second purge: %d %v, want nothing left", n, err)
	}
}

// A key kept in an encoding this binary does not know (a later version wrote it) means the first request may have happened: the
// replay cannot be sent and the write must not be done twice, so the request is refused as outcome_unknown (503), the same until
// the key is forgotten, and nothing is written. The version this binary writes is still read.
func TestAKeptAnswerOfALaterVersionRefusesTheRequestAndWritesNothing(t *testing.T) {
	t.Parallel()
	store := testdb.NewStore(t, order)
	h, _ := Handler([]model.Resource{order}, store)
	first := keyed(h, "POST", "/orders", `{"number":"A"}`, "k")
	var kr model.KeyRecord
	ctx := context.Background()
	if err := store.Do(ctx, func(tx model.Tx) (err error) {
		kr, _, err = tx.LoadKey(model.ViaSep, "k", time.Now().Add(-time.Hour))
		return
	}); err != nil || !strings.Contains(string(kr.Value), `"v":1`) {
		t.Fatalf("%v %s", err, kr.Value)
	}
	if again := keyed(h, "POST", "/orders", `{"number":"A"}`, "k"); again.Code != 201 || again.Body.String() != first.Body.String() {
		t.Fatalf("v:1 is not read: %d %s", again.Code, again.Body)
	}
	kr.Value = []byte(strings.Replace(string(kr.Value), `"v":1`, `"v":2`, 1))
	if _, err := PurgeKeys(ctx, store, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.Do(ctx, func(tx model.Tx) error { return tx.SaveKey(kr, time.Now().Add(-KeyTTL)) }); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		w := keyed(h, "POST", "/orders", `{"number":"A"}`, "k")
		var p map[string]any
		unmarshal(t, w.Body.Bytes(), &p)
		if w.Code != 503 || p["code"] != "outcome_unknown" || !strings.Contains(w.Body.String(), "newer version") {
			t.Errorf("%d %s", w.Code, w.Body)
		}
	}
	if n := countOrders(t, h); n != 1 {
		t.Errorf("%d records, want the 1 of the first request", n)
	}
}

func TestOneKeyAtTheSameTimeWritesOnce(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	bodies := map[string]int{}
	replays := 0
	for range 8 {
		wg.Go(func() {
			w := keyed(h, "POST", "/orders", `{"number":"A"}`, "k")
			mu.Lock()
			defer mu.Unlock()
			bodies[w.Body.String()]++
			if w.Header().Get("Idempotent-Replayed") == "true" {
				replays++
			}
			if w.Code != 201 {
				t.Errorf("%d %s", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	if len(bodies) != 1 || replays != 7 || countOrders(t, h) != 1 {
		t.Errorf("%d different answers, %d replays, %d records; want 1, 7, 1", len(bodies), replays, countOrders(t, h))
	}
}

func TestSpecDocumentsTheKey(t *testing.T) {
	t.Parallel()
	raw, _ := OpenAPI([]model.Resource{order})
	var spec struct {
		Paths map[string]map[string]json.RawMessage
	}
	unmarshal(t, raw, &spec)
	has := func(path, method string) (key, c422 bool) {
		op := string(spec.Paths[path][method])
		return strings.Contains(op, `"Idempotency-Key"`), strings.Contains(op, `"422"`)
	}
	for _, c := range [][2]string{{"/orders", "post"}, {"/orders/{id}", "put"}, {"/orders/{id}", "patch"}, {"/orders/{id}", "delete"}, {"/orders/{id}/restore", "post"}} {
		if key, c422 := has(c[0], c[1]); !key || !c422 {
			t.Errorf("%s %s should document the key and 422", c[1], c[0])
		}
	}
	for _, c := range [][2]string{{"/orders", "get"}, {"/orders/{id}", "get"}} {
		if key, _ := has(c[0], c[1]); key {
			t.Errorf("%s %s takes no key", c[1], c[0])
		}
	}
	if !strings.Contains(string(spec.Paths["/orders"]["post"]), `"Idempotent-Replayed"`) {
		t.Error("the 201 should document the replay header")
	}
}

// TestEveryWriteOfARecordTakesTheKey: every row that writes a record takes Idempotency-Key, a PUT and a DELETE too; sent twice
// with one key they write once.
func TestEveryWriteOfARecordTakesTheKey(t *testing.T) {
	t.Parallel()
	for _, op := range operations(order) {
		if op.Idempotent != op.Writes {
			t.Errorf("%s %s: the table says it takes the key: %v, it writes a record: %v", op.Method, op.Path, op.Idempotent, op.Writes)
		}
	}
	h := newServer(t)
	id := create(t, h, `{"number":"K1"}`)
	path := "/orders/" + id
	twice := func(method, path, body, key string) {
		t.Helper()
		etag := currentETag(h, path)
		first := keyedAt(h, method, path, body, key, etag)
		version := currentVersion(h, path)
		again := keyedAt(h, method, path, body, key, etag)
		if first.Code >= 300 || again.Code != first.Code || again.Body.String() != first.Body.String() || again.Header().Get("Idempotent-Replayed") != "true" {
			t.Errorf("%s with a key sent twice: %d then %d %s, replayed %q", method, first.Code, again.Code, again.Body, again.Header().Get("Idempotent-Replayed"))
		}
		if v := currentVersion(h, path); v != version {
			t.Errorf("%s sent again with its key wrote: version %d, then %d", method, version, v)
		}
	}
	twice("PUT", path, `{"number":"K1","total":3}`, "put-1")
	twice("PATCH", path, `{"total":5}`, "patch-1")
	twice("DELETE", path, "", "delete-1")
	do(h, "POST", path+"/restore", "")
	do(h, "DELETE", path, "")
	deleted := currentETag(h, path)
	restored := keyedAt(h, "POST", path+"/restore", "", "restore-1", deleted)
	if again := keyedAt(h, "POST", path+"/restore", "", "restore-1", deleted); restored.Code != 200 || again.Code != 200 || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("restore with a key sent twice: %d then %d, replayed %q", restored.Code, again.Code, again.Header().Get("Idempotent-Replayed"))
	}
}

// TestADeleteUnderAKeyThatPatchedIsKeyReused: one key is for one request, so a DELETE under the key of a PATCH is refused and
// deletes nothing.
func TestADeleteUnderAKeyThatPatchedIsKeyReused(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"K2"}`)
	if w := keyed(h, "PATCH", "/orders/"+id, `{"total":5}`, "k"); w.Code != 200 {
		t.Fatalf("patch: %d %s", w.Code, w.Body)
	}
	if w := keyed(h, "DELETE", "/orders/"+id, "", "k"); w.Code != 422 || !strings.Contains(w.Body.String(), `"key_reused"`) {
		t.Errorf("a delete under the key of a patch: %d %s, want 422 key_reused", w.Code, w.Body)
	}
	if w := do(h, "GET", "/orders/"+id, ""); w.Code != 200 {
		t.Errorf("the record after the refused delete: %d, want it live", w.Code)
	}
}

// keyedAt is keyed with the If-Match of the client: an honest retry sends the one it sent first.
func keyedAt(h http.Handler, method, path, body, key, version string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Idempotency-Key", key)
	req.Header.Set("If-Match", version)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// TestAKeyUsedForAnotherVersionIsKeyReused: the If-Match is part of the request a key was used with, so a DELETE sent again under
// its key for a later version is refused, never answered with the 204 of the first one while the record is live.
func TestAKeyUsedForAnotherVersionIsKeyReused(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"V1"}`)
	path := "/orders/" + id
	if w := keyedAt(h, "DELETE", path, "", "k", `"1"`); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", path+"/restore", ""); w.Code != 200 {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if w := keyedAt(h, "DELETE", path, "", "k", `"3"`); w.Code != 422 || !strings.Contains(w.Body.String(), `"key_reused"`) {
		t.Errorf("a delete of another version under the key: %d %s, want 422 key_reused", w.Code, w.Body)
	}
	if w := keyedAt(h, "DELETE", path, "", "k", `"1"`); w.Code != 204 || w.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("the same request again: %d %s, want the replayed 204", w.Code, w.Body)
	}
	if w := keyedAt(h, "PATCH", path, `{"total":5}`, "p", `"3"`); w.Code != 200 {
		t.Fatalf("patch: %d %s", w.Code, w.Body)
	}
	if w := keyedAt(h, "PATCH", path, `{"total":5}`, "p", `"4"`); w.Code != 422 || !strings.Contains(w.Body.String(), `"key_reused"`) {
		t.Errorf("a patch of another version under the key: %d %s, want 422 key_reused", w.Code, w.Body)
	}
}

// TestAReplayedDeleteAsksTheScopeOfTheToken: a plain-JSON delete replay shows no record and asks no rule, and a token that lacks the
// delete scope is still refused.
func TestAReplayedDeleteAsksTheScopeOfTheToken(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	path := "/orders/" + create(t, h, `{"number":"S1"}`)
	holding := func(scope string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			h.ServeHTTP(w, req.WithContext(model.WithActor(req.Context(), model.Actor{Token: &model.Token{Scopes: []string{scope}, Check: true}})))
		})
	}
	if w := keyedAt(holding("orders:delete"), "DELETE", path, "", "k", `"1"`); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := keyedAt(holding("orders:update"), "DELETE", path, "", "k", `"1"`); w.Code != 403 || !strings.Contains(w.Body.String(), `"insufficient_scope"`) || !strings.Contains(w.Body.String(), `"orders:delete"`) {
		t.Errorf("a replay by a token without the delete scope: %d %s, want 403 insufficient_scope", w.Code, w.Body)
	}
	if w := keyedAt(holding("orders:delete"), "DELETE", path, "", "k", `"1"`); w.Code != 204 || w.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("a replay by a token with it: %d %s", w.Code, w.Body)
	}
}

// TestHrefsFollowWhereTheServiceIs: the Location of a create is right at the root, under
// http.StripPrefix (which the handler reads from the request), and behind a proxy that took the
// prefix away before the handler saw it, where WithBasePath says it.
func TestHrefsFollowWhereTheServiceIs(t *testing.T) {
	t.Parallel()
	serve := func(opts ...Option) http.Handler {
		h, err := Handler([]model.Resource{order}, testdb.NewStore(t, order), opts...)
		if err != nil {
			t.Fatal(err)
		}
		return versioned(h)
	}
	location := func(h http.Handler, path string) string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path+"?x=1", strings.NewReader(`{"number":"L"}`))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(w, req)
		return pathpkg.Dir(w.Header().Get("Location")) // the Location is the collection and the id of the new record
	}
	if got := location(serve(), "/orders"); got != "/orders" {
		t.Errorf("at the root: %q", got)
	}
	if got := location(http.StripPrefix("/api", serve()), "/api/orders"); got != "/api/orders" {
		t.Errorf("under StripPrefix: %q", got)
	}
	if got := location(serve(WithBasePath("/api")), "/orders"); got != "/api/orders" {
		t.Errorf("behind a proxy that strips the prefix: %q", got)
	}
	if got := location(serve(WithBasePath("/api/")), "/orders"); got != "/api/orders" {
		t.Errorf("a trailing slash in the option: %q", got)
	}
	if got := location(http.StripPrefix("/v1", serve(WithBasePath("/shop"))), "/v1/orders"); got != "/shop/v1/orders" {
		t.Errorf("the two stack: %q", got)
	}
	for _, bad := range []string{"api", "http://x/api", "/a b", "/api?x=1", "//api", "/api#f"} {
		if _, err := Handler([]model.Resource{order}, testdb.NewStore(t, order), WithBasePath(bad)); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
	raw, err := OpenAPI([]model.Resource{order}, WithBasePath("/api"))
	if err != nil || !strings.Contains(string(raw), `"url": "/api/"`) {
		t.Errorf("the spec says where the service is: %v %.200s", err, raw)
	}
}

// TestAReplayAtAStaleVersionAnswersTheFirstTime: the same keyed write sent again after it changed the record carries an
// If-Match that is stale now, and still gets the first answer, not 412.
func TestAReplayAtAStaleVersionAnswersTheFirstTime(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	patch := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("PATCH", "/orders/"+id, strings.NewReader(`{"total":7}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"1.z0"`)
		req.Header.Set("Idempotency-Key", "p1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	first, again := patch(), patch()
	if first.Code != 200 || again.Code != 200 || again.Body.String() != first.Body.String() || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("first %d, replay %d %q\n%s\n%s", first.Code, again.Code, again.Header().Get("Idempotent-Replayed"), first.Body, again.Body)
	}
}

// rerunStore runs every Do twice, the first time rolled back as a serialization failure rolls it back, and records the window
// and the stored time of each attempt.
type rerunStore struct {
	model.Store
	since, at []time.Time
}

type recordingTx struct {
	model.Tx
	s *rerunStore
}

func (t recordingTx) LoadKey(actor, key string, since time.Time) (model.KeyRecord, bool, error) {
	t.s.since = append(t.s.since, since)
	return t.Tx.LoadKey(actor, key, since)
}

func (t recordingTx) SaveKey(k model.KeyRecord, since time.Time) error {
	t.s.at = append(t.s.at, k.At)
	return t.Tx.SaveKey(k, since)
}

func (s *rerunStore) Do(ctx context.Context, fn func(tx model.Tx) error) error {
	errRollback := errors.New("rolled back")
	err := s.Store.Do(ctx, func(tx model.Tx) error {
		if err := fn(recordingTx{tx, s}); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		return err
	}
	time.Sleep(5 * time.Millisecond) // a clock read of the attempt would differ from the first
	return s.Store.Do(ctx, func(tx model.Tx) error { return fn(recordingTx{tx, s}) })
}

func TestARerunOfAKeyedCreateHasOneWindowAndOneAt(t *testing.T) {
	t.Parallel()
	store := &rerunStore{Store: testdb.NewStore(t, order)}
	h, err := Handler([]model.Resource{order}, store)
	if err != nil {
		t.Fatal(err)
	}
	if w := keyed(h, "POST", "/orders", `{"number":"A"}`, "k"); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(store.since) != 2 || len(store.at) != 2 {
		t.Fatalf("%d windows, %d stored times; want 2 attempts of each", len(store.since), len(store.at))
	}
	if !store.since[0].Equal(store.since[1]) || !store.at[0].Equal(store.at[1]) {
		t.Errorf("the attempts differ: windows %v, stored times %v", store.since, store.at)
	}
}
