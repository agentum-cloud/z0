// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// capBody makes a response of more than maxBody bytes an error while it is read, instead of an unbounded read of go-oidc.
type capBody struct{ base http.RoundTripper }

func (c capBody) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(r)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, maxBody)
	}
	return resp, err
}

// errThrottled is what a request for the key set gets when the last one was less than the refresh time ago and did not fail.
var errThrottled = errors.New("oidc: key set was fetched a moment ago")

// errNoKeys is a key set that holds no key to verify with: the provider's problem, not the token's.
var errNoKeys = errors.New("oidc: the key set holds no usable key (its keys are not signature keys of an allowed algorithm and curve)")

// gate is the transport of the key set. go-oidc asks for the keys again on every token whose key it does not hold, with no limit
// but one request at a time: the gate lets one request through per interval. When the one before failed, the same failure is
// the answer until the interval is over, so that an outage stays an outage (503) and does not turn into refused tokens.
// ponytail: one mutex around a time and an error; a token bucket if a provider rotates keys more than once an interval.
type gate struct {
	base  http.RoundTripper
	every time.Duration
	now   func() time.Time
	algs  []jose.SignatureAlgorithm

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
	g.last = g.now() // g.err stays until the key set that follows is READ: a token that finds it later must not see it cleared by a fetch that has just begun
	g.mu.Unlock()

	resp, err := g.base.RoundTrip(r)
	switch {
	case err != nil:
		g.fail(err)
	case resp.StatusCode != http.StatusOK:
		g.fail(fmt.Errorf("oidc: key set answered %s", resp.Status))
	default:
		return g.checked(resp)
	}
	return resp, err
}

// checked reads the key set, which is capped, and hands go-oidc the keys that may verify an allowed algorithm and no other (a key for
// encryption, or of a kind no allowed algorithm uses, would else verify a token). When there is none the key set is the provider's
// failure (errNoKeys), not a verdict on the token. What is not a key set is left to go-oidc, whose error is an outage as well.
func (g *gate) checked(resp *http.Response) (*http.Response, error) {
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		g.fail(err)
		return nil, err
	}
	var set jose.JSONWebKeySet
	var failure error // one write of the outcome, so that no reader sees it half way
	if json.Unmarshal(b, &set) == nil {
		set.Keys = slices.DeleteFunc(set.Keys, func(k jose.JSONWebKey) bool { return !g.usable(k) })
		if len(set.Keys) == 0 {
			failure = errNoKeys
		}
		if b, err = json.Marshal(set); err != nil {
			g.fail(err)
			return nil, err
		}
	}
	g.fail(failure)
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return resp, nil
}

// minRSABits is the shortest RSA key a key set may hold (NIST SP 800-131A): a shorter one is skipped like an unusable key.
const minRSABits = 2048

// usable is a key that may verify: for signatures (use sig or none), of a kind one of the allowed algorithms uses.
func (g *gate) usable(k jose.JSONWebKey) bool {
	if k.Use != "" && k.Use != "sig" {
		return false
	}
	return slices.ContainsFunc(g.algs, func(a jose.SignatureAlgorithm) bool {
		switch pub := k.Key.(type) {
		case *rsa.PublicKey:
			return pub.N.BitLen() >= minRSABits && (strings.HasPrefix(string(a), "RS") || strings.HasPrefix(string(a), "PS"))
		case *ecdsa.PublicKey:
			return curves[a] != nil && pub.Curve == curves[a]
		case ed25519.PublicKey:
			return a == jose.EdDSA
		}
		return false
	})
}

// curves is the curve each ECDSA algorithm signs on (RFC 7518 section 3.4).
var curves = map[jose.SignatureAlgorithm]elliptic.Curve{jose.ES256: elliptic.P256(), jose.ES384: elliptic.P384(), jose.ES512: elliptic.P521()}

// failure is the failure of the last request for the keys, nil when it gave a key set.
func (g *gate) failure() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.err
}

// fail records that the last request for the keys did not give a key set (the transport, the status, the body or the JSON).
func (g *gate) fail(err error) {
	g.mu.Lock()
	g.err = err
	g.mu.Unlock()
}
