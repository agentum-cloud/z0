// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// MCP-auth-sec-15, MCP-auth-sec-16: a client a person creates through the resource API (the shipped template lets anyone) has the source api, whatever
// the body says about source, so it is never redirected to as the operator's; a client of the operator (a seed record) is the only static one.
func TestAClientCreatedByAPersonThroughTheAPIHasTheSourceAPI_Spec_MCPauthsec16(t *testing.T) {
	t.Parallel()
	r := newRegRig(t, false, 10, 100)
	r.mode.Store("person")
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	source := func(name string) string {
		t.Helper()
		var s string
		if err := r.pool.QueryRow(context.Background(), `SELECT source FROM oauth_clients WHERE name = $1`, name).Scan(&s); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return s
	}
	for i, in := range []string{"", `,"source":"static"`, `,"source":"dynamic"`} {
		name := fmt.Sprintf("Notes %d", i)
		body := `{"name":"` + name + `","redirect_uris":["https://app.example.com/cb"],"allowed_scopes":"notes:read","signup_mode":"closed"` + in + `}`
		if c, out, _ := r.do(t, "POST", "/oauth_clients", "application/json", body, auth...); c != http.StatusCreated {
			t.Fatalf("create with %q: %d %v", in, c, out)
		}
		if got := source(name); got != "api" {
			t.Errorf("a client created through the API with %q has the source %q", in, got)
		}
	}
	// no write changes it: an owner who may update the client (an open row) cannot make it the operator's
	r.mode.Store("open")
	var id, cid string
	if err := r.pool.QueryRow(context.Background(), `SELECT id, client_id FROM oauth_clients WHERE name = 'Notes 0'`).Scan(&id, &cid); err != nil {
		t.Fatal(err)
	}
	_, _, h := r.do(t, "GET", "/oauth_clients/"+id, "", "", auth...)
	etag := h.Get("ETag")
	for _, method := range []string{"PATCH", "PUT"} {
		body := `{"source":"static"}`
		if method == "PUT" {
			body = `{"client_id":"` + cid + `","name":"Notes 0","redirect_uris":["https://app.example.com/cb"],"allowed_scopes":"notes:read","signup_mode":"closed","source":"static"}`
		}
		c, out, _ := r.do(t, method, "/oauth_clients/"+id, "application/json", body, append(auth, "If-Match", etag)...)
		t.Logf("%s: %d %v", method, c, out)
		if got := source("Notes 0"); got != "api" {
			t.Errorf("%s of the source: %d, now %q", method, c, got)
		}
	}
	// 18.27b P7: client_id is Immutable, so core's 400 immutable answers a change of it (the Hook's hand check, a 422, is gone)
	for _, f := range []string{"client_id"} {
		c, out, _ := r.do(t, "PATCH", "/oauth_clients/"+id, "application/json", `{"`+f+`":"other"}`, append(auth, "If-Match", etag)...)
		if c != http.StatusBadRequest || !strings.Contains(fmt.Sprint(out), "immutable") {
			t.Errorf("a PATCH of %s: %d %v, want 400 immutable", f, c, out)
		}
	}
	// the actor edge is Immutable and a registrant's rows leave it out: a person's patch that names one is refused
	if c, out, _ := r.do(t, "PATCH", "/oauth_clients/"+id, "application/json", `{"actor_id":"00000000-0000-4000-8000-0000000000b1"}`, append(auth, "If-Match", etag)...); c < 400 || c >= 500 {
		t.Errorf("a PATCH of actor_id: %d %v, want a refusal", c, out)
	}
	if _, _, err := identity.AddClient(context.Background(), r.pool, identity.ClientSpec{Name: "Operator app", RedirectURIs: []string{"https://app.example.com/cb"}, Scopes: []string{"notes:read"}}); err != nil || source("Operator app") != "static" {
		t.Errorf("a client of the operator: %v", err)
	}
}
