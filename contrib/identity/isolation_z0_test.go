// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"strings"
	"testing"
)

// The account routes take the token of a login only: a token issued to an OAuth client is refused there, with the audience and every scope of
// a login but the names of session. Those are the scopes of core's list, get and delete of the resource session, which a client given them by a
// consent passes like any resource's (the rows judge whose records), so GET /sessions is refused here by its scope. The cookie of the browser
// session is no credential of the API.
func TestAnOAuthClientTokenIsRefusedOnEveryAccountRoute(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	uid, tk := r.user(t, "iso@example.com")
	login := s(tk, "access_token")
	clientTok := "z0at_" + strings.Repeat("Q", 43)
	r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id)
		SELECT encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'access', gen_random_uuid()::text, actor_id,
		       (SELECT coalesce(string_agg(x, ' '), '') FROM unnest(string_to_array(scopes, ' ')) x WHERE x NOT LIKE 'sessions:%'), audience, now(), amr, now() + interval '1 hour', 'person', 'client-1', 'client-1'
		FROM token WHERE kind = 'access' AND client_id IS NULL LIMIT 1`, clientTok)
	if p, err := r.m.Verify(context.Background(), clientTok); err != nil || p.Claims["client_id"] != "client-1" {
		t.Fatalf("the client token does not verify: %+v %v", p, err)
	}
	if got := r.sessions(t, login); len(got) != 1 {
		t.Fatalf("the login lists %d sessions: a client's family is not one of them", len(got))
	}
	for _, rt := range []struct{ method, path, body string }{
		{"GET", "/sessions", ""},
		{"POST", endOthers(uid), ""},
		{"POST", "/auth/password", `{"current":"correct horse battery","new":"another long passphrase"}`},
		{"POST", "/auth/email", `{"email":"new@example.com","current":"correct horse battery"}`},
		{"POST", "/api_keys", `{"name":"k","kind":"agent","scopes":"notes:read","audience":"` + resource + `"}`},
	} {
		if c, b, _ := r.do(t, rt.method, rt.path, clientTok, rt.body); c != 403 {
			t.Errorf("%s %s with a client's token: %d %v", rt.method, rt.path, c, b)
		}
	}
	// a client's token ends no session: the record is not the client's to get (404, as another person's), and the family stays live
	if c, b, _ := r.do(t, "DELETE", "/sessions/"+r.family(t, login), clientTok, "", "If-Match", `"x"`); c != 403 && c != 404 {
		t.Errorf("DELETE /sessions/{id} with a client's token: %d %v", c, b)
	}
	if r.count(t, `SELECT count(*) FROM token WHERE family = '`+r.family(t, login)+`' AND deleted_at IS NULL`) == 0 {
		t.Errorf("a client's token ended the login's family")
	}
	// the cookie names no one at the API
	if c, _, _ := r.do(t, "GET", "/sessions", "", "", "Cookie", "__Host-z0_session=z0bs_"+strings.Repeat("A", 43)); c != 401 {
		t.Errorf("a request with only the cookie: %d", c)
	}
	// the password is still the user's: the refused change changed nothing
	if c, b, _ := r.do(t, "POST", "/auth/login", "", `{"email":"iso@example.com","password":"correct horse battery"}`); c != 200 {
		t.Errorf("login after the refused change: %d %v", c, b)
	}
}
