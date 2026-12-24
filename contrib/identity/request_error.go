// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// requestError answers an error of an authorization request whose client and redirect address are known good (OpenID Connect Core 3.1.2.6,
// RFC 6749 4.1.2.1). Only a client the operator made (static) or trusts ever gets it at its address, with error, state and iss, and only once the
// user is authenticated (RFC 9700 4.11.2: authenticate the user first, redirect automatically only to an address the issuer trusts):
//   - a user signed in: the redirect now;
//   - nobody signed in: the request is stored with its error and the visitor goes to the login page, on the issuer; once signed in, proceed answers
//     the error through this function again (answerStored), with the client read then. Not for prompt=none (any copy, under an asked openid), which
//     never shows a page but this one, and not for a state too long to keep;
//   - every other case is the error page: a client anybody may register (api, dynamic, document) never receives a redirect.
//
// It is not promptError, whose condition is "signed in OR static or trusted" (a prompt=none that finds nobody signed in). No error_description:
// the page keeps the words. The state is echoed when the request sent exactly one. The caller passed the throttle of /authorize before: a
// stored request is a row.
// Law: OAuthSpec.request_error_after_login
func (m *Identity) requestError(w http.ResponseWriter, r *http.Request, c client, live bool, q url.Values, code, desc string) {
	state := ""
	if len(q["state"]) == 1 {
		state = q.Get("state")
	}
	operator := c.trusted || c.source == sourceStatic
	switch {
	case operator && live:
		p := url.Values{"error": {code}}
		if state != "" {
			p.Set("state", state)
		}
		m.redirectWith(w, q.Get("redirect_uri"), p)
	case operator && !askedNone(q) && len(state) <= maxOpaque:
		id, err := m.storeRequest(r.Context(), areq{client: c.id, redirect: q.Get("redirect_uri"), state: state, reqErr: code}, nil)
		if err != nil {
			m.busyPage(w, err)
			return
		}
		redirectTo(w, loginPath, id)
	default:
		// Law: OAuthSpec.request_error_page_unless_operator
		msg := "the application's request is not valid (" + code + ")"
		if desc != "" {
			msg += ": " + desc
		}
		m.errorPage(w, http.StatusBadRequest, msg)
	}
}

// askedNone says the request asks prompt=none under an asked openid, read from every copy of both: readOpenID, which reads prompt for good, may
// stop at an earlier error (a parameter sent twice, prompt=none with another value) before it does.
func askedNone(q url.Values) bool {
	holds := func(k, v string) bool {
		return slices.ContainsFunc(q[k], func(s string) bool { return slices.Contains(strings.Fields(s), v) })
	}
	return holds("scope", "openid") && holds("prompt", "none")
}

// answerStored answers a request that /authorize stored with its error (requestError, nobody signed in) once the user is signed in: it consumes
// the request, then answers the error through requestError with c, the client read after the login, so a trust withdrawn in between gets the page.
// A request already used, by this route or another, gets that page. The consume is one conditional UPDATE of the row it names, at READ COMMITTED:
// the anomaly it rules out is a request answered twice (two consumes racing), and the row lock with PostgreSQL's check of the WHERE again on the
// row's latest version lets one of them match (TestRacingConsumesOfAStoredErrorAnswerItOnce); SERIALIZABLE would add retries and predicate locks
// only (iso_rc_test.go, request_error_test.go).
func (m *Identity) answerStored(w http.ResponseWriter, r *http.Request, id string, a areq, c client) {
	var used bool
	err := m.readCommitted(r.Context(), func(tx pgx.Tx) error {
		tag, e := tx.Exec(r.Context(), `UPDATE auth_request SET consumed_at = now() WHERE digest = $1 AND consumed_at IS NULL AND expires_at > now()`, z0.DigestOf(id))
		used = tag.RowsAffected() == 1
		return e
	})
	switch {
	case err != nil:
		m.busyPage(w, err)
	case !used:
		m.errorPage(w, http.StatusBadRequest, "this request has already been used or has expired: start again from the application")
	default: // a request stored with no state has "", which requestError does not echo
		m.requestError(w, r, c, true, url.Values{"redirect_uri": {a.redirect}, "state": {a.state}}, a.reqErr, "")
	}
}
