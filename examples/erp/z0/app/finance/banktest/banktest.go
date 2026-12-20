// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package banktest is a bank for the tests of the ERP: an HTTP server that the record bank_connection points at, which holds each transfer
// once by its key (as a bank deduplicates by an idempotency key) and can lose its first answer to each key.
package banktest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/examples/erp/z0/app/finance"
)

// Bank is the bank of one test.
type Bank struct {
	*httptest.Server
	mu    sync.Mutex
	held  map[string]finance.Transfer // by key: what the bank holds
	refs  map[string]string           // by key: the reference it gave
	calls map[string]int              // by key: how many posts it got
	drop  bool                        // lose the first answer to each key
}

// New starts a bank for the test t, stopped at its end.
func New(t testing.TB) *Bank {
	b := &Bank{held: map[string]finance.Transfer{}, refs: map[string]string{}, calls: map[string]int{}}
	b.Server = httptest.NewServer(http.HandlerFunc(b.serve))
	t.Cleanup(b.Close)
	return b
}

// DropFirstAnswers makes the bank lose its first answer to each key: it holds the transfer, then closes the connection without a word.
func (b *Bank) DropFirstAnswers() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.drop = true
}

func (b *Bank) serve(w http.ResponseWriter, r *http.Request) {
	var t finance.Transfer
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil || t.Key == "" || t.Key != r.Header.Get("Idempotency-Key") {
		http.Error(w, "bad transfer", http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	b.calls[t.Key]++
	if _, ok := b.held[t.Key]; !ok {
		b.held[t.Key], b.refs[t.Key] = t, fmt.Sprintf("BANK-%d", len(b.held)+1)
	}
	ref, lose := b.refs[t.Key], b.drop && b.calls[t.Key] == 1
	b.mu.Unlock()
	if hj, ok := w.(http.Hijacker); lose && ok {
		if conn, _, err := hj.Hijack(); err == nil {
			_ = conn.Close() // the answer is lost on the way back: the bank holds the transfer, the sender does not know it
			return
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"ref": ref})
}

// Held is what the bank holds, by key.
func (b *Bank) Held() map[string]finance.Transfer {
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.held)
}

// Calls is how many posts the bank got for the key.
func (b *Bank) Calls(key string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls[key]
}
