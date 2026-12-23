// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http/httptest"
	"strings"
	"testing"
)

// ASVS V4.1.1: every answer of the module that has a body names its media type, and the type is what the body is. A text type names
// charset=utf-8; a JSON type (application/json, and the +json types) names no parameter (RFC 8259 11 registers none) and its body is JSON; an
// HTML page is a document. The answers: the two documents, the JWKS, the login page and an error page, the refusals of /token, /revoke and
// /introspect, the account API's problems, the app's 404 and 405, and the 403 of a cross-origin form.
func TestEveryAnswerNamesItsMediaType_Spec_ASVS_4_1_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	login := newAgent(t, m).do("GET", authz(c, chal), nil).Header().Get("Location")
	send := func(method, path, ct, body string, hdr ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "192.0.2.1:1234"
		req.Header.Set("Content-Type", ct)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		served(m).ServeHTTP(w, req)
		return w
	}
	const form, js = "application/x-www-form-urlencoded", "application/json"
	for name, w := range map[string]*httptest.ResponseRecorder{
		"the OpenID document":      get(m, "/.well-known/openid-configuration"),
		"the RFC 8414 document":    get(m, "/.well-known/oauth-authorization-server"),
		"the JWKS":                 get(m, "/.well-known/jwks.json"),
		"the login page":           get(m, login),
		"an error page":            get(m, "/authorize"),
		"a refusal of /token":      send("POST", "/token", form, "grant_type=nope"),
		"a refusal of /revoke":     send("POST", "/revoke", form, ""),
		"a refusal of /introspect": send("POST", "/introspect", form, "token=x"),
		"a login refused":          send("POST", "/auth/login", js, `{"email":"ann@example.com","password":"wrong password!"}`),
		"a body refused":           send("POST", "/auth/login", js, `{"x":1}`),
		"a change with no token":   send("POST", "/auth/password", js, `{"new":"a brand new password"}`),
		"the app's 404":            get(m, "/auth/nothing-here"),
		"the app's 405":            get(m, "/token"),
		"a cross-origin form":      send("POST", "/consent", form, "request=x", "Sec-Fetch-Site", "cross-site"),
	} {
		ct, body := w.Header().Get("Content-Type"), w.Body.Bytes()
		mt, params, err := mime.ParseMediaType(ct)
		switch {
		case len(body) == 0:
			t.Errorf("%s: %d with no body: the case checks nothing", name, w.Code)
		case err != nil:
			t.Errorf("%s: %d, Content-Type %q: %v", name, w.Code, ct, err)
		case strings.HasPrefix(mt, "text/"):
			if params["charset"] != "utf-8" || len(params) != 1 {
				t.Errorf("%s: %d, Content-Type %q, want charset=utf-8 alone", name, w.Code, ct)
			}
			if mt == "text/html" && !bytes.HasPrefix(bytes.ToLower(bytes.TrimSpace(body)), []byte("<!doctype html")) {
				t.Errorf("%s: %d, text/html that is no document: %.60s", name, w.Code, body)
			}
		case mt == "application/json" || strings.HasSuffix(mt, "+json"):
			if len(params) != 0 || !json.Valid(body) {
				t.Errorf("%s: %d, Content-Type %q with parameters %v or a body that is no JSON: %.60s", name, w.Code, ct, params, body)
			}
		default:
			t.Errorf("%s: %d, Content-Type %q is neither text nor JSON", name, w.Code, ct)
		}
	}
}
