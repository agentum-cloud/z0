// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// capBody makes a response of more than maxBody bytes an error while it is read, instead of an unbounded read of go-oidc.
type capBody struct{ base http.RoundTripper }

func (c capBody) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := secure(r.URL.String()); err != nil { // belt and braces: whatever the client is about to fetch obeys the rule
		return nil, fmt.Errorf("oidc: %w", err)
	}
	resp, err := c.base.RoundTrip(r)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, maxBody)
	}
	return resp, err
}

// errThrottled is what a request for the key set gets when the last one was less than the refresh time ago and did not fail.
var errThrottled = errors.New("oidc: key set was fetched a moment ago")

// gate is the transport of the key set. go-oidc asks for the keys again on every token whose key it does not hold, with no limit
// but one request at a time: the gate lets one request through per interval. When the one before failed, the same failure is
// the answer until the interval is over, so that an outage stays an outage (503) and does not turn into refused tokens.
// ponytail: one mutex around a time and an error; a token bucket if a provider rotates keys more than once an interval.
type gate struct {
	base  http.RoundTripper
	every time.Duration
	now   func() time.Time

	mu   sync.Mutex
	last time.Time
	err  error
}

func (g *gate) RoundTrip(r *http.Request) (*http.Response, error) {
	g.mu.Lock()
	if !g.last.IsZero() && g.now().Sub(g.last) < g.every {
		err := g.err
		g.mu.Unlock()
		if err == nil {
			err = errThrottled
		}
		return nil, err
	}
	g.last, g.err = g.now(), nil
	g.mu.Unlock()

	resp, err := g.base.RoundTrip(r)
	switch {
	case err != nil:
		g.fail(err)
	case resp.StatusCode != http.StatusOK:
		g.fail(fmt.Errorf("oidc: key set answered %s", resp.Status))
	}
	return resp, err
}

// fail records that the last request for the keys did not give a key set (the transport, the status, the body or the JSON).
func (g *gate) fail(err error) {
	g.mu.Lock()
	g.err = err
	g.mu.Unlock()
}
