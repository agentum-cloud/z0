// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// The scopes of a token the module issues (wave 5, story scope, P4): each operation has its own name, and a key, a client's token and a
// client-credentials token are always held to it (Law: ScopeCheck.issued_token_always_checked). The rows of these tests allow everything, so
// only the check of z0 can refuse.

// clientToken writes a live access token issued to client for actor, with exactly these scopes, and returns it.
func clientToken(t *testing.T, r *tokRig, actor, client string, scopes ...string) string {
	t.Helper()
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok := "z0at_" + base64.RawURLEncoding.EncodeToString(b)
	r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id)
		VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'access', gen_random_uuid()::text, $2::uuid, $3, $4, now(), 'pwd', now() + interval '1 hour', 'person', $5, $5)`,
		tok, actor, strings.Join(scopes, " "), resource, client)
	return tok
}

// foreignKey is a key of ann whose stored names are scopes (a list of names, as the column holds it). The mint refuses a name no operation or
// declaration has, so the row is written as one that predates the rule would be: the key is held to its list only by the flag of the verifier.
func foreignKey(t *testing.T, l *leaving, scopes string) string {
	t.Helper()
	key := s(l.r.mint(t, l.annTok, keyBody("agent", "notes:read"), 201), "key")
	l.r.exec(t, `ALTER TABLE api_keys DISABLE TRIGGER USER`)
	l.r.exec(t, `UPDATE api_keys SET scopes = $2 WHERE digest = $1`, z0.DigestOf(key), scopes)
	l.r.exec(t, `ALTER TABLE api_keys ENABLE TRIGGER USER`)
	return key
}

// refusedFor says the answer is the 403 that names scope.
func refusedFor(t *testing.T, what string, c int, b map[string]any, scope string) {
	t.Helper()
	if c != 403 || b["code"] != "insufficient_scope" || b["scope"] != scope {
		t.Errorf("%s: %d %v, want the 403 insufficient_scope naming %s", what, c, b, scope)
	}
}

// openNote puts a table that allows every action in force for the notes and makes a note as ann's login: its id and its ETag.
func openNote(t *testing.T, l *leaving, name string) (id, etag string) {
	t.Helper()
	setTable(t, l.r.srv.URL, "note", rowsTable("", allowAllRow))
	c, out, _ := l.r.do(t, "POST", "/notes", l.annTok, `{"name":"`+name+`"}`)
	if c != 201 {
		t.Fatalf("a login makes a note: %d %v", c, out)
	}
	id = s(out, "id")
	_, _, h := l.r.do(t, "GET", "/notes/"+id, l.annTok, "")
	return id, h.Get("ETag")
}

// A token holding notes:read and only a name no operation has (notes:write) is refused a delete under a table that allows it, naming
// notes:delete, on every path that issues one: an opaque token of a client, the token of a client-credentials grant, and an API key. The token
// that holds notes:delete passes, so the refusal is the check and not the table. One with no scope of notes at all is checked too, and is
// answered 404.
func TestAnIssuedTokenWithNoNameOfTheOperationIsRefusedOnEveryPath(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	ctx := context.Background()
	id, etag := openNote(t, l, "n1")
	bot, err := identity.AddNonPerson(ctx, l.r.pool, "robot@example.com")
	if err != nil {
		t.Fatal(err)
	}
	cid, secret, err := identity.AddClient(ctx, l.r.pool, identity.ClientSpec{Name: "Robot", Method: "client_secret_post", Scopes: []string{"notes:read", "notes:write"}, Actor: bot})
	if err != nil {
		t.Fatal(err)
	}
	c, out := l.form(t, "/token", url.Values{"grant_type": {"client_credentials"}, "client_id": {cid}, "client_secret": {secret}}, "", "")
	if c != 200 {
		t.Fatalf("client credentials: %d %v", c, out)
	}
	// each token also holds notes:read, so that it is told which scope it lacks (a token with no scope of the resource is told nothing: below)
	paths := map[string]string{
		"an opaque client token": clientToken(t, l.r, l.ann, l.client, "notes:write", "notes:read"),
		"client credentials":     s(out, "access_token"),
		"an API key":             s(l.r.mint(t, l.annTok, keyBody("agent", "notes:write", "notes:read"), 201), "key"),
		// a key none of whose names is one of the schema's: only the flag of the verifier (CheckScopes) holds it to its list, so it is refused the delete
		"an API key with a foreign name":    foreignKey(t, l, "legacy:write notes:read"),
		"an API key with another op's name": s(l.r.mint(t, l.annTok, keyBody("agent", "notes:create", "notes:read"), 201), "key"),
		"a foreign name":                    clientToken(t, l.r, l.ann, l.client, "legacy:write", "notes:read"),
		"the name of another op":            clientToken(t, l.r, l.ann, l.client, "notes:create", "notes:read"),
		"the get alone":                     clientToken(t, l.r, l.ann, l.client, "notes:read"),
	}
	for name, tok := range paths {
		c, b, _ := l.r.do(t, "DELETE", "/notes/"+id, tok, "", "If-Match", etag)
		refusedFor(t, name+" deletes", c, b, "notes:delete")
	}
	// a token none of whose names is of the resource is checked all the same: the delete is refused as for an absent note, never done
	bare := map[string]string{
		"an API key with a foreign name only": foreignKey(t, l, "legacy:write"),
		"a client token with a foreign name":  clientToken(t, l.r, l.ann, l.client, "legacy:write"),
		"an API key with notes:write only":    s(l.r.mint(t, l.annTok, keyBody("agent", "notes:write"), 201), "key"),
	}
	for name, tok := range bare {
		if c, b, _ := l.r.do(t, "DELETE", "/notes/"+id, tok, "", "If-Match", etag); c != 404 {
			t.Errorf("%s deletes: %d %v, want 404", name, c, b)
		}
	}
	if n := l.r.count(t, `SELECT count(*) FROM notes WHERE id = '`+id+`' AND deleted_at IS NULL`); n != 1 {
		t.Errorf("a refused delete left %d live notes, want 1", n)
	}
	if c, b, _ := l.r.do(t, "DELETE", "/notes/"+id, clientToken(t, l.r, l.ann, l.client, "notes:delete"), "", "If-Match", etag); c != 204 {
		t.Errorf("the token that holds notes:delete: %d %v", c, b)
	}
}

// A client token whose scopes are the OpenID ones only is refused every operation of the API, and /userinfo, which is no operation, still
// answers it.
func TestAnOpenIDOnlyClientTokenIsRefusedEveryOperationAndStillReadsUserinfo(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	id, etag := openNote(t, l, "n1")
	tok := clientToken(t, l.r, l.ann, l.client, "openid", "email", "offline_access")
	for _, call := range []struct{ method, path, body, scope string }{
		{"GET", "/notes", "", "notes:list"},
		{"GET", "/notes/" + id, "", "notes:read"},
		{"POST", "/notes", `{"name":"x"}`, "notes:create"},
		// a write on a note: the token holds no scope of notes, so it is told nothing of the note (the 404 of an absent id)
		{"PATCH", "/notes/" + id, `{"name":"x"}`, ""},
		{"PUT", "/notes/" + id, `{"name":"x"}`, ""},
		{"DELETE", "/notes/" + id, "", ""},
	} {
		c, b, _ := l.r.do(t, call.method, call.path, tok, call.body, "If-Match", etag)
		if call.scope == "" {
			if c != 404 {
				t.Errorf("%s %s: %d %v, want 404", call.method, call.path, c, b)
			}
			continue
		}
		refusedFor(t, call.method+" "+call.path, c, b, call.scope)
	}
	if c, b, _ := l.r.do(t, "GET", "/userinfo", tok, ""); c != 200 || b["sub"] != l.ann || b["email"] != "ann@example.com" {
		t.Errorf("/userinfo: %d %v", c, b)
	}
}

// A token issued before a scope became two (notes:update and notes:read, from the time of one name for a read and a list and one for a PUT and
// a PATCH) keeps its names: the get and the PUT pass, the list is refused naming notes:list and the PATCH naming notes:patch.
func TestATokenIssuedBeforeTheSplitKeepsItsNames(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	id, etag := openNote(t, l, "n1")
	tok := clientToken(t, l.r, l.ann, l.client, "notes:update", "notes:read")
	if c, b, _ := l.r.do(t, "GET", "/notes/"+id, tok, ""); c != 200 {
		t.Errorf("get: %d %v", c, b)
	}
	c, b, _ := l.r.do(t, "GET", "/notes", tok, "")
	refusedFor(t, "list", c, b, "notes:list")
	c, b, _ = l.r.do(t, "PATCH", "/notes/"+id, tok, `{"name":"patched"}`, "If-Match", etag)
	refusedFor(t, "patch", c, b, "notes:patch")
	if c, b, _ := l.r.do(t, "PUT", "/notes/"+id, tok, `{"name":"put"}`, "If-Match", etag); c != 200 || b["name"] != "put" {
		t.Errorf("put: %d %v", c, b)
	}
}

// The writes an action makes inside are the action's own (Law: Replay.first_run_scope_is_outer): the token holds the scope of the outer
// operation alone, and the rows of each inner write judge it. Three cases of the plan (section 1), none of which needs a second scope.

// send_invitation: an invitation made by a token that holds invitations:create queues one mail, whose Secret is the clear token, with the
// rows of the app and of the mail allowing it; the token has no scope of mails.
func TestAnInvitationQueuesItsMailWithTheScopeOfTheInvitationAlone(t *testing.T) {
	t.Parallel()
	r := newInviteRig(t, true)
	var admin string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM users WHERE email = 'admin@example.com'`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	before := r.count(t, `SELECT count(*) FROM mails`)
	tok := clientToken(t, r.tokRig, admin, "client-1", "invitations:create")
	if c, out, _ := r.do(t, "POST", "/invitations", tok, `{"email":"cap@example.com"}`); c != 201 {
		t.Fatalf("the invitation: %d %v", c, out)
	}
	m := r.mails.next(t)
	for m.Purpose == "verify" {
		m = r.mails.next(t)
	}
	if m.To != "cap@example.com" || m.Purpose != "invite" || len(m.Code) != 43 {
		t.Errorf("the Transport got %+v", m)
	}
	if n := r.count(t, `SELECT count(*) FROM mails`); n != before+1 {
		t.Errorf("%d mails after the invitation, want %d", n, before+1)
	}
	if c, out, _ := r.do(t, "POST", "/invitations", clientToken(t, r.tokRig, admin, "client-1", "invitations:read"), `{"email":"no@example.com"}`); c != 403 {
		t.Errorf("a token with no scope of the create: %d %v", c, out)
	}
}

// rotate_signing_key: the rotate retires the old key in the same transaction, with the token holding signing_keys:rotate alone (the retire
// is the action's own write; the rows of signing_key judge it).
func TestARotateRetiresTheOldKeyWithTheScopeOfTheRotateAlone(t *testing.T) {
	t.Parallel()
	r, rows, acc := keysRig(t)
	rows.create.Store(true)
	c, nxt, _ := r.do(t, "POST", "/signing_keys", acc, `{"alg":"RS256"}`)
	if c != 201 {
		t.Fatalf("create: %d %v", c, nxt)
	}
	rows.rotate.Store(true)
	rows.retire.Store(true)
	r.exec(t, `ALTER TABLE signing_keys DISABLE TRIGGER USER`)
	r.exec(t, `UPDATE signing_keys SET not_before = now() - interval '1 second' WHERE status = 'next'`)
	r.exec(t, `ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	var ann string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM users LIMIT 1`).Scan(&ann); err != nil {
		t.Fatal(err)
	}
	path := "/signing_keys/" + s(nxt, "id") + "/rotate"
	c, out, _ := r.do(t, "POST", path, clientToken(t, r, ann, "client-1", "signing_keys:create", "signing_keys:read"), `{}`, "If-Match", `"1"`)
	refusedFor(t, "a rotate with the scope of a create", c, out, "signing_keys:rotate")
	if c, out, _ = r.do(t, "POST", path, clientToken(t, r, ann, "client-1", "signing_keys:rotate"), `{}`, "If-Match", `"1"`); c != 200 || out["status"] != "active" {
		t.Fatalf("rotate: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE alg = 'RS256' AND status = 'active'`); n != 1 {
		t.Errorf("%d active keys after the rotate, want 1", n)
	}
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE alg = 'RS256' AND status = 'retired'`); n != 1 {
		t.Errorf("%d retired keys after the rotate, want 1: the old key retires with it", n)
	}
}

// delete_oauth_client: the delete of a client with three live grants ends all three, with the token holding oauth_clients:delete alone (the
// grants end as inner writes the rows of oauth_grant judge).
func TestAClientDeleteEndsItsGrantsWithTheScopeOfTheClientAlone(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	for _, res := range []string{"oauth_client", "oauth_grant"} {
		setTable(t, l.r.srv.URL, res, rowsTable("", allowAllRow))
	}
	cat, _ := l.r.user(t, "cat@example.com")
	for _, user := range []string{l.ann, l.bob, cat} {
		l.grant(t, user)
	}
	var id string
	if err := l.r.pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = $1`, l.client).Scan(&id); err != nil {
		t.Fatal(err)
	}
	_, _, h := l.r.do(t, "GET", "/oauth_clients/"+id, ownerToken, "")
	c, out, _ := l.r.do(t, "DELETE", "/oauth_clients/"+id, clientToken(t, l.r, l.bob, "client-1", "oauth_grants:delete", "oauth_clients:read"), "", "If-Match", h.Get("ETag"))
	refusedFor(t, "a delete with the scope of a grant", c, out, "oauth_clients:delete")
	if c, out, _ = l.r.do(t, "DELETE", "/oauth_clients/"+id, clientToken(t, l.r, l.bob, "client-1", "oauth_clients:delete"), "", "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("delete: %d %v", c, out)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants WHERE client_id = '`+l.client+`' AND deleted_at IS NOT NULL`); n != 3 {
		t.Errorf("%d grants ended by the delete of their client, want 3", n)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants WHERE client_id = '`+l.client+`' AND deleted_at IS NULL`); n != 0 {
		t.Errorf("%d grants of the deleted client are live", n)
	}
}
