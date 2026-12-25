// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/base64"
	"net/url"
	"strconv"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// A client that was deleted stays deleted: an API restore is refused by its hook, whatever the rows allow, and the client does not
// authenticate at /token.
func TestADeletedClientIsNotRestored(t *testing.T) {
	t.Parallel()
	r := newRegRig(t, false, 10, 100)
	r.mode.Store("open")
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	cid, secret, err := identity.AddClient(context.Background(), r.pool, identity.ClientSpec{Name: "App", RedirectURIs: []string{"https://app.example.com/cb"}, Scopes: []string{"notes:read"}, Method: "client_secret_basic"})
	if err != nil {
		t.Fatal(err)
	}
	exchange := func(want string) {
		t.Helper()
		form := url.Values{"grant_type": {"authorization_code"}, "code": {"x"}, "redirect_uri": {"https://app.example.com/cb"}, "code_verifier": {"0123456789012345678901234567890123456789012"}}
		c, out, _ := r.do(t, "POST", "/token", "application/x-www-form-urlencoded", form.Encode(), "Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(cid)+":"+url.QueryEscape(secret))))
		if s(out, "error") != want {
			t.Fatalf("/token: %d %v, want %s", c, out, want)
		}
	}
	exchange("invalid_grant") // the client authenticates, its code is no code
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT id FROM oauth_clients WHERE client_id = $1`, cid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	_, _, h := r.do(t, "GET", "/oauth_clients/"+id, "", "", auth...)
	if c, out, _ := r.do(t, "DELETE", "/oauth_clients/"+id, "", "", append(auth, "If-Match", h.Get("ETag"))...); c != 200 && c != 204 {
		t.Fatalf("delete: %d %v", c, out)
	}
	exchange("invalid_client")
	var version int
	if err := r.pool.QueryRow(context.Background(), `SELECT version FROM oauth_clients WHERE id = $1`, id).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "POST", "/oauth_clients/"+id+"/restore", "", "", append(auth, "If-Match", `"`+strconv.Itoa(version)+`"`)...); c != 422 || s(out, "code") != "hook_refused" {
		t.Errorf("restore: %d %v, want 422 hook_refused", c, out)
	}
	exchange("invalid_client")
}
