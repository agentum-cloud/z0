// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"mime"
	"net/http"
)

// authorizePost is POST /authorize (OpenID Connect Core 3.1.2.1: the endpoint supports GET and POST). It changes nothing itself: it answers
// 303 to GET /authorize with the same parameters in the address, so every check is the GET's. Not a second call of authorize: the browser
// session cookie is SameSite=Lax and is not sent with a POST from the client's site, but it is with the top-level GET this answer leads to.
// It is not behind CrossOriginProtection (a client posts it from its own site) and reads no cookie.
func (m *Identity) authorizePost(w http.ResponseWriter, r *http.Request) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" {
		m.errorPage(w, http.StatusBadRequest, "the request is not valid: send the parameters as a form, and none in the address")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthorizeQuery)
	if err := r.ParseForm(); err != nil {
		m.errorPage(w, http.StatusBadRequest, "the request is not valid or is too long")
		return
	}
	w.Header().Set("Location", authorizePath+"?"+r.PostForm.Encode())
	w.WriteHeader(http.StatusSeeOther)
}
