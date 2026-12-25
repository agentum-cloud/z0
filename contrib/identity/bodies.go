// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// The bodies of the routes that read what an anonymous request sends: each is the one declaration of the route's document and of the handler's
// read, which answers before anything is counted or judged (core's 413, 415 and 400, none echoing a value). A Secret member is in no answer.
// A member whose refusal is uniform (a challenge or a token that is malformed answers as one that is wrong: Law Invite.accept_refusal_uniform)
// is bounded in length only, never by a Pattern: a 400 for its shape would tell a malformed one from an unknown one.
var (
	// credentialsBody is the body of login. The password is bounded in characters here and in bytes by [passwordSized].
	credentialsBody = z0.Body{
		z0.String("email").MaxLen(maxEmail),
		z0.String("password").MinLen(minPassword).MaxLen(maxPassword).Secret().Comment(fmt.Sprintf("at least %d characters", minPassword)),
	}
	// signupBody is the body of signup: exactly one of a password and an identity proof (the handler's cross rule), and, for a provider, the client
	// the sign-up goes through, whose mode admits it. The proof is another provider's token: its aud binds it, and the code mailed to the address
	// proves the address.
	signupBody = z0.Body{
		z0.String("email").MaxLen(maxEmail),
		z0.String("password").MinLen(minPassword).MaxLen(maxPassword).Optional().Secret().Comment(fmt.Sprintf("at least %d characters; exactly one of password and proof", minPassword)),
		z0.String("proof").MaxLen(jose.MaxForeignToken).Optional().Secret().Comment("exactly one of password and proof: another provider's token that holds this API's audience"),
		z0.String("client_id").MaxLen(2048).Optional().NotEdge().Comment("The client the sign-up goes through (a provider's): its mode must be open. It is the OAuth client identifier the client presents (RFC 6749 section 2.2, or the URL of its metadata document), not the id of a record."),
	}
	// otpBody is the body of otp: the purposes a code may be asked for.
	otpBody = z0.Body{
		z0.String("email").MaxLen(maxEmail),
		z0.Enum("purpose").Values(PurposeVerify, PurposeReset),
	}
	// verifyBody is the body of otp/verify: a reset carries a password and no other purpose does (the handler's cross rule).
	verifyBody = z0.Body{
		z0.String("challenge").Pattern(`[A-Za-z0-9_-]{43}`).MaxLen(43).Secret(),
		z0.String("email").MaxLen(maxEmail),
		z0.Enum("purpose").Values(PurposeVerify, PurposeReset, PurposeChange),
		z0.String("code").Pattern(fmt.Sprintf("[0-9]{%d,%d}", minDigits, maxDigits)).MaxLen(maxDigits).Secret(),
		z0.String("password").MinLen(minPassword).MaxLen(maxPassword).Optional().Secret().Comment("a reset only"),
	}
	// mfaLoginBody is the body of login/mfa: the challenge of the first step and one of a code and a recovery code (the handler's cross rule).
	mfaLoginBody = z0.Body{
		z0.String("challenge").MaxLen(64).Secret(),
		z0.String("code").MaxLen(64).Optional().Secret().Comment("exactly one of code and recovery_code"),
		z0.String("recovery_code").MaxLen(64).Optional().Secret().Comment("exactly one of code and recovery_code"),
	}
	// enrolChallengeBody is the body of login/mfa/enrol, enrolConfirmBody the one of login/mfa/enrol/confirm.
	enrolChallengeBody = z0.Body{z0.String("challenge").MaxLen(64).Secret()}
	enrolConfirmBody   = z0.Body{z0.String("challenge").MaxLen(64).Secret(), z0.String("code").MaxLen(64).Secret()}
	// inviteBody is the body of invitations/accept: the token, the client the accept goes through (a provider's: its mode must be invitation_only or
	// open) and at most one of a password and, to link the new user to another provider's sign-in, the proof of it (the handler's cross rule).
	inviteBody = z0.Body{
		z0.String("token").MaxLen(256).Secret(),
		z0.String("password").MinLen(minPassword).MaxLen(maxPassword).Optional().Secret().Comment(fmt.Sprintf("at least %d characters: the password of the user the accept makes, or whose address it is the first to prove; an account that was verified before keeps its own, with the same answer", minPassword)),
		z0.String("client_id").MaxLen(2048).Optional().NotEdge().Comment("The client the accept goes through (a provider's): its mode must be invitation_only or open. It is the OAuth client identifier the client presents (RFC 6749 section 2.2, or the URL of its metadata document), not the id of a record."),
		z0.String("proof").MaxLen(jose.MaxForeignToken).Optional().Secret().Comment("another provider's token that holds this API's audience: the user the accept makes is linked to its sign-in"),
	}
)

// The forms of the token routes (RFC 6749 3.2, 7009 2.1, 7662 2.1): a member is text, each is optional here (the handler says which a request
// needs), and a member the form does not name is ignored. A refusal of any of them is invalid_request.
var (
	tokenForm = z0.Body{
		formText("grant_type", 64), formText("code", 512).Secret(), formText("redirect_uri", 2048), formText("client_id", 2048),
		formText("client_secret", maxPassword).Secret(), formText("code_verifier", 128).Secret(), formText("refresh_token", 512).Secret(),
		formText("scope", 4096), formText("resource", 2048),
	}
	revokeForm     = z0.Body{formText("token", 2048).Secret(), formText("token_type_hint", 64), formText("client_id", 2048), formText("client_secret", maxPassword).Secret()}
	introspectForm = revokeForm
)

// formText is an optional text member of a form.
func formText(name string, most int) *z0.FieldBuilder { return z0.String(name).MaxLen(most).Optional() }

// withBody is r with the body it reads.
func withBody(b z0.Body, r z0.Route) z0.Route {
	r.Body = b
	return r
}

// readCapped is b.Read of a body of at most [maxBody] bytes (413 body_too_large beyond): the bound core takes from the fields (twelve bytes a
// character) is far above it once a body holds a proof (jose.MaxForeignToken) and a client_id, and an anonymous route reads no more.
func readCapped(b z0.Body, w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	return b.Read(w, r)
}

// credentials is what [readCredentials] read.
type credentials struct{ Email, Password string }

// readCredentials reads the body of login and holds the password to the bytes of [passwordSized]. It answers the error itself and
// returns false.
func readCredentials(w http.ResponseWriter, r *http.Request) (c credentials, ok bool) {
	b, ok := readCapped(credentialsBody, w, r)
	if !ok {
		return c, false
	}
	c = credentials{asString(b["email"]), asString(b["password"])}
	if !passwordSized(c.Password) {
		problem(w, http.StatusBadRequest, "invalid_record", passwordSizeRule, 0)
		return c, false
	}
	return c, true
}

// signupIn is what [readSignup] read: Password or Proof is empty, the other is not.
type signupIn struct{ Email, Password, Proof, ClientID string }

// readSignup reads the body of signup and holds the password to the bytes of [passwordSized]. It answers the error itself and returns false.
func readSignup(w http.ResponseWriter, r *http.Request) (s signupIn, ok bool) {
	b, ok := readCapped(signupBody, w, r)
	if !ok {
		return s, false
	}
	s = signupIn{asString(b["email"]), asString(b["password"]), asString(b["proof"]), asString(b["client_id"])}
	if (s.Password == "") == (s.Proof == "") {
		problem(w, http.StatusBadRequest, "invalid_record", "exactly one of password and proof", 0)
		return s, false
	}
	if s.Password != "" && !passwordSized(s.Password) {
		problem(w, http.StatusBadRequest, "invalid_record", passwordSizeRule, 0)
		return s, false
	}
	return s, true
}

// checkForm holds the members of the form f that b declares to b's limits and ignores the others; a fault answers invalid_request and returns
// false. A member sent twice is held at its first value, which the handlers read; their own refusals of a repeat stay.
func checkForm(w http.ResponseWriter, f url.Values, b z0.Body) bool {
	rec := make(map[string]any, len(f))
	for k, v := range f {
		if len(v) > 0 {
			rec[k] = v[0]
		}
	}
	if b.Check(b.Pick(rec)) != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return false
	}
	return true
}
