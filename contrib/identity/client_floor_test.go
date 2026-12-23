// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// A client's way of authenticating (and so whether it is confidential) never changes through the API: a code that /authorize issued to a
// confidential client without a challenge (PKCE off, which only a confidential client may have) must not be redeemable by whoever holds a
// public client's id after an edit, and a client id is never reused.
func TestAClientAuthMethodDoesNotFlip(t *testing.T) {
	t.Parallel()
	hook := OAuthClient{}.Hook()
	ctx := context.Background()
	rec := func(method string) map[string]any {
		return map[string]any{"redirect_uris": []any{cb}, "kind_ceiling": "agent", "token_endpoint_auth_method": method, "pkce_required": true, "trusted": false, "source": sourceStatic}
	}
	for _, kind := range []z0.Kind{z0.KindPerson, z0.KindAgent, z0.KindService} {
		for _, flip := range [][2]string{{authBasic, authNone}, {authPost, authNone}, {authNone, authBasic}, {authBasic, authPost}} {
			err := hook(ctx, z0.Request{Op: z0.OpUpdate, Kind: kind, Actor: "x", Old: rec(flip[0])}, rec(flip[1]))
			if err == nil {
				t.Errorf("%s: %s to %s was allowed", kind, flip[0], flip[1])
			}
		}
		// an edit that leaves the method alone is not a flip
		old, n := rec(authBasic), rec(authBasic)
		n["name"] = "renamed"
		if err := hook(ctx, z0.Request{Op: z0.OpUpdate, Kind: kind, Actor: "x", Old: old}, n); err != nil {
			t.Errorf("%s: an edit that keeps the method: %v", kind, err)
		}
	}
}

// The Hook, which every write of a client passes (the API's too), holds the resource rule: a confidential client has a resource, an absolute
// https address; a public client, an http address or a fragment are refused, and the scheme and host are stored in lower case.
func TestTheHookRefusesAResourceThatIsNotAConfidentialHTTPSAddress(t *testing.T) {
	t.Parallel()
	hook := OAuthClient{}.Hook()
	rec := func(method, resource string) map[string]any {
		return map[string]any{"redirect_uris": []any{cb}, "kind_ceiling": "agent", "token_endpoint_auth_method": method, "pkce_required": true, "trusted": false, "source": sourceAPI, "resource": resource, "signup_mode": signupModeClosed}
	}
	req := z0.Request{Op: z0.OpCreate, Kind: z0.KindPerson, Actor: "x"}
	for name, r := range map[string]map[string]any{
		"a public client":   rec(authNone, "https://rs.example.com/api"),
		"an http address":   rec(authBasic, "http://rs.example.com/api"),
		"a fragment":        rec(authBasic, "https://rs.example.com/api#x"),
		"a relative string": rec(authBasic, "rs/api"),
	} {
		if err := hook(context.Background(), req, r); err == nil || !strings.Contains(err.Error(), "resource") {
			t.Errorf("%s was allowed: %v", name, err)
		}
	}
	ok := rec(authBasic, "HTTPS://RS.Example.com/Api")
	if err := hook(context.Background(), req, ok); err != nil || ok["resource"] != "https://rs.example.com/Api" {
		t.Errorf("a confidential client's resource: %v %v", err, ok["resource"])
	}
}

// TestTheModuleSetsTheElevatingValues: the module's own write (the fixture AddClient) gives the three values the API refuses.
func TestTheModuleSetsTheElevatingValues(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	operatorOnly(t, pool)
	ctx := context.Background()
	id, secret, err := AddClient(ctx, pool, ClientSpec{Name: "First party", RedirectURIs: []string{cb}, Scopes: []string{"notes:read"}, Ceiling: "person", Method: authBasic, Trusted: true, NoPKCE: true, NoPKCEReason: "conformance"})
	if err != nil || secret == "" || len(secret) < 43 {
		t.Fatalf("AddClient: %v %q", err, secret)
	}
	c, found, err := readClient(ctx, pool, id)
	if err != nil || !found || !c.trusted || c.pkce || c.ceiling != "person" || !c.secretOK(secret) || c.secretOK("other") {
		t.Fatalf("the client as read: %+v %v %v", c, found, err)
	}
	var stored, by string
	if err := pool.QueryRow(ctx, `SELECT s.secret, c.created_by FROM oauth_clients c JOIN oauth_client_secrets s ON s.oauth_client_id = c.id WHERE c.client_id = $1`, id).Scan(&stored, &by); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, secret) || by != adminActor {
		t.Errorf("secret and author: %q %s", stored, by)
	}
	// a bad ceiling and a bad redirect
	if _, _, err := AddClient(ctx, pool, ClientSpec{Name: "x", RedirectURIs: []string{cb}, Scopes: []string{"a"}, Ceiling: "root"}); err == nil {
		t.Error("a ceiling that is not a kind")
	}
	if _, _, err := AddClient(ctx, pool, ClientSpec{Name: "x", RedirectURIs: []string{"http://evil.example.com/cb"}, Scopes: []string{"a"}}); err == nil {
		t.Error("a plain http redirect to a remote host")
	}
	if _, secret, err := AddClient(ctx, pool, ClientSpec{Name: "public", RedirectURIs: []string{cb}, Scopes: []string{"a"}}); err != nil || secret != "" {
		t.Errorf("a public client has no secret: %v %q", err, secret)
	}
}
