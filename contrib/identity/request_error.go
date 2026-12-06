// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/url"
)

// requestError answers an error of an authorization request whose client and redirect address are known good (OpenID Connect Core 3.1.2.6,
// RFC 6749 4.1.2.1): with error, state and iss at that address when the user IS signed in and the client is one the operator made (static)
// or trusts, and with the error page for every other case. RFC 9700 4.11.2 asks the issuer to authenticate the user first and to redirect
// automatically only to an address it trusts: a client anybody may register (api, dynamic, document) never receives one. It is not
// promptError, whose condition is "signed in OR static or trusted" (a prompt=none that finds nobody signed in). No error_description: the page
// keeps the words. The state is echoed when the request sent exactly one.
func (m *Module) requestError(w http.ResponseWriter, r *http.Request, c client, live bool, q url.Values, code, desc string) {
	if !live || (!c.trusted && c.source != sourceStatic) {
		msg := "the application's request is not valid (" + code + ")"
		if desc != "" {
			msg += ": " + desc
		}
		errorPage(w, http.StatusBadRequest, msg)
		return
	}
	p := url.Values{"error": {code}}
	if len(q["state"]) == 1 {
		p.Set("state", q.Get("state"))
	}
	m.redirectWith(w, r, q.Get("redirect_uri"), p)
}
