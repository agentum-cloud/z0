// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
	"github.com/agentum-cloud/z0/contrib/identity/oidc"
)

// The nonce start_link draws is a challenge of the purpose link, bound to the login family that asked for it. It is spent by the action link only;
// otp/verify never judges it ([verifyBody] does not list it).
const linkWhat = "the link could not be made" // the 503 text of the link routes

// linkBody is the body of POST /users/{id}/link: the identity proof (the other provider's token, which holds the nonce start_link answered) and,
// when the login is not fresh, the current password.
var linkBody = z0.Body{
	z0.String("proof").MaxLen(jose.MaxForeignToken).Secret(),
	z0.String("current").MaxLen(maxPassword).Optional().Secret(),
}

// linkBad is every refusal of a proof, one answer: a token the provider's verifier refuses, one for another audience, with another nonce, a nonce
// that was spent, expired or drawn for another login. It tells none of them from another.
var linkBad = &factorNo{http.StatusUnauthorized, "invalid_proof", "the proof is not valid for this link"}

// startLink is the override of the action start_link of the user, POST /users/{id}/start_link (a person's own login, no Via): it draws the nonce
// the identity proof must carry, keeps its digest in a challenge of purpose link bound to the caller's login family, and answers it once as
// {challenge, expires_in}. The current password or a fresh login; the rows judge the action. 404 until [Module.Linked] was called.
func (m *Module) startLink(w http.ResponseWriter, r *http.Request) {
	if len(m.linkVerifiers()) == 0 {
		problem(w, http.StatusNotFound, "no_such_path", "no such route", 0)
		return
	}
	p, tokenID, ok := ownPerson(w, r)
	if !ok {
		return
	}
	b, ok := enrolBody.Read(w, r)
	if !ok {
		return
	}
	c, ok := m.reauth(w, r, "link", p, tokenID, asString(b["current"]))
	if !ok {
		return
	}
	ctx := r.Context()
	ch := m.challenge(ctx) // its code is never shown: only the challenge is the nonce
	if done, _ := m.callerTx(w, r, c, true, linkWhat, z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		if e := lockUser(ctx, dtx.SQL(), c.id); e != nil {
			return nil, e
		}
		if e := actUser(dtx, c.id, "start_link", nil); e != nil { // the rows judge it first: a refused one has written nothing
			return nil, e
		}
		_, e := dtx.SQL().Exec(ctx, `INSERT INTO identity.otp (id_digest, code_digest, user_id, email, purpose, family, expires_at, created_at)
			SELECT $1, $2, u.id, u.email_key, 'link', $4::uuid, now() + $5::float8 * interval '1 second', $6 FROM users u WHERE u.id = $3::uuid`,
			ch.id, ch.digest, c.id, t.family, ch.ttl.Seconds(), z0.At(ctx))
		return nil, e
	}); !done {
		return
	}
	m.event(r, "link", "started", "user", c.id)
	ch.answer(w)
}

// spendLink spends the nonce of a link ($1 its id digest, $2 the family of the caller's login, $3 the caller): one UPDATE of a challenge of purpose
// link that is of this family and this user, unused, unexpired and made after the user's last mark. No row is a refusal.
const spendLink = `UPDATE identity.otp SET used_at = now() WHERE id_digest = $1 AND purpose = 'link' AND family = $2::uuid AND user_id = $3::uuid
	AND used_at IS NULL AND expires_at > now() AND created_at > ` + cutSHead + "$3::uuid" + cutTail

// linkDead is the one read of a link's instant against the user's cut ($1 the instant, $2 the user): true when a link made at $1 would be at or
// below cutK, so that it could never act (selLinked refuses it): such a link is refused, not made.
const linkDead = `SELECT $1::timestamptz <= ` + cutKHead + "$2::uuid" + cutTail

// linkVerifiers is a copy of the verifiers [Module.Linked] kept: one for each provider whose sign-in may be linked.
func (m *Module) linkVerifiers() []z0.Verifier {
	m.proofMu.Lock()
	defer m.proofMu.Unlock()
	return slices.Clone(m.proofVs)
}

// proofOf is the pair and the nonce an identity proof holds, with its issue time, end (zero when the token has none: the verifier checked exp already) and
// token id (jti, empty when none), and, for a proof of a door, the digest it is kept under once used and the instant that digest may go.
type proofOf struct {
	iss, sub, nonce, jti string
	iat, exp             time.Time
	digest               []byte
	until                time.Time
}

// errProofUsed rolls the Do of a door back: the proof was used before, so nothing is written.
var errProofUsed = errors.New("identity: the proof was used before")

// errNoUserRead is the answer of [Module.canLink] when the rows of the app give the module no get of the user a link names.
var errNoUserRead = errors.New("identity: the rows do not let the module get the user")

// errLinkProbe ends the Do of canLink: it is always rolled back.
var errLinkProbe = errors.New("identity: the link probe is rolled back")

// canLink asks the rows, before a sign-up with a proof keeps anything, what the sign-up and its verify will ask of them. Its answer depends on the rows alone,
// never on the request's address (a synthetic one is used, so a new and a taken address are asked alike). Two Dos, each ended in [errLinkProbe] so that nothing
// is committed and no outbox row is left:
//   - the create of a user, as the sign-up makes it: the module's handler for the new person (the user's own id), the same record shape;
//   - the create of a link of this pair to that user, as the verify makes it: the module with no person (the check of the reference to the user asks for the
//     module's get of it, which no read of the module can ask for itself: Tx.Get is raw, Allowed drops the handler's mark). The user is written raw in this
//     Do: its create was judged in the first one, as the person, which a row of the app may admit only so.
//
// It answers [errNoUserRead] when the reference is refused; a pair that is linked already (a conflict) is for the sign-up's own path to answer, and any
// other error is the database's or the rows'.
func (m *Module) canLink(ctx context.Context, pr proofOf) error {
	id := newUUID()
	email := "probe-" + id + "@probe.invalid" // lower case already: it is its own key
	err := m.asPerson(ctx, id, func(tx z0.Tx) error {
		if _, _, e := createUser(tx, id, email, email, false); e != nil {
			return e
		}
		return errLinkProbe
	})
	if !errors.Is(err, errLinkProbe) {
		return err
	}
	err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		if _, e := tx.SQL().Exec(tx.Context(), `INSERT INTO users (id, version, created_at, updated_at, email, email_key) VALUES ($1, 1, now(), now(), $2, $2)`, id, email); e != nil {
			return e
		}
		if _, e := tx.Create("login_identity", map[string]any{"issuer": pr.iss, "subject": pr.sub, "user_id": id}); e != nil {
			return e
		}
		return errLinkProbe
	})
	switch {
	case errors.Is(err, errLinkProbe), conflict(err):
		return nil
	case z0.Code(err) == codeUnknownReference:
		return errNoUserRead
	}
	return err
}

// proofDigest is the digest a used proof is kept under: of what the verifier vouched for (issuer, subject, token id and issue time), never of the token's
// bytes, which can be spelled twice (an ECDSA signature (r, s) is valid as (r, n-s)), and never stored itself. Two tokens of one person issued in the same
// second and with no jti are one proof: the second is refused, which is harmless.
func proofDigest(pr proofOf) []byte {
	h := sha256.New()
	h.Write([]byte("z0.proof\x00"))
	for _, part := range []string{pr.iss, pr.sub, pr.jti} {
		_, _ = fmt.Fprintf(h, "%d:%s", len(part), part) // length first: no two lists of parts spell alike
	}
	_, _ = fmt.Fprintf(h, "%d", pr.iat.UnixNano())
	return h.Sum(nil)
}

// proofMaxAgeMax is the upper bound of identity.proof.max_age: the longest a proof's iat may lie from now.
const proofMaxAgeMax = time.Hour

// proof verifies token with the verifiers [Module.Linked] kept, in turn: the first that accepts it gives the pair (the others are asked only when one
// refuses). When none accepts, the answer is the verifier's outage if one had it, else a refusal. It reads what a link needs of the Principal: the pair
// from the claims (not Actor: a mapper may rewrite it), the nonce, and this API's audience among the token's (Config.Resource, which a claim mapper
// sets for an ID token). needNonce asks for the nonce of start_link (the action link); a door of the provider (signup, accept) passes false: it has no
// account to draw a nonce for, the aud binds the proof to this API and the mailed code proves the address. A refusal wraps [z0.ErrInvalidToken]; any
// other error is a verifier's outage.
func (m *Module) proof(ctx context.Context, verifiers []z0.Verifier, token string, needNonce bool) (pr proofOf, err error) {
	var p z0.Principal
	err = invalidToken()
	for _, verify := range verifiers {
		var e error
		if p, e = verify(ctx, token); e == nil {
			err = nil
			break
		}
		if !errors.Is(e, z0.ErrInvalidToken) {
			err = e // an outage: kept unless a later verifier accepts the token
		}
	}
	if err != nil {
		return pr, err
	}
	pr = proofOf{iss: asString(p.Claims["iss"]), sub: asString(p.Claims["sub"]), nonce: asString(p.Claims["nonce"]), jti: asString(p.Claims["jti"])}
	if t, ok := numericDate(p.Claims["iat"]); ok {
		pr.iat = t
	}
	if t, ok := numericDate(p.Claims["exp"]); ok {
		pr.exp = t
	}
	if pr.iss == "" || pr.sub == "" || needNonce && pr.nonce == "" || len(pr.iss) > 255 || len(pr.sub) > 255 || !slices.Contains(p.Audience, m.cfg.Resource) {
		return proofOf{}, invalidToken()
	}
	return pr, nil
}

// doorProof is the proof a door of the provider (signup, accept) takes: only a provider has clients, whose modes admit an outside identity, so
// a module without the provider refuses every proof. The proof is verified before anything is read or written, and it must be fresh: its iat lies
// within identity.proof.max_age of now (either side), else it is refused as every refusal is. It carries no nonce, so a live token a thief has would
// work again and again: [spendProof] makes it work once (ASVS 5.0 V10.5.1).
func (m *Module) doorProof(ctx context.Context, token string) (proofOf, error) {
	if !m.provider() {
		return proofOf{}, invalidToken()
	}
	pr, err := m.proof(ctx, m.linkVerifiers(), token, false)
	if err != nil {
		return proofOf{}, err
	}
	age := m.acct.proofMaxAge.Get(ctx)
	if pr.iat.IsZero() || z0.At(ctx).Sub(pr.iat).Abs() > age {
		return proofOf{}, invalidToken()
	}
	// The digest is kept until no verifier takes the proof any more: its exp, or the latest iat + max_age the setting allows (the setting may be raised
	// later), and the clock skew a verifier allows past exp, so a use inside the skew finds the record.
	pr.digest, pr.until = proofDigest(pr), pr.iat.Add(proofMaxAgeMax)
	if pr.exp.After(pr.until) {
		pr.until = pr.exp
	}
	pr.until = pr.until.Add(oidc.MaxClockSkew)
	return pr, nil
}

// spendProof makes the proof of a door work once: it keeps its digest until the proof's end, in the transaction of the door, so a door that writes
// nothing spends nothing. A digest that is kept already is [errProofUsed]. Two doors that use one proof at once meet in the primary key: one is run
// again (40001) and finds the digest.
func spendProof(tx z0.Tx, pr proofOf) error {
	tag, err := tx.SQL().Exec(tx.Context(), `INSERT INTO identity.proof_used (digest, expires_at) VALUES ($1, $2) ON CONFLICT DO NOTHING`, pr.digest, pr.until)
	if err == nil && tag.RowsAffected() == 0 {
		return errProofUsed
	}
	return err
}

// link is the override of the action link of the user, POST /users/{id}/link (a person's own login, no Via): the identity proof is verified first,
// outside the transaction (it may call the provider); then, in ONE Do as the person, the nonce is spent (it is the caller's, of their login family,
// unused), the rows judge the action, and the module creates the link. 201 {link_id}. A refused proof is 401 invalid_proof, a pair that is linked
// already is 409 conflict (the unique index, a race included), a stale login is the 401 step-up. 404 until [Module.Linked] was called.
//
// Law: Accounts.link_needs_both
func (m *Module) link(w http.ResponseWriter, r *http.Request) {
	verifiers := m.linkVerifiers()
	if len(verifiers) == 0 {
		problem(w, http.StatusNotFound, "no_such_path", "no such route", 0)
		return
	}
	p, tokenID, ok := ownPerson(w, r)
	if !ok {
		return
	}
	b, ok := linkBody.Read(w, r)
	if !ok {
		return
	}
	c, ok := m.reauth(w, r, "link", p, tokenID, asString(b["current"]))
	if !ok {
		return
	}
	ctx := r.Context()
	pr, err := m.proof(ctx, verifiers, asString(b["proof"]), true)
	switch {
	case errors.Is(err, z0.ErrInvalidToken):
		m.event(r, "link", "refused", "user", c.id)
		problem(w, linkBad.status, linkBad.code, linkBad.detail, 0)
		return
	case err != nil:
		busy(w, linkWhat, err)
		return
	}
	var id string
	done, refused := m.callerTx(w, r, c, true, linkWhat, z0.AsHandlerFor(m.self, p), func(dtx z0.Tx, t tokenRow) (*factorNo, error) {
		id = ""
		if e := lockUser(ctx, dtx.SQL(), c.id); e != nil {
			return nil, e
		}
		// A link made at or below the user's cut (a credential change committed first and this Do ran again) could never act: it is the step-up again,
		// with nothing written (the nonce is not spent either), not a 201.
		var dead bool
		if e := dtx.SQL().QueryRow(ctx, linkDead, z0.At(ctx), c.id).Scan(&dead); e != nil {
			return nil, e
		} else if dead {
			return callerStale, nil
		}
		tag, e := dtx.SQL().Exec(ctx, spendLink, idDigest(pr.nonce), t.family, c.id)
		switch {
		case e != nil:
			return nil, e
		case tag.RowsAffected() == 0:
			return linkBad, nil
		}
		if e = actUser(dtx, c.id, "link", nil); e != nil { // the rows judge it first
			return nil, e
		}
		rec, e := dtx.Create("login_identity", map[string]any{"issuer": pr.iss, "subject": pr.sub, "user_id": c.id})
		if e != nil {
			return nil, e
		}
		id = asString(rec["id"])
		return nil, m.notice(dtx, Message{To: c.email, Purpose: PurposeLinked, Locale: locale(r)}) // a new way to sign in: the owner is told (ASVS V6.3.7), in the transaction of the link
	})
	switch {
	case refused:
		m.event(r, "link", "refused", "user", c.id)
	case done:
		m.event(r, "link", "ok", "user", c.id, "link", id)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, map[string]string{"link_id": id})
	}
}
