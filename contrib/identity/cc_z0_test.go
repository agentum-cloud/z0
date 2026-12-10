// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// Through the served application: the API never writes who a machine is or which secrets prove it, the rest of its row stays writable, and
// deleting it through the API ends its token.
func TestAMachineClientThroughTheAPI_Spec_RFC6749_4_4(t *testing.T) {
	t.Parallel()
	r := newRegRig(t, false, 10, 100)
	r.mode.Store("person")
	actor, tok := r.person(t, "robot@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	r.mode.Store("open")
	ctx := context.Background()
	cid, secret, err := identity.AddClient(ctx, r.pool, identity.ClientSpec{Name: "Robot", Method: "client_secret_post", Scopes: []string{"notes:read"}, Actor: actor})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := r.pool.QueryRow(ctx, `SELECT id FROM oauth_clients WHERE client_id = $1`, cid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// a rotated machine client: a previous secret still inside its window, so the API's patch of either column is a change
	if _, err := r.pool.Exec(ctx, `UPDATE oauth_clients SET secret_previous = 'sha256:aa', secret_previous_until = now() + interval '1 hour' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	write := func(method, body string) (int, string) {
		t.Helper()
		_, _, h := r.do(t, "GET", "/oauth_clients/"+id, "", "", auth...)
		c, out, _ := r.do(t, method, "/oauth_clients/"+id, "application/json", body, append(auth, "If-Match", h.Get("ETag"))...)
		return c, fmt.Sprint(out)
	}
	// (a secret_previous* patch is the rows' to refuse: TestARegistrantIsRefusedEachWideningFieldUnderTheShippedRows; these rows allow all)
	for _, body := range []string{`{"actor":"` + actor + `x"}`} {
		if c, out := write("PATCH", body); c < 400 || c >= 500 {
			t.Errorf("PATCH %s: %d %s", body, c, out)
		}
	}
	create := `{"name":"mine","redirect_uris":["https://app.example.com/cb"],"allowed_scopes":"notes:read","actor":"` + actor + `"}`
	if c, out, _ := r.do(t, "POST", "/oauth_clients", "application/json", create, auth...); c != http.StatusForbidden && c != http.StatusUnprocessableEntity && c != http.StatusBadRequest {
		t.Errorf("create with an actor: %d %v", c, out)
	}
	if c, out := write("PATCH", `{"name":"Robot 2"}`); c != http.StatusOK {
		t.Errorf("a rename of a rotated machine client: %d %s", c, out)
	}
	form := "grant_type=client_credentials&client_id=" + cid + "&client_secret=" + secret
	c, out, _ := r.do(t, "POST", "/token", "application/x-www-form-urlencoded", form)
	access := fmt.Sprint(out["access_token"])
	if c != http.StatusOK {
		t.Fatalf("token: %d %v", c, out)
	}
	if p, err := r.m.Verify(ctx, access); err != nil || p.Actor != actor {
		t.Fatalf("verify %+v %v", p, err)
	}
	if c, out := write("DELETE", ""); c >= 300 {
		t.Fatalf("delete: %d %s", c, out)
	}
	if _, err := r.m.Verify(ctx, access); err == nil {
		t.Error("the token of a deleted client verifies")
	}
}
