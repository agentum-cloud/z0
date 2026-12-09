// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// SET2 S06: ending a session from the account page asks `session` delete (audit I8), not a made-up oauth_grant record.

const (
	endAllowed = `{"key":"end-any","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"allow"}}`
	endDenied  = `{"key":"no-end","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"deny"}}`
)

// endRows is the rows function of reuseApp for a table that has one row about delete.
func endRows(row string) func(cfx) string { return func(cfx) string { return row } }

// endOf posts the end of the session `fam` from the browser a (the page sets no token when the rows refuse the list, so the form token is made here).
func endOf(a *agent, fam string) int {
	a.cookies[cookieCSRF] = strings.Repeat("c", bodyLen+8)
	return a.do("POST", "/account/end", url.Values{"id": {fam}, "csrf": {a.cookies[cookieCSRF]}}).Code
}

func browserFamilies(t *testing.T, m *Module, user string) []string {
	t.Helper()
	rows, err := m.pool.Query(context.Background(), `SELECT family::text FROM identity.token WHERE kind = 'browser' AND actor = $1 ORDER BY created_at`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var f string
		if err = rows.Scan(&f); err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
	return out
}

// The question of ending a session is a delete of `session` with the session's own methods and login time; no oauth_grant question is put.
func TestEndSessionAsksSession(t *testing.T) {
	t.Parallel()
	m, pool, through, first, _ := reuseApp(t, endRows(endAllowed))
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	grants := &recording{asker: m.consent.(*asker), say: true}
	m.consent = grants
	var mu sync.Mutex
	var reqs []z0.Request
	var whos []z0.Principal
	real := m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, who z0.Principal) error {
		mu.Lock()
		reqs, whos = append(reqs, req), append(whos, who)
		mu.Unlock()
		return real(ctx, req, who)
	}
	ag := loggedIn(t, m, through, first, "ann@example.com")
	fam := browserFamilies(t, m, ann)[0]
	var authTime time.Time
	if err := pool.QueryRow(context.Background(), `SELECT auth_time FROM identity.token WHERE kind = 'browser' AND family = $1::uuid`, fam).Scan(&authTime); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	reqs, whos = nil, nil
	mu.Unlock()
	if code := endOf(ag, fam); code != 200 || countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", fam) != 0 {
		t.Fatalf("ending the own session: %d", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 1 || reqs[0].Resource != "session" || reqs[0].Op != z0.OpDelete || reqs[0].Old["user"] != ann {
		t.Fatalf("the question: %+v", reqs)
	}
	if _, named := reqs[0].Old["id"]; named { // the id the caller picked would make the answer an oracle for whether a session exists
		t.Errorf("the question names the id of the session: %v", reqs[0].Old)
	}
	if whos[0].Kind != z0.KindPerson || whos[0].Actor != ann || whos[0].Claims["auth_time"] != authTime.Unix() || !strings.Contains(strings.Join(anyStrings(whos[0].Claims["amr"]), " "), "pwd") {
		t.Errorf("who asked: %+v (auth_time %d)", whos[0], authTime.Unix())
	}
	if grants.op.Load() != nil {
		t.Errorf("an oauth_grant question was put: %v %v", grants.op.Load(), grants.grant.Load())
	}
}

func anyStrings(v any) []string {
	s, _ := v.([]string)
	return s
}

// A deny row on session delete refuses the end and the session lives.
func TestEndSessionDeniedByRow(t *testing.T) {
	t.Parallel()
	m, pool, through, first, _ := reuseApp(t, endRows(endDenied))
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	m.consent = &recording{asker: m.consent.(*asker), say: true} // the old question said yes: only the row of session may say no now
	ag := loggedIn(t, m, through, first, "ann@example.com")
	fam := browserFamilies(t, m, ann)[0]
	if code := endOf(ag, fam); code != 403 || countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", fam) == 0 {
		t.Errorf("a deny row: %d, the session lives: %v", code, countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", fam) > 0)
	}
}

// A table that allows every delete does not lift the 10-minute fresh login for ending another session (ASVS V7.5.2): that stays in Go.
func TestEndSessionStaleStillRefused(t *testing.T) {
	t.Parallel()
	m, pool, through, first, _ := reuseApp(t, endRows(endAllowed))
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	ag := loggedIn(t, m, through, first, "ann@example.com")
	loggedIn(t, m, through, first, "ann@example.com") // another browser of the same person
	fams := browserFamilies(t, m, ann)
	if len(fams) != 2 {
		t.Fatalf("two browser sessions expected: %v", fams)
	}
	other := fams[1]
	if _, err := pool.Exec(context.Background(), `UPDATE identity.token SET auth_time = now() - interval '11 minutes' WHERE kind = 'browser' AND family = $1::uuid`, fams[0]); err != nil {
		t.Fatal(err)
	}
	if code := endOf(ag, other); code != 403 || countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", other) == 0 {
		t.Fatalf("a stale login ends another session: %d", code)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE identity.token SET auth_time = now() WHERE kind = 'browser' AND family = $1::uuid`, fams[0]); err != nil {
		t.Fatal(err)
	}
	if code := endOf(ag, other); code != 303 || countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", other) != 0 {
		t.Errorf("a fresh login ends it: %d", code)
	}
}
