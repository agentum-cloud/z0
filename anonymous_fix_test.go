// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
