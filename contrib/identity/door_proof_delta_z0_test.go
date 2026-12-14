// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// The delta review of G5a (VERDICT-w5-g5a, "Delta review": N1, N2, N3, D2).

// ecIdP is another provider over HTTP that signs with ES256: a key set at /jwks, and the verifier oidc.New makes of it for ID tokens of the client given.
type ecIdP struct {
	srv    *httptest.Server
	priv   *ecdsa.PrivateKey
	client string
	verify z0.Verifier
}

func newECIdP(t *testing.T, client string) *ecIdP {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	jwks, _ := json.Marshal(map[string]any{"keys": []map[string]string{{"kty": "EC", "crv": "P-256", "kid": "k", "alg": "ES256", "use": "sig",
		"x": enc(priv.X.FillBytes(make([]byte, 32))), "y": enc(priv.Y.FillBytes(make([]byte, 32)))}}})
	p := &ecIdP{priv: priv, client: client}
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

// idToken is an ID token of sub for the client, issued a few seconds ahead of now, signed ES256 with (r, s); other is the same token with the signature
// (r, n-s), the other encoding that ecdsa.VerifyASN1 takes.
func (p *ecIdP) idToken(sub string) (token, other string) {
	now := time.Now()
	c := map[string]any{"iss": p.srv.URL, "sub": sub, "aud": p.client, "iat": now.Add(2 * time.Second).Unix(), "exp": now.Add(time.Hour).Unix()}
	h, _ := json.Marshal(map[string]any{"alg": "ES256", "kid": "k", "typ": "JWT"})
	payload, _ := json.Marshal(c)
	enc := base64.RawURLEncoding.EncodeToString
	in := enc(h) + "." + enc(payload)
	digest := sha256.Sum256([]byte(in))
	r, s, err := ecdsa.Sign(rand.Reader, p.priv, digest[:])
	if err != nil {
		panic(err)
	}
	sign := func(half *big.Int) string {
		return in + "." + enc(append(r.FillBytes(make([]byte, 32)), half.FillBytes(make([]byte, 32))...))
	}
	return sign(s), sign(new(big.Int).Sub(elliptic.P256().Params().N, s))
}

// Law: Accounts.link_needs_both. A proof works once whatever its spelling: an ES256 token whose signature (r, s) is re-encoded as (r, n-s) is another
// string of the same proof (both verify), so the record of a used proof is keyed on what the verifier vouched for, and the second spelling is the one 401
// invalid_proof with nothing written, at a sign-up and at an accept.
func TestProofSpelledTwiceWorksOnce(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	p := newECIdP(t, "ec-client")
	r.m.Linked(p.verify)
	first, again := p.idToken("s-ec")
	if _, err := p.verify(context.Background(), again); err != nil {
		t.Fatalf("the other spelling of the proof is no valid token: %v", err)
	}
	if c, out := r.signupProof(t, "ec1@example.com", first, ""); c != 202 {
		t.Fatalf("the first use of the proof: %d %v", c, out)
	}
	r.mails.next(t)
	if c, out := r.signupProof(t, "ec2@example.com", again, ""); c != 401 || s(out, "code") != "invalid_proof" {
		t.Errorf("the proof spelled the other way, at a sign-up: %d %v, want 401 invalid_proof", c, out)
	}
	if n, o := r.userCount(t, "ec2@example.com"), r.otpRows(t, "ec2@example.com"); n != 0 || o != 0 {
		t.Errorf("the second spelling wrote %d users and %d challenges", n, o)
	}
	id, tok := r.invite(t, "ec3@example.com")
	if c, out := r.acceptVia(t, tok, rigClientID, again); c != 401 || s(out, "code") != "invalid_invitation" {
		t.Errorf("the proof spelled the other way, at an accept: %d %v, want 401 invalid_invitation", c, out)
	}
	if st, h := r.state(t, id); st != "pending" || !h || r.userCount(t, "ec3@example.com") != 0 {
		t.Errorf("the second spelling at an accept wrote: %s %v", st, h)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.proof_used`); n != 1 {
		t.Errorf("%d proofs kept as used, want one for the two spellings", n)
	}
}

// Law: Accounts.link_needs_both. The record of a used proof is kept until max(exp, iat + 1 hour, the upper bound of identity.proof.max_age) plus the skew a
// verifier may allow past exp (5 minutes): a token of a short life is still refused inside the setting's reach, after a raise of it, and inside the skew; a
// token of a long life is kept to its own end.
func TestUsedProofIsKeptToTheEndOfEveryVerifier(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, _ := linkWorld(r.tokRig)
	iat := time.Now().Add(2 * time.Second).Truncate(time.Second)
	short := d.issue(map[string]any{"iss": idpIssuer, "sub": "s-short", "iat": float64(iat.Unix()), "exp": float64(iat.Add(10 * time.Minute).Unix())}, resource)
	long := d.issue(map[string]any{"iss": idpIssuer, "sub": "s-long", "iat": float64(iat.Unix()), "exp": float64(iat.Add(3 * time.Hour).Unix())}, resource)
	none := d.tokenAt(idpIssuer, "s-none", "", iat) // no exp: the verifier checked it already
	for i, tok := range []string{short, long, none} {
		if c, out := r.signupProof(t, fmt.Sprintf("keep%d@example.com", i), tok, ""); c != 202 {
			t.Fatalf("the sign-up %d: %d %v", i, c, out)
		}
		r.mails.next(t)
	}
	skew := 5 * time.Minute // oidc.MaxClockSkew
	for what, end := range map[string]time.Time{
		"a short life (iat + 1 hour + skew)": iat.Add(time.Hour + skew),
		"a long life (exp + skew)":           iat.Add(3*time.Hour + skew),
	} {
		if n := r.count(t, fmt.Sprintf(`SELECT count(*) FROM identity.proof_used WHERE expires_at = to_timestamp(%d)`, end.Unix())); n < 1 {
			t.Errorf("no record ends at %s for %s", end.UTC().Format(time.RFC3339), what)
		}
	}
	if n := r.count(t, fmt.Sprintf(`SELECT count(*) FROM identity.proof_used WHERE expires_at = to_timestamp(%d)`, iat.Add(time.Hour+skew).Unix())); n != 2 {
		t.Errorf("%d records end at iat + 1 hour + skew, want the short life and the one with no exp", n)
	}
}

// The tests of N1.

// Law: Accounts.account_through_admitted_door. A code sent again (POST /otp, purpose verify) for a user a client's sign-up made carries the client of the
// sign-up, and not its pair: once the client is closed the verify of that code is the 401 invalid_code, the code not spent, the address not verified, and
// the same code verifies once the client is open again, linking nobody. A reset of an account that exists is not covered: it works through a closed client.
func TestResendAsksTheClientAgain(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, _ := linkWorld(r.tokRig)
	addModeClient(t, r.pool, "m-late", "open")
	const email = "ann@example.com"
	if c, out := r.signupProof(t, email, d.token(idpIssuer, "s-resend", ""), "m-late"); c != 202 {
		t.Fatalf("the sign-up: %d %v", c, out)
	}
	r.mails.next(t)
	id := r.userID(t, email)
	if c, out := r.patchClient(t, "m-late", `{"signup":"closed"}`); c != 200 {
		t.Fatalf("the patch to closed: %d %v", c, out)
	}
	ch, code := r.ask(t, r.mails, email, "verify")
	if c, out := r.prove(t, ch, email, "verify", code, ""); c != 401 || s(out, "code") != "invalid_code" {
		t.Errorf("the verify of a code sent again after the client was closed: %d %v, want 401 invalid_code", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE id = '`+id+`' AND email_verified_at IS NULL`); n != 1 {
		t.Error("the refused verify verified the address")
	}
	if n := r.count(t, `SELECT count(*) FROM identity.otp WHERE email = '`+email+`' AND purpose = 'verify' AND (used_at IS NOT NULL OR attempts <> 0)`); n != 0 {
		t.Error("the refused verify spent or counted the code")
	}
	if n := r.count(t, `SELECT count(*) FROM identity.otp WHERE email = '`+email+`' AND link_issuer IS NOT NULL AND signup_client IS NOT NULL AND NOT signup`); n != 0 {
		t.Error("the code sent again carries the pair")
	}
	if c, out := r.patchClient(t, "m-late", `{"signup":"open"}`); c != 200 {
		t.Fatalf("the patch to open: %d %v", c, out)
	}
	if c, out := r.prove(t, ch, email, "verify", code, ""); c != 200 {
		t.Fatalf("the same code once the client is open again: %d %v", c, out)
	}
	if n := r.liveLinks(t, id); n != 0 {
		t.Errorf("the code sent again linked %d pairs", n)
	}

	addModeClient(t, r.pool, "m-late2", "open")
	if c, out := r.signupVia(t, "bob@example.com", "m-late2"); c != 202 {
		t.Fatalf("the sign-up with a password: %d %v", c, out)
	}
	r.mails.next(t)
	if c, out := r.patchClient(t, "m-late2", `{"signup":"closed"}`); c != 200 {
		t.Fatalf("the patch to closed: %d %v", c, out)
	}
	ch, code = r.ask(t, r.mails, "bob@example.com", "reset")
	if c, out := r.prove(t, ch, "bob@example.com", "reset", code, modePassword+"-2"); c != 200 {
		t.Errorf("a reset through the closed client: %d %v, want 200 (the account exists: a reset is not the sign-up's)", c, out)
	}
}

// The tests of N3.

// The rows of an app that lets the module create a user with a verified address as itself (an accepted invitation, CreateUser: the row that satisfies the
// need of the handler's create) and an unverified one only as that person, whose own record it is (a sign-up).
const (
	moduleCreatesVerified = `{"key":"identity-creates-verified-user","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"},{"field":"email_verified_at","ne":null}]},"then":{"effect":"allow"}}`
	ownCreatesUser        = `{"key":"identity-creates-own-user","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"},{"field":"id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
)

// Law: Accounts.link_needs_both. The probe a sign-up with a proof makes before it keeps anything judges as the sign-up does: rows that let the module create an
// unverified user only as that person (and the get of a user the link names) let the sign-up through, the code verifies and the pair is linked. No 503.
func TestProofSignupWithRowsThatAllowOnlyThePersonsOwnCreate(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, lv := linkWorld(r.tokRig)
	setTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleCreatesVerified, ownCreatesUser, moduleEndsOthers, moduleReadsUsers))
	const email = "own@example.com"
	c, out := r.signupProof(t, email, d.token(idpIssuer, "s-own", ""), "")
	if c != 202 {
		t.Fatalf("a sign-up with a proof under rows that allow the person's own create alone: %d %v, want 202", c, out)
	}
	code := r.mails.next(t).Code
	id := r.userID(t, email)
	if c, ans := r.prove(t, s(out, "challenge"), email, "verify", code, ""); c != 200 {
		t.Fatalf("the verify: %d %v", c, ans)
	}
	if r.liveLinks(t, id) != 1 || !actsAs(t, lv, d.token(idpIssuer, "s-own", ""), id) {
		t.Error("the pair is not linked after the verify")
	}
}

// Law: Accounts.link_needs_both. The probe's answer cannot depend on which addresses have users: under a row that lets the module get a user only when its
// address is verified (a condition on the record), a taken address (verified) and a new one answer alike, as the synthetic user the probe makes would, and
// nothing is written.
func TestProofSignupAnswersAlikeForATakenAndANewAddress(t *testing.T) {
	t.Parallel()
	r := newProviderInviteRig(t)
	d, _ := linkWorld(r.tokRig)
	bob, _ := r.user(t, "bob@example.com")
	r.mails.next(t)
	readsVerified := `{"key":"identity-reads-verified-users","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"get"},{"field":"email_verified_at","ne":null}]},"then":{"effect":"allow"}}`
	setTable(t, r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleEndsOthers, readsVerified))
	var answers []string
	for _, email := range []string{"bob@example.com", "new@example.com"} {
		c, out := r.signupProof(t, email, d.token(idpIssuer, "s-"+email, ""), "")
		answers = append(answers, fmt.Sprint(c, " ", s(out, "code")))
	}
	if answers[0] != answers[1] {
		t.Errorf("a taken address answers %q and a new one %q: the answer tells them apart", answers[0], answers[1])
	}
	if !strings.HasPrefix(answers[1], "403 ") {
		t.Errorf("the answer is %q, want 403 (the synthetic user is unverified: the row refuses its get)", answers[1])
	}
	if n, o := r.userCount(t, "new@example.com"), r.otpRows(t, "new@example.com"); n != 0 || o != 0 || r.liveLinks(t, bob) != 0 {
		t.Errorf("the refused sign-ups wrote %d users, %d challenges, %d links", n, o, r.liveLinks(t, bob))
	}
	r.mails.none(t, "the refused sign-ups")
}
