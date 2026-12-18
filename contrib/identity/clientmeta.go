// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The client metadata of a registration (RFC 7591) and of a Client ID Metadata Document (draft-ietf-oauth-client-id-metadata-document) is read
// by ONE function, [checkMeta]. Everything it does not name is ignored: not stored, not echoed, never fetched (the URIs logo_uri, client_uri,
// tos_uri, policy_uri and jwks_uri are never shown and never dereferenced; software_statement, software_id and software_version are not
// supported: RFC 7591 2 and 3.1.1 let a server ignore them, so a registration carrying them is judged by its other members alone).

// regMeta is what a registration or a document comes to once it is checked.
type regMeta struct {
	name       string
	redirects  []string
	postLogout []string // post_logout_redirect_uris (RP-Initiated Logout 3.1)
	scopes     []string // what the client may ask for: declared scopes only, offline_access only with the refresh_token grant
	grantTypes []string
	appType    string
	idAlg      string // id_token_signed_response_alg: empty is RS256
	logoutURI  string // backchannel_logout_uri (Back-Channel Logout 2.2): empty for none
	sidNeeded  bool   // backchannel_logout_session_required: every logout token carries sid anyway
}

// metaError is a refusal with its RFC 7591 3.2.2 code: invalid_redirect_uri or invalid_client_metadata.
type metaError struct{ code, desc string }

func (e *metaError) Error() string { return e.code + ": " + e.desc }

func bad(code, f string, a ...any) *metaError { return &metaError{code, fmt.Sprintf(f, a...)} }

var (
	supportedGrants    = []string{"authorization_code", "refresh_token"}
	supportedResponses = []string{"code"}
	secretMethods      = []string{"client_secret_basic", "client_secret_post", "client_secret_jwt"}
	privateJWKMembers  = []string{"d", "p", "q", "dp", "dq", "qi", "k", "oth"}
)

// strList reads an optional member that is a list of strings.
func strList(doc map[string]any, k string) (list []string, present bool, err *metaError) {
	v, ok := doc[k]
	if !ok || v == nil {
		return nil, false, nil
	}
	l, isList := v.([]any)
	if !isList {
		return nil, true, bad("invalid_client_metadata", "%s is a list of strings", k)
	}
	for _, e := range l {
		s, isStr := e.(string)
		if !isStr || len(s) > 200 {
			return nil, true, bad("invalid_client_metadata", "%s is a list of strings", k)
		}
		list = append(list, s)
	}
	return list, true, nil
}

// checkMeta judges the metadata doc: for a dynamic registration (cimd false) and for a document (cimd true). The two differ in what they do with
// a value this server does not support: a registration that asks for one is refused (RFC 7591 2.1), a document is intersected with what the
// server supports and refused only when nothing is left (CIMD 6). Both give a PUBLIC client: a shared secret is refused outright (RFC 6749
// 10.1, CIMD 4.1) and no member of the document can ask for trust, a ceiling or the end of PKCE: those are not read at all.
func (m *Module) checkMeta(doc map[string]any, cimd bool) (rm regMeta, _ *metaError) {
	for _, k := range []string{"client_secret", "client_secret_expires_at"} { // CIMD 4.1: refused in a document; a registrant never chooses one either
		if _, ok := doc[k]; ok {
			return rm, bad("invalid_client_metadata", "a client secret is never part of the metadata: the client is public")
		}
	}
	_, jwks := doc["jwks"]
	_, jwksURI := doc["jwks_uri"]
	if jwks && jwksURI {
		return rm, bad("invalid_client_metadata", "jwks and jwks_uri are not both present (RFC 7591 2)")
	}
	if cimd && jwks { // CIMD 4.1: no private key material; the keys of a client are not used (private_key_jwt is not supported)
		if set, ok := doc["jwks"].(map[string]any); ok {
			keys, _ := set["keys"].([]any)
			for _, k := range keys {
				if km, ok := k.(map[string]any); ok && slices.ContainsFunc(privateJWKMembers, func(p string) bool { _, has := km[p]; return has }) {
					return rm, bad("invalid_client_metadata", "the jwks holds private key material")
				}
			}
		}
	}
	// the authentication method: none, and only none (CIMD 5: none when neither property is present, never the default of RFC 7591)
	methods, hasList, err := strList(doc, "token_endpoint_auth_methods_supported")
	if err != nil {
		return rm, err
	}
	if one, ok := doc["token_endpoint_auth_method"]; ok {
		s, isStr := one.(string)
		if !isStr {
			return rm, bad("invalid_client_metadata", "token_endpoint_auth_method is a string")
		}
		if hasList && !slices.Contains(methods, s) {
			return rm, bad("invalid_client_metadata", "token_endpoint_auth_method is among token_endpoint_auth_methods_supported")
		}
		methods, hasList = append(methods, s), true
	}
	if slices.ContainsFunc(methods, func(s string) bool { return slices.Contains(secretMethods, s) }) {
		return rm, bad("invalid_client_metadata", "a client made through registration or a document is public: no shared secret method")
	}
	if hasList && !slices.Contains(methods, authNone) { // only a method this server does not support (private_key_jwt)
		return rm, bad("invalid_client_metadata", "token_endpoint_auth_method none is the only one supported")
	}
	// grant and response types
	grants, hasGrants, err := strList(doc, "grant_types")
	if err != nil {
		return rm, err
	}
	resps, hasResps, err := strList(doc, "response_types")
	if err != nil {
		return rm, err
	}
	if !hasGrants {
		grants = []string{"authorization_code"}
	}
	if !hasResps {
		resps = []string{"code"}
	}
	if cimd {
		grants = slices.DeleteFunc(grants, func(g string) bool { return !slices.Contains(supportedGrants, g) })
		resps = slices.DeleteFunc(resps, func(g string) bool { return !slices.Contains(supportedResponses, g) })
	} else if slices.ContainsFunc(grants, func(g string) bool { return !slices.Contains(supportedGrants, g) }) || slices.ContainsFunc(resps, func(g string) bool { return !slices.Contains(supportedResponses, g) }) {
		return rm, bad("invalid_client_metadata", "grant_types are authorization_code and refresh_token, response_types is code")
	}
	grants, resps = slices.Compact(slices.Sorted(slices.Values(grants))), slices.Compact(slices.Sorted(slices.Values(resps)))
	if len(grants) == 0 || len(resps) == 0 || !slices.Contains(grants, "authorization_code") { // RFC 7591 2.1: a code response needs the code grant
		return rm, bad("invalid_client_metadata", "the client must use the authorization_code grant with the response type code")
	}
	rm.grantTypes = grants
	// redirect addresses: required, each judged as the operator's own are (S1b), and https only for a web client
	if rm.appType, _ = doc["application_type"].(string); doc["application_type"] != nil && rm.appType != "web" && rm.appType != "native" {
		return rm, bad("invalid_client_metadata", "application_type is web or native")
	}
	if err := checkRedirects(doc["redirect_uris"]); err != nil {
		return rm, bad("invalid_redirect_uri", "%s", err.Error())
	}
	for _, r := range doc["redirect_uris"].([]any) {
		rm.redirects = append(rm.redirects, r.(string))
	}
	if rm.appType == "web" && slices.ContainsFunc(rm.redirects, func(r string) bool { return !strings.HasPrefix(r, "https://") }) {
		return rm, bad("invalid_redirect_uri", "a web client has https redirect addresses only")
	}
	if err := m.logoutMeta(doc, &rm); err != nil {
		return rm, err
	}
	// the name: plain text; shown only after the host of the client
	if n, ok := doc["client_name"]; ok {
		s, isStr := n.(string)
		if !isStr || len(s) > 100 || !utf8.ValidString(s) || strings.IndexFunc(s, func(r rune) bool { return isHidden(r) }) >= 0 {
			return rm, bad("invalid_client_metadata", "client_name is plain text of at most 100 bytes")
		}
		rm.name = strings.TrimSpace(s)
	} else if cimd {
		return rm, bad("invalid_client_metadata", "a document has a client_name")
	}
	if rm.name == "" {
		rm.name = "(no name)"
	}
	// scopes: what the application declares; none asked is every one
	allowed := slices.Clone(m.declaredScopes())
	rm.scopes = allowed
	if sv, ok := doc["scope"]; ok {
		s, isStr := sv.(string)
		if !isStr || len(s) > 2000 {
			return rm, bad("invalid_client_metadata", "scope is a string")
		}
		rm.scopes = slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(strings.Fields(s)))), func(x string) bool { return !slices.Contains(allowed, x) })
		if len(rm.scopes) == 0 && len(strings.Fields(s)) > 0 {
			return rm, bad("invalid_client_metadata", "none of the scopes asked for is one this server has")
		}
	}
	// the algorithm of the ID tokens (OpenID Registration 2): one this server signs with; none and the HMAC ones are never signed or accepted (RFC 8725 3.1,
	// 3.2). A document (cimd) may name RS256 only: its client is not kept in a table that has the column.
	if v, ok := doc["id_token_signed_response_alg"]; ok && v != nil {
		s, isStr := v.(string)
		if !isStr || !slices.Contains(m.algs(), s) || (cimd && s != rs256) {
			return rm, bad("invalid_client_metadata", "id_token_signed_response_alg is an algorithm this server signs ID tokens with (RS256 for a client metadata document)")
		}
		rm.idAlg = s
	}
	if !slices.Contains(grants, "refresh_token") { // no refresh grant: a refresh token is issued only with offline_access (S1b), which the client does not get
		rm.scopes = slices.DeleteFunc(rm.scopes, func(s string) bool { return s == "offline_access" })
	}
	return rm, nil
}

// logoutMeta reads the members of the two logouts into rm (its appType read already): post_logout_redirect_uris (RP-Initiated Logout 3.1, judged
// as redirect_uris are, https only for a web client), backchannel_logout_uri (Back-Channel Logout 2.2: an absolute https address with no fragment
// on the one port the delivery's dialer connects to; BCL-8: refused here rather than accepted and never delivered) and
// backchannel_logout_session_required, a boolean (a true one changes nothing: every logout token has sid).
func (m *Module) logoutMeta(doc map[string]any, rm *regMeta) *metaError {
	if v := doc["post_logout_redirect_uris"]; v != nil {
		if err := checkPostLogout(v, true); err != nil {
			return bad("invalid_client_metadata", "post_logout_redirect_uris: %s", err.Error())
		}
		for _, r := range v.([]any) {
			rm.postLogout = append(rm.postLogout, r.(string))
		}
		if rm.appType == "web" && slices.ContainsFunc(rm.postLogout, func(r string) bool { return !strings.HasPrefix(r, "https://") }) {
			return bad("invalid_client_metadata", "a web client has https post_logout_redirect_uris only")
		}
	}
	if v, ok := doc["backchannel_logout_uri"]; ok && v != nil {
		s, isStr := v.(string)
		if !isStr {
			return bad("invalid_client_metadata", "backchannel_logout_uri is a string")
		}
		if err := checkLogoutURI(s, m.fetch.port); err != nil {
			return bad("invalid_client_metadata", "backchannel_logout_uri: %s", err.Error())
		}
		rm.logoutURI = s
	}
	if v, ok := doc["backchannel_logout_session_required"]; ok && v != nil {
		b, isBool := v.(bool)
		if !isBool {
			return bad("invalid_client_metadata", "backchannel_logout_session_required is a boolean")
		}
		rm.sidNeeded = b
	}
	return nil
}

// jsonList is a list of strings as a JSON array, never null.
func jsonList(l []string) string {
	b, _ := json.Marshal(append([]string{}, l...))
	return string(b)
}

// isHidden says r is a character a name should not carry: a control (Cc), a format character (Cf: the bidirectional controls of UAX #9 that reorder the text
// shown after the name, the zero-width ones, the invisible tags) or a line or paragraph separator (Zl, Zp). A name that has one is refused.
func isHidden(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) }
