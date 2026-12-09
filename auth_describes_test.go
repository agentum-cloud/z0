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

// TestAuthTheAPIDescribesItsAuthentication: with WithAuth the OpenAPI document needs a token like everything else and says what
// the token is; the explorer page is public and carries the marker that shows its token field. Without WithAuth neither says a word.
func TestAuthTheAPIDescribesItsAuthentication(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Order{}})
	if w := f.do("GET", "/openapi.json"); w.Code != 401 || !strings.Contains(w.Header().Get("WWW-Authenticate"), `resource_metadata="`+authMeta+`"`) {
		t.Errorf("/openapi.json with no token: %d %v", w.Code, w.Header())
	}
	w := f.do("GET", "/openapi.json", bearerOf("rest")...)
	if w.Code != 200 {
		t.Fatalf("/openapi.json with a token: %d %s", w.Code, w.Body)
	}
	var doc struct {
		Security   []map[string][]string
		Components struct {
			SecuritySchemes map[string]map[string]any
			Responses       map[string]any
		}
		Paths map[string]map[string]any
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if s := doc.Components.SecuritySchemes["bearer"]; s["type"] != "http" || s["scheme"] != "bearer" || len(doc.Security) != 1 || doc.Security[0]["bearer"] == nil {
		t.Errorf("scheme %v, security %v", doc.Components.SecuritySchemes, doc.Security)
	}
	if doc.Components.Responses["Unauthorized"] == nil || !strings.Contains(w.Body.String(), `"unauthorized"`) {
		t.Error("no Unauthorized response, or no unauthorized code")
	}
	if p := f.do("GET", "/_explorer"); p.Code != 200 || !strings.Contains(p.Body.String(), `<meta name="z0-auth" content="bearer">`) {
		t.Errorf("explorer with WithAuth: %d, no marker", p.Code)
	}

	plain, err := newApp(context.Background(), resourcesOf(t, Bare{}), envOf(), io.Discard, newConfig([]Option{withOpenRules(), pgStore(t, []Interface{Bare{}}, withOpenRules()), pgStore(t, []Interface{Bare{}}, withOpenRules(), pgStore(t, []Interface{Bare{}}, withOpenRules())), pgStore(t, []Interface{Bare{}}, withOpenRules(), pgStore(t, []Interface{Bare{}}, withOpenRules()), pgStore(t, []Interface{Bare{}}, withOpenRules(), pgStore(t, []Interface{Bare{}}, withOpenRules())))}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(plain.Close)
	for path, bad := range map[string]string{"/openapi.json": "bearer", "/_explorer": `<meta name="z0-auth"`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "localhost"
		plain.ServeHTTP(rec, req)
		if rec.Code != 200 || strings.Contains(strings.ToLower(rec.Body.String()), bad) || strings.Contains(rec.Body.String(), "unauthorized") {
			t.Errorf("%s without WithAuth: %d, mentions %q or unauthorized", path, rec.Code, bad)
		}
	}
}

// Bare has no Policy: the assembly closes it.
type Bare struct{ Schema }

func (Bare) Fields() []Field { return []Field{String("n").MaxLen(10)} }

// Bare2 is a second resource with no Policy.
type Bare2 struct{ Schema }

func (Bare2) Fields() []Field { return []Field{String("n").MaxLen(10)} }
