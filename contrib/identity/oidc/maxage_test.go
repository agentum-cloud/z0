// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"sync"
	"testing"
	"time"
)

// unpublishFirst makes the provider take its first key out of the set.
func (p *provider) unpublishFirst() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.published = p.published[1:]
}

func hitsOf(t *testing.T, p *provider, want int32) {
	t.Helper()
	if got := p.jwksHits.Load(); got != want {
		t.Fatalf("%d requests for the key set, want %d", got, want)
	}
}

func TestRemovedKeyRefusedAfterMaxAge(t *testing.T) {
	t.Parallel()
	a, b := newKey(t, "a", "RS256"), newKey(t, "b", "ES256")
	p := newProvider(t, a, b)
	v, c := verifierOf(t, p) // the default max age is one hour
	claims := p.claims("exp", t0.Add(48*time.Hour).Unix())
	accept(t, v, a.sign(t, claims))
	hitsOf(t, p, 1)

	p.unpublishFirst() // the issuer removes a and adds nothing
	c.advance(59 * time.Minute)
	accept(t, v, a.sign(t, claims)) // the cache is younger than the max age: no request
	hitsOf(t, p, 1)

	c.advance(2 * time.Minute)
	refuse(t, v, a.sign(t, claims)) // the set is read again with no unknown kid to ask for it
	hitsOf(t, p, 2)
	accept(t, v, b.sign(t, claims))
	hitsOf(t, p, 2)
}

func TestMaxAgeKeepsSetWhenIssuerDown(t *testing.T) {
	t.Parallel()
	a := newKey(t, "a", "RS256")
	p := newProvider(t, a)
	v, c := verifierOf(t, p, WithKeyMaxAge(time.Hour))
	claims := p.claims("exp", t0.Add(48*time.Hour).Unix())
	accept(t, v, a.sign(t, claims))

	p.jwksStatus.Store(503)
	c.advance(61 * time.Minute)
	for range 5 {
		accept(t, v, a.sign(t, claims)) // the old set still verifies
	}
	hitsOf(t, p, 2) // one failed fetch, then none inside the interval

	c.advance(11 * time.Second)
	accept(t, v, a.sign(t, claims))
	hitsOf(t, p, 3) // one fetch per interval

	p.jwksStatus.Store(0)
	c.advance(11 * time.Second)
	accept(t, v, a.sign(t, claims))
	hitsOf(t, p, 4)
	accept(t, v, a.sign(t, claims)) // the set is fresh again
	hitsOf(t, p, 4)
}

func TestMaxAgeRateLimited(t *testing.T) {
	t.Parallel()
	a := newKey(t, "a", "RS256")
	p := newProvider(t, a)
	v, c := verifierOf(t, p, WithKeyMaxAge(time.Minute))
	claims := p.claims()
	accept(t, v, a.sign(t, claims))
	c.advance(2 * time.Minute)
	tok := a.sign(t, p.claims("exp", t0.Add(time.Hour).Unix()))
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if _, err := v(context.Background(), tok); err != nil {
				t.Errorf("refused: %v", err)
			}
		})
	}
	wg.Wait()
	hitsOf(t, p, 2)
}

func TestKeyMaxAgeIsPositive(t *testing.T) {
	t.Parallel()
	p := newProvider(t, newKey(t, "a", "RS256"))
	for _, d := range []time.Duration{0, -time.Second} {
		if _, err := New(context.Background(), p.srv.URL, WithKeyMaxAge(d)); err == nil {
			t.Errorf("WithKeyMaxAge(%v) was accepted", d)
		}
	}
}
