// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

// SET2 S06: ending a session from the account page asks `session` delete (audit I8), not a made-up oauth_grant record.

const (
	endAllowed = `{"key":"end-any","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"allow"}}`
	endDenied  = `{"key":"no-end","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"deny"}}` // the module's own delete (Prune: no actor) is a Need, so a deny row names who is refused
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

// The question of ending a session is a delete of `session` by the handler for the person (the rows judge it by kind, user, scopes and handler); no
// oauth_grant question is put. The page's claims (amr, auth_time) are not the rows' to read (M5): its 10-minute check is in code.
func TestEndSessionAsksSession(t *testing.T) {
	t.Parallel()
	m, pool, through, first, _ := reuseApp(t, endRows(endAllowed))
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	grants := &recording{say: true}
	m.grantsBy(grants)
	ag := loggedIn(t, m, through, first, "ann@example.com")
	fam := browserFamilies(t, m, ann)[0]
	if code := endOf(ag, fam); code != 200 || countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", fam) != 0 {
		t.Fatalf("ending the own session: %d", code)
	}
	if n := countWhere(t, pool, "sessions", "id = $1::uuid AND deleted_at IS NOT NULL", fam); n != 1 {
		t.Errorf("the record of the session is not deleted: %d", n)
	}
	if grants.op.Load() != nil {
		t.Errorf("an oauth_grant question was put: %v %v", grants.op.Load(), grants.grant.Load())
	}
}

// An id that is not a live session of the person (another's, unknown, no uuid) is the same 404, whatever the freshness; the ownership read is in code.
func TestEndSessionOfAnotherPersonIsNotFound(t *testing.T) {
	t.Parallel()
	m, pool, through, first, _ := reuseApp(t, endRows(endAllowed))
	signed(t, m, "ann@example.com", goodPassword, true)
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	ag := loggedIn(t, m, through, first, "ann@example.com")
	loggedIn(t, m, through, first, "bob@example.com")
	theirs := browserFamilies(t, m, bob)[0]
	for _, id := range []string{theirs, "00000000-0000-4000-8000-000000000001", "not-a-uuid"} {
		if code := endOf(ag, id); code != 404 {
			t.Errorf("ending %q: %d, want 404", id, code)
		}
	}
	if countWhere(t, pool, "identity.token", "family = $1::uuid AND revoked_at IS NULL", theirs) == 0 {
		t.Error("another person's session was ended")
	}
}

// A deny row on session delete refuses the end and the session lives.
func TestEndSessionDeniedByRow(t *testing.T) {
	t.Parallel()
	// a row lets the person get the session, as the shipped read-own does: with none the engine hides the record, and a refused delete is a 404, as for a grant
	m, pool, through, first, _ := reuseApp(t, endRows(`{"key":"read-any","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}},`+endDenied))
	ann := signed(t, m, "ann@example.com", goodPassword, true)
	m.grantsBy(&recording{say: true}) // the old question said yes: only the row of session may say no now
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
