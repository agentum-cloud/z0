// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// fetchLimit ends a request for the key set that a client without a timeout would leave open: no other starts while it runs.
const fetchLimit = time.Minute

// errNoMatch is a token that no key of the set the provider has verifies.
var errNoMatch = errors.New("oidc: no key verifies")

// remote is the key set of a provider, cached. A token no cached key verifies asks for the set again: one request is in flight at a
// time and the others wait for it, and there is at most one per interval, so that a client that sends random key ids does not make one
// each. Within the interval the answer is the last outcome: after a failure the same failure, so that an outage stays an outage
// (503) and does not turn into refused tokens.
// ponytail: one request per interval; a token bucket if a provider rotates keys more than once an interval.
type remote struct {
	url    string
	client *http.Client
	algs   []string
	every  time.Duration
	now    func() time.Time

	mu     sync.Mutex
	keys   jose.Keys     // of the last key set that was read
	err    error         // of the last request that ended; nil when it gave a key set with a key to use
	last   time.Time     // when the last request began
	flight chan struct{} // closed when the request in flight ends; nil when there is none
}

// verify returns the payload of a token a key of the provider signed. errNoMatch refuses the token; any other error says that the keys
// could not be had.
func (r *remote) verify(ctx context.Context, token string) ([]byte, error) {
	r.mu.Lock()
	keys := r.keys
	r.mu.Unlock()
	if _, payload, err := keys.Verify(token, r.algs); err == nil {
		return payload, nil
	}
	keys, err := r.refresh(ctx)
	if _, payload, e := keys.Verify(token, r.algs); e == nil {
		return payload, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errNoMatch
}

// refresh asks for the key set if the interval allows it, waits for the request in flight and returns what is then known. The request
// is not the caller's: a caller that goes away gets its own context's error and the request goes on.
func (r *remote) refresh(ctx context.Context) (jose.Keys, error) {
	r.mu.Lock()
	if r.flight == nil && (r.last.IsZero() || r.now().Sub(r.last) >= r.every) {
		r.last, r.flight = r.now(), make(chan struct{})
		go r.fetch(context.WithoutCancel(ctx), r.flight)
	}
	flight := r.flight
	r.mu.Unlock()
	if flight != nil {
		select {
		case <-flight:
		case <-ctx.Done():
		}
	}
	if err := ctx.Err(); err != nil {
		return jose.Keys{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.keys, r.err
}

func (r *remote) fetch(ctx context.Context, done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	var keys jose.Keys
	b, err := get(ctx, r.client, r.url)
	if err == nil {
		keys, err = jose.ParseForeignJWKS(b, r.algs)
	}
	r.mu.Lock()
	// A set that was read and holds no key replaces the cache (the provider took its keys away); a request that failed leaves it.
	if err == nil || errors.Is(err, jose.ErrNoKeys) {
		r.keys = keys
	}
	r.err, r.flight = err, nil
	r.mu.Unlock()
	close(done)
}

// get is the body of a 200 answer of at most maxBody bytes.
func get(ctx context.Context, hc *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, clipped{err}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, clipped{err}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	switch {
	case err != nil:
		return nil, clipped{err}
	case len(b) > maxBody:
		return nil, errors.New("the answer is over 1 MiB")
	}
	return b, nil
}
