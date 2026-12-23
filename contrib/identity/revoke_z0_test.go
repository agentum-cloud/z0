// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"
)

// When someone leaves (docs/identity.md): an admin ends the person's keys and consents with the DELETE that exists, judged by the rows of
// api_key and oauth_grant; the old credential stops at once. The people: ann leaves, bob is the admin the rows name.
const (
	rsAddr    = "https://a.rs.example/api"
	ownGrants = `{"key":"own-grants-and-delete","when":{"all":[{"field":"$request.action","in":["get","list","delete"]},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
)

// adminRow lets the user id do the actions (a list of JSON strings) on every record of the resource.
func adminRow(key, id, actions string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$request.action","in":[` + actions + `]},{"field":"$request.kind","eq":"person"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]},{"field":"$actor.id","eq":"` + id + `"}]},"then":{"effect":"allow"}}`
}

type leaving struct {
	r              *tokRig
	ann, bob       string // the ids
	annTok, bobTok string // the access tokens of their logins
	client         string // a public client both consented to
	rs, rsSecret   string // the resource server's client id and its secret
}

func newLeaving(t *testing.T) *leaving {
	t.Helper()
	return newLeavingOwn(t, nil, nil, nil)
}

// newLeavingOn is the leaving world on the shipped rows, with the app's own options.
func newLeavingOn(t *testing.T, opts []z0.Option) *leaving { return newLeavingMail(t, nil, nil, opts) }

// newLeavingOwn is newLeavingMail with the table of oauth_grant narrowed to the person's own grants and the module's deletes (the premise of
// leaving: the admin's rows come with l.rows).
func newLeavingOwn(t *testing.T, tr pgx.QueryTracer, send mail.Transport, opts []z0.Option) *leaving {
	t.Helper()
	l := newLeavingMail(t, tr, send, opts)
	narrow(t, l.r.srv.URL, tableOf("oauth_grant", grantInputs, ownGrants, moduleEndsGrants, moduleEndsCutGrants))
	return l
}

// newLeavingMail is newLeavingOn with a Transport, on a pool whose statements tr sees (nil: none).
func newLeavingMail(t *testing.T, tr pgx.QueryTracer, send mail.Transport, opts []z0.Option) *leaving {
	t.Helper()
	r := newTracedRig(t, tr, func(c *identity.Config) { c.Issuer = "http://localhost" }, send, opts,
		identity.WithScopes("notes:read", "notes:list", "notes:write", "notes:create", "users:read", "users:disable", "users:reset_factors", "api_keys:read", "api_keys:list", "api_keys:update", "api_keys:patch", "api_keys:delete"))
	l := &leaving{r: r}
	var tk map[string]any
	l.ann, tk = r.user(t, "ann@example.com")
	l.annTok = s(tk, "access_token")
	l.bob, tk = r.user(t, "bob@example.com")
	l.bobTok = s(tk, "access_token")
	var err error
	if l.client, _, err = identity.AddClient(context.Background(), r.pool, identity.ClientSpec{Name: "Tool", RedirectURIs: []string{"http://127.0.0.1:8765/cb"},
		Scopes: []string{"notes:read", "notes:list", "offline_access"}, Ceiling: "person"}); err != nil {
		t.Fatal(err)
	}
	if l.rs, l.rsSecret, err = identity.AddClient(context.Background(), r.pool, identity.ClientSpec{Name: "RS", RedirectURIs: []string{"https://rs.example/cb"}, Scopes: []string{"notes:read"},
		Method: "client_secret_basic", Resource: rsAddr}); err != nil {
		t.Fatal(err)
	}
	return l
}

// rows puts the tables of api_key and oauth_grant in force: the owner's reads and writes, the admin reads everything and does adminActions.
func (l *leaving) rows(t *testing.T, adminKeys, adminGrants string) {
	t.Helper()
	keys := []string{ownKeyReads, ownKeyWrites, personMints, personActivates, loginRequiredKeyRow, moduleEndsKeys, adminRow("admin-reads", l.bob, `"get","list"`)}
	grants := []string{ownGrants, moduleEndsGrants, adminRow("admin-reads", l.bob, `"get","list"`)}
	if adminKeys != "" {
		keys = append(keys, adminRow("admin-ends", l.bob, adminKeys))
	}
	if adminGrants != "" {
		grants = append(grants, adminRow("admin-ends", l.bob, adminGrants))
	}
	setTable(t, l.r.srv.URL, "api_key", rowsTable("", keys...))
	setTable(t, l.r.srv.URL, "oauth_grant", rowsTable("", grants...))
}

// grant writes a grant of user to the client and a live access and refresh token on it (the rows the provider writes), as the flow of the
// consent page leaves them: the grant names the client's row by its edge oauth_client, as authorize.go sets it for a client that has one.
func (l *leaving) grant(t *testing.T, user string) (gid, access, refresh string) {
	t.Helper()
	ctx := context.Background()
	if err := l.r.pool.QueryRow(ctx, `INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind, oauth_client_id)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, 'notes:read notes:list offline_access', $3, 'person', (SELECT id FROM oauth_clients WHERE client_id = $2)) RETURNING id::text`, user, l.client, resource+" "+rsAddr).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 32)
	token := func(prefix string) string {
		_, _ = rand.Read(b)
		return prefix + base64.RawURLEncoding.EncodeToString(b)
	}
	access, refresh = token("z0at_"), token("z0rt_")
	for _, tk := range [][2]string{{access, "access"}, {refresh, "refresh"}} { // the family of the pair is the grant's id
		l.r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, grant_id, oauth_client_id)
			VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), $2, $7::text, $3::uuid, 'notes:read notes:list offline_access', $4 || ' ' || $5, now(), 'pwd', now() + interval '30 days',
			'person', $6, $6, $7::uuid, (SELECT id FROM oauth_clients WHERE client_id = $6))`, tk[0], tk[1], user, resource, rsAddr, l.client, gid)
	}
	return gid, access, refresh
}

// orphan writes a live access token of user issued to client with grant_id NULL, as a path that sets no grant leaves it (the client_credentials
// grant of a machine whose actor is the person: cc.go).
func (l *leaving) orphan(t *testing.T, user, client string) (access string) {
	t.Helper()
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	access = "z0at_" + base64.RawURLEncoding.EncodeToString(b)
	l.r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id)
		VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'access', gen_random_uuid()::text, $2::uuid, 'notes:read notes:list', $3 || ' ' || $4, now(), '', now() + interval '1 hour',
		'person', $5, $5)`, access, user, resource, rsAddr, client)
	return access
}

// live counts the tokens of the grant that are not ended.
func (l *leaving) live(t *testing.T, gid string) int {
	t.Helper()
	return l.r.count(t, `SELECT count(*) FROM token WHERE grant_id = '`+gid+`' AND deleted_at IS NULL`)
}

// form sends a form to the app, with Basic credentials when user is not empty.
func (l *leaving) form(t *testing.T, path string, f url.Values, user, pass string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("POST", l.r.srv.URL+path, strings.NewReader(f.Encode()))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if user != "" {
		req.SetBasicAuth(url.QueryEscape(user), url.QueryEscape(pass))
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return res.StatusCode, out
}

func (l *leaving) refresh(t *testing.T, rt string) (int, map[string]any) {
	return l.form(t, "/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {l.client}}, "", "")
}

// active is what the resource server's introspection says of the token.
func (l *leaving) active(t *testing.T, token string) bool {
	t.Helper()
	c, out := l.form(t, "/introspect", url.Values{"token": {token}}, l.rs, l.rsSecret)
	if c != 200 {
		t.Fatalf("introspect: %d %v", c, out)
	}
	return out["active"] == true
}

// del is the DELETE of a record by token, with the ETag the token reads.
func (l *leaving) del(t *testing.T, token, path string) int {
	t.Helper()
	_, _, h := l.r.do(t, "GET", path, token, "")
	etag := h.Get("ETag")
	if etag == "" { // an id the person cannot read has none: the delete is 404 all the same
		etag = `"x"`
	}
	c, _, _ := l.r.do(t, "DELETE", path, token, "", "If-Match", etag)
	return c
}

func (l *leaving) apps(t *testing.T, token string) int {
	t.Helper()
	return len(l.listed(t, token))
}

// An admin whose row allows the delete ends another person's key: the key's next request is 401. With no such row the delete is 403 and the key
// works.
func TestAdminRevokesKey(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	made := l.r.mint(t, l.annTok, keyBody("agent"), 201)
	key, path := s(made, "key"), "/api_keys/"+s(made, "id")
	l.rows(t, "", "")
	if c := l.del(t, l.bobTok, path); c != 403 {
		t.Fatalf("an admin with no row to delete: %d", c)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", key, ""); c != 200 {
		t.Fatalf("the key after the refused delete: %d", c)
	}
	l.rows(t, `"delete"`, "")
	if c := l.del(t, l.bobTok, path); c != 204 {
		t.Fatalf("an admin's delete: %d", c)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", key, ""); c != 401 {
		t.Errorf("the deleted key: %d, want 401 at once", c)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", l.annTok, ""); c != 200 {
		t.Errorf("the person's own login is not the key: %d", c)
	}
}

// An admin ends a person's consent: the grant's access token stops at the API and at /introspect, its refresh token is invalid_grant, and the
// application is no longer listed. Another person's grant of the same client is untouched.
func TestAdminRevokesGrant(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	l.rows(t, "", `"delete"`)
	gid, access, refresh := l.grant(t, l.ann)
	_, bobAccess, bobRefresh := l.grant(t, l.bob)
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 200 || !l.active(t, access) || l.apps(t, l.annTok) != 1 {
		t.Fatalf("the grant's token before: %d", c)
	}
	if c, out := l.refresh(t, bobRefresh); c != 200 {
		t.Fatalf("a refresh of the rows written by the test: %d %v", c, out) // else the refusal below proves nothing
	}
	if c := l.del(t, l.bobTok, "/oauth_grants/"+gid); c != 204 {
		t.Fatalf("an admin's delete of a grant: %d", c)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 401 {
		t.Errorf("the access token of the deleted grant: %d", c)
	}
	if l.active(t, access) {
		t.Error("the access token is active at /introspect")
	}
	if c, out := l.refresh(t, refresh); c != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the refresh token: %d %v", c, out)
	}
	if n := l.apps(t, l.annTok); n != 0 {
		t.Errorf("the application is still listed: %d", n)
	}
	if n := l.live(t, gid); n != 0 {
		t.Errorf("%d live tokens of the grant", n)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants WHERE id = '`+gid+`' AND revoked_at IS NOT NULL AND deleted_at IS NOT NULL`); n != 1 {
		t.Errorf("the grant is not both revoked and deleted: %d", n)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", bobAccess, ""); c != 200 {
		t.Errorf("another person's grant: %d", c)
	}
}

// The delete of a grant through the API is the rows' to allow: an admin with no row is 403 and the grant stands; the person's own row lets them.
func TestGrantDeleteNeedsRow(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	l.rows(t, "", "")
	gid, access, _ := l.grant(t, l.ann)
	if c := l.del(t, l.bobTok, "/oauth_grants/"+gid); c != 403 {
		t.Fatalf("an admin with no row: %d", c)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 200 || l.live(t, gid) != 2 {
		t.Fatalf("the grant after the refusal: %d, %d live", c, l.live(t, gid))
	}
	if c := l.del(t, l.annTok, "/oauth_grants/"+gid); c != 204 || l.live(t, gid) != 0 {
		t.Errorf("the person's own delete: %d, %d live", c, l.live(t, gid))
	}
}

// A restore is refused whoever the rows let: a withdrawn consent is made again by the consent page.
func TestGrantRestoreRefused(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	l.rows(t, "", `"delete"`) // a row cannot name restore: oauth_grant is NoRestore
	gid, access, _ := l.grant(t, l.ann)
	path := "/oauth_grants/" + gid
	if c := l.del(t, l.bobTok, path); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	_, _, h := l.r.do(t, "GET", path, l.bobTok, "", "Accept", "application/vnd.z0+json")
	if c, out, _ := l.r.do(t, "POST", path+"/restore", l.bobTok, "", "If-Match", h.Get("ETag")); c != 404 && c != 405 {
		t.Errorf("restore: %d %v", c, out)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants WHERE id = '`+gid+`' AND (deleted_at IS NULL OR revoked_at IS NULL)`); n != 0 {
		t.Error("the grant is live again")
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 401 {
		t.Errorf("the token after a refused restore: %d", c)
	}
}

// Every other write of the API stays refused, whoever the rows let: a grant is made and widened by the handler alone (Only: the create, 403),
// and its members are Immutable (a patch or a put, 400).
func TestGrantPatchStillRefused(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	l.rows(t, "", `"create","update","patch","delete"`)
	gid, access, _ := l.grant(t, l.ann)
	path := "/oauth_grants/" + gid
	_, _, h := l.r.do(t, "GET", path, l.bobTok, "")
	for name, c := range map[string][3]string{
		"patch":  {"PATCH", path, `{"scopes":"notes:read notes:write"}`},
		"put":    {"PUT", path, `{"actor_id":"` + l.ann + `","client_id":"` + l.client + `","scopes":"notes:write","audience":"` + resource + `","consent_kind":"person"}`},
		"create": {"POST", "/oauth_grants", `{"actor_id":"` + l.bob + `","client_id":"x","scopes":"notes:read","audience":"` + resource + `","consent_kind":"person"}`},
		"revoke": {"PATCH", path, `{"revoked_at":"2001-01-01T00:00:00Z"}`},
	} {
		want := 400
		if name == "create" {
			want = 403
		}
		if got, out, _ := l.r.do(t, c[0], c[1], l.bobTok, c[2], "If-Match", h.Get("ETag")); got != want {
			t.Errorf("%s: %d %v, want %d", name, got, out, want)
		}
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 200 || l.live(t, gid) != 2 {
		t.Errorf("the grant after the refused writes: %d, %d live", c, l.live(t, gid))
	}
}

// A delete and a refresh of the same grant at once (SERIALIZABLE, each retried): whichever commits first, no token of the grant is live after
// both.
func TestRevokeRacesRefresh(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	l.rows(t, "", `"delete"`)
	for i := range 12 {
		gid, _, refresh := l.grant(t, l.ann)
		var wg sync.WaitGroup
		var deleted, refreshed int
		wg.Go(func() { deleted = l.del(t, l.bobTok, "/oauth_grants/"+gid) })
		wg.Go(func() { refreshed, _ = l.refresh(t, refresh) })
		wg.Wait()
		if deleted != 204 || refreshed != 200 && refreshed != 400 {
			t.Fatalf("round %d: delete %d, refresh %d", i, deleted, refreshed)
		}
		if n := l.live(t, gid); n != 0 {
			t.Fatalf("round %d: delete %d, refresh %d: %d live tokens of the deleted grant", i, deleted, refreshed, n)
		}
	}
}

// Under the shipped rows (testdata/tables.json) a person ends their own consent with their login (the API's DELETE /oauth_grants, a verifier's
// the direct row: own-grants-end) or through the connected applications (DELETE /oauth_grants here, the account page in
// TestTheShippedRowsLetAPersonEndTheirConsentInTheirBrowser: the handler's delete for the person, which has no the direct row:
// own-grants-end-by-identity), and a token issued to an OAuth client does not, by either path, even the person's own and whatever its scopes (the
// same gate as own-change of the keys); it reads.
func TestShippedRowsGateTheGrantDelete(t *testing.T) {
	t.Parallel()
	l := newLeavingOn(t, nil)
	gid, access, _ := l.grant(t, l.ann) // a token of the grant: issued to the client, so Via is the client
	path := "/oauth_grants/" + gid
	// an app that declares these scopes lets a client be consented to them: the scope check of core passes, so the rows alone must refuse
	l.r.exec(t, `UPDATE token SET scopes = 'oauth_grants:read oauth_grants:delete' WHERE grant_id = $1::uuid`, gid)
	if c, out, _ := l.r.do(t, "GET", path, access, ""); c != 200 {
		t.Fatalf("the client token reads its person's grant: %d %v", c, out)
	}
	_, _, h := l.r.do(t, "GET", path, l.annTok, "")
	if c, out, _ := l.r.do(t, "DELETE", path, access, "", "If-Match", h.Get("ETag")); c != 403 {
		t.Errorf("the client token deletes the grant: %d %v", c, out)
	}
	if c := l.del(t, access, "/oauth_grants/"+gid); c == 204 { // the connected applications take the person's login alone, whatever the handler's row says
		t.Errorf("the client token ends the grant through DELETE /oauth_grants: %d", c)
	}
	if l.live(t, gid) != 2 {
		t.Errorf("%d live tokens after a refused delete", l.live(t, gid))
	}
	if c := l.del(t, l.annTok, path); c != 204 || l.live(t, gid) != 0 {
		t.Errorf("the person's login deletes: %d, %d live", c, l.live(t, gid))
	}
	gid2, _, _ := l.grant(t, l.ann)
	if c := l.del(t, l.annTok, "/oauth_grants/"+gid2); c != 204 {
		t.Errorf("DELETE /oauth_grants with the login: %d", c)
	}
}

// The admin rows of the shipped tables (admin-ends-keys, admin-ends-grants) are the admin's own login's: a token issued to an OAuth client
// for the admin (kind person after the ceiling, the resource scopes consented) lists and deletes nobody's keys and grants, as it ends no
// consent of its own (own-grants-end). The admin's id of the file is replaced by the test's bob.
func TestShippedAdminRowsNeedADirectLogin(t *testing.T) {
	t.Parallel()
	l := newLeavingOn(t, nil)
	for _, res := range []string{"api_key", "oauth_grant"} { // the shipped tables with the admin's id of the file replaced by the test's bob
		setTable(t, l.r.srv.URL, res, strings.ReplaceAll(identity.Shipped(res), "00000000-0000-4000-8000-0000000000ad", l.bob))
	}
	setTable(t, l.r.srv.URL, "note", rowsTable("")) // the shipped tables have no table of notes: no row admits a read of one
	made := l.r.mint(t, l.annTok, keyBody("agent"), 201)
	key, keyPath := s(made, "key"), "/api_keys/"+s(made, "id")
	gid, access, _ := l.grant(t, l.ann)
	grantPath := "/oauth_grants/" + gid
	// the admin's token issued to a client, with the scopes of the four resources consented
	_, adminClient, _ := l.grant(t, l.bob)
	l.r.exec(t, `UPDATE token SET scopes = 'api_keys:read api_keys:delete oauth_grants:read oauth_grants:delete' WHERE actor_id = $1::uuid AND client_id = $2`, l.bob, l.client)
	for _, path := range []string{keyPath, grantPath} {
		if c := l.del(t, adminClient, path); c < 400 {
			t.Errorf("the admin's client token deletes %s: %d", path, c)
		}
	}
	for _, list := range []string{"/api_keys", "/oauth_grants"} {
		if c, out, _ := l.r.do(t, "GET", list, adminClient, ""); c == 200 {
			for _, it := range out["items"].([]any) {
				if a, _ := it.(map[string]any)["actor_id"].(string); a == l.ann {
					t.Errorf("the admin's client token lists the record of another person at %s", list)
				}
			}
		}
	}
	// the shipped tables have no row of notes: a live credential is known (403: refused by the table), an ended one is not (401)
	if c, _, _ := l.r.do(t, "GET", "/notes", key, ""); c != 403 || l.live(t, gid) != 2 {
		t.Fatalf("after the refused deletes: the key %d, %d live tokens of the grant", c, l.live(t, gid))
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 403 {
		t.Fatalf("the grant's token: %d", c)
	}
	// the admin's own login does end them
	for _, path := range []string{keyPath, grantPath} {
		if c := l.del(t, l.bobTok, path); c != 204 {
			t.Errorf("the admin's login deletes %s: %d", path, c)
		}
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", key, ""); c != 401 || l.live(t, gid) != 0 {
		t.Errorf("after the admin's login: the key %d, %d live tokens of the grant", c, l.live(t, gid))
	}
}

// A grant's delete ends the tokens that name it (the cascade of the edge token.grant, IdentityWrites.grant_cascade_refines_unconsent) and no
// other: a token of the person and the client that names no grant (a client-credentials token whose actor is the person) is the client's, ended
// with the client's row or by revokeClientTokens, and stays; so do another client's and another person's.
func TestAGrantsDeleteEndsTheTokensThatNameIt(t *testing.T) {
	t.Parallel()
	l := newLeaving(t)
	l.rows(t, "", `"delete"`)
	gid, access, _ := l.grant(t, l.ann)
	mine, otherClient, otherPerson := l.orphan(t, l.ann, l.client), l.orphan(t, l.ann, l.rs), l.orphan(t, l.bob, l.client)
	for _, tk := range []string{access, mine, otherClient, otherPerson} {
		if c, _, _ := l.r.do(t, "GET", "/notes", tk, ""); c != 200 {
			t.Fatalf("a token before: %d", c)
		}
	}
	if c := l.del(t, l.bobTok, "/oauth_grants/"+gid); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 401 || l.live(t, gid) != 0 {
		t.Errorf("the grant's token after its delete: %d, %d live", c, l.live(t, gid))
	}
	for name, tk := range map[string]string{"the client's own": mine, "another client's": otherClient, "another person's": otherPerson} {
		if c, _, _ := l.r.do(t, "GET", "/notes", tk, ""); c != 200 {
			t.Errorf("%s token: %d, want 200", name, c)
		}
	}
}

// The tokens of a grant end by the cascade of the engine's delete alone: DELETE /oauth_grants/{id} ends the grant and the families through it,
// and with the trigger oauth_grants_revoked gone (it only stamps revoked_at) the delete still ends them: no trigger and no Go statement of the
// module ends a grant's tokens.
func TestEndGrantsOneSource(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test drops a trigger
	l := newLeaving(t)
	l.rows(t, "", "")
	gid, access, refresh := l.grant(t, l.ann)
	if c := l.del(t, l.annTok, "/oauth_grants/"+gid); c != 204 {
		t.Fatalf("DELETE /oauth_grants: %d", c)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 401 || l.live(t, gid) != 0 {
		t.Errorf("after DELETE /oauth_grants: %d, %d live", c, l.live(t, gid))
	}
	if c, out := l.refresh(t, refresh); c != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the refresh token: %d %v", c, out)
	}
	l.r.exec(t, `DROP TRIGGER oauth_grants_revoked ON public.oauth_grants`)
	gid, _, _ = l.grant(t, l.ann)
	if c := l.del(t, l.annTok, "/oauth_grants/"+gid); c != 204 {
		t.Fatalf("DELETE /oauth_grants: %d", c)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants WHERE id = '`+gid+`' AND deleted_at IS NOT NULL AND revoked_at IS NULL`); n != 1 || l.live(t, gid) != 0 {
		t.Errorf("with no trigger: grant deleted %d, %d live tokens (the cascade ends them)", n, l.live(t, gid))
	}
}
