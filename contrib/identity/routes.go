// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// The routes of GET and POST /userinfo are two operations (OpenID Connect Core 5.3.1): one operationId and one scope each. A client's token
// that holds the scope openid has both scopes (Verify): the rule is OpenID's, and nothing is stored.
const (
	idUserinfo     = "userinfo"
	idUserinfoPost = "userinfo_post"
)

var userinfoScopes = []string{"routes:" + idUserinfo, "routes:" + idUserinfoPost}

// routes are the routes the module serves itself, each declared with its operationId (z0.Route): the override of an action the module owns
// through z0.Handler.Only, the sign-in routes under Prefix (S), the token pair, and, for a provider, the pages (G) and the protocol routes
// (P) at the root of the host, with the public documents. The start checks each against its row.
func (m *Identity) routes() []z0.Route {
	rs := slices.Concat([]z0.Route{{
		Method:   http.MethodPost,
		Path:     "/users/{id}/reset_factors",
		ID:       "reset_factors_user",
		Summary:  "An administrator removes the user's second factors, the passkeys too, and their recovery codes: the user's keys, consents and links of before are deleted with them",
		Status:   http.StatusNoContent,
		AsksRows: true,
		Handler:  http.HandlerFunc(m.resetFactors),
	}}, m.ownRoutes(), m.signInRoutes(), m.tokenRoutes())
	if m.provider() {
		rs = slices.Concat(rs, m.pageRoutes(), m.protocolRoutes())
		rs = append(rs, z0.Route{Method: http.MethodGet, Path: passkeyEndpointsPath, ID: "passkey_endpoints", Summary: "The Passkey Endpoints document: where a passkey is made and managed",
			Public: true, CrossOrigin: true, Handler: publicDocument(m.passkeyEndpoints)})
	}
	// with no provider too: its people make passkeys all the same
	rs = append(rs, public(http.MethodGet, relatedOriginsPath, "webauthn_origins", "The origins of other sites that use this application's passkeys (WebAuthn Level 3, 5.11), for browsers; 404 when none is named", 0, m.relatedOrigins))
	for _, p := range m.providerPaths() { // the public documents (discovery, the JWKS): a script of any origin reads them
		d := z0.Route{Method: http.MethodGet, Path: p, ID: discoveryID(p), Summary: "The discovery document (RFC 8414, OpenID Connect Discovery)",
			Public: true, CrossOrigin: true, Handler: publicDocument(m.serveMetadata)}
		if p == jwksPath {
			d.ID, d.Summary, d.Handler = "jwks", "The public signing keys (RFC 7517)", publicDocument(m.jwks)
		}
		rs = append(rs, d)
	}
	return rs
}

// discoveryID is the ID of the route of a discovery document: its well-known name, and with _appended the second address of an issuer that has a
// path (providerPaths: the name after the path, where older clients look).
func discoveryID(path string) string {
	id, name := "oauth_authorization_server", metadataPath
	if strings.HasPrefix(path, openidMetadataName) || strings.HasSuffix(path, openidMetadataName) {
		id, name = "openid_configuration", openidMetadataName
	}
	if !strings.HasPrefix(path, name) {
		id += "_appended"
	}
	return id
}

// ownRoutes are the overrides for the account of the caller alone: a password, an address, a factor, a passkey, a link, the other logins. Each is a
// step of a page or a program that asks for a secret, a code or the answer of a device, so none is a control of a record (NoControl).
func (m *Identity) ownRoutes() []z0.Route {
	rs := slices.Concat([]z0.Route{{
		Method:  http.MethodPost,
		Path:    "/users/{id}/end_other_sessions",
		ID:      "end_other_sessions_user",
		Summary: "End every other login of the caller",
		Status:  http.StatusOK,
		Answer:  z0.Body{z0.Int("ended")},
		Handler: http.HandlerFunc(m.endOtherSessions),
	}, {
		Method:  http.MethodPost,
		Path:    "/users/{id}/change_password",
		ID:      "change_password_user",
		Summary: "Change the caller's password: with the current password, or within ten minutes of the login",
		Status:  http.StatusNoContent,
		Body:    passwordBody,
		Handler: http.HandlerFunc(m.changePassword),
	}, {
		Method:  http.MethodPost,
		Path:    "/users/{id}/request_email_change",
		ID:      "request_email_change_user",
		Summary: "Ask to change the caller's address: a code is sent to the new address, and it changes when the code is verified at otp/verify",
		Status:  http.StatusAccepted,
		Body:    emailBody,
		Answer:  z0.Body{z0.String("challenge"), z0.Int("expires_in")},
		Handler: http.HandlerFunc(m.requestEmailChange),
	}}, m.factorRoutes(), m.passkeyRoutes(), m.linkRoutes())
	for i := range rs {
		rs[i].NoControl = true
	}
	return rs
}

// factorRoutes are the overrides of the second factor of a user, each on the caller's own record (a person's login, no Via): the answer of
// enrol_authenticator holds the secret and the otpauth link, shown once; confirm_authenticator and regenerate_recovery_codes answer the recovery codes, a list of
// strings (z0.Strings: for an Answer only), once; confirm_authenticator none to a person who has some.
func (m *Identity) factorRoutes() []z0.Route {
	post := http.MethodPost
	return []z0.Route{{
		Method: post, Path: "/users/{id}/enrol_authenticator", ID: "enrol_authenticator_user", Status: http.StatusCreated,
		Summary: "Ask for a new authenticator: the secret and its otpauth link, shown once",
		Body:    enrolBody, Answer: z0.Body{z0.String("secret"), z0.String("uri")}, Handler: http.HandlerFunc(m.mfaEnrol),
	}, {
		Method: post, Path: "/users/{id}/confirm_authenticator", ID: "confirm_authenticator_user",
		Summary: "Confirm the new authenticator with its first code: the recovery codes made with it are answered once as recovery_codes, an empty list for a person who has some",
		Body:    confirmBody, Answer: z0.Body{z0.Strings("recovery_codes")}, Handler: http.HandlerFunc(m.mfaConfirm),
	}, {
		Method: post, Path: "/users/{id}/remove_authenticator", ID: "remove_authenticator_user", Status: http.StatusNoContent,
		Summary: "Remove the authenticator, against a code of it or a recovery code; the passkeys stay",
		Body:    removeBody, Handler: http.HandlerFunc(m.mfaRemove),
	}, {
		Method: post, Path: "/users/{id}/regenerate_recovery_codes", ID: "regenerate_recovery_codes_user",
		Summary: "Make new recovery codes for a person with a second factor on, an authenticator or a passkey, the old ones void: they are answered once as recovery_codes, from a login that used one",
		Body:    enrolBody, Answer: z0.Body{z0.Strings("recovery_codes")}, Handler: http.HandlerFunc(m.mfaRegenerate),
	}}
}

// passkeyEndpointsPath is the well-known address of the Passkey Endpoints document (W3C Editor's Draft).
const passkeyEndpointsPath = "/.well-known/passkey-endpoints" // #nosec G101 -- a URL path, no credential

// relatedOriginsPath is the well-known address of the document of [Identity.relatedOrigins] (WebAuthn Level 3 §5.11).
const relatedOriginsPath = "/.well-known/webauthn"

// passkeyRoutes are the overrides that register a passkey, each on the caller's own record (a person's own fresh login, no Via): begin_passkey
// answers PublicKeyCredentialCreationOptionsJSON, add_passkey takes the RegistrationResponseJSON (WebAuthn Level 3 §5.1; the bodies of
// SimpleWebAuthn's browser calls, unchanged) and makes the passkey. The two JSON forms are nested objects, which a z0.Body does not declare: the
// handlers read and answer them themselves.
func (m *Identity) passkeyRoutes() []z0.Route {
	post := http.MethodPost
	return []z0.Route{{
		Method: post, Path: "/users/{id}/begin_passkey", ID: "begin_passkey_user",
		Summary: "Ask for the options of a new passkey: WebAuthn PublicKeyCredentialCreationOptionsJSON, whose challenge serves this session for five minutes",
		Handler: http.HandlerFunc(m.beginPasskey),
	}, {
		Method: post, Path: "/users/{id}/add_passkey", ID: "add_passkey_user", Status: http.StatusCreated,
		Summary: "Register a passkey with the answer of the authenticator (WebAuthn RegistrationResponseJSON, and an optional name of at most 100 characters)",
		Answer: z0.Body{z0.String("passkey_id").NotEdge().Comment("The id of the passkey made."),
			z0.Strings("recovery_codes").Comment("The recovery codes made with it, shown once; an empty list for a person who has unused ones.")}, Handler: http.HandlerFunc(m.addPasskey),
	}}
}

// linkRoutes are the overrides of the link of a user to another provider's sign-in, each on the caller's own record (a person's login, no Via):
// begin_link answers the nonce the identity proof must carry, once; link verifies the proof and makes the login_identity. Both answer 404 until
// [Identity.Linked] was called.
func (m *Identity) linkRoutes() []z0.Route {
	post := http.MethodPost
	return []z0.Route{{
		Method: post, Path: "/users/{id}/begin_link", ID: "begin_link_user", Status: http.StatusAccepted,
		Summary: "Ask for the nonce of a link to another provider's sign-in: it is answered once as challenge, and the provider's token must carry it",
		Body:    enrolBody, Answer: z0.Body{z0.String("challenge"), z0.Int("expires_in")}, Handler: http.HandlerFunc(m.beginLink),
	}, {
		Method: post, Path: "/users/{id}/link", ID: "link_user", Status: http.StatusCreated,
		Summary: "Link another provider's sign-in to the caller's account: the provider's token (proof) holds the nonce of begin_link and this API's audience",
		Body:    linkBody, Answer: z0.Body{z0.String("login_identity_id").NotEdge().Comment("The id of the login_identity the link made.")}, Handler: http.HandlerFunc(m.link),
	}}
}

// public is a route that needs no token; status 0 is 200.
func public(method, path, id, summary string, status int, h http.HandlerFunc, calls ...string) z0.Route {
	return z0.Route{Method: method, Path: path, ID: id, Summary: summary, Status: status, Public: true, Calls: calls, Handler: h}
}

// guards are what a page or a form of the provider is served behind: read sets the headers of secure, write adds net/http's
// CrossOriginProtection (a write a browser sends from another origin is refused).
func guards() (read, write func(http.HandlerFunc) http.HandlerFunc) {
	cop := http.NewCrossOriginProtection()
	return func(h http.HandlerFunc) http.HandlerFunc { return secure(h).ServeHTTP },
		func(h http.HandlerFunc) http.HandlerFunc { return secure(cop.Handler(h)).ServeHTTP }
}

// signInRoutes are the S routes: the sign-in of a person by the API, which the handlers answer with a token pair.
func (m *Identity) signInRoutes() []z0.Route {
	p, post := m.cfg.Prefix, http.MethodPost
	return []z0.Route{
		withBody(signupBody, public(post, p+"/signup", "signup", "Sign up (when the application, or the client the body names, allows it) with a password or another provider's proof; the answer is the same for a new and a known address", http.StatusAccepted, m.signup, "create_user")),
		withBody(credentialsBody, public(post, p+"/login", "login", "Log in with an email and a password; a user with a second factor is answered 401 mfa_required with a challenge", 0, m.login, "create_session")),
		withBody(mfaLoginBody, public(post, p+"/login/mfa", "login_mfa", "The second step of a login: the challenge with a code of the authenticator or with a recovery code, which a person with only passkeys has too", 0, m.loginMFA, "create_session")),
		withBody(passkeyOptionsBody, public(post, p+"/login/passkey/options", "login_passkey_options", "The options of a sign-in with a passkey (WebAuthn PublicKeyCredentialRequestOptionsJSON), the same for everybody but the challenge; with the challenge of a login's second step, for that step", 0, m.passkeyOptions)),
		public(post, p+"/login/passkey", "login_passkey", "Sign in with a passkey (WebAuthn AuthenticationResponseJSON), or, with the challenge of a login's second step, answer it", 0, m.passkeyLogin, "create_session"),
		withBody(enrolChallengeBody, public(post, p+"/login/mfa/enrol", "login_mfa_enrol", "Set up the second factor a login is refused for: the secret of a new authenticator and its otpauth link", http.StatusCreated, m.loginEnrol)),
		withBody(enrolConfirmBody, public(post, p+"/login/mfa/enrol/confirm", "login_mfa_enrol_confirm", "Confirm the new authenticator with its first code: the pair of the login and the recovery codes, shown once", 0, m.loginEnrolConfirm, "confirm_authenticator_user", "create_session")),
		withBody(otpBody, public(post, p+"/otp", "otp", "Ask for a code by mail, to verify an address or to reset a password; the answer is the same for every address", http.StatusAccepted, m.otp)),
		withBody(verifyBody, public(post, p+"/otp/verify", "otp_verify", "Prove an address with the code of a mail: verify an address, reset a password or complete a change of address. After a reset, a person with one recovery code left signs in with the new password and gives it there: a login that began with a mail changes no credential", 0, m.otpVerify, "verify_email_user", "confirm_email_change_user")),
		withBody(inviteBody, public(post, p+"/invitations/accept", "accept_invitation_by_token", "Accept an invitation with the token of its mail; no session is started", http.StatusNoContent, m.acceptInvitation, "accept_invitation")),
	}
}

// tokenRoutes are the token and the revocation (RFC 6749 6, RFC 7009), which authenticate a client themselves (Authorization). With the
// provider only the pair at the root of the host is mounted, and a script of a registered origin may call it; without it, the pair under Prefix.
func (m *Identity) tokenRoutes() []z0.Route {
	token, revoke := m.logged("token", true, m.token), m.logged("revoke", false, m.revoke)
	if !m.provider() {
		p := m.cfg.Prefix
		t, r := public(http.MethodPost, p+"/token", "token", "Exchange a refresh token for a new access token and a new refresh token (the old one is used up)", 0, token),
			public(http.MethodPost, p+"/revoke", "revoke", "Revoke a token (RFC 7009)", 0, revoke)
		t.Authorization, r.Authorization = true, true
		t.Form, r.Form, t.Body, r.Body = true, true, tokenForm, revokeForm
		return []z0.Route{t, r}
	}
	cop := http.NewCrossOriginProtection()
	pair := func(path, id, summary string, b z0.Body, h http.HandlerFunc) z0.Route { // another origin's script: cors.go
		r := public(http.MethodPost, path, id, summary, 0, secure(m.registeredOrigin(cop, h)).ServeHTTP)
		r.Authorization, r.CrossOrigin, r.Form, r.Body = true, true, true, b
		return r
	}
	return []z0.Route{
		pair(tokenPath, "token", "The token endpoint (RFC 6749 3.2): the code, refresh token and client credentials grants", tokenForm, token),
		pair(revokePath, "revoke", "Revoke a token (RFC 7009)", revokeForm, revoke),
	}
}

// pageRoutes are the G routes: the pages of the provider and their forms, each behind the CSRF token and the headers of secure.
func (m *Identity) pageRoutes() []z0.Route {
	read, write := guards()
	get, post := http.MethodGet, http.MethodPost
	return []z0.Route{
		public(get, loginPath, "login_page", "The login page of an authorization request, or of a page of the application (return)", 0, read(m.loginPage)),
		public(post, loginPath, "login_submit", "The login form", 0, write(m.loginSubmit), "create_session"),
		public(post, mfaPath, "mfa_submit", "The form of the second step of a login", 0, write(m.mfaSubmit), "create_session"),
		public(post, mfaPath+"/enrol", "mfa_enrol_submit", "The form that turns on the second factor of a login", 0, write(m.enrolSubmit), "enrol_authenticator_user", "confirm_authenticator_user", "create_session"),
		public(post, loginPath+"/passkey", "login_passkey_submit", "The login page's sign-in with a passkey (the AuthenticationResponseJSON its script made)", 0, write(m.passkeySubmit(false)), "create_session"),
		public(post, mfaPath+"/passkey", "mfa_passkey_submit", "The second step of a login answered with a passkey (the AuthenticationResponseJSON the page's script made)", 0, write(m.passkeySubmit(true)), "create_session"),
		public(get, consentPath, "consent_page", "The consent page of an authorization request", 0, read(m.consentPage)),
		public(post, consentPath, "consent_submit", "The consent form: approve or deny", 0, write(m.consentSubmit), "create_oauth_grant", "widen_oauth_grant"),
		public(post, logoutPath, "logout", "Sign out of this browser", 0, write(m.logout)),
		public(get, forgotPath, "forgot_page", "The page of a forgotten password", 0, read(m.forgotPage)),
		public(post, forgotPath, "forgot_submit", "The forms of a forgotten password: the address a code is mailed to, then the code with a new password", 0, write(m.forgotSubmit), "verify_email_user"),
		public(get, signupPath, "signup_page", "The page of an account to make, where the client the person comes through is open; 404 where it is not", 0, read(m.signupPage)),
		public(post, signupPath, "signup_submit", "The forms of an account to make: an address and a password, then the code of the mail, which signs the person in", 0, write(m.signupSubmit), "create_user", "verify_email_user", "create_session"),
		public(get, invitationPath, "invitation_page", "The page of an invitation, the link of its mail (token, client_id): opening it does nothing", 0, read(m.invitationPage)),
		public(post, invitationPath, "invitation_submit", "Accept an invitation with a password; no session is started", 0, write(m.invitationSubmit), "accept_invitation"),
		public(get, accountPath, "account_page", "The account page: the password, the second factor, the passkeys, the connected applications and the sessions", 0, read(m.accountGet), "list_sessions", "list_oauth_grants", "list_passkeys"),
		public(get, accountPassword, "account_password_page", "The page of a new password", 0, read(m.passwordPage)),
		public(post, accountPassword, "account_password_submit", "Change the password of the account, with the one it has now", 0, write(m.passwordSubmit), "change_password_user"),
		public(get, accountPasskey, "account_passkey_page", "The page of a new passkey: opening it begins nothing", 0, read(m.passkeyPage)),
		public(post, accountPasskey, "account_passkey_submit", "Add a passkey to the account (the RegistrationResponseJSON the page's script made)", 0, write(m.passkeyAdd), "add_passkey_user"),
		public(post, accountOptions, "account_passkey_options", "The options of a new passkey, for the script of its page", 0, write(m.passkeyBegin), "begin_passkey_user"),
		public(get, passkeyRename, "account_passkey_rename_page", "The page of another name for a passkey of the account", 0, read(m.renamePage)),
		public(post, passkeyRename, "account_passkey_rename", "Give a passkey of the account another name", 0, write(m.renameSubmit), "patch_passkey"),
		public(get, passkeyRemove, "account_passkey_remove_page", "The question before a passkey of the account is removed", 0, read(m.removePage)),
		public(post, passkeyRemove, "account_passkey_remove", "Remove a passkey of the account", 0, write(m.removeSubmit), "delete_passkey"),
		public(get, accountCodes, "account_codes_page", "The page that makes new recovery codes: opening it makes none", 0, read(m.codesPage)),
		public(post, accountCodes, "account_codes_submit", "Make new recovery codes for the account, shown once", 0, write(m.codesSubmit), "regenerate_recovery_codes_user"),
		public(post, accountRevoke, "account_revoke", "Disconnect an application", 0, write(m.accountRevokeApp), "delete_oauth_grant"),
		public(post, accountEnd, "account_end", "End a session", 0, write(m.accountEndSession), "delete_session"),
	}
}

// protocolRoutes are the P routes of the provider, but the token pair: authorize, end_session, introspection, registration and userinfo.
func (m *Identity) protocolRoutes() []z0.Route {
	read, write := guards()
	get, post := http.MethodGet, http.MethodPost
	introspect := public(post, introspectPath, "introspect", "Ask whether a token is valid for this resource server (RFC 7662); a confidential client authenticates as at /token", 0, write(m.logged("introspect", false, m.introspect)))
	introspect.Authorization, introspect.Form, introspect.Body = true, true, introspectForm
	// the two forms are not behind cop: a client and a relying party post them from their own site as a navigation; each answers such a one with a 303
	// to its own GET and reads no cookie of it (ownPage, logout.go). CrossSite, never CrossOrigin: no CORS at the authorization endpoint (RFC 9700 section 2.6)
	authorize := public(post, authorizePath, "authorize_post", "The authorization request sent as a form (OpenID Connect Core 3.1.2.1)", 0, read(m.authorizePost))
	end := public(post, endSessionPath, "end_session_post", "RP-Initiated Logout as a form", 0, read(m.endSessionPost))
	authorize.CrossSite, end.CrossSite = true, true
	rs := []z0.Route{
		introspect,
		public(post, registerPath, "register", "Register a client (RFC 7591)", http.StatusCreated, write(m.register), "create_oauth_client"),
		public(get, authorizePath, "authorize", "The authorization request (RFC 6749 3.1)", 0, read(m.authorize)),
		authorize,
		public(get, endSessionPath, "end_session", "RP-Initiated Logout", 0, read(m.endSessionGet)),
		end,
	}
	for _, u := range []struct{ method, id, summary string }{
		{get, idUserinfo, "The claims of the user an access token was issued for (OpenID Connect Core 5.3), read with GET"},
		{post, idUserinfoPost, "The claims of the user an access token was issued for (OpenID Connect Core 5.3), read with POST"},
	} { // behind the token, and its scope: the one WithAuth reads the Authorization header of
		rs = append(rs, z0.Route{Method: u.method, Path: userinfoPath, ID: u.id, Summary: u.summary, CrossOrigin: true, Handler: http.HandlerFunc(m.userinfo)})
	}
	return rs
}
