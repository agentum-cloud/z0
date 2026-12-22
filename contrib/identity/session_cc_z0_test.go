// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"net/url"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// client_credentials is an issue too, asked as the client's actor with no user, the client's kind and the methods [].

// machine makes a service client that acts as a user and returns the form of its token request.
func (r *regRig) machine(t *testing.T) url.Values {
	t.Helper()
	ctx := context.Background()
	actor, err := identity.AddNonPerson(ctx, r.pool, "robot@example.com")
	if err != nil {
		t.Fatal(err)
	}
	cid, secret, err := identity.AddClient(ctx, r.pool, identity.ClientSpec{Name: "Robot", Method: "client_secret_post", Scopes: []string{"notes:read"}, Actor: actor, Ceiling: "service"})
	if err != nil {
		t.Fatal(err)
	}
	return url.Values{"grant_type": {"client_credentials"}, "client_id": {cid}, "client_secret": {secret}}
}

func (r *regRig) setSession(t *testing.T, rows ...string) {
	t.Helper()
	setTable(t, r.srv.URL, "session", rowsTable("", append([]string{moduleWritesSession}, rows...)...))
}

func (r *regRig) token(t *testing.T, form url.Values) (int, map[string]any) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/token", "application/x-www-form-urlencoded", form.Encode())
	return c, out
}

// A row on the kind refuses a client_credentials grant with unauthorized_client and issues no token; a table that allows gives one.
func TestClientCredentialsAsked(t *testing.T) {
	t.Parallel()
	r := newRegRig(t, false, 10, 100)
	form := r.machine(t)
	before := r.count(t)
	r.setSession(t, `{"key":"no-services","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"service"}]},"then":{"effect":"deny"}}`, issueRow)
	if c, out := r.token(t, form); c != 400 || s(out, "error") != "unauthorized_client" || r.count(t) != before {
		t.Errorf("a service refused by a row: %d %v (%d tokens, were %d)", c, out, r.count(t), before)
	}
	r.setSession(t, issueRow)
	if c, out := r.token(t, form); c != 200 || s(out, "access_token") == "" {
		t.Errorf("an allowing table: %d %v", c, out)
	}
	r.setSession(t, onlyGetsRow) // no row decides: refused all the same
	if c, out := r.token(t, form); c != 400 || s(out, "error") != "unauthorized_client" {
		t.Errorf("a table that decides nothing: %d %v", c, out)
	}
}

func (r *regRig) count(t *testing.T) (n int) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM token`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The question of a machine sees the known empty set of methods, never NULL: a row that denies a login without mfa refuses it, and so does a
// table whose only allow row asks for mfa.
func TestClientCredentialsAmrEmpty(t *testing.T) {
	t.Parallel()
	r := newRegRig(t, false, 10, 100)
	form := r.machine(t)
	var mu sync.Mutex
	var who z0.Principal
	var req z0.Request
	r.m.Spy(func(q z0.Request, p z0.Principal) {
		if q.Resource == "session" {
			mu.Lock()
			req, who = q, p
			mu.Unlock()
		}
	})
	r.setSession(t, `{"key":"mfa-only","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.amr","has":"mfa"}]},"then":{"effect":"allow"}}`)
	if c, out := r.token(t, form); c != 400 || s(out, "error") != "unauthorized_client" {
		t.Errorf("a row that asks amr has mfa: %d %v", c, out)
	}
	r.setSession(t, `{"key":"no-lacking","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"$request.amr","lacks":"mfa"}]},"then":{"effect":"deny"}}`, issueRow)
	if c, out := r.token(t, form); c != 400 || s(out, "error") != "unauthorized_client" {
		t.Errorf("a row that denies amr lacks mfa: %d %v", c, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if amr, ok := who.Claims["amr"].([]string); !ok || amr == nil || len(amr) != 0 {
		t.Errorf("the question saw amr %#v", who.Claims["amr"])
	}
	if _, ok := req.New["user_id"]; ok || req.New["client_id"] == nil || who.Kind != z0.KindService {
		t.Errorf("the question: %+v as %+v", req, who)
	}
}
