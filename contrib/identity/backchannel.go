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
// and so does a 400, a 404, a 405 or a 410 (§2.8: a 400 is the client's final answer; the others say the address takes no logout token, and another
// try gets the same answer); any other answer, a time limit or a refused address is a failed try, and the row is dead after the handler's attempts.
//
// The handler's runners (bclRunners) are shared by every client and by the module's notices, so one client must not hold them (the BCL review's M1),
// and no client is held back by its own posts (H-D1, H-D7: a rule of one post at a time per client sent the client's waiting rows to one instant
// and left the runners idle between its posts). Each instance keeps the starts of its posts in flight, and for each client that failed or was
// slow the end of its last failed post, its last slow instant and the length of its last post (bclAdmit). A client is slow or failing while it
// failed and has not answered since, while a post to it took bclSlow or more less than bclPause ago, or while a post to it is in flight for
// bclSlow or more. A row of the client:
//   - waits for the end of the pause (z0.RetryAt: its attempt given back, M-D2) while the client's last post failed less than bclPause ago (§2.5:
//     delay a retransmission so as not to overwhelm the RP);
//   - waits for the probe while the client failed, has not answered since and has a post in flight: one post tries a failed client after its pause;
//   - waits for a slot of the slow lane while the client is slow or failing and the instance has bclRunners/2 posts in flight to slow or failing
//     clients (a post admitted to such a client, or one in flight for bclSlow or more: the review's M-D5). The slots are spaced by the client's
//     last post length over bclRunners/2, from the instant the lane is expected to have a place, so the waiting rows come due one by one at
//     the rate the lane frees (bclNext), not together; a failing client's rows share one slot, its probe's;
//   - is posted otherwise, beside any other post to the client.
//
// So a client that answers fast is posted to by every runner that claims its rows, and a slow one by as many as the slow lane has free; all the
// slow or failing clients together get a new post only while fewer than half the runners are theirs, so the other half stays for the fast
// clients and the notices, whatever the number of client ids; a failing client holds one runner for one probe after each pause. A row lives
// bclLife from its end, whatever its attempts: a client paused for ever has its rows end. The state is the process's own (a map, the list of the
// posts in flight, at most one per runner, and the next slot, under one mutex held for no I/O): no lock of the database, and each instance judges
// its own posts.
const (
	logoutAction = "backchannel_logout"                                 // the action of a delivery row (identity.session_ended)
	logoutEvent  = "http://schemas.openid.net/event/backchannel-logout" // the member of events that makes a JWT a logout token (§2.4)
	logoutTyp    = "logout+jwt"                                         // the header typ of a logout token (§2.4): never an ID token's, nor an application's (Sign refuses it)
	logoutLife   = 2 * time.Minute                                      // exp is iat plus this (§2.4: at most two minutes RECOMMENDED)
	maxLogoutURI = 2000
	bclPause     = time.Minute // how long a client whose post failed is sent nothing
	bclSlow      = time.Second // a post in flight this long, or a post that took this long, marks its client slow: it posts in the slow lane
	bclRunners   = 16          // the runners of a provider's handler: core's most
	// bclLife is how long a delivery row is tried, from the end it tells of: longer than the span of the handler's ten attempts (1 s + 16 s + ...
	// + 6561 s, about 4.3 h), so a client that fails at every try still gets its ten, and the bound of a row whose client's pauses gave its waits
	// back. §2.5 retransmits only after a recoverable error, delayed so as not to overwhelm the RP; a logout older than this tells of a session
	// the RP's own limits have long ended.
	bclLife = 6 * time.Hour
)

// logoutEnds are the answers that end a delivery row besides a 200 or a 204 (§2.8): the client refused the token (400), or its address takes none
// (404, 405, 410: a mistyped address, a page, an address gone for good, RFC 9110 15.5.11); another try of the same token gets the same answer.
var logoutEnds = []int{http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusGone}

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
	start := z0.At(ctx) // a delivery is of no request: z0's clock at this call
	if start.Sub(e.At) >= bclLife {
		slog.Warn("identity: a back-channel logout past its life: dropped with no request", "client_id", client, "id", e.ID, "ended", e.At)
		return nil
	}
	if isClientURL(client) && !m.cimdOn(ctx) { // documents are off: no request goes to the address of one
		return nil
	}
	if wait, ok := m.bclAdmit(client, start); !ok { // the client is paused, or slow with a post in flight: no request, the attempt given back
		return z0.RetryAt(wait)
	}
	posted, failed := false, false
	defer func() { m.bclEnd(client, start, z0.At(ctx), posted, failed) }()
	var now time.Time
	var uri, alg string
	if err := m.pool.QueryRow(ctx, logoutTargetSQL, client).Scan(&now, &uri, &alg); err != nil {
		return err
	}
	if uri == "" || checkLogoutURI(uri, m.fetch.port) != nil { // nothing to tell, or an address written past the checks: no request
		return nil
	}
	claims, err := mintLogout(m.cfg.Issuer, client, e.RecordID, sub, now)
	if err != nil {
		return err
	}
	tok, err := m.signWith(ctx, cmp.Or(alg, rs256), claims, logoutTyp)
	if err != nil {
		return err
	}
	status, err := m.fetch.post(ctx, uri, url.Values{"logout_token": {tok}})
	posted = true
	if err != nil || status != http.StatusOK && status != http.StatusNoContent && !slices.Contains(logoutEnds, status) {
		failed = true
		return cmp.Or(err, fmt.Errorf("the client answered %d to the back-channel logout", status))
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		slog.Warn("identity: a client refused a back-channel logout", "client_id", client, "status", status)
	}
	return nil
}

// bclClient is what an instance remembers of one client besides its posts in flight: the end of its last failed post (zero once a post to it was
// answered), the last instant it is known slow (the end of a post that took bclSlow or more, or the slot a row of it waits for), the length of
// its last post (est, within bclSlow and fetchTimeout: how long a post to it is expected to hold a runner; zero for none: bclEst),
// and, while it fails, the slot of the slow lane its probe waits for (next).
type bclClient struct {
	failed, slow, next time.Time
	est                time.Duration
}

// bclPost is a post in flight (Module.bclFlight, at most one per runner): its client, its start, and whether it was admitted to a client that was
// slow or failing.
type bclPost struct {
	client string
	start  time.Time
	held   bool
}

// bclAdmit says whether a row of client may be posted at now (its start is then recorded, for bclEnd), or else the instant the row waits for:
// the end of the client's pause; for a failed client's probe in flight, the instant it turns slow (bclSlow after its start) or, once slow, its
// time limit (fetchTimeout); or, for a slow or failing client while half the runners post to slow or failing clients, a slot of the slow lane.
// A row that waits spends no runner and, by z0.RetryAt, no attempt.
func (m *Module) bclAdmit(client string, now time.Time) (wait time.Time, ok bool) {
	m.bclMu.Lock()
	defer m.bclMu.Unlock()
	var oldest time.Time
	var ends []time.Time // when each post in flight to a slow or failing client (admitted to one, or in flight for bclSlow or more) is expected to end
	mine := false
	for _, p := range m.bclFlight {
		if p.client == client && (!mine || p.start.Before(oldest)) {
			mine, oldest = true, p.start
		}
		if p.held || now.Sub(p.start) >= bclSlow {
			ends = append(ends, p.start.Add(m.bclEst(p.client, now.Sub(p.start))))
		}
	}
	c := m.bcl[client]
	failing := c != nil && !c.failed.IsZero() // failed and not answered since
	switch {
	case failing && now.Before(c.failed.Add(bclPause)):
		return c.failed.Add(bclPause), false
	case failing && mine: // its probe is in flight
		if turns := oldest.Add(bclSlow); turns.After(now) {
			return turns, false
		}
		return oldest.Add(fetchTimeout), false
	}
	known := failing || c != nil && now.Before(c.slow.Add(bclPause)) || mine && now.Sub(oldest) >= bclSlow
	if known && len(ends) >= bclRunners/2 {
		if failing && c.next.After(now) { // its rows wait for one slot, its probe's
			return c.next, false
		}
		var age time.Duration // of its oldest post in flight
		if mine {
			age = now.Sub(oldest)
		}
		step := m.bclEst(client, age) / (bclRunners / 2) // the lane's share of a post to client
		slices.SortFunc(ends, time.Time.Compare)
		free := ends[len(ends)-bclRunners/2] // the lane has a place once all but bclRunners/2 - 1 of its posts have ended
		slot := latest(m.bclNext, free, now.Add(step))
		m.bclNext = slot.Add(step)
		if c == nil { // slow by its post in flight
			c = m.bclEntry(client)
		}
		if failing {
			c.next = slot
		} else { // turned away, it has shown nothing faster: it stays slow until its slot (a failed one stays failed until it answers)
			c.slow = latest(c.slow, slot)
		}
		return slot, false
	}
	m.bclFlight = append(m.bclFlight, bclPost{client: client, start: now, held: known})
	return now, true
}

// bclEst is how long a post to client is expected to hold a runner: its last post's length; when none is known, twice the age of its post in
// flight (at least bclSlow, at most fetchTimeout), the usual guess of a length of which only a lower bound is known. The age alone is short of
// it, so the rows scheduled by it would come due before the lane has a place and wait again; the time limit is far beyond it, so it would push
// the rows of a new client a whole try away each (under bclMu).
func (m *Module) bclEst(client string, age time.Duration) time.Duration {
	if c := m.bcl[client]; c != nil && c.est > 0 {
		return c.est
	}
	return min(max(2*age, bclSlow), fetchTimeout)
}

// bclEntry is a new entry of client in the map (under bclMu).
func (m *Module) bclEntry(client string) *bclClient {
	if m.bcl == nil {
		m.bcl = map[string]*bclClient{}
	}
	c := &bclClient{}
	m.bcl[client] = c
	return c
}

// latest is the latest of ts.
func latest(ts ...time.Time) time.Time { return slices.MaxFunc(ts, time.Time.Compare) }

// bclEnd records, at now, the end of the try of client that began at start: posted says a request was answered or failed (not a try that ended
// before its post: a read or a signature of this instance failed, which says nothing of the client), failed that it failed. A client with no post
// in flight and nothing to remember leaves no entry.
func (m *Module) bclEnd(client string, start, now time.Time, posted, failed bool) {
	m.bclMu.Lock()
	defer m.bclMu.Unlock()
	if i := slices.IndexFunc(m.bclFlight, func(p bclPost) bool { return p.client == client && p.start.Equal(start) }); i >= 0 {
		m.bclFlight = slices.Delete(m.bclFlight, i, i+1)
	}
	c := m.bcl[client]
	if c == nil && (failed || posted && now.Sub(start) >= bclSlow) {
		c = m.bclEntry(client)
	}
	if c == nil {
		return
	}
	if posted {
		c.est = min(max(now.Sub(start), bclSlow), fetchTimeout)
	}
	switch {
	case failed:
		c.failed = now
	case posted:
		c.failed, c.next = time.Time{}, time.Time{}
		if now.Sub(start) >= bclSlow {
			c.slow = latest(c.slow, now)
		}
	}
	m.bclForget(client, c, now)
}

// bclForget drops the entry of client when it holds nothing at now: no post in flight, no pause and no slow post within bclPause (under bclMu).
func (m *Module) bclForget(client string, c *bclClient, now time.Time) {
	if !slices.ContainsFunc(m.bclFlight, func(p bclPost) bool { return p.client == client }) && !now.Before(c.failed.Add(bclPause)) && !now.Before(c.slow.Add(bclPause)) {
		delete(m.bcl, client)
	}
}

// forgetLogoutClients drops, at the hourly Prune, the entries that hold nothing at now (a client that failed or was slow and was never posted to
// again): the map holds the clients that failed or were slow within the hour, and those with a post in flight.
func (m *Module) forgetLogoutClients(now time.Time) {
	m.bclMu.Lock()
	defer m.bclMu.Unlock()
	for client, c := range m.bcl {
		m.bclForget(client, c, now)
	}
}
