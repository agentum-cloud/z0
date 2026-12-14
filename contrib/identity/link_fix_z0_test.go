// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// G5 fix round (VERDICT-w5-g5-sec and -cor): the tests of F2, F3, F4, F5, F8, I1, S1, S3, S4, S5 and S7.

// The rows of the table of login_identity the module seeds, and the rows an app may add to it.
const (
	linkWritesRow    = `{"key":"identity-writes-link","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	linkEndsRow      = `{"key":"module-ends-links","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`
	ownLinksRow      = `{"key":"own-links","when":{"all":[{"field":"$request.action","in":["get","list","delete"]},{"field":"user_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	anyoneCreatesRow = `{"key":"anyone-creates","when":{"all":[{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
)

// F3 and S4 (Accounts L2): the create of a link is the module's alone (Handler.Only), whatever the rows of an app say: a table of login_identity made
// active through the API with a row that allows every create still refuses a person's POST, makes no link, and leaves the module's own create (the
// action link) working.
func TestADirectCreateOfALinkIsRefusedWhateverTheRowsSay(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, _ := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	setTable(t, r.srv.URL, "login_identity", rowsTable("", linkWritesRow, linkEndsRow, ownLinksRow, anyoneCreatesRow))
	c, out, _ := r.do(t, "POST", "/login_identities", access, `{"issuer":"`+idpIssuer+`","subject":"forged","user_id":"`+id+`"}`)
	if c < 400 || c > 499 {
		t.Errorf("a person's direct create of a link: %d %v, want a refusal", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM login_identities`); n != 0 {
		t.Errorf("%d links after a refused create", n)
	}
	r.linked(t, d, id, access, "s1") // the module's own create, under the same rows
}

// F8 and S4 (Accounts L7): a link that was deleted is never restored. The resource is Immutable, so the catalogue has no restore row for it: the route
// does not exist (404 or 405), whatever rows say, and the pair stays free. Off HTTP the engine refuses a Tx.Restore of an Immutable resource for every
// caller (before the Hook and the rows are asked), so the resource has no Hook of its own: a module's z0.Do that restores a link is refused too.
func TestARestoreOfAnUnlinkIsRefused(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, _ := linkWorld(r)
	setTable(t, r.srv.URL, "login_identity", rowsTable("", linkWritesRow, linkEndsRow, ownLinksRow, anyoneCreatesRow))
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	lid := r.linked(t, d, id, access, "s1")
	_, _, h := r.do(t, "GET", "/login_identities/"+lid, access, "")
	if c, out, _ := r.do(t, "DELETE", "/login_identities/"+lid, access, "", "If-Match", h.Get("ETag")); c/100 != 2 {
		t.Fatalf("the unlink: %d %v", c, out)
	}
	v := r.count(t, `SELECT version FROM login_identities WHERE id = '`+lid+`'`)
	if c, out, _ := r.do(t, "POST", "/login_identities/"+lid+"/restore", access, `{}`, "If-Match", fmt.Sprintf(`"%d"`, v)); c != 404 && c != 405 {
		t.Errorf("the restore of an unlinked pair: %d %v, want 404 or 405 (no such route)", c, out)
	}
	// through a tx, as the module: the engine refuses it (the resource is Immutable), before the Hook and the rows are asked
	err := z0.Do(r.app.Context(context.Background()), z0.AsHandler(r.m.Self()), func(tx z0.Tx) error {
		_, e := tx.Restore("login_identity", lid)
		return e
	})
	if err == nil || !strings.Contains(err.Error(), "Immutable") {
		t.Errorf("a tx restore of an unlinked pair: %v, want the engine's refusal (Immutable)", err)
	}
	if n := r.liveLinks(t, id); n != 0 {
		t.Errorf("%d live links after a refused restore", n)
	}
}

// F2: an app whose table of user has no row that lets the person get their own user: the link is 403 forbidden, never 503 (a refusal is not "try
// again"), and writes nothing.
func TestALinkWithNoGetRowForTheUserIs403NotAnOutage(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, seedOf(tableOf("user", "", moduleWritesUser, moduleEndsOthers), tableOf("api_key", "", moduleEndsKeys), noteTable))
	d, _ := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	nonce := r.startLink(t, id, access)
	if c, out := r.link(t, id, access, d.token(idpIssuer, "s1", nonce)); c != 403 || s(out, "code") != "forbidden" {
		t.Errorf("link with no get row for the user: %d %v, want 403 forbidden", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM login_identities`); n != 0 {
		t.Errorf("%d links after a refused link", n)
	}
}

// D1: callerTx answers 403 for the refusal of a reference check only (z0.Code is unknown_reference: a target the person may not get). A body the
// module built that the schema refuses (here an issuer past its length) is the module's own fault: 503 "unavailable" (logged by busy), never a 403
// that tells the person their rules are at fault.
func TestACallerTxIs403ForAReferenceTheRulesRefuseAndNotForAModuleBuiltBadBody(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	linkWorld(r)
	id, _ := r.user(t, "ann@example.com")
	var tokenID string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM identity.token WHERE actor = $1 AND kind = 'access' AND client_id IS NULL`, id).Scan(&tokenID); err != nil {
		t.Fatal(err)
	}
	answer := func(body map[string]any) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/x", nil).WithContext(r.app.Context(context.Background()))
		r.m.CallerTx(w, req, id, tokenID, func(tx z0.Tx) error {
			_, err := tx.Create("login_identity", body)
			return err
		})
		return w.Code
	}
	if c := answer(map[string]any{"issuer": strings.Repeat("x", 300), "subject": "s", "user_id": id}); c != 503 {
		t.Errorf("a module-built body the schema refuses: %d, want 503 (the module's fault, not a 403)", c)
	}
	if c := answer(map[string]any{"issuer": "https://idp.example.com", "subject": "s", "user_id": "6f9619ff-8b86-4011-b42d-00c04fc964ff"}); c != 403 {
		t.Errorf("a reference to a user that is not there: %d, want 403 (unknown_reference)", c)
	}
}

// S7: a link whose instant is at or below the user's cut (a credential change committed first) is the 401 step-up with nothing written, the nonce
// unspent: no 201 for a link that could never act.
func TestALinkAtOrBelowTheCutIsTheStepUpAndWritesNothing(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, _ := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	nonce := r.startLink(t, id, access)
	r.sql(t, `UPDATE users SET credentials_changed_at = now() + interval '1 hour' WHERE id = $1`, id)
	c, out := r.link(t, id, access, d.token(idpIssuer, "s1", nonce))
	if c != 401 || s(out, "code") != "insufficient_user_authentication" {
		t.Errorf("a link at the cut: %d %v, want the 401 step-up", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM login_identities`); n != 0 {
		t.Errorf("%d links written at the cut", n)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.otp WHERE purpose = 'link' AND used_at IS NULL`); n != 1 {
		t.Errorf("%d unspent link nonces, want 1 (the refusal spends nothing)", n)
	}
}

// S5 (ASVS V6.3.7): a committed link tells the person, with its own purpose.
func TestALinkMailsANoticeToThePerson(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	d, _ := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	<-mails // the mail of the signup
	r.linked(t, d, id, s(tk, "access_token"), "s1")
	if m := mails.next(t); m.Purpose != identity.PurposeLinked || m.To != "ann@example.com" {
		t.Errorf("the mail of a link: %s to %s, want %s to ann@example.com", m.Purpose, m.To, identity.PurposeLinked)
	}
}

// S3: Linked drops oidc.OwnClaims (z0's own facts about a token) from a copy of the claims, whatever verifier it wraps, and leaves the verifier's own
// map as it was.
func TestLinkedDropsTheNamesOfZ0sOwnTokens(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, lv := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	r.linked(t, d, id, s(tk, "access_token"), "s1")
	claims := map[string]any{"iss": idpIssuer, "sub": "s1", "iat": float64(time.Now().Add(2 * time.Second).Unix())}
	for _, k := range oidc.OwnClaims {
		claims[k] = "forged"
	}
	p, err := lv(context.Background(), d.issue(claims, resource))
	if err != nil || p.Actor != id {
		t.Fatalf("the linked pair: %+v %v, want the actor %s", p, err, id)
	}
	for _, k := range oidc.OwnClaims {
		if _, has := p.Claims[k]; has {
			t.Errorf("the Principal of a Linked sign-in carries %s", k)
		}
		if claims[k] != "forged" {
			t.Errorf("the claims of the inner verifier lost %s: Linked changed the map it was given", k)
		}
	}
}

// F5: Prune ends a link that a credential change left (a crash before the cleanup): it was live, it is deleted, and its pair is free.
func TestPruneEndsTheLinksTheCutLeft(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, _ := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	r.linked(t, d, id, s(tk, "access_token"), "s1")
	r.sql(t, `UPDATE users SET credentials_changed_at = now() + interval '1 minute' WHERE id = $1`, id)
	if n := r.liveLinks(t, id); n != 1 {
		t.Fatalf("%d live links before Prune, want 1", n)
	}
	if _, err := r.m.Prune(r.app.Context(context.Background())); err != nil {
		t.Fatal(err)
	}
	if n := r.liveLinks(t, id); n != 0 {
		t.Errorf("%d live links after Prune, want 0", n)
	}
}

// realIdP is another provider over HTTP: an Ed25519 key set at /jwks, and the verifier oidc.New makes of it as the README gives it for Google: ID
// tokens, the audience of this client, and a mapper that sets Audience to this API.
type realIdP struct {
	srv    *httptest.Server
	priv   ed25519.PrivateKey
	client string
	verify z0.Verifier
}

func newRealIdP(t *testing.T, client string) *realIdP {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwks, _ := json.Marshal(map[string]any{"keys": []map[string]string{{"kty": "OKP", "crv": "Ed25519", "kid": "k", "alg": "EdDSA", "use": "sig", "x": base64.RawURLEncoding.EncodeToString(pub)}}})
	p := &realIdP{priv: priv, client: client}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwks)
	}))
	t.Cleanup(p.srv.Close)
	p.verify, err = oidc.New(context.Background(), p.srv.URL, oidc.WithJWKS(p.srv.URL+"/jwks"), oidc.WithIDTokens(), oidc.WithAudience(client),
		oidc.WithClaims(func(_ map[string]any, pr z0.Principal) (z0.Principal, error) {
			pr.Audience = []string{resource}
			return pr, nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// idToken is an ID token of the provider for the client aud, of sub, with nonce when it is not empty, issued a few seconds ahead of now (the skew of
// the other tests).
func (p *realIdP) idToken(aud, sub, nonce string) string {
	now := time.Now()
	c := map[string]any{"iss": p.srv.URL, "sub": sub, "aud": aud, "iat": now.Add(2 * time.Second).Unix(), "exp": now.Add(time.Hour).Unix()}
	if nonce != "" {
		c["nonce"] = nonce
	}
	h, _ := json.Marshal(map[string]any{"alg": "EdDSA", "kid": "k", "typ": "JWT"})
	payload, _ := json.Marshal(c)
	enc := base64.RawURLEncoding.EncodeToString
	in := enc(h) + "." + enc(payload)
	return in + "." + enc(ed25519.Sign(p.priv, []byte(in)))
}

// I1, S1 and F4: two providers, each wrapped by Linked with the verifier oidc.New makes: both can be linked (a proof is taken when one of them
// verifies it), the ID token of ANOTHER client of the same provider with the right nonce is 401 invalid_proof and no sign-in, and a linked ID token
// is also a bearer of the API (the consequence of WithIDTokens), as a Linked Principal that is no module login: it reads the person's links and
// makes no start_link.
func TestLinkThroughTheVerifiersOfTwoProviders(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	g, ms := newRealIdP(t, "google-client"), newRealIdP(t, "microsoft-client")
	lg, lm := r.m.Linked(g.verify), r.m.Linked(ms.verify)
	r.foreign.Store(z0.Verifier(func(ctx context.Context, tok string) (z0.Principal, error) {
		if p, err := lg(ctx, tok); !errors.Is(err, z0.ErrInvalidToken) {
			return p, err
		}
		return lm(ctx, tok)
	}))
	ann, annTk := r.user(t, "ann@example.com")
	access := s(annTk, "access_token")
	nonce := r.startLink(t, ann, access)
	if c, out := r.link(t, ann, access, g.idToken("another-client", "sg", nonce)); c != 401 || s(out, "code") != "invalid_proof" {
		t.Errorf("the ID token of another client with the right nonce: %d %v, want 401 invalid_proof", c, out)
	}
	if n := r.liveLinks(t, ann); n != 0 {
		t.Fatalf("%d links after a refused proof", n)
	}
	if c, out := r.link(t, ann, access, g.idToken(g.client, "sg", nonce)); c != 201 {
		t.Fatalf("the proof of the first provider: %d %v", c, out)
	}
	if actsAs(t, lg, g.idToken("another-client", "sg", ""), ann) {
		t.Error("Linked takes the ID token of another client as a sign-in")
	}
	if !actsAs(t, lg, g.idToken(g.client, "sg", ""), ann) {
		t.Error("the linked pair of the first provider does not act")
	}
	bearer := g.idToken(g.client, "sg", "")
	if c, out, _ := r.do(t, "GET", "/login_identities", bearer, ""); c != 200 {
		t.Errorf("the linked ID token as a bearer: %d %v, want 200", c, out)
	} else if items, _ := out["items"].([]any); len(items) != 1 {
		t.Errorf("the linked ID token lists %d links, want 1", len(items))
	}
	if c, out, _ := r.do(t, "POST", "/users/"+ann+"/start_link", bearer, `{}`); c != 403 {
		t.Errorf("start_link by an ID token: %d %v, want 403 (it is no module login)", c, out)
	}
	bob, bobTk := r.user(t, "bob@example.com")
	bobAccess := s(bobTk, "access_token")
	if c, out := r.link(t, bob, bobAccess, ms.idToken(ms.client, "sm", r.startLink(t, bob, bobAccess))); c != 201 {
		t.Fatalf("the proof of the second provider: %d %v, want 201", c, out)
	}
	if !actsAs(t, lm, ms.idToken(ms.client, "sm", ""), bob) || !actsAs(t, lg, g.idToken(g.client, "sg", ""), ann) {
		t.Error("a linked pair of one provider no longer acts after the other was linked")
	}
	if actsAs(t, lm, g.idToken(g.client, "sg", ""), ann) {
		t.Error("the second provider's verifier takes the first provider's token")
	}
}

// endLeftKeys runs inside the request of a password change, a proof or an accepted invitation: a client waits, so a batch PostgreSQL cannot
// serialize is run again for the request's two seconds, not for Prune's minute. The end of every key fails with 40001 for ever, the deadline of
// the deletes is twenty seconds, and the call returns long before it.
func TestEndLeftKeysKeepsTheRequestBudget(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	id, tk := r.user(t, "ann@example.com")
	r.mint(t, s(tk, "access_token"), keyBody("agent"), 201)
	r.sql(t, `CREATE FUNCTION always_40001() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced' USING ERRCODE = '40001'; END $$`)
	r.sql(t, `CREATE TRIGGER always_40001 BEFORE UPDATE ON api_keys FOR EACH ROW WHEN (NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION always_40001()`)
	r.sql(t, `UPDATE users SET credentials_changed_at = now() + interval '1 minute' WHERE id = $1`, id)
	r.m.SetLeftKeysDeadline(20 * time.Second)
	start := time.Now()
	r.m.EndLeftKeys(r.app.Context(context.Background()), id)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("endLeftKeys ran %v on a batch that never serializes, want about the request's 2 s (not Prune's minute, up to its 20 s deadline here)", d)
	}
}

// D4: endLeftKeys goes on after a table that fails. The database refuses the end of every key (a trigger of the test), the first table of the
// deletes; the link of the same user, the next table, is still ended, and the key is left for the next Prune.
func TestEndLeftKeysGoesOnAfterATableThatFails(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, _ := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	r.mint(t, access, keyBody("agent"), 201)
	r.linked(t, d, id, access, "s1")
	r.sql(t, `CREATE FUNCTION refuse_key_end() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'the end of a key is refused'; END $$`)
	r.sql(t, `CREATE TRIGGER refuse_key_end BEFORE UPDATE ON api_keys FOR EACH ROW WHEN (NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION refuse_key_end()`)
	r.sql(t, `UPDATE users SET credentials_changed_at = now() + interval '1 minute' WHERE id = $1`, id)
	r.m.EndLeftKeys(r.app.Context(context.Background()), id)
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE actor = '`+id+`' AND deleted_at IS NULL`); n != 1 {
		t.Fatalf("%d live keys after the refused end, want 1 (the test needs the first table to have failed)", n)
	}
	if n := r.liveLinks(t, id); n != 0 {
		t.Errorf("%d live links after endLeftKeys, want 0 (the next table goes on after the one that failed)", n)
	}
}
