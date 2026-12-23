// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/agentum-cloud/z0"
)

// Row OIDC-RPI-3.1-1: the metadata of a client, by the API, by a registration and by a document, judged as redirect_uris are.
func TestThePostLogoutAddressesOfAClient_Spec_OIDC_RPI_3_1(t *testing.T) {
	t.Parallel()
	hook := OAuthClient{}.Hook()
	rec := func(v any) error {
		return hook(context.Background(), z0.Request{Op: z0.OpCreate, Kind: z0.KindPerson, Actor: "a"}, map[string]any{"redirect_uris": []any{cb}, "token_endpoint_auth_method": authNone,
			"pkce_required": true, "trusted": false, "kind_ceiling": "agent", "post_logout_redirect_uris": v, "signup_mode": signupModeClosed})
	}
	for _, v := range []any{nil, []any{}, []any{out}} {
		if err := rec(v); err != nil {
			t.Errorf("%v: %v", v, err)
		}
	}
	for _, v := range []any{"x", []any{"http://evil.example.com/out"}, []any{out + "?state=1"}, []any{out + "#f"}, []any{1}} {
		if rec(v) == nil {
			t.Errorf("%v accepted", v)
		}
	}
	// RP-Initiated Logout 2 and 3.1: http only for a confidential client; a private-use scheme of a native one is fine
	loopback, app := []any{"http://127.0.0.1/out"}, []any{"com.example.app:/out"}
	if rec(loopback) == nil {
		t.Error("http of a public client accepted through the API")
	}
	if err := rec(app); err != nil {
		t.Errorf("a private-use scheme: %v", err)
	}
	old := map[string]any{"token_endpoint_auth_method": authBasic}
	confidential := map[string]any{"redirect_uris": []any{cb}, "token_endpoint_auth_method": authBasic, "pkce_required": true, "trusted": false,
		"kind_ceiling": "agent", "post_logout_redirect_uris": loopback}
	if err := hook(context.Background(), z0.Request{Op: z0.OpUpdate, Kind: z0.KindPerson, Actor: "a", Old: old}, confidential); err != nil {
		t.Errorf("http of a confidential client: %v", err)
	}
	m, pool, _ := pm(t)
	registrationOpen(m) // the registered client below is a visitor's create
	add := func(method string) error {
		_, _, err := AddClient(context.Background(), pool, ClientSpec{Name: "x", RedirectURIs: []string{cb}, Scopes: []string{"openid"}, Method: method,
			PostLogoutRedirectURIs: []string{"http://127.0.0.1/out"}})
		return err
	}
	if err := add(authNone); err == nil {
		t.Error("http of a public static client accepted")
	}
	if err := add(authBasic); err != nil {
		t.Errorf("http of a confidential static client: %v", err)
	}
	native := map[string]any{"redirect_uris": []any{cb}, "application_type": "native", "post_logout_redirect_uris": loopback}
	if _, err := m.checkMeta(native, false); err == nil || err.code != "invalid_client_metadata" {
		t.Errorf("http of a registered client, which is public: %v", err)
	}
	native["post_logout_redirect_uris"] = app
	if _, err := m.checkMeta(native, false); err != nil {
		t.Errorf("a private-use scheme: %v", err)
	}
	doc := func(v any) (regMeta, *metaError) {
		return m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "application_type": "web", "post_logout_redirect_uris": v}, false)
	}
	for _, bad := range []string{"http://evil.example.com/out", "http://127.0.0.1/out", "com.example.app:/out"} { // the last: a web client has https only
		if _, err := doc([]any{bad}); err == nil || err.code != "invalid_client_metadata" {
			t.Errorf("%s: %v", bad, err)
		}
	}
	rm, merr := doc([]any{out})
	if merr != nil {
		t.Fatal(merr)
	}
	id := randomID(24)
	if _, err := m.insertDynamic(appCtx(m), z0.Principal{}, "test", registrationRecord(id, rm), rm); err != nil {
		t.Fatal(err)
	}
	if c, found, err := m.client(context.Background(), pool, id); err != nil || !found || len(c.postLogout) != 1 || c.postLogout[0] != out {
		t.Errorf("%v %v %v", c.postLogout, found, err)
	}
	r, _ := newDocRig(t, true)
	r.set(metaDoc(r.id, map[string]any{"post_logout_redirect_uris": []string{out}}), 200, "")
	if err := r.m.refreshClient(appCtx(r.m), httptest.NewRequest("GET", "/", nil), r.id); err != nil {
		t.Fatal(err)
	}
	if c, found, err := r.m.client(context.Background(), r.pool, r.id); err != nil || !found || len(c.postLogout) != 1 || c.postLogout[0] != out {
		t.Errorf("a document: %v %v %v", c.postLogout, found, err)
	}
}

// Rows OIDC-RPI-2-2, RFC8725-3.8-1, OIDC-Core-10.1.1-1: after a rotation an ID token of the old key is a hint while the key is in its window,
// and not after.
func TestTheHintOfARetiredKeyHoldsOnlyInsideItsWindow_Spec_RFC8725_3_8(t *testing.T) {
	t.Parallel()
	m, pool, _, a, idt := logoutRig(t, nil)
	ctx := appCtx(m)
	if _, err := m.AddNextKey(ctx, rs256); err != nil {
		t.Fatal(err)
	}
	// published long enough: the test moves the instant itself, past the trigger that keeps it
	exec(t, pool, `ALTER TABLE signing_keys DISABLE TRIGGER USER`)
	exec(t, pool, `UPDATE signing_keys SET not_before = now() - interval '1 second' WHERE status = 'next'`)
	exec(t, pool, `ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	exec(t, pool, `UPDATE signing_horizon SET horizon = NULL`) // and the horizon its first sight started
	if _, err := m.Rotate(ctx, rs256); err != nil {
		t.Fatal(err)
	}
	if w := end(newAgent(t, m), "id_token_hint", idt, "post_logout_redirect_uri", out); w.Header().Get("Location") != out {
		t.Fatalf("inside the window: %d %s", w.Code, w.Body)
	}
	// the test moves the instant itself, past the trigger that keeps it
	exec(t, pool, `ALTER TABLE signing_keys DISABLE TRIGGER USER`)
	exec(t, pool, `UPDATE signing_keys SET published_until = now() - interval '1 second' WHERE status = 'retired'`)
	exec(t, pool, `ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	if w := end(a, "id_token_hint", idt); w.Code != 400 || sessions(t, pool) != 1 {
		t.Errorf("past the window: %d %s", w.Code, w.Body)
	}
}
