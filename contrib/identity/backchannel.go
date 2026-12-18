// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentum-cloud/z0"
)

// OpenID Connect Back-Channel Logout 1.0, the provider's side (round table 102, A7). A session record lists the clients that got an ID token
// whose sid is the session (its field clients, appended by the redemption of a code: joinSQL). When the record ends, whoever ends it, the trigger
// identity.session_ended leaves one row in the outbox for each listed client that has a backchannel_logout_uri: the handler identity, the action
// backchannel_logout, the session as the record and the client and the user as the tags, nothing else. The module's handler delivers each row
// (deliverLogout): it reads the client's address again, signs a NEW logout token (a token signed at the end would have expired by a retry), and
// posts it through the one client of the addresses a stranger chose (cimdfetch.go). A 200 (or the 204 some frameworks answer for it) ends the row,
// and so does a 400, a 404 or a 405 (§2.8: a 400 is the client's final answer; a 404 or a 405 says the address takes no logout token, and another
// try gets the same answer); any other answer, a time limit or a refused address is a failed try, and the row is dead after the handler's attempts.
//
// The handler's runners are shared by every client and by the module's notices, so one client must not hold them (the BCL review's M1): a client
// has at most one post in flight (another row of it waits for that post's end, its attempt given back), and while its last post failed less than
// bclPause ago its rows fail at once with no request (an attempt spent, not 5 s of a runner). What a client costs is then its own failures, at most
// one try of 5 s a minute, never its number of rows. The state is the process's own (two sync.Maps keyed by the client): no lock of the database,
// and each instance of the app judges its own posts.
const (
	logoutAction = "backchannel_logout"                                 // the action of a delivery row (identity.session_ended)
	logoutEvent  = "http://schemas.openid.net/event/backchannel-logout" // the member of events that makes a JWT a logout token (§2.4)
	logoutTyp    = "logout+jwt"                                         // the header typ of a logout token (§2.4): never an ID token's, nor an application's (Sign refuses it)
	logoutLife   = 2 * time.Minute                                      // exp is iat plus this (§2.4: at most two minutes RECOMMENDED)
	maxLogoutURI = 2000
	bclPause     = time.Minute // how long a client whose post failed is sent nothing
	bclRunners   = 16          // the runners of a provider's handler: core's most
)

// logoutEnds are the answers that end a delivery row besides a 200 or a 204 (§2.8): the client refused the token (400), or its address takes none
// (404, 405: a mistyped address, a page); another try of the same token gets the same answer.
var logoutEnds = []int{http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed}

// checkLogoutURI judges a backchannel_logout_uri (§2.2) wherever a client gives one (the API's write, a registration, a document): an absolute https
// address with a host, no user and no fragment, on the one port the delivery's dialer connects to (port: 443; a test server has another), so a
// client is refused at its registration rather than accepted and never told.
func checkLogoutURI(s, port string) error {
	u, err := url.Parse(s)
	if err != nil || len(s) > maxLogoutURI || !utf8.ValidString(s) || !strings.HasPrefix(s, "https://") || strings.ContainsAny(s, "\\ \t\r\n#") ||
		u.User != nil || u.Opaque != "" || u.Hostname() == "" || (u.Port() != "" && u.Port() != port) {
		return errors.New("a backchannel_logout_uri is an absolute https address on port 443 with a host, and no user or fragment")
	}
	return nil
}

// logoutClaims is the claim set of a logout token (§2.4): iss, aud (the one client), iat, exp, a new jti for each try, events with the one member
// of a logout, and both sub and sid; never a nonce (§2.4 forbids it, so an ID token's check refuses it, and an ID token, which has no events, is
// never taken for one: Logout.id_token_not_logout).
type logoutClaims struct {
	Iss    string              `json:"iss"`
	Aud    string              `json:"aud"`
	Iat    int64               `json:"iat"`
	Exp    int64               `json:"exp"`
	Jti    string              `json:"jti"`
	Events map[string]struct{} `json:"events"`
	Sub    string              `json:"sub"`
	Sid    string              `json:"sid"`
}

// mintLogout is the claims of the logout token of session sid of user sub for client, at now.
// Law: Logout.mint_shape, Logout.jti_per_try
func mintLogout(issuer, client, sid, sub string, now time.Time) ([]byte, error) {
	return json.Marshal(logoutClaims{Iss: issuer, Aud: client, Iat: now.Unix(), Exp: now.Add(logoutLife).Unix(), Jti: randomID(16),
		Events: map[string]struct{}{logoutEvent: {}}, Sub: sub, Sid: sid})
}

// logoutTargetSQL reads, at a try, the database's clock (the instant of the token) and the client's backchannel_logout_uri now (empty for none:
// a client that is gone, or that dropped its address) with the algorithm of its ID tokens: a registered client's row, or a document's cache.
const logoutTargetSQL = `SELECT now(),
	coalesce((SELECT backchannel_logout_uri FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL),
	  (SELECT backchannel_logout_uri FROM client_metadata WHERE url = $1 AND deleted_at IS NULL), ''),
	coalesce((SELECT id_token_alg FROM oauth_clients WHERE client_id = $1 AND deleted_at IS NULL), '')`

// deliverLogout is one try of a delivery row e (the module's handler gives it the rows of logoutAction): one POST at most. nil ends the row; an
// error is a failed try, which the outbox runs again later, at most the handler's attempts in all.
// Law: Logout.tries_bounded, Logout.minted_accepted, Logout.signed_at_end_expires
func (m *Module) deliverLogout(ctx context.Context, e z0.Event) error {
	if len(e.Tags) != 2 || e.RecordID == "" {
		slog.Error("identity: a back-channel logout row that is not the module's shape: dropped", "id", e.ID) //mutant:equivalent drop-call the log line only: the row is dropped with no request either way
		return nil
	}
	client, sub := e.Tags[0], e.Tags[1]
	if isClientURL(client) && !m.cimdOn(ctx) { // documents are off: no request goes to the address of one
		return nil
	}
	var now time.Time
	var uri, alg string
	if err := m.pool.QueryRow(ctx, logoutTargetSQL, client).Scan(&now, &uri, &alg); err != nil {
		return err
	}
	if uri == "" || checkLogoutURI(uri, m.fetch.port) != nil { // nothing to tell, or an address written past the checks: no request
		return nil
	}
	if at, failed := m.bclFailed.Load(client); failed && time.Since(at.(time.Time)) < bclPause {
		return errors.New("the client's last back-channel logout failed less than a minute ago: no request")
	}
	if _, busy := m.bclBusy.LoadOrStore(client, struct{}{}); busy { // another runner is posting to the client: this row waits for that post's end
		return z0.RetryAt(time.Now().Add(fetchTimeout))
	}
	defer m.bclBusy.Delete(client)
	claims, err := mintLogout(m.cfg.Issuer, client, e.RecordID, sub, now)
	if err != nil {
		return err
	}
	tok, err := m.signWith(ctx, cmp.Or(alg, rs256), claims, logoutTyp)
	if err != nil {
		return err
	}
	status, err := m.fetch.post(ctx, uri, url.Values{"logout_token": {tok}})
	if err != nil || status != http.StatusOK && status != http.StatusNoContent && !slices.Contains(logoutEnds, status) {
		m.bclFailed.Store(client, time.Now())
		return cmp.Or(err, fmt.Errorf("the client answered %d to the back-channel logout", status))
	}
	m.bclFailed.Delete(client)
	if status != http.StatusOK && status != http.StatusNoContent {
		slog.Warn("identity: a client refused a back-channel logout", "client_id", client, "status", status)
	}
	return nil
}

// forgetLogoutFailures drops the failures older than bclPause (the hourly Prune): a client that is never posted to again leaves no entry behind.
func (m *Module) forgetLogoutFailures() {
	m.bclFailed.Range(func(client, at any) bool {
		if time.Since(at.(time.Time)) >= bclPause {
			m.bclFailed.CompareAndDelete(client, at)
		}
		return true
	})
}
