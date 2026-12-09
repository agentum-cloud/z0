// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestNoCallerOfTheAPISetsAnElevatingValue: trusted, pkce_required false and a person ceiling are refused to a person, an agent and a
// service alike, on a create and on an update; the same value already stored stays while the client is edited, and a lowering is allowed.
func TestNoCallerOfTheAPISetsAnElevatingValue(t *testing.T) {
	t.Parallel()
	hook := OAuthClient{}.Hook()
	ctx := context.Background()
	base := func() map[string]any {
		return map[string]any{"redirect_uris": []any{cb}, "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false, "source": sourceStatic}
	}
	for _, kind := range []z0.Kind{z0.KindPerson, z0.KindAgent, z0.KindService} {
		for field, v := range map[string]any{"trusted": true, "pkce_required": false, "kind_ceiling": "person"} {
			r := base()
			r[field] = v
			err := hook(ctx, z0.Request{Op: z0.OpCreate, Kind: kind, Actor: "x"}, r)
			var fe z0.FieldError
			if !errors.As(err, &fe) || fe.Code != "operator_only" || fe.Field != "/"+field {
				t.Errorf("create by %s with %s=%v: %v", kind, field, v, err)
			}
			old := base()
			n := base()
			n[field] = v
			if err := hook(ctx, z0.Request{Op: z0.OpUpdate, Kind: kind, Actor: "x", Old: old}, n); !errors.As(err, &fe) || fe.Code != "operator_only" {
				t.Errorf("update by %s with %s=%v: %v", kind, field, v, err)
			}
			// stored by the operator: an edit of another field keeps it, lowering it is allowed
			old[field] = v
			n = base()
			n[field] = v
			n["name"] = "renamed"
			if err := hook(ctx, z0.Request{Op: z0.OpUpdate, Kind: kind, Actor: "x", Old: old}, n); err != nil {
				t.Errorf("an edit that leaves %s=%v alone by %s: %v", field, v, kind, err)
			}
			if err := hook(ctx, z0.Request{Op: z0.OpUpdate, Kind: kind, Actor: "x", Old: old}, base()); err != nil {
				t.Errorf("a lowering of %s by %s: %v", field, kind, err)
			}
		}
	}
}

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

// TestTheOperatorSetsTheElevatingValuesAndTheGhostsSayOperator uses AddClient and SetClient, the code of z0identity client.
func TestTheOperatorSetsTheElevatingValuesAndTheGhostsSayOperator(t *testing.T) {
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
	var stored, tk, ta, pk, pa, ck, ca, by string
	if err := pool.QueryRow(ctx, `SELECT secret, trusted_set_by_kind, trusted_set_by_actor, pkce_set_by_kind, pkce_set_by_actor, ceiling_set_by_kind, ceiling_set_by_actor, created_by FROM oauth_clients WHERE client_id = $1`, id).
		Scan(&stored, &tk, &ta, &pk, &pa, &ck, &ca, &by); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, secret) || tk != "operator" || ta != "cli" || pk != "operator" || pa != "cli" || ck != "operator" || ca != "cli" || by != "cli" {
		t.Errorf("ghosts: %q %s %s %s %s %s %s %s", stored, tk, ta, pk, pa, ck, ca, by)
	}
	// a client of the API: a change of one value leaves the ghosts of the others
	exec(t, pool, `UPDATE oauth_clients SET trusted_set_by_kind = 'person', trusted_set_by_actor = 'ann', trusted = false WHERE client_id = $1`, id)
	yes, agent := true, "agent"
	if err := SetClient(ctx, pool, id, ClientChange{Trusted: &yes, Ceiling: &agent}); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT trusted_set_by_kind, trusted_set_by_actor, pkce_set_by_actor, ceiling_set_by_kind, kind_ceiling FROM oauth_clients WHERE client_id = $1`, id).Scan(&tk, &ta, &pa, &ck, &by); err != nil {
		t.Fatal(err)
	}
	if tk != "operator" || ta != "cli" || pa != "cli" || ck != "operator" || by != "agent" {
		t.Errorf("after set: %s %s %s %s %s", tk, ta, pa, ck, by)
	}
	// a dynamic client, an unknown one, a bad ceiling and a bad redirect
	exec(t, pool, `UPDATE oauth_clients SET source = 'dynamic' WHERE client_id = $1`, id)
	if err := SetClient(ctx, pool, id, ClientChange{Trusted: &yes}); !errors.Is(err, ErrNoClient) {
		t.Errorf("a dynamic client: %v", err)
	}
	if err := SetClient(ctx, pool, "nope", ClientChange{Trusted: &yes}); !errors.Is(err, ErrNoClient) {
		t.Errorf("an unknown client: %v", err)
	}
	bad := "root"
	if err := SetClient(ctx, pool, id, ClientChange{Ceiling: &bad}); err == nil {
		t.Error("a ceiling that is not a kind")
	}
	if _, _, err := AddClient(ctx, pool, ClientSpec{Name: "x", RedirectURIs: []string{"http://evil.example.com/cb"}, Scopes: []string{"a"}}); err == nil {
		t.Error("a plain http redirect to a remote host")
	}
	if _, secret, err := AddClient(ctx, pool, ClientSpec{Name: "public", RedirectURIs: []string{cb}, Scopes: []string{"a"}}); err != nil || secret != "" {
		t.Errorf("a public client has no secret: %v %q", err, secret)
	}
}
