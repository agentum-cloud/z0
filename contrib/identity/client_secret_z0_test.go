// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

// Law: SecretDigest.regenerate_overlap: the secret of a confidential client is the row of its own Digest resource oauth_client_secret,
// as a key is an api_key; a public, dynamic or CIMD client has none (so core's 24 hour purge of pending rows never reaches a client).
const (
	personWritesSecrets = `{"key":"person-writes-secrets","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`
	confClient          = `{"name":"Conf","redirect_uris":["https://app.example.com/cb"],"allowed_scopes":"notes:read","token_endpoint_auth_method":"client_secret_basic","signup_mode":"closed"}`
	pubClient           = `{"name":"Pub","redirect_uris":["https://app.example.com/cb"],"allowed_scopes":"notes:read","signup_mode":"closed"}`
	// ownClientGet is the one row that lets a person get a client: their own (the client's created_by is the requester).
	ownClientGet = `{"key":"own-client-get","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	// anyoneCreatesClients lets any signed-in person create a client and nothing else (a get is for ownClientGet).
	anyoneCreatesClients = `{"key":"anyone-creates","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}`
)

// newSecretRig is an app whose rows let anyone create a client (clientRows, when given, are the rows of oauth_client instead) and a person
// write the secrets; a static client is a seed record, and its secret is made through the API like any other.
func newSecretRig(t *testing.T, clientRows ...string) *regRig {
	t.Helper()
	return newSecretRigOf(t, false, clientRows...)
}

// newSecretRigOf is newSecretRig; own is an app that declares identity.OAuthClientSecret{} itself (not the module's Resources) and reads its
// settings from a stored table, as examples/identity does.
func newSecretRigOf(t *testing.T, own bool, clientRows ...string) *regRig {
	t.Helper()
	return newSecretRigWith(t, nil, own, clientRows...)
}

// newSecretRigWith is newSecretRigOf with options of the app too (a seed with a record, say).
func newSecretRigWith(t *testing.T, extra []z0.Option, own bool, clientRows ...string) *regRig {
	t.Helper()
	if clientRows == nil {
		clientRows = []string{moduleDeletesClients, allowAllRow, visitorRow}
	}
	sp := rigSpec{
		edit: func(c *identity.Config) {
			c.Issuer, c.TrustedProxies = "http://localhost", []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
		},
		module: func(m *identity.Identity) { m.SetRegistration(true, 100, 100) },
		app:    extra,
	}
	if own { // the app declares the secrets itself, beside the settings it stores
		sp.stored = map[string]string{}
		sp.resources = func(rs []z0.Interface) []z0.Interface {
			return append(slices.DeleteFunc(rs, func(i z0.Interface) bool { _, ok := i.(identity.OAuthClientSecret); return ok }), identity.OAuthClientSecret{})
		}
	}
	r := buildRig(t, sp)
	narrow(t, r.srv.URL, tableOf("oauth_client", "", clientRows...), tableOf("oauth_client_secret", "", personWritesSecrets))
	return &regRig{pool: r.pool, m: r.m, srv: r.srv, signupClient: r.signupClient}
}

// asClient is the /token answer of a request for a code that is no code, made as the client id with the secret: 400 invalid_grant means the
// client authenticated, 401 invalid_client that it did not.
func (r *regRig) asClient(t *testing.T, id, secret string) (int, string) {
	t.Helper()
	form := url.Values{"grant_type": {"authorization_code"}, "code": {"x"}, "redirect_uri": {"https://app.example.com/cb"}, "code_verifier": {"0123456789012345678901234567890123456789012"}}
	c, out, _ := r.do(t, "POST", "/token", "application/x-www-form-urlencoded", form.Encode(), "Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(id)+":"+url.QueryEscape(secret))))
	return c, fmt.Sprint(out)
}

func (r *regRig) authed(t *testing.T, id, secret string) bool {
	t.Helper()
	c, _ := r.asClient(t, id, secret)
	return c == 400
}

// create makes a client as the person and returns its client_id and row id.
func (r *regRig) create(t *testing.T, body string, auth []string) (cid, id string) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/oauth_clients", "application/json", body, auth...)
	if c != 201 {
		t.Fatalf("create client: %d %v", c, out)
	}
	return s(out, "client_id"), s(out, "id")
}

// The rows an app is told to begin with (testdata/tables.json) let an administrator finish a confidential client: they make it, read the client_id it was
// given, and make its secret, which opens /token. Another person does none of it.
func TestTheShippedRowsFinishAConfidentialClient(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t)
	admin, adminTok := r.person(t, "admin@example.com")
	_, annTok := r.person(t, "ann@example.com")
	mine := func(res string) string {
		return strings.ReplaceAll(`{"name":"`+res+`","resource":"`+res+`","table":`+identity.Shipped(res)+`}`, "00000000-0000-4000-8000-0000000000ad", admin)
	}
	narrow(t, r.srv.URL, mine("oauth_client"), mine("oauth_client_secret"))
	auth := []string{"Authorization", "Bearer " + adminTok}
	cid, id := r.create(t, confClient, auth)
	if c, out, _ := r.do(t, "GET", "/oauth_clients/"+id, "", "", auth...); c != 200 || cid == "" || s(out, "client_id") != cid {
		t.Fatalf("the administrator reads the client: %d %v, made as %q", c, out, cid)
	}
	c, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+id+`"}`, auth...)
	if c != 201 || !r.authed(t, cid, s(out, "secret")) {
		t.Errorf("the administrator makes the secret: %d %v", c, out)
	}
	for method, path := range map[string]string{"GET": "/oauth_clients/" + id, "POST": "/oauth_client_secrets"} {
		if c, _, _ := r.do(t, method, path, "application/json", `{"oauth_client_id":"`+id+`"}`, "Authorization", "Bearer "+annTok); c < 400 {
			t.Errorf("another person, %s %s: %d", method, path, c)
		}
	}
}

// Who has a row, and the refusals: a public client, registered by a visitor or made by a person, has no secret row, no
// activate and no regenerate (it holds no digest, so core's purge of a pending row has nothing of it to take); a secret is made for a live
// confidential client only (422), once (409), and the value is shown to the person once and opens /token; a body naming a member core makes is 400.
func TestOnlyALiveConfidentialClientHasASecretRow(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t)
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	if c, out, _ := r.register(t, goodReg); c != 201 {
		t.Fatalf("a visitor registers: %d %v", c, out)
	}
	pub, pubID := r.create(t, pubClient, auth)
	if n := r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets`); n != 0 {
		t.Errorf("a public client made a secret row: %d", n)
	}
	for _, move := range []string{"activate", "regenerate"} {
		if c, _, _ := r.do(t, "POST", "/oauth_clients/"+pubID+"/"+move, "", "", append(auth, "If-Match", `"1"`)...); c != 404 && c != 405 {
			t.Errorf("a client has a move %s: %d", move, c)
		}
	}
	post := func(body string) (int, map[string]any) {
		c, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", body, auth...)
		return c, out
	}
	deleted, deletedID := r.create(t, confClient, auth)
	_ = deleted
	if c, _, _ := r.do(t, "DELETE", "/oauth_clients/"+deletedID, "", "", append(auth, "If-Match", `"1"`)...); c != 200 && c != 204 {
		t.Fatalf("delete client: %d", c)
	}
	// a public client is the Hook's refusal (422, to a writer who may get it); a client that is not a live record the writer may get is core's check of the
	// edge (400 unknown_reference), and an id that is no uuid is the body's (400)
	for name, c := range map[string]struct {
		id   string
		want int
	}{"public": {pubID, 422}, "unknown": {"00000000-0000-4000-8000-000000000999", 400}, "not an id": {"nope", 400}, "deleted": {deletedID, 400}} {
		if code, out := post(`{"oauth_client_id":"` + c.id + `"}`); code != c.want {
			t.Errorf("a secret for a %s client: %d %v, want %d", name, code, out, c.want)
		}
	}
	cid, id := r.create(t, confClient, auth)
	c, out := post(`{"oauth_client_id":"` + id + `"}`)
	secret := s(out, "secret")
	if c != 201 || len(secret) != 43 {
		t.Fatalf("a person's create shows the value: %d %v", c, out)
	}
	if !r.authed(t, cid, secret) || r.authed(t, cid, "wrong") || r.authed(t, pub, secret) {
		t.Error("the shown value opens /token for its client only")
	}
	if c, out := post(`{"oauth_client_id":"` + id + `"}`); c != 409 {
		t.Errorf("a second live secret: %d %v, want 409", c, out)
	}
	for _, f := range []string{"secret", "secret_previous", "secret_previous_until"} {
		other, otherID := r.create(t, confClient, auth)
		_ = other
		if c, out := post(`{"oauth_client_id":"` + otherID + `","` + f + `":"2030-01-01T00:00:00Z"}`); c != 400 {
			t.Errorf("a body naming %s: %d %v, want 400", f, c, out)
		}
	}
	if n := r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets WHERE secret_previous IS NOT NULL OR secret_previous_until IS NOT NULL`); n != 0 {
		t.Errorf("a create wrote a previous digest: %d", n)
	}
}

// A secret is made for a client the writer may get, judged by the rows (core's check of the edge). A person with a create
// row on oauth_client_secret and no get on client X is refused for X (400 unknown_reference, the same refusal as for an unknown client) and nothing is
// written; the client's creator, who may get it, makes the secret.
func TestAPersonWhoCannotGetAClientCannotMakeItsSecret(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t, moduleDeletesClients, identityReadsClients, anyoneCreatesClients, ownClientGet)
	_, ann := r.person(t, "ann@example.com")
	_, bob := r.person(t, "bob@example.com")
	_, id := r.create(t, confClient, []string{"Authorization", "Bearer " + ann})
	post := func(tok string) int {
		c, _, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+id+`"}`, "Authorization", "Bearer "+tok)
		return c
	}
	if c := post(bob); c != 400 {
		t.Errorf("a person who may not get the client makes its secret: %d, want 400 (unknown_reference, as for a client that is not there)", c)
	}
	if n := r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets`); n != 0 {
		t.Errorf("a refused create wrote a row: %d", n)
	}
	if c := post(ann); c != 201 {
		t.Errorf("the owner makes the secret: %d, want 201", c)
	}
}

// Regenerate, overlap and lookup: a regenerate shows the new value once; the old one opens /token until the window ends and then
// answers what an unknown client answers; a second regenerate ends the first value at once; a secret opens its own client only; a
// deleted secret or client opens nothing. A static client made by the test helper (its digest written by SQL) opens /token with its own secret only.
func TestRegeneratingAClientSecretKeepsTheOldOneForTheWindow(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t)
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	spec := identity.ClientSpec{Name: "Static", RedirectURIs: []string{"https://app.example.com/cb"}, Scopes: []string{"notes:read"}, Method: "client_secret_basic", Secret: "a-deploys-own-secret-of-at-least-32-chars"}
	staticID, deploy, err := identity.AddClient(context.Background(), r.pool, spec)
	if err != nil || deploy != spec.Secret || !r.authed(t, staticID, deploy) {
		t.Fatalf("a static client's own secret opens /token: %v", err)
	}
	cid, id := r.create(t, confClient, auth)
	_, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+id+`"}`, auth...)
	v1, sid := s(out, "secret"), s(out, "id")
	if !r.authed(t, cid, v1) || r.authed(t, staticID, v1) || r.authed(t, cid, deploy) {
		t.Fatal("a secret opens its own client only")
	}
	regen := func(version int) string {
		t.Helper()
		c, out, _ := r.do(t, "POST", "/oauth_client_secrets/"+sid+"/regenerate", "application/json", "{}", append(auth, "If-Match", `"`+strconv.Itoa(version)+`"`)...)
		if c != 200 || len(s(out, "secret")) != 43 || s(out, "secret_previous") != "" {
			t.Fatalf("regenerate: %d %v", c, out)
		}
		return s(out, "secret")
	}
	v2 := regen(1)
	if !r.authed(t, cid, v1) || !r.authed(t, cid, v2) {
		t.Error("both values open /token in the window")
	}
	r.runSQL(t, `UPDATE oauth_client_secrets SET secret_previous_until = now() - interval '1 second' WHERE id = $1`, sid)
	c1, b1 := r.asClient(t, cid, v1)
	c2, b2 := r.asClient(t, "no-such-client", v1)
	if c1 != 401 || c2 != 401 || b1 != b2 || !r.authed(t, cid, v2) {
		t.Errorf("an old value after the window answers as an unknown client: %d %s / %d %s", c1, b1, c2, b2)
	}
	v3 := regen(2)
	v4 := regen(3)
	if r.authed(t, cid, v2) || !r.authed(t, cid, v3) || !r.authed(t, cid, v4) {
		t.Error("a second regenerate ends the value before the old one at once")
	}
	if c, out, _ := r.do(t, "DELETE", "/oauth_client_secrets/"+sid, "", "", append(auth, "If-Match", `"4"`)...); c != 200 && c != 204 {
		t.Fatalf("delete secret: %d %v", c, out)
	}
	if r.authed(t, cid, v3) || r.authed(t, cid, v4) {
		t.Error("a deleted secret opens /token")
	}
	var stored []byte
	if err := r.pool.QueryRow(context.Background(), `SELECT to_jsonb(s) FROM oauth_client_secrets s WHERE id = $1`, sid).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	_ = json.Unmarshal(stored, &row)
	for _, v := range []string{v1, v2, v3, v4} {
		if strings.Contains(string(stored), v) {
			t.Errorf("the stored row holds a value in the clear: %s", stored)
		}
	}
	if row["secret"] != z0.DigestOf(v4) {
		t.Errorf("the stored secret is %v, want the digest of the last value", row["secret"])
	}
}

// A deleted secret is not restored. The client secret is NoRestore, so it has no restore route (404 or 405), and the revoked value
// stays closed at /token.
func TestADeletedClientSecretIsNotRestored(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t)
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	cid, id := r.create(t, confClient, auth)
	_, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+id+`"}`, auth...)
	v1, sid := s(out, "secret"), s(out, "id")
	if !r.authed(t, cid, v1) {
		t.Fatal("the value opens /token")
	}
	if c, out, _ := r.do(t, "DELETE", "/oauth_client_secrets/"+sid, "", "", append(auth, "If-Match", `"1"`)...); c != 200 && c != 204 {
		t.Fatalf("delete secret: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/oauth_client_secrets/"+sid+"/restore", "", "", append(auth, "If-Match", `"2"`)...); c != 404 && c != 405 {
		t.Errorf("restore: %d %v, want no route (NoRestore)", c, out)
	}
	if r.authed(t, cid, v1) {
		t.Error("a restore reopened /token for a revoked value")
	}
}

// An app that declares identity.OAuthClientSecret{} itself (not the module's Resources) reads the stored overlap: a stored 0 closes the
// old value at once, where the Default (one hour) would have kept it open.
func TestADeclaredClientSecretReadsTheStoredOverlap(t *testing.T) {
	t.Parallel()
	r := newSecretRigOf(t, true)
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	cid, id := r.create(t, confClient, auth)
	_, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+id+`"}`, auth...)
	v1, sid := s(out, "secret"), s(out, "id")
	r.runSQL(t, `INSERT INTO setting_rows (id, version, created_at, updated_at, key, value, status) VALUES (gen_random_uuid(), 1, now(), now(), 'identity.client.secret_overlap', '0', 'active')`)
	// The app rereads the stored settings once a second. A regenerate is the probe: it regenerates until one kept the replaced value for no
	// time (its secret_previous_until is not after the request), which is the stored 0 in force; the default would put it an hour ahead.
	old, cur, end := "", v1, time.Now().Add(pgtest.Patience)
	for version := 1; ; version++ {
		c, out, _ := r.do(t, "POST", "/oauth_client_secrets/"+sid+"/regenerate", "application/json", "{}", append(auth, "If-Match", `"`+strconv.Itoa(version)+`"`)...)
		if c != 200 {
			t.Fatalf("regenerate: %d %v", c, out)
		}
		old, cur = cur, s(out, "secret")
		if r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets WHERE id = $1 AND secret_previous_until <= now()`, sid) == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the stored overlap of 0 never came in force")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !r.authed(t, cid, cur) || r.authed(t, cid, old) {
		t.Error("a stored overlap of 0 ends the old value at once, and the new one opens")
	}
}

// One client has one live secret row, whatever case its id is written in: the column is a uuid (the canonical form is the type's), and the
// unique index of the edge is over it.
func TestAClientHasOneLiveSecretRowWhateverTheCaseOfItsID(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t)
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	_, id := r.create(t, confClient, auth)
	post := func(client string) int {
		c, _, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+client+`"}`, auth...)
		return c
	}
	if c := post(strings.ToUpper(id)); c != 201 {
		t.Fatalf("an upper-case id: %d, want 201", c)
	}
	if c := post(id); c != 409 {
		t.Errorf("the canonical id after it: %d, want 409 (one live secret row)", c)
	}
	var stored string
	if err := r.pool.QueryRow(context.Background(), `SELECT oauth_client_id::text FROM oauth_client_secrets`).Scan(&stored); err != nil || stored != id {
		t.Errorf("stored client %q, want the canonical %q: %v", stored, id, err)
	}
}

func (r *regRig) rowsN(t *testing.T, sql string, args ...any) (n int) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (r *regRig) runSQL(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := r.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}
