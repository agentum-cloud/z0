// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Article is a blog article: a visitor reads the published ones, its author reads their own too.
type Article struct{ Schema }

func (Article) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("status").MaxLen(20), String("author").MaxLen(20)}
}
func (Article) Public() []Op { return []Op{OpGet, OpList} }
func (Article) Policy() Rule {
	return func(ctx context.Context, _ Reader, req Request) (Decision, error) {
		if req.Anonymous {
			return Allow(Eq("status", "published")), nil
		}
		if _, ok := PrincipalFrom(ctx); !ok {
			return Deny(), nil
		}
		if req.Op == OpGet || req.Op == OpList {
			return Allow(Any(Eq("status", "published"), Eq("author", req.Actor))), nil
		}
		return Allow(), nil
	}
}

// Memoir allows everyone and declares no Public: a visitor must not reach it.
type Memoir struct{ Schema }

func (Memoir) Fields() []Field { return []Field{String("text").MaxLen(50)} }
func (Memoir) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

func anonBlog(t *testing.T, opts ...Option) *authFixture {
	t.Helper()
	return newAuth(t, nil, []Interface{Article{}, Memoir{}, Sealed{}, Leaflet{}}, append([]Option{WithAnonymous()}, opts...)...)
}

func (f *authFixture) send(t *testing.T, path, body string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Add(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	return w
}

func (f *authFixture) newArticle(t *testing.T, status string) string {
	t.Helper()
	w := f.send(t, "/articles", `{"title":"t-`+status+`","status":"`+status+`","author":"ann"}`, bearerOf("rest")...)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil || rec.ID == "" {
		t.Fatalf("create %s: %d %s", status, w.Code, w.Body)
	}
	return rec.ID
}

func TestAVisitorReadsOnlyWhatTheRuleAndPublicAllow(t *testing.T) {
	f := anonBlog(t)
	draft, pub := f.newArticle(t, "draft"), f.newArticle(t, "published")
	f.calls.Store(0)
	list := f.do("GET", "/articles")
	if list.Code != 200 || !strings.Contains(list.Body.String(), "t-published") || strings.Contains(list.Body.String(), "t-draft") {
		t.Fatalf("visitor list: %d %s", list.Code, list.Body)
	}
	if w := f.do("GET", "/articles/"+pub); w.Code != 200 {
		t.Errorf("visitor get published: %d", w.Code)
	}
	if w := f.do("GET", "/articles/"+draft); w.Code != 404 {
		t.Errorf("visitor get draft: %d, want 404 (no oracle)", w.Code)
	}
	if w := f.do("GET", "/articles/"+draft, bearerOf("rest")...); w.Code != 200 {
		t.Errorf("author get own draft: %d", w.Code)
	}
	if w := f.do("GET", "/articles", bearerOf("readonly")...); strings.Contains(w.Body.String(), "t-draft") {
		t.Errorf("another reader sees a draft: %s", w.Body)
	}
	if n := f.calls.Load(); n != 2 {
		t.Errorf("the verifier was called %d times, want 2 (only the two requests with a token)", n)
	}
	if h := list.Header(); h.Get("Cache-Control") != "private, no-cache" || h.Get("Vary") == "" || !strings.Contains(strings.Join(h.Values("Vary"), ","), "Authorization") {
		t.Errorf("visitor cache headers: %v", h)
	}
}

func TestAVisitorIsNeverMoreThanTheTwoKeysSay(t *testing.T) {
	f := anonBlog(t)
	id := f.newArticle(t, "published")
	for _, c := range []struct {
		name, method, path string
		hdr                []string
		want               int
	}{
		{"write", "POST", "/articles", nil, 401},
		{"patch", "PATCH", "/articles/" + id, nil, 401},
		{"delete", "DELETE", "/articles/" + id, nil, 401},
		{"batch", "POST", "/batch", nil, 401},
		{"no Public", "GET", "/memoirs", nil, 401},
		{"unknown path", "GET", "/nothing", nil, 401},
		{"mcp", "GET", "/mcp", nil, 401},
		{"extra segment", "GET", "/articles/a/b", nil, 401},
		{"trailing slash", "GET", "/articles/", nil, 401},
		{"head of a write route", "HEAD", "/batch", nil, 401},
		{"denied by the rule", "GET", "/sealeds", nil, 401},
		{"head of a resource without Public", "HEAD", "/memoirs", nil, 401},
		{"options", "OPTIONS", "/articles", nil, 401},
		{"openapi", "GET", "/openapi.json", nil, 401},
		{"include_deleted", "GET", "/articles?include_deleted=true", nil, 400},
		{"include_deleted false", "GET", "/articles?include_deleted=false", nil, 400},
		{"idempotency key", "GET", "/articles", []string{"Idempotency-Key", "k"}, 400},
		{"empty idempotency key", "GET", "/articles", []string{"Idempotency-Key", ""}, 400},
		{"empty header", "GET", "/articles", []string{"Authorization", ""}, 401},
		{"another scheme", "GET", "/articles", []string{"Authorization", "Basic x"}, 401},
		{"two headers", "GET", "/articles", []string{"Authorization", "Bearer rest", "Authorization", "Bearer rest"}, 400},
		{"lower-case other scheme", "GET", "/articles", []string{"Authorization", "digest x"}, 401},
		{"bad token", "GET", "/articles", bearerOf("nope"), 401},
		{"verifier down", "GET", "/articles", bearerOf("down"), 503},
	} {
		w := f.do(c.method, c.path, c.hdr...)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
		if c.want == 401 && !strings.Contains(w.Header().Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s: no challenge", c.name)
		}
	}
}

func TestAnAnswerToATokenIsPrivateWhateverAMiddlewareSaid(t *testing.T) {
	pub := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=300")
			next.ServeHTTP(w, r)
		})
	})
	f := anonBlog(t, pub)
	if w := f.do("GET", "/articles", bearerOf("rest")...); w.Header().Get("Cache-Control") != "private, no-cache" || !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Authorization") {
		t.Errorf("token answer: Cache-Control %q Vary %q", w.Header().Get("Cache-Control"), w.Header().Get("Vary"))
	}
	if w := f.do("GET", "/articles"); w.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Errorf("visitor answer keeps the middleware's: %q", w.Header().Get("Cache-Control"))
	}
}

func TestAnonymousIsRefusedAtStartWhenItDoesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		schemas []Interface
		auth    bool
	}{
		"no Public":   {[]Interface{Memoir{}}, true},
		"no WithAuth": {[]Interface{Article{}}, false},
	} {
		opts := []Option{InMemory(), WithAnonymous()}
		if c.auth {
			opts = append(opts, WithAuth(authRes, verifier(nil), "https://idp.example.com"))
		}
		a, err := newApp(context.Background(), resourcesOf(t, c.schemas...), envOf(), io.Discard, newConfig(opts))
		if err == nil {
			a.Close()
			t.Errorf("%s: started", name)
		}
	}
	for name, s := range map[string]Interface{"Public with no rule": PublicNoRule{}, "Public names a write": PublicWrite{}, "Public names nothing": PublicEmpty{}, "Public of the wrong type": PublicWrong{}, "Public names a get and a delete": PublicMixed{}} {
		if _, err := resources([]Interface{s}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

type PublicNoRule struct{ Schema }

func (PublicNoRule) Fields() []Field { return []Field{String("a").MaxLen(5)} }
func (PublicNoRule) Public() []Op    { return []Op{OpGet} }

type PublicWrite struct{ Memoir }

func (PublicWrite) Public() []Op { return []Op{OpCreate} }

// Sealed is Public but its rule refuses a visitor: the answer is the 401 of a request without a token, not a 403.
type Sealed struct{ Schema }

func (Sealed) Fields() []Field { return []Field{String("a").MaxLen(5)} }
func (Sealed) Public() []Op    { return []Op{OpList} }
func (Sealed) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Anonymous {
			return Deny(), nil
		}
		return Allow(), nil
	}
}

type PublicEmpty struct{ Memoir }

func (PublicEmpty) Public() []Op { return nil }

type PublicWrong struct{ Memoir }

func (PublicWrong) Public() []string { return []string{"get"} }

type PublicMixed struct{ Memoir }

func (PublicMixed) Public() []Op { return []Op{OpGet, OpDelete} }

func TestTheCacheWriterAddsVaryOnFlushAndKeepsNoStore(t *testing.T) {
	rec := httptest.NewRecorder()
	w := &cacheWriter{ResponseWriter: rec, private: true}
	w.Header().Set("Cache-Control", "no-store")
	w.Flush()
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Vary") != "Authorization" || !rec.Flushed {
		t.Errorf("flush: %v flushed=%v", rec.Header(), rec.Flushed)
	}
	if w.Unwrap() != rec {
		t.Error("Unwrap does not give the writer")
	}
}

// Chest holds a Secret and is read by a visitor: the secret is never in an answer and no filter, sort or search can probe it.
type Chest struct{ Schema }

func (Chest) Fields() []Field { return []Field{String("name").MaxLen(20), String("pin").Secret()} }
func (Chest) Public() []Op    { return []Op{OpGet, OpList} }
func (Chest) Policy() Rule {
	return func(ctx context.Context, _ Reader, req Request) (Decision, error) {
		if _, ok := PrincipalFrom(ctx); req.Anonymous || ok {
			return Allow(), nil
		}
		return Deny(), nil
	}
}

func TestAVisitorCannotReadOrProbeASecret(t *testing.T) {
	f := newAuth(t, nil, []Interface{Chest{}}, WithAnonymous())
	w := f.send(t, "/chests", `{"name":"v","pin":"s3cr3t-PIN-42"}`, bearerOf("rest")...)
	var rec struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &rec)
	if w.Code != 201 || rec.ID == "" {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/chests", "/chests/" + rec.ID, "/chests?pin=s3cr3t-PIN-42", "/chests?q=s3cr3t", "/chests?sort=pin", "/chests?sort=-pin", "/chests?pin[gte]=a"} {
		w := f.do("GET", path)
		if strings.Contains(w.Body.String(), "s3cr3t") || (w.Code == 200 && strings.Contains(w.Body.String(), `"pin"`)) {
			t.Errorf("%s: %d leaks the secret: %s", path, w.Code, w.Body)
		}
	}
	hit, miss := f.do("GET", "/chests?pin=s3cr3t-PIN-42"), f.do("GET", "/chests?pin=nope")
	if hit.Code != miss.Code || strings.ReplaceAll(hit.Body.String(), "s3cr3t-PIN-42", "nope") != miss.Body.String() {
		t.Errorf("a filter on the secret tells a match from a miss: %d %s / %d %s", hit.Code, hit.Body, miss.Code, miss.Body)
	}
}

// A visitor is shown the read controls its rule allows and no write control.
func TestAVisitorIsShownOnlyTheReadControls(t *testing.T) {
	f := anonBlog(t)
	id := f.newArticle(t, "published")
	for _, path := range []string{"/articles", "/articles/" + id} {
		w := f.do("GET", path, "Accept", "application/vnd.z0+json")
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		for _, bad := range []string{`"PATCH"`, `"PUT"`, `"DELETE"`, `"POST"`, `"update"`, `"delete"`, `"create"`} {
			if strings.Contains(w.Body.String(), bad) {
				t.Errorf("%s: a visitor is offered %s: %s", path, bad, w.Body)
			}
		}
	}
}

func TestTheExplorerAndTheDiscoveryStayOpenToAVisitor(t *testing.T) {
	f := anonBlog(t)
	for _, p := range []string{"/_explorer", "/healthz", "/.well-known/oauth-protected-resource"} {
		if w := f.do("GET", p); w.Code != 200 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if f.calls.Load() != 0 {
		t.Errorf("the verifier was asked %d times", f.calls.Load())
	}
}

func TestTheCacheWriterFixesTheHeadersOnce(t *testing.T) {
	rec := httptest.NewRecorder()
	w := &cacheWriter{ResponseWriter: rec, private: true}
	w.WriteHeader(200)
	_, _ = w.Write([]byte("a"))
	_, _ = w.Write([]byte("b"))
	if v := rec.Header().Values("Vary"); len(v) != 1 {
		t.Errorf("Vary %v, want one value", v)
	}
}

func TestAVisitorAnswerOfAnErrorHasVaryToo(t *testing.T) {
	f := anonBlog(t)
	for _, p := range []string{"/articles/0b7b2c3a-0000-4000-8000-000000000001", "/memoirs", "/nothing"} {
		if w := f.do("GET", p); !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Authorization") {
			t.Errorf("%s: Vary %v", p, w.Header().Values("Vary"))
		}
	}
}

// Leaflet is Public and has an edge to Memoir, which allows everyone and declares no Public: a visitor's expand must not embed it.
type Leaflet struct{ Schema }

func (Leaflet) Fields() []Field { return []Field{String("title").MaxLen(20)} }
func (Leaflet) Edges() []Edge   { return []Edge{To("memoir", Memoir{})} }
func (Leaflet) Public() []Op    { return []Op{OpGet, OpList} }
func (Leaflet) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

func TestAVisitorsExpandChecksTheTargetsOwnPublic(t *testing.T) {
	f := anonBlog(t)
	mem := f.send(t, "/memoirs", `{"text":"top-secret-memoir"}`, bearerOf("rest")...)
	var m struct{ ID string }
	_ = json.Unmarshal(mem.Body.Bytes(), &m)
	pg := f.send(t, "/leaflets", `{"title":"p","memoir_id":"`+m.ID+`"}`, bearerOf("rest")...)
	var p struct{ ID string }
	_ = json.Unmarshal(pg.Body.Bytes(), &p)
	if m.ID == "" || p.ID == "" {
		t.Fatalf("setup: %d %s / %d %s", mem.Code, mem.Body, pg.Code, pg.Body)
	}
	hy := []string{"Accept", "application/vnd.z0+json"}
	for _, path := range []string{"/leaflets/" + p.ID + "?expand=memoir", "/leaflets?expand=memoir"} {
		if w := f.do("GET", path, hy...); w.Code != 200 || strings.Contains(w.Body.String(), "top-secret") {
			t.Errorf("visitor %s: %d, the memoir was embedded or the page refused: %s", path, w.Code, w.Body)
		}
		if w := f.do("GET", path, append(hy, bearerOf("rest")...)...); !strings.Contains(w.Body.String(), "top-secret-memoir") {
			t.Errorf("token %s: the memoir is not embedded (the test proves nothing): %d %s", path, w.Code, w.Body)
		}
	}
	// expand is one hop: a path through the target is refused, and no second level exists to gate
	if w := f.do("GET", "/leaflets/"+p.ID+"?expand=memoir.leaflet", hy...); w.Code != 400 {
		t.Errorf("a nested expand: %d, want 400", w.Code)
	}
}

func TestAHeadIsJudgedLikeAGet(t *testing.T) {
	f := anonBlog(t)
	for path, want := range map[string]int{"/articles": 200, "/memoirs": 401, "/nothing": 401, "/articles?include_deleted=true": 400} {
		if w := f.do("HEAD", path); w.Code != want {
			t.Errorf("HEAD %s: %d (want %d)", path, w.Code, want)
		}
	}
}

// Every refusal and every error answer says Vary: Authorization and keeps no-store, so a shared cache stores none of them.
func TestEveryErrorAnswerSaysVaryAndKeepsNoStore(t *testing.T) {
	f := anonBlog(t)
	absent := "/articles/0b7b2c3a-0000-4000-8000-000000000001"
	for name, c := range map[string]struct {
		path string
		hdr  []string
		want int
	}{
		"bad token":     {"/articles", bearerOf("nope"), 401},
		"verifier down": {"/articles", bearerOf("down"), 503},
		"malformed":     {"/articles", []string{"Authorization", "Bearer a b"}, 400},
		"absent record": {absent, bearerOf("rest"), 404},
		"bad query":     {"/articles?limit=x", bearerOf("rest"), 400},
		"visitor 401":   {"/memoirs", nil, 401},
		"visitor 404":   {absent, nil, 404},
		"visitor 400":   {"/articles?include_deleted=true", nil, 400},
		"unknown path":  {"/nothing", bearerOf("rest"), 404},
	} {
		w := f.do("GET", c.path, c.hdr...)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", name, w.Code, c.want, w.Body)
		}
		if c.want >= 400 && (!strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Authorization") || !strings.Contains(w.Header().Get("Cache-Control"), "no-store")) {
			t.Errorf("%s: Vary %q, Cache-Control %q", name, w.Header().Values("Vary"), w.Header().Get("Cache-Control"))
		}
	}
}

// varies says whether an answer carries Vary: Authorization.
func varies(h http.Header) bool {
	return strings.Contains(strings.Join(h.Values("Vary"), ","), "Authorization")
}

// A 1xx answer (103 Early Hints sent by a middleware) is not the answer: the cache headers are still fixed at the final one.
func TestAnEarlyHintsDoesNotDisarmTheCacheWriter(t *testing.T) {
	hint := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Set("Cache-Control", "public, max-age=300")
			next.ServeHTTP(w, r)
		})
	})
	f := anonBlog(t, hint)
	srv := httptest.NewServer(f.app)
	t.Cleanup(srv.Close)
	absent := "/articles/0b7b2c3a-0000-4000-8000-000000000001"
	for _, c := range []struct {
		name, path string
		token      bool
		code       int
		cache      string
	}{
		{"token 200", "/articles", true, 200, "private, no-cache"},
		{"token 404", absent, true, 404, "no-store"},
		{"visitor 200", "/articles", false, 200, "public, max-age=300"},
		{"visitor 404", absent, false, 404, "no-store"},
	} {
		req, _ := http.NewRequest("GET", srv.URL+c.path, nil)
		req.Host = "localhost"
		if c.token {
			req.Header.Set("Authorization", "Bearer rest")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != c.code || res.Header.Get("Cache-Control") != c.cache || !varies(res.Header) {
			t.Errorf("%s: %d Cache-Control %q Vary %q, want %d %q with Vary: Authorization", c.name, res.StatusCode, res.Header.Get("Cache-Control"), res.Header.Values("Vary"), c.code, c.cache)
		}
	}
}

// A middleware that answers with Write alone, no WriteHeader, still gets the cache headers of a token's answer.
func TestAWriteWithNoWriteHeaderIsFixedToo(t *testing.T) {
	raw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/raw" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=300")
			_, _ = w.Write([]byte("x"))
		})
	})
	f := anonBlog(t, raw)
	w := f.do("GET", "/raw", bearerOf("rest")...)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-cache" || !varies(w.Header()) {
		t.Errorf("raw write: %d Cache-Control %q Vary %q", w.Code, w.Header().Get("Cache-Control"), w.Header().Values("Vary"))
	}
}

// strictVisitor allows everything and refuses a visitor that is not what the docs promise: Request.Actor "" and no Principal.
func strictVisitor(ctx context.Context, _ Reader, req Request) (Decision, error) {
	if _, ok := PrincipalFrom(ctx); req.Anonymous && (ok || req.Actor != "") {
		return Deny(), nil
	}
	return Allow(), nil
}

// Rack is Public for list only, Plate for get only: the two are told apart by a visitor.
type Rack struct{ Schema }

func (Rack) Fields() []Field { return []Field{String("a").MaxLen(5)} }
func (Rack) Public() []Op    { return []Op{OpList} }
func (Rack) Policy() Rule    { return strictVisitor }

type Plate struct{ Schema }

func (Plate) Fields() []Field { return []Field{String("a").MaxLen(5)} }
func (Plate) Public() []Op    { return []Op{OpGet} }
func (Plate) Policy() Rule    { return strictVisitor }

func TestAVisitorGetsOnlyTheOperationThatPublicNames(t *testing.T) {
	f := newAuth(t, nil, []Interface{Rack{}, Plate{}}, WithAnonymous())
	id := func(path string) string {
		w := f.send(t, path, `{"a":"x"}`, bearerOf("rest")...)
		var rec struct{ ID string }
		if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil {
			t.Fatalf("create %s: %d %s", path, w.Code, w.Body)
		}
		return rec.ID
	}
	rack, plate := id("/racks"), id("/plates")
	// the visitor's Request.Actor is "" and it has no Principal: strictVisitor refuses it otherwise, so a 200 proves both
	for path, want := range map[string]int{
		"/racks": 200, "/racks/" + rack: 401,
		"/plates/" + plate: 200, "/plates": 401,
	} {
		if w := f.do("GET", path); w.Code != want {
			t.Errorf("visitor GET %s: %d, want %d: %s", path, w.Code, want, w.Body)
		}
	}
}

type PublicUpdate struct{ Memoir }

func (PublicUpdate) Public() []Op { return []Op{OpUpdate} }

type PublicPatch struct{ Memoir }

func (PublicPatch) Public() []Op { return []Op{OpPatch} }

type PublicRestore struct{ Memoir }

func (PublicRestore) Public() []Op { return []Op{OpRestore} }

func TestPublicNamesNoWriteAtAll(t *testing.T) {
	for name, s := range map[string]Interface{"update": PublicUpdate{}, "patch": PublicPatch{}, "restore": PublicRestore{}} {
		if _, err := resources([]Interface{s}); err == nil {
			t.Errorf("Public names %s: accepted", name)
		}
	}
}

// A middleware's own no-cache (or any no-* directive but no-store) does not make a token's answer private.
func TestAMiddlewaresNoCacheDoesNotLeaveATokenAnswerShared(t *testing.T) {
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, no-cache")
			next.ServeHTTP(w, r)
		})
	})
	f := anonBlog(t, mw)
	if w := f.do("GET", "/articles", bearerOf("rest")...); w.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("token answer: Cache-Control %q", w.Header().Get("Cache-Control"))
	}
}
