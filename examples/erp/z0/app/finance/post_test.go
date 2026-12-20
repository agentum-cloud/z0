// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestPostRefusesRedirect (the G1 review's bank client): a bank that answers a redirect is an error, and the target it points at is never
// called (no POST, no transfer, no key goes there); an answer past the bound is an error too, never read whole.
func TestPostRefusesRedirect(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"ref":"EVIL"}`))
	}))
	defer target.Close()
	bank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			_, _ = w.Write([]byte(`{"ref":"` + strings.Repeat("a", maxAnswer) + `"}`))
			return
		}
		http.Redirect(w, r, target.URL+"/internal/admin", http.StatusTemporaryRedirect)
	}))
	defer bank.Close()
	tr := Transfer{Key: "k1", Amount: "100.00", Lines: 1}
	if ref, err := post(context.Background(), bank.URL+"/pay", tr); err == nil || ref != "" {
		t.Errorf("a redirecting bank: %q %v", ref, err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the redirect's target was called %d times", n)
	}
	if ref, err := post(context.Background(), bank.URL+"/big", tr); err == nil {
		t.Errorf("an answer past the bound: %d bytes of ref", len(ref))
	}
}
