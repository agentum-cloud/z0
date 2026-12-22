// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// G5 P1, the link of an account to a sign-in at another provider (LoginIdentity, Identity.Linked, the actions begin_link and link): "one account, one
// ID" (Accounts.lean link_needs_both, link_functional, link_is_grant_aux, actor_of_account, unlinked_never_acts, credReset).

// idp is the double of another provider: a z0.Verifier that knows the tokens it issued, with the claims of a verified ID token (iss, sub, nonce, iat)
// and this API's audience. The signature and the discovery are oidc's own tests; what a link asks of the verifier is the claims.
type idp struct {
	mu    sync.Mutex
	toks  map[string]z0.Principal
	calls int // how many tokens the verifier was asked about
}

const idpIssuer = "https://idp.example"

func newIdP() *idp { return &idp{toks: map[string]z0.Principal{}} }

// asked is how many tokens the verifier has been asked about.
func (d *idp) asked() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func (d *idp) verify(_ context.Context, tok string) (z0.Principal, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	p, ok := d.toks[tok]
	if !ok {
		return z0.Principal{}, fmt.Errorf("idp double: unknown token: %w", z0.ErrInvalidToken)
	}
	return p, nil
}

// issue is a token with exactly the claims given, for the audiences given.
func (d *idp) issue(claims map[string]any, aud ...string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	tok := fmt.Sprintf("idp-token-%d", len(d.toks))
	sub, _ := claims["sub"].(string)
	d.toks[tok] = z0.Principal{Actor: sub, Kind: z0.KindPerson, Audience: aud, Claims: claims}
	return tok
}

// tokenAt is the token of (iss, sub) that carries nonce, issued at iat, for this API.
func (d *idp) tokenAt(iss, sub, nonce string, iat time.Time) string {
	c := map[string]any{"iss": iss, "sub": sub, "iat": float64(iat.Unix())}
	if nonce != "" {
		c["nonce"] = nonce
	}
	return d.issue(c, resource)
}

// token is tokenAt a few seconds ahead of now: the instant of the provider's clock is not the instant of this one (Lean L5, the skew), and a mark
// of the account stamped in the second before it must not refuse a sign-in issued after.
func (d *idp) token(iss, sub, nonce string) string {
	return d.tokenAt(iss, sub, nonce, time.Now().Add(2*time.Second))
}

// linkWorld gives r a verifier of another provider and the Linked wrapper of it.
func linkWorld(r *tokRig) (*idp, z0.Verifier) {
	d := newIdP()
	return d, r.m.Linked(d.verify)
}

// startLink is POST /users/{id}/begin_link as access, and answers the nonce.
func (r *tokRig) startLink(t *testing.T, id, access string) string {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/users/"+id+"/begin_link", access, `{}`)
	if c != 202 || s(out, "challenge") == "" {
		t.Fatalf("begin_link: %d %v, want 202 with a challenge", c, out)
	}
	return s(out, "challenge")
}

// link is POST /users/{id}/link as access with the proof.
func (r *tokRig) link(t *testing.T, id, access, proof string) (int, map[string]any) {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/users/"+id+"/link", access, `{"proof":"`+proof+`"}`)
	return c, out
}

// linked makes the whole link of (idpIssuer, sub) to the user id, as access, and answers the id of the link.
func (r *tokRig) linked(t *testing.T, d *idp, id, access, sub string) string {
	t.Helper()
	c, out := r.link(t, id, access, d.token(idpIssuer, sub, r.startLink(t, id, access)))
	if c != 201 || s(out, "login_identity_id") == "" {
		t.Fatalf("link of %s: %d %v, want 201", sub, c, out)
	}
	return s(out, "login_identity_id")
}

// liveLinks counts the live links of the user.
func (r *tokRig) liveLinks(t *testing.T, id string) int {
	t.Helper()
	return r.count(t, `SELECT count(*) FROM login_identities WHERE user_id = '`+id+`' AND deleted_at IS NULL`)
}

// actsAs says whether the Linked verifier takes the token for the account id.
func actsAs(t *testing.T, lv z0.Verifier, tok, id string) bool {
	t.Helper()
	p, err := lv(context.Background(), tok)
	if err != nil && !errors.Is(err, z0.ErrInvalidToken) {
		t.Fatalf("Linked: %v, want a token or ErrInvalidToken", err)
	}
	return err == nil && p.Actor == id
}

// A link is refused for an email match alone, a forwarded proof (another audience), another login's nonce, another person's nonce, no nonce, and a
// replayed nonce: each is the one 401 invalid_proof and writes no link. The pair is matched exactly, a stale login is the step-up, and a key makes
// no link.
func TestLinkRefusesAProofThatIsNotBothOfTheirs(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, lv := linkWorld(r)
	// The route's own throttle counts every begin_link and link of a pair (address, email) and admits 5 in its window, refused or not (a lockout of
	// guesses is the module's design): each group below is a user of its own, so that none of them reaches it.
	ann, annTk := r.user(t, "ann@example.com")
	access := s(annTk, "access_token")
	bob, bobTk := r.user(t, "bob@example.com")
	cat, catTk := r.user(t, "cat@example.com")
	dee, deeTk := r.user(t, "dee@example.com")
	_, catOther := r.do2(t, "cat@example.com") // a second login of cat: another family
	bad := func(what, token string, who, as string) {
		t.Helper()
		if c, out := r.link(t, who, as, token); c != 401 || s(out, "code") != "invalid_proof" {
			t.Errorf("%s: %d %v, want 401 invalid_proof", what, c, out)
		}
	}
	// ann (5 calls): an email match, no nonce and another audience; the nonce those refusals did not spend still links
	nonce := r.startLink(t, ann, access)
	bad("an email match alone (a nonce nobody drew)", d.issue(map[string]any{"iss": idpIssuer, "sub": "s1", "email": "ann@example.com", "nonce": "never-drawn", "iat": float64(time.Now().Unix())}, resource), ann, access)
	bad("a proof with no nonce", d.token(idpIssuer, "s1", ""), ann, access)
	bad("a forwarded proof (another audience)", d.issue(map[string]any{"iss": idpIssuer, "sub": "s1", "nonce": nonce, "iat": float64(time.Now().Unix())}, "https://another.example"), ann, access)
	if n := r.liveLinks(t, ann); n != 0 {
		t.Fatalf("%d links after refused proofs", n)
	}
	if c, out := r.link(t, ann, access, d.token(idpIssuer, "s1", nonce)); c != 201 {
		t.Fatalf("the right proof: %d %v", c, out)
	}
	// cat (4 calls): the nonce of another login of cat is refused, the right one links, and a replay of it is refused
	catNonce := r.startLink(t, cat, s(catTk, "access_token"))
	bad("another login's nonce", d.token(idpIssuer, "s2", catNonce), cat, catOther)
	if c, out := r.link(t, cat, s(catTk, "access_token"), d.token(idpIssuer, "s2", catNonce)); c != 201 {
		t.Fatalf("the right proof of cat: %d %v", c, out)
	}
	bad("a replayed nonce", d.token(idpIssuer, "s4", catNonce), cat, s(catTk, "access_token"))
	// dee (2 calls): the nonce of another person, and a token the provider does not know
	bad("another person's nonce", d.token(idpIssuer, "s5", r.startLink(t, bob, s(bobTk, "access_token"))), dee, s(deeTk, "access_token"))
	bad("a token the provider does not know", "not-a-token", dee, s(deeTk, "access_token"))
	for who, want := range map[string]int{ann: 1, cat: 1, bob: 0, dee: 0} {
		if n := r.liveLinks(t, who); n != want {
			t.Errorf("%d links of %s, want %d", n, who, want)
		}
	}

	// the pair is exact: the same sub of another issuer, the issuer with a slash, another case, and a sub that is bob's id, name nobody
	for _, c := range [][2]string{{idpIssuer + "/", "s1"}, {"https://other.example", "s1"}, {idpIssuer, "S1"}, {idpIssuer, "s1 "}, {idpIssuer, bob}} {
		if actsAs(t, lv, d.token(c[0], c[1], ""), ann) || actsAs(t, lv, d.token(c[0], c[1], ""), bob) {
			t.Errorf("the pair %q %q acts as an account", c[0], c[1])
		}
	}
	if !actsAs(t, lv, d.token(idpIssuer, "s1", ""), ann) {
		t.Error("the linked pair does not act as ann")
	}

	// a stale login is the step-up; the current password is the other way
	fay, fayTk := r.user(t, "fay@example.com") // a user of its own (4 calls), for the throttle
	fayAccess := s(fayTk, "access_token")
	r.stale(t, fay)
	if c, out, _ := r.do(t, "POST", "/users/"+fay+"/begin_link", fayAccess, `{}`); c != 401 || s(out, "code") != "insufficient_user_authentication" {
		t.Errorf("begin_link of a stale login: %d %v, want the 401 step-up", c, out)
	}
	n2 := r.startLinkWith(t, fay, fayAccess, `{"current":"correct horse battery"}`)
	if c, out, _ := r.do(t, "POST", "/users/"+fay+"/link", fayAccess, `{"proof":"`+d.token(idpIssuer, "s3", n2)+`"}`); c != 401 || s(out, "code") != "insufficient_user_authentication" {
		t.Errorf("link of a stale login with no current password: %d %v, want the 401 step-up", c, out)
	}
	if c, out, _ := r.do(t, "POST", "/users/"+fay+"/link", fayAccess, `{"current":"correct horse battery","proof":"`+d.token(idpIssuer, "s3", n2)+`"}`); c != 201 {
		t.Errorf("link of a stale login with the current password: %d %v, want 201", c, out)
	}

	// a key is no login: it makes no link and starts none
	key := s(r.mint(t, s(bobTk, "access_token"), `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201), "key")
	for _, path := range []string{"/begin_link", "/link"} {
		if c, out, _ := r.do(t, "POST", "/users/"+bob+path, key, `{"proof":"x"}`); c != 403 {
			t.Errorf("a key at %s: %d %v, want 403", path, c, out)
		}
	}
}

// startLinkWith is startLink with a body.
func (r *tokRig) startLinkWith(t *testing.T, id, access, body string) string {
	t.Helper()
	c, out, _ := r.do(t, "POST", "/users/"+id+"/begin_link", access, body)
	if c != 202 {
		t.Fatalf("begin_link %s: %d %v", body, c, out)
	}
	return s(out, "challenge")
}

// Two accounts that link one pair at once: one is 201 and the other 409 conflict (the unique index, never a 503), and one link is left.
func TestTwoLinksOfOnePairGive201And409(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, _ := linkWorld(r)
	type who struct{ id, access, nonce string }
	var ws []who
	for _, e := range []string{"ann@example.com", "bob@example.com"} {
		id, tk := r.user(t, e)
		ws = append(ws, who{id, s(tk, "access_token"), r.startLink(t, id, s(tk, "access_token"))})
	}
	codes := make([]int, len(ws))
	bodies := make([]map[string]any, len(ws))
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for i, w := range ws {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			codes[i], bodies[i] = r.link(t, w.id, w.access, d.token(idpIssuer, "same-sub", w.nonce))
		}()
	}
	close(gate)
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{201, 409}) {
		t.Fatalf("two links of one pair: %v %v, want 201 and 409", codes, bodies)
	}
	for _, b := range bodies {
		if c := s(b, "code"); c != "" && c != "unique_conflict" {
			t.Errorf("the refused link says %v, want conflict", b)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM login_identities WHERE deleted_at IS NULL`); n != 1 {
		t.Errorf("%d live links of one pair", n)
	}
}

// An unlink is the engine's delete, judged by the rows: the person's own link only, created_by stays, the pair acts no more, and the same pair can be
// linked again (to anyone) with both proofs. A link is read and listed by its person alone and is never written.
func TestAnUnlinkIsADeleteByTheRows(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, lv := linkWorld(r)
	ann, annTk := r.user(t, "ann@example.com")
	access := s(annTk, "access_token")
	bob, bobTk := r.user(t, "bob@example.com")
	lid := r.linked(t, d, ann, access, "s1")
	var by string
	read := func() {
		_ = r.pool.QueryRow(context.Background(), `SELECT coalesce(created_by, '') FROM login_identities WHERE id = $1`, lid).Scan(&by)
	}
	read()
	before := by
	_, _, h := r.do(t, "GET", "/login_identities/"+lid, access, "")
	etag := h.Get("ETag")
	if etag == "" {
		t.Fatal("ann does not read her own link")
	}
	c, out, _ := r.do(t, "GET", "/login_identities", access, "")
	if items, _ := out["items"].([]any); c != 200 || len(items) != 1 {
		t.Errorf("ann lists her links: %d %v", c, out)
	}
	c, out, _ = r.do(t, "GET", "/login_identities", s(bobTk, "access_token"), "")
	if items, _ := out["items"].([]any); c == 200 && len(items) != 0 {
		t.Errorf("bob lists ann's link: %v", out)
	}
	if c, _, _ := r.do(t, "DELETE", "/login_identities/"+lid, s(bobTk, "access_token"), "", "If-Match", etag); c/100 == 2 {
		t.Errorf("bob deletes ann's link: %d", c)
	}
	if c, out, _ := r.do(t, "PATCH", "/login_identities/"+lid, access, `{"subject":"s9"}`, "If-Match", etag); c/100 == 2 {
		t.Errorf("a link was patched: %d %v", c, out)
	}
	if !actsAs(t, lv, d.token(idpIssuer, "s1", ""), ann) {
		t.Fatal("the link does not act before the unlink")
	}
	if c, out, _ := r.do(t, "DELETE", "/login_identities/"+lid, access, "", "If-Match", etag); c/100 != 2 {
		t.Fatalf("ann unlinks: %d %v", c, out)
	}
	read()
	if by != before {
		t.Errorf("created_by was %q and is %q after the unlink", before, by)
	}
	if actsAs(t, lv, d.token(idpIssuer, "s1", ""), ann) || r.liveLinks(t, ann) != 0 {
		t.Error("the pair acts after the unlink")
	}
	r.linked(t, d, bob, s(bobTk, "access_token"), "s1") // the pair is free: bob links it
	if !actsAs(t, lv, d.token(idpIssuer, "s1", ""), bob) {
		t.Error("the pair does not act as bob after his link")
	}
}

// H3 and Lean actor_of_account, unlinked_never_acts: a pair with no live link is 401 whatever its sub says (a user's id, a flow's id, an address); a
// linked pair acts as the account its link names, never as the id its sub is; a token with no iss, sub or iat names nothing.
func TestAnUnlinkedPairNeverActs(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, lv := linkWorld(r)
	ann, annTk := r.user(t, "ann@example.com")
	bob, _ := r.user(t, "bob@example.com")
	flow := "00000000-0000-4000-8000-0000000000f1"
	for _, sub := range []string{ann, bob, flow, "ann@example.com", "unknown"} {
		if _, err := lv(context.Background(), d.token(idpIssuer, sub, "")); !errors.Is(err, z0.ErrInvalidToken) {
			t.Errorf("the unlinked sub %q: %v, want ErrInvalidToken", sub, err)
		}
	}
	for what, claims := range map[string]map[string]any{
		"no iss": {"sub": "s1", "iat": float64(time.Now().Unix())},
		"no sub": {"iss": idpIssuer, "iat": float64(time.Now().Unix())},
		"no iat": {"iss": idpIssuer, "sub": "s1"},
	} {
		if _, err := lv(context.Background(), d.issue(claims, resource)); !errors.Is(err, z0.ErrInvalidToken) {
			t.Errorf("a token with %s: %v, want ErrInvalidToken", what, err)
		}
	}
	// ann links the pair whose sub is bob's id: it acts as ann, never as bob
	r.linked(t, d, ann, s(annTk, "access_token"), bob)
	p, err := lv(context.Background(), d.token(idpIssuer, bob, ""))
	if err != nil || p.Actor != ann || p.Claims["sub"] != bob {
		t.Errorf("the pair with bob's id as sub: %+v %v, want the actor %s", p, err, ann)
	}
	// the verifier of the provider that refuses a token is the answer, and the account's own ID token never reaches the link's read
	if _, err := lv(context.Background(), "unknown-token"); !errors.Is(err, z0.ErrInvalidToken) {
		t.Errorf("a token the provider refuses: %v", err)
	}
	// a skew: an iat a few seconds ahead of this clock is accepted (Lean L5)
	if !actsAs(t, lv, d.tokenAt(idpIssuer, bob, "", time.Now().Add(5*time.Second)), ann) {
		t.Error("an iat 5 s ahead is refused")
	}
}

// H1, M6 and Lean credReset: a link ends at a password change, a reset and the proof of an address the first owner never proved (the trojan: an
// unverified sign-up links, the owner proves the address), and it ends for good: it is collected, and a row that came back with deleted_at null
// still does not act (the cut of the account, cutK). A link made after the mark acts.
func TestALinkDiesAtACredentialChange(t *testing.T) {
	t.Parallel()
	dead := func(t *testing.T, r *tokRig, lv z0.Verifier, d *idp, id, sub string) {
		t.Helper()
		eventually(t, "the link is collected", func() bool { return r.liveLinks(t, id) == 0 })
		r.sql(t, `UPDATE login_identities SET deleted_at = NULL WHERE user_id = $1`, id) // a row that came back: only the cut refuses it
		if actsAs(t, lv, d.token(idpIssuer, sub, ""), id) {
			t.Error("a link older than the credential change still acts")
		}
	}
	t.Run("a password change", func(t *testing.T) {
		t.Parallel()
		r := newTokRig(t)
		d, lv := linkWorld(r)
		id, tk := r.user(t, "ann@example.com")
		access := s(tk, "access_token")
		r.linked(t, d, id, access, "s1")
		if !actsAs(t, lv, d.token(idpIssuer, "s1", ""), id) {
			t.Fatal("the link does not act before the change")
		}
		if c, out, _ := r.do(t, "POST", "/auth/password", access, `{"new":"a brand new password"}`); c != 204 {
			t.Fatalf("the change: %d %v", c, out)
		}
		dead(t, r, lv, d, id, "s1")
		r.sql(t, `UPDATE login_identities SET deleted_at = now() WHERE user_id = $1`, id)
		r.linked(t, d, id, access, "s2") // the caller's own login stays and links again
		if !actsAs(t, lv, d.token(idpIssuer, "s2", ""), id) {
			t.Error("a link made after the change does not act")
		}
	})
	t.Run("a reset", func(t *testing.T) {
		t.Parallel()
		mails := make(inbox, 20)
		r := newMailRig(t, mails.send)
		d, lv := linkWorld(r)
		id, tk := r.user(t, "ann@example.com")
		<-mails
		r.linked(t, d, id, s(tk, "access_token"), "s1")
		mails.next(t) // the notice of the link
		ch, code := r.ask(t, mails, "ann@example.com", "reset")
		c, out := r.prove(t, ch, "ann@example.com", "reset", code, "a brand new password")
		if c != 200 {
			t.Fatalf("the reset: %d %v", c, out)
		}
		dead(t, r, lv, d, id, "s1")
		r.sql(t, `UPDATE login_identities SET deleted_at = now() WHERE user_id = $1`, id)
		r.linked(t, d, id, s(out, "access_token"), "s2")
		if !actsAs(t, lv, d.token(idpIssuer, "s2", ""), id) {
			t.Error("a link made after the reset does not act")
		}
	})
	t.Run("the proof of the owner of an unverified address", func(t *testing.T) {
		t.Parallel()
		mails := make(inbox, 20)
		r := newCfgRig(t, func(c *identity.Config) { c.AllowUnverifiedLogin = true }, mails.send)
		d, lv := linkWorld(r)
		r.signup(t, mails, "bob@example.com", "the strangers password")
		c, tk := r.login(t, "bob@example.com", "the strangers password")
		if c != 200 {
			t.Fatalf("the stranger's login: %d %v", c, tk)
		}
		id := r.userID(t, "bob@example.com")
		r.linked(t, d, id, s(tk, "access_token"), "mallory")
		mails.next(t) // the notice of the link
		ch, code := r.ask(t, mails, "bob@example.com", "verify")
		if c, out := r.prove(t, ch, "bob@example.com", "verify", code, ""); c != 200 {
			t.Fatalf("the owner's proof: %d %v", c, out)
		}
		dead(t, r, lv, d, id, "mallory")
	})
}

// A factor reset deletes the links of before in its own transaction (credReset), a disable refuses them and an enable before any reset revives them (the link is a grant of the
// account: cutK holds the later of the credential change and the factor reset, not a disable), and a mark of the sessions (end_sessions) refuses a
// sign-in issued before it, though the link lives.
func TestALinkAtAFactorResetAndTheMarksOfTheAccount(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	d, lv := linkWorld(o.r)
	o.r.linked(t, d, o.ann, o.annTok, "s1")
	if !actsAs(t, lv, d.token(idpIssuer, "s1", ""), o.ann) {
		t.Fatal("the link does not act")
	}
	if c := o.act(t, o.bobTok, o.ann, "disable"); c != 200 {
		t.Fatalf("disable: %d", c)
	}
	if actsAs(t, lv, d.token(idpIssuer, "s1", ""), o.ann) {
		t.Error("a disabled account's link acts")
	}
	if c := o.act(t, o.bobTok, o.ann, "enable"); c != 200 {
		t.Fatalf("enable: %d", c)
	}
	if !actsAs(t, lv, d.token(idpIssuer, "s1", ""), o.ann) || o.r.liveLinks(t, o.ann) != 1 {
		t.Error("an enable before any reset does not revive the link")
	}
	if c := o.act(t, o.bobTok, o.ann, "end_sessions"); c != 200 {
		t.Fatalf("end_sessions: %d", c)
	}
	if actsAs(t, lv, d.tokenAt(idpIssuer, "s1", "", time.Now().Add(-time.Hour)), o.ann) {
		t.Error("a sign-in issued before the mark of the sessions acts")
	}
	if !actsAs(t, lv, d.token(idpIssuer, "s1", ""), o.ann) {
		t.Error("a sign-in issued after the mark does not act: end_sessions is not a credential change")
	}
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 204 {
		t.Fatalf("reset_factors: %d", c)
	}
	if n := o.r.liveLinks(t, o.ann); n != 0 { // the reset's own transaction deleted it (RT99 a)
		t.Errorf("%d live links at the 204 of the factor reset, want none", n)
	}
	o.r.sql(t, `UPDATE login_identities SET deleted_at = NULL WHERE user_id = $1`, o.ann)
	if actsAs(t, lv, d.token(idpIssuer, "s1", ""), o.ann) {
		t.Error("a link older than the factor reset acts")
	}
}

// The owner check counts a link: see TestEveryCredentialOfAnUnverifiedOwnerRefusesTheStart (the case "a link"). A user's delete ending their links
// is G5e's test (the cascade edge).
