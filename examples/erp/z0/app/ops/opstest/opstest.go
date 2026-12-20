// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package opstest is the outside parties of the ERP's ops tests in one HTTP server: the payment gateway, the carrier and the e-signature
// service, each at its own path (/gateway, /carrier, /esign), where the records party_connection point. It holds each message once by its key
// (as a party deduplicates by an idempotency key) and answers a reference; the gateway also answers when its payment link expires.
package opstest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/z0/app/ops"
)

// Parties are the parties of one test.
type Parties struct {
	*httptest.Server
	mu    sync.Mutex
	held  map[string]ops.Message // by key
	refs  map[string]string      // by key
	calls map[string]int         // by key
	link  time.Duration          // how long the gateway's payment link lives
}

// New starts the parties for the test t, stopped at its end; a payment link lives an hour.
func New(t testing.TB) *Parties {
	p := &Parties{held: map[string]ops.Message{}, refs: map[string]string{}, calls: map[string]int{}, link: time.Hour}
	p.Server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.Close)
	return p
}

// LinkLives sets how long the gateway's payment links live from their post.
func (p *Parties) LinkLives(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.link = d
}

func (p *Parties) serve(w http.ResponseWriter, r *http.Request) {
	var m ops.Message
	party := strings.TrimPrefix(r.URL.Path, "/")
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil || m.Key == "" || m.Key != r.Header.Get("Idempotency-Key") || m.Party != party {
		http.Error(w, "bad message", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	p.calls[m.Key]++
	if _, ok := p.held[m.Key]; !ok {
		p.held[m.Key], p.refs[m.Key] = m, fmt.Sprintf("%s-%d", strings.ToUpper(party), len(p.held)+1)
	}
	a := ops.Answer{Ref: p.refs[m.Key]}
	if party == "gateway" {
		a.ExpiresAt = time.Now().Add(p.link).UTC().Format(time.RFC3339)
	}
	p.mu.Unlock()
	_ = json.NewEncoder(w).Encode(a)
}

// Held is the message the parties hold under the key, and how many posts they got for it.
func (p *Parties) Held(key string) (ops.Message, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.held[key], p.calls[key]
}
