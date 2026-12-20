// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestPostRefusesRedirect (M1, the review's probe F): a party that answers a redirect is an error, and the target it points at is never
// called (no POST, no body, no key goes there); an answer past the bound is an error too, never read whole.
func TestPostRefusesRedirect(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"ref":"EVIL"}`))
	}))
	defer target.Close()
	party := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			_, _ = w.Write([]byte(`{"ref":"` + strings.Repeat("a", maxAnswer) + `"}`))
			return
		}
		http.Redirect(w, r, target.URL+"/internal/admin", http.StatusTemporaryRedirect)
	}))
	defer party.Close()
	m := Message{Key: "k1", Party: "gateway", Amount: "30.00"}
	if a, err := post(context.Background(), party.URL+"/gateway", m); err == nil || a.Ref != "" {
		t.Errorf("a redirecting party: %v %v", a, err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the redirect's target was called %d times", n)
	}
	if a, err := post(context.Background(), party.URL+"/big", m); err == nil {
		t.Errorf("an answer past the bound: %d bytes of ref", len(a.Ref))
	}
}
