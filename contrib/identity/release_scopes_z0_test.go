// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// A release adds an action to an application whose people are signed in: the cases of the law ReleaseScopes. Two releases are two applications over one
// database, as while a deploy runs.

// Order is what the shop of these tests sells. The later release of the shop has the action refund.
type Order struct {
	z0.Schema
	refunds bool
}

func (Order) Fields() []z0.Field {
	return []z0.Field{z0.Enum("status").Values("paid", "refunded").Default("paid")}
}

func (o Order) Actions() []z0.Action {
	if !o.refunds {
		return nil
	}
	return []z0.Action{z0.Act("refund").Sets("status", "refunded").From("paid")}
}

const (
	ordersDDL = `CREATE TABLE orders (` + systemCols + `, status text NOT NULL)`
	assistant = "assistant" // the client_id of the AI
	aiScopes  = "orders:read offline_access"
	aiClient  = `{"name":"assistant","resource":"oauth_client","record":{"client_id":"` + assistant + `","source":"static","name":"Assistant","redirect_uris":["` + agentCB + `"],` +
		`"allowed_scopes":"` + aiScopes + `","kind_ceiling":"agent","signup_mode":"closed"}}`
	// noRefund lets everybody read and make an order, and nobody refund one.
	noRefund = `{"key":"no-refund","when":{"field":"$request.action","in":["get","list","create"]},"then":{"effect":"allow"}}`
	// listed lets in who holds the name notes:list.
	listed = `{"key":"listed","when":{"field":"$request.scopes","has":"notes:list"},"then":{"effect":"allow"}}`
)

// release is what a release of the shop has: refund, and refund served by a route of the plugin.
type release struct{ refunds, served bool }

func shopDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return identity.NewDB(t, nil, notesDDL, ordersDDL)
}

// shop is a release of the shop on pool. Whoever made an order may do everything with it. GET /takings is a route of its plugin that overrides no action.
func shop(t *testing.T, pool *pgxpool.Pool, is release) *tokRig {
	t.Helper()
	var h z0.Handler
	p := z0.Plugin{Name: "shop", Schemas: []z0.Interface{Order{refunds: is.refunds}}, Seed: []byte("[" + tableOf("order", "", allowWhoMade) + "]"),
		Routes: []z0.Route{{Method: "GET", Path: "/takings", ID: "takings", Summary: "The takings", Status: 204,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })}}}
	if is.served {
		p.Handler = z0.Handler{Only: []z0.Need{{Resource: "order", Op: "refund"}}}
		p.Routes = append(p.Routes, z0.Route{Method: "POST", Path: "/orders/{id}/refund", ID: "refund_order", Summary: "Refund an order", Status: 204,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				who, _ := z0.PrincipalFrom(r.Context())
				err := z0.Do(r.Context(), z0.AsHandlerFor(h, who), func(tx z0.Tx) error {
					_, e := tx.Action("order", r.PathValue("id"), "refund", map[string]any{})
					return e
				})
				switch {
				case err == nil:
					w.WriteHeader(http.StatusNoContent)
				case errors.Is(err, z0.ErrForbidden):
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"code":"forbidden"}`))
				default:
					http.Error(w, err.Error(), http.StatusInternalServerError)
				}
			})})
	}
	h, plug := z0.WithPlugin(p)
	r, _ := openApp(t, pool, true, []string{tableOf("note", "", allowWhoMade), webClient, aiClient}, plug)
	return r
}

// sold makes an order as token and returns its path.
func (r *tokRig) sold(t *testing.T, token string) string {
	t.Helper()
	return "/orders/" + s(r.call(t, "POST", "/orders", token, `{}`, 201, ""), "id")
}

// refund refunds the order at path as token.
func (r *tokRig) refund(t *testing.T, path, token string) (int, map[string]any) {
	t.Helper()
	c, out, _ := r.do(t, "POST", path+"/refund", token, "", "If-Match", r.etagOf(t, path, token))
	return c, out
}

// lacks checks that the answer refuses a token because it does not hold scope.
func lacks(t *testing.T, what, scope string, c int, out map[string]any) {
	t.Helper()
	if c != 403 || s(out, "code") != "insufficient_scope" || s(out, "scope") != scope {
		t.Errorf("%s: %d %v, want 403 insufficient_scope for %s", what, c, out, scope)
	}
}

// exchange presents a refresh token at the token endpoint; more are other members of the form, name and value.
func (r *tokRig) exchange(t *testing.T, refresh string, more ...string) (int, map[string]any) {
	t.Helper()
	path := "/auth/token"
	if r.signupClient != "" { // the provider's is at the root alone
		path = "/token"
	}
	f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}
	for i := 0; i+1 < len(more); i += 2 {
		f.Set(more[i], more[i+1])
	}
	c, out, _ := r.do(t, "POST", path, "", f.Encode())
	return c, out
}

// exchanged is exchange that must answer a new pair.
func (r *tokRig) exchanged(t *testing.T, refresh string, more ...string) map[string]any {
	t.Helper()
	c, out := r.exchange(t, refresh, more...)
	if c != 200 || s(out, "access_token") == "" {
		t.Fatalf("a refresh %v: %d %v", more, c, out)
	}
	return out
}

// connect is the pair the AI gets for a code of user, who consented to aiScopes: the grant and the code as the pages leave them, redeemed at POST /token.
func (r *tokRig) connect(t *testing.T, user string) map[string]any {
	t.Helper()
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	code, sum := "z0cd_"+base64.RawURLEncoding.EncodeToString(b), sha256.Sum256([]byte(codeVerifier))
	r.exec(t, `WITH g AS (INSERT INTO oauth_grants (id, version, created_at, updated_at, actor_id, client_id, scopes, audience, consent_kind, oauth_client_id)
			VALUES (gen_random_uuid(), 1, now(), now(), $2, $4, $3, $5, 'agent', (SELECT id FROM oauth_clients WHERE client_id = $4)) RETURNING id)
		INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, client_id, grant_id, redirect_uri, code_challenge)
		SELECT encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'code', gen_random_uuid()::text, $2::uuid, $3, $5, now(), 'pwd', now() + interval '1 hour', 'person', $4, g.id, $6, $7 FROM g`,
		code, user, aiScopes, assistant, resource, agentCB, base64.RawURLEncoding.EncodeToString(sum[:]))
	c, out, _ := r.do(t, "POST", "/token", "", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {agentCB}, "code_verifier": {codeVerifier}, "client_id": {assistant}}.Encode())
	if c != 200 || s(out, "refresh_token") == "" {
		t.Fatalf("the code of the AI: %d %v", c, out)
	}
	return out
}

// isWhole says the row of an access token stores the mark.
func (r *tokRig) isWhole(t *testing.T, access string) (whole bool) {
	t.Helper()
	if err := r.pool.QueryRow(t.Context(), `SELECT coalesce(whole, false) FROM token WHERE digest = $1 AND kind = 'access'`, z0.DigestOf(access)).Scan(&whole); err != nil {
		t.Fatal(err)
	}
	return whole
}

// keyFor is the body of a key of these scopes.
func keyFor(scopes string) string {
	return `{"name":"k","kind":"agent","scopes":"` + scopes + `","audience":"` + resource + `"}`
}

// Lan is signed in. A release adds refund, and the rules allow it to her: she refunds at once, with the token of this morning, and where the rules refuse her it is
// the rules that say so. The AI she connected before and the key she made gain nothing, though the same rules would let them: not at once, and not by a refresh.
// She makes a key for refund after her own refresh.
//
// Law: ReleaseScopes.login_judged_by_rules
func TestAReleaseShutsNobodyOutAndGivesNoProgramMore(t *testing.T) {
	t.Parallel()
	pool := shopDB(t)
	before := shop(t, pool, release{})
	lan, tk := before.user(t, "lan@example.com")
	morning, ai := s(tk, "access_token"), before.connect(t, lan)
	key := s(before.call(t, "POST", "/api_keys", morning, keyFor("orders:read"), 201, ""), "digest")
	first, second := before.sold(t, morning), before.sold(t, morning)

	after := shop(t, pool, release{refunds: true})
	c, out := after.refund(t, first, s(ai, "access_token"))
	lacks(t, "the AI refunds with the token of before", "orders:refund", c, out)
	ai = after.exchanged(t, s(ai, "refresh_token"), "client_id", assistant)
	if s(ai, "scope") != aiScopes {
		t.Errorf("the scopes of the AI after a refresh: %q, want what Lan consented to: %q", s(ai, "scope"), aiScopes)
	}
	c, out = after.refund(t, first, s(ai, "access_token"))
	lacks(t, "the AI refunds after a refresh", "orders:refund", c, out)
	c, out = after.refund(t, first, key)
	lacks(t, "the key refunds", "orders:refund", c, out)

	if c, out := after.refund(t, first, morning); c != 200 || out["status"] != "refunded" {
		t.Errorf("Lan refunds with the token of this morning: %d %v", c, out)
	}
	before.call(t, "GET", second, morning, "", 200, "") // the release that still runs beside it
	after.call(t, "POST", "/api_keys", morning, keyFor("orders:refund"), 422, "")
	tk = after.exchanged(t, s(tk, "refresh_token"))
	after.call(t, "POST", "/api_keys", s(tk, "access_token"), keyFor("orders:refund"), 201, "")

	setTable(t, after.srv.URL, "order", rowsTable("", noRefund))
	for what, access := range map[string]string{"of this morning": morning, "of the refresh": s(tk, "access_token")} {
		if c, out := after.refund(t, second, access); c != 403 || s(out, "code") != "forbidden" {
			t.Errorf("Lan refunds with the token %s where the rules refuse it: %d %v, want 403 forbidden", what, c, out)
		}
	}
	if n := after.count(t, `SELECT count(*) FROM token WHERE whole IS NOT NULL AND (client_id IS NOT NULL OR kind <> 'access')`); n != 0 {
		t.Errorf("%d rows that are no access token of a login store the mark", n)
	}
}

// A refresh of a login takes the list its refresh token has, in any order, or none: the answer is the whole login of the release that gives it. Any other list is
// refused and spends nothing, the list of the last release too, once the pair is of the next.
//
// Law: ReleaseScopes.fewer_list_refused
// Law: ReleaseScopes.fixed_list_shut_out
func TestARefreshOfALoginAsksForItsOwnListOrNone(t *testing.T) {
	t.Parallel()
	pool := shopDB(t)
	before := shop(t, pool, release{})
	_, tk := before.user(t, "lan@example.com")
	access, own := s(tk, "access_token"), s(tk, "scope")
	order := before.sold(t, access)
	refused := func(r *tokRig, what, scope string) {
		t.Helper()
		if c, out := r.exchange(t, s(tk, "refresh_token"), "scope", scope); c != 400 || s(out, "error") != "invalid_scope" {
			t.Errorf("a refresh with %s: %d %v, want 400 invalid_scope", what, c, out)
		}
		if n := r.count(t, `SELECT count(*) FROM token WHERE client_id IS NULL AND deleted_at IS NULL AND digest IN ('`+z0.DigestOf(s(tk, "access_token"))+`', '`+z0.DigestOf(s(tk, "refresh_token"))+`')`); n != 2 {
			t.Errorf("a refresh refused for %s left %d tokens of the pair", what, n)
		}
	}
	refused(before, "one name", "orders:read")
	refused(before, "all but one", strings.TrimSpace(strings.Replace(" "+own+" ", " orders:read ", " ", 1)))
	refused(before, "one name more", own+" orders:refund")
	before.call(t, "GET", order, access, "", 200, "")

	after := shop(t, pool, release{refunds: true})
	refused(after, "the list of today, which is not the token's", own+" orders:refund")
	names := strings.Fields(own)
	slices.Reverse(names)
	tk = after.exchanged(t, s(tk, "refresh_token"), "scope", strings.Join(names, " "))
	if !after.isWhole(t, s(tk, "access_token")) || !slices.Contains(strings.Fields(s(tk, "scope")), "orders:refund") {
		t.Errorf("the pair of a refresh with the token's own list: whole %v, scope %q", after.isWhole(t, s(tk, "access_token")), s(tk, "scope"))
	}
	if c, out := after.refund(t, order, s(tk, "access_token")); c != 200 {
		t.Errorf("a refund after it: %d %v", c, out)
	}
	refused(after, "the list of the release before", own)
	after.exchanged(t, s(tk, "refresh_token"))
}

// The list is compared last: a refresh token that was used ends its family, and so does a session the rows refuse, whatever scope is asked for.
//
// Law: Tokens.reuse_revokes
func TestASpentTokenEndsItsFamilyWhateverScopeItAsksFor(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	next := r.exchanged(t, s(tk, "refresh_token"))
	if c, out := r.exchange(t, s(tk, "refresh_token"), "scope", "notes:list"); c != 400 || s(out, "error") != "invalid_grant" {
		t.Errorf("a spent refresh token with one name: %d %v, want invalid_grant", c, out)
	}
	r.call(t, "GET", "/notes", s(next, "access_token"), "", 401, "")
	if c, out := r.exchange(t, s(next, "refresh_token")); c != 400 || s(out, "error") != "invalid_grant" {
		t.Errorf("the refresh token of a family that ended: %d %v", c, out)
	}

	_, tk = r.user(t, "bob@example.com")
	r.setSession(t, needsMFARow, issueRow)
	if c, out := r.exchange(t, s(tk, "refresh_token"), "scope", "notes:list"); c != 400 || s(out, "error") != "invalid_grant" {
		t.Errorf("a session the rows refuse, with one name: %d %v, want invalid_grant", c, out)
	}
	if n := r.count(t, liveTokensSQL); n != 0 {
		t.Errorf("%d live tokens after both families ended", n)
	}
}

// What the release before the mark, v0.8.0, writes and reads for a login, as it was.
const (
	v080Insert = `INSERT INTO token (digest, kind, family, actor_id, session_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, created_at)
		SELECT $1, 'access', $2, $3, $4, $5, $6, COALESCE($7::timestamptz, now()), $8, now() + $9::float8 * interval '1 second', $10, NULLIF($11::text, ''), $12
		WHERE identity.can_login($3::uuid) AND $12::timestamptz > identity.cut('S', $3::uuid)
		  AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = $4::uuid AND s.deleted_at IS NULL)`
	v080Select = `SELECT t.id, t.actor_id::text, t.scopes, t.audience, t.auth_time, t.amr, t.principal_kind, coalesce(t.via, ''), coalesce(t.client_id, ''), t.expires_at, t.family
		FROM token t WHERE t.digest = $1 AND t.kind = 'access' AND identity.session_live(t, NULL)`
)

// The release before still runs beside this one. Its INSERT works, and says nothing of a mark: the token is held to its list, though it is the very list of today,
// until its refresh gives a whole login. What it reads of a login of this release is what it always read: the list it takes for whole.
//
// Law: ReleaseScopes.unmarked_is_held
// Law: ReleaseScopes.side_by_side
func TestTheReleaseBeforeRunsBesideThisOne(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	note := "/notes/" + s(r.call(t, "POST", "/notes", s(tk, "access_token"), `{"name":"milk"}`, 201, ""), "id")
	var list string
	var skip any
	if err := r.pool.QueryRow(t.Context(), v080Select, z0.DigestOf(s(tk, "access_token"))).Scan(&skip, &skip, &list, &skip, &skip, &skip, &skip, &skip, &skip, &skip, &skip); err != nil || list != strings.Join(rigScopes, " ") {
		t.Errorf("the release before reads %q (%v), want the list of the module, which it takes for a whole login", list, err)
	}

	old := "z0at_" + strings.Repeat("Q", 43)
	fam := r.family(t, s(tk, "access_token"))
	if tag, err := r.pool.Exec(t.Context(), v080Insert, z0.DigestOf(old), fam, id, fam, list, resource, nil, "pwd", 3600.0, "person", "", rowTime(t, r, fam)); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("the INSERT of the release before: %v %v", tag, err)
	}
	rename := func(access string) (int, map[string]any) {
		t.Helper()
		c, out, _ := r.do(t, "PATCH", note, access, `{"name":"bread"}`, "If-Match", r.etagOf(t, note, access))
		return c, out
	}
	c, out := rename(old)
	lacks(t, "a token of the release before does what its list does not name", "notes:patch", c, out)
	r.call(t, "GET", "/notes", old, "", 200, "")
	tk = r.exchanged(t, s(tk, "refresh_token"))
	if c, out := rename(s(tk, "access_token")); c != 200 || !r.isWhole(t, s(tk, "access_token")) {
		t.Errorf("after its refresh: %d %v", c, out)
	}
}

// rowTime is when the tokens of a family were made, in the database's words.
func rowTime(t *testing.T, r *tokRig, family string) (at any) {
	t.Helper()
	if err := r.pool.QueryRow(t.Context(), `SELECT max(created_at) FROM token WHERE family = $1`, family).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

// Whose row it is comes before the mark and before the list: the token of a client, of an agent for a person and of a service, and a key, are held to their list,
// an empty one and with the mark written by hand.
//
// Law: ReleaseScopes.bounded_never_gains
func TestNoTokenButALoginsIsEverWhole(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	setTable(t, r.srv.URL, "note", rowsTable("", allowAllRow))
	tokens := map[string]string{}
	for i, c := range []struct{ name, kind, via string }{{"a client's", "person", "client-1"}, {"an agent's", "agent", "client-1"}, {"a service's", "service", ""}} {
		tok := "z0at_" + strings.Repeat(string(rune('a'+i)), 42) + "Q"
		r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, whole)
			SELECT encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'access', gen_random_uuid()::text, actor_id, '', audience, now(), amr, now() + interval '1 hour', $2, NULLIF($3, ''), 'client-1', true
			FROM token WHERE kind = 'access' AND client_id IS NULL LIMIT 1`, tok, c.kind, c.via)
		tokens[c.name] = tok
	}
	tokens["a key"] = s(r.mint(t, s(tk, "access_token"), keyFor("notes:read"), 201), "key")
	r.exec(t, `UPDATE api_keys SET scopes = ''`)
	for name, tok := range tokens {
		c, out, _ := r.do(t, "GET", "/notes", tok, "")
		lacks(t, name+" with an empty list", "notes:list", c, out)
	}
	r.exec(t, `UPDATE api_keys SET scopes = 'notes:list'`)
	r.exec(t, `UPDATE token SET scopes = 'notes:list' WHERE client_id IS NOT NULL`)
	for name, tok := range tokens {
		r.call(t, "GET", "/notes", tok, "", 200, "")
		c, out, _ := r.do(t, "POST", "/notes", tok, `{"name":"x"}`)
		lacks(t, name+" with one name", "notes:create", c, out)
	}
}

// A route of a plugin that overrides no action has no rules behind it, so it is for keys and connected applications: a person who is signed in is refused. The same
// route as an action of a resource asks the rules, and they say who may.
func TestARouteOfAPluginIsForProgramsAndAnActionForPeople(t *testing.T) {
	t.Parallel()
	r := shop(t, shopDB(t), release{refunds: true, served: true})
	_, tk := r.user(t, "lan@example.com")
	lan := s(tk, "access_token")
	c, out, _ := r.do(t, "GET", "/takings", lan, "")
	lacks(t, "a person at a route of a plugin", "routes:takings", c, out)
	key := s(r.call(t, "POST", "/api_keys", lan, keyFor("routes:takings"), 201, ""), "digest")
	r.call(t, "GET", "/takings", key, "", 204, "")

	first, second := r.sold(t, lan), r.sold(t, lan)
	if c, out := r.refund(t, first, lan); c != 204 || r.count(t, `SELECT count(*) FROM orders WHERE status = 'refunded'`) != 1 {
		t.Errorf("a person at an action that a route serves: %d %v", c, out)
	}
	setTable(t, r.srv.URL, "order", rowsTable("", noRefund))
	if c, out := r.refund(t, second, lan); c != 403 || s(out, "code") != "forbidden" {
		t.Errorf("the same where the rules refuse it: %d %v, want 403 forbidden", c, out)
	}
}

// What a login of the release before is let through and a whole one is not, known and short: its row names its scopes, so a route of a plugin and a rule on
// $request.scopes take it by them, until its refresh.
//
// Law: ReleaseScopes.unmarked_shows_its_list
func TestAnUnmarkedLoginShowsItsNamesUntilItsRefresh(t *testing.T) {
	t.Parallel()
	r := shop(t, shopDB(t), release{refunds: true})
	setTable(t, r.srv.URL, "note", rowsTable("", listed))
	_, tk := r.user(t, "lan@example.com")
	asks := func(when string, takings, notes int) {
		t.Helper()
		for path, want := range map[string]int{"/takings": takings, "/notes": notes} {
			if c, out, _ := r.do(t, "GET", path, s(tk, "access_token"), ""); c != want {
				t.Errorf("%s, GET %s: %d %v, want %d", when, path, c, out, want)
			}
		}
	}
	asks("a whole login", 403, 403)
	r.sql(t, `UPDATE token SET whole = NULL`)
	asks("a login of the release before", 204, 200)
	tk = r.exchanged(t, s(tk, "refresh_token"))
	asks("after its refresh", 403, 403)
}

// A key is bounded by the list of the row it is made with, and by nothing else of it: the mark does not lift the bound.
//
// Law: ReleaseScopes.mint_exactly_within
func TestAWholeLoginMakesNoKeyBeyondTheListOfItsRow(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	r.sql(t, `UPDATE token SET scopes = 'notes:list'`) // the list of an earlier release; the mark stays
	r.mint(t, s(tk, "access_token"), keyFor("notes:list notes:read"), 422)
	r.mint(t, s(tk, "access_token"), keyFor("notes:list"), 201)
}

// Every way in by the API gives a whole login: each of these is walked, and what the document of the API says of the sign-in is what is walked here, so a way that
// is added is added here. No other row stores the mark.
//
// Law: ReleaseScopes.sign_in_is_whole
func TestEveryWayInGivesAWholeLogin(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 40)
	r := &mfaRig{tokRig: newMailRig(t, mails.send), mails: mails, email: "ann@example.com", pw: enrolPW}
	walked := map[string]bool{}
	in := func(path, how string, c int, out map[string]any) string {
		t.Helper()
		access := s(out, "access_token")
		if c != 200 || access == "" {
			t.Fatalf("%s (%s): %d %v", path, how, c, out)
		}
		p, err := r.m.Verify(t.Context(), access)
		if err != nil || !r.isWhole(t, access) || p.CheckScopes || len(p.Scopes) != 0 {
			t.Errorf("%s (%s) gives a login that is not whole: stored %v, checked %v, scopes %v (%v)", path, how, r.isWhole(t, access), p.CheckScopes, p.Scopes, err)
		}
		walked[path] = true
		return access
	}
	ch, code := r.signup(t, mails, r.email, r.pw)
	c, out := r.prove(t, ch, r.email, "verify", code, "")
	in("/auth/otp/verify", "the code of a sign-up", c, out)
	r.id = r.userID(t, r.email)
	c, out = r.byMail(t, "reset", `,"password":"`+enrolNewPW+`"`)
	in("/auth/otp/verify", "the code of a new password", c, out)
	r.pw = enrolNewPW
	c, out = r.tokRig.login(t, r.email, r.pw)
	in("/auth/login", "a password", c, out)
	c, out = r.refresh(t, s(out, "refresh_token"))
	access := in("/auth/token", "a refresh", c, out)

	key := webauthntest.New(webauthntest.ES256, handleOf(t, r.id))
	r.mustAddPasskey(t, r.id, access, key)
	c, out = r.passkeyLogin(t, key, "")
	access = in("/auth/login/passkey", "a passkey", c, out)
	c, out = r.passkeyLogin(t, key, r.password(t))
	in("/auth/login/passkey", "a password and a passkey", c, out)
	r.midStep(t)
	r.secret, r.codes = r.confirmed(t, access)
	r.sql(t, `UPDATE mfa SET last_step = 0`)
	in("/auth/login/mfa", "a password and a code", 200, r.second(t, r.password(t), "code", r.code(t, r.secret, 0), 200))
	in("/auth/login/mfa", "a password and a recovery code", 200, r.second(t, r.password(t), "recovery_code", r.codes[0], 200))

	bob := &mfaRig{tokRig: r.tokRig, mails: mails, email: "bob@example.com", pw: enrolPW}
	bob.user(t, bob.email)
	bob.setSession(t, needsMFARow, issueRow)
	ch = bob.forced(t, bob.pw)
	bob.midStep(t)
	in("/auth/login/mfa/enrol/confirm", "an enrolment", 200, bob.confirmWith(t, ch, bob.code(t, bob.secretOf(t, ch), 0), 200, ""))

	for _, path := range []string{"/auth/signup", "/auth/otp", "/auth/login/passkey/options", "/auth/login/mfa/enrol", "/auth/invitations/accept", "/auth/revoke"} {
		walked[path] = true // these issue no token
	}
	doc := r.call(t, "GET", "/openapi.json", access, "", 200, "")
	paths, _ := doc["paths"].(map[string]any)
	maps.DeleteFunc(paths, func(path string, _ any) bool { return !strings.HasPrefix(path, "/auth/") })
	if got, want := slices.Sorted(maps.Keys(paths)), slices.Sorted(maps.Keys(walked)); !slices.Equal(got, want) {
		t.Errorf("the routes of the sign-in:\n%v\nwant, each walked above or known to issue nothing:\n%v", got, want)
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE (kind = 'access' AND client_id IS NULL) IS DISTINCT FROM (whole IS TRUE) OR whole IS FALSE`); n != 0 {
		t.Errorf("%d rows where the mark is not exactly on the access tokens of the logins", n)
	}
}

var (
	sqlWord     = regexp.MustCompile(`\b(SELECT|INSERT|UPDATE|SET|WHERE|VALUES)\b`)
	wholeWord   = regexp.MustCompile(`\bwhole\b`)
	setsOfToken = regexp.MustCompile(`(?s)UPDATE (?:public\.)?token\b[^;]*\bSET\b[^;]*\b(?:scopes|whole)\s*=`)
)

// Two statements of the module name the mark: the INSERT of a login's access token, which writes true, and the SELECT of the verifier. None changes the mark or the
// scopes of a row that exists, and no function of the database names the mark.
//
// Law: ReleaseScopes.keeps
func TestOneStatementWritesTheMark(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			sql, err := strconv.Unquote(lit.Value)
			if err != nil || !sqlWord.MatchString(sql) {
				return true
			}
			if setsOfToken.MatchString(sql) {
				t.Errorf("%s: a statement changes the scopes or the mark of a token: %s", path, sql)
			}
			if wholeWord.MatchString(sql) {
				named = append(named, strings.Join(strings.Fields(sql), " "))
			}
			return true
		})
	}
	slices.Sort(named)
	if len(named) != 2 || !strings.HasPrefix(named[0], "INSERT INTO token (") || !strings.Contains(named[0], ", whole) SELECT $1, 'access',") || strings.Contains(named[0], "client_id") ||
		!strings.HasPrefix(named[1], "SELECT ") {
		t.Errorf("the statements that name the mark:\n%s\nwant the INSERT of a login's access token and the SELECT of the verifier", strings.Join(named, "\n"))
	}
	b, err := os.ReadFile("identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := regexp.MustCompile(`--[^\n]*`).ReplaceAllString(string(b), "")
	if wholeWord.MatchString(sql) || setsOfToken.MatchString(sql) {
		t.Error("identity.sql names the mark, or changes the scopes of a token")
	}
}
