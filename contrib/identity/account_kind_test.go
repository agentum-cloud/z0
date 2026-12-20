// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// G-K3 (Accounts.login_subject_person) and the liveness of what a person held (identity.session_live): from a store where a user who is no person
// holds a login's pair, a browser session and its session record, live and above every cut (the kind was a person's when they were made), the
// issue of a login's pair is refused by its own statement (insAccess: identity.can_login is the one condition that is false), the access token
// no longer authenticates, the browser session is not live and its last use is not written, and /authorize issues no code from it.
func TestGK3TheLoginPairAndTheBrowserOfANonPersonAreDead(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := signedIn(t, m, c, "ann@example.com") // its browser session made a code once
	cookie, digest, family := browserOf(t, m, uid)
	ctx := appCtx(m)
	p, err := m.loginPair(ctx, uid, storedHash(t, pool, uid), amrPassword)
	if err != nil {
		t.Fatal(err)
	}
	issue := func() error { // a login's pair on the live session record of the browser session, in a transaction rolled back
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		g := grant{family: newUUID(), session: family, actor: uid, scopes: m.opt.scopes, aud: m.audiences(), amr: []string{amrPassword}, kind: string(z0.KindPerson)}
		_, err = m.insertPair(ctx, tx, g, g.aud)
		return err
	}
	if err := issue(); err != nil {
		t.Fatalf("the control, a person's pair: %v", err)
	}
	exec(t, pool, `UPDATE users SET person = false WHERE id = $1`, uid)
	exec(t, pool, `UPDATE token SET used_at = now() - interval '2 minutes' WHERE digest = $1`, digest) // stale: a use writes it
	var canAct, recordLive, aboveCut bool
	if err := pool.QueryRow(ctx, `SELECT identity.can_act($1::uuid), EXISTS (SELECT 1 FROM sessions WHERE id = $2::uuid AND deleted_at IS NULL),
		now() > identity.cut('S', $1::uuid)`, uid, family).Scan(&canAct, &recordLive, &aboveCut); err != nil || !canAct || !recordLive || !aboveCut {
		t.Fatalf("the store: can act %v, the record live %v, above the cut %v: %v", canAct, recordLive, aboveCut, err)
	}
	if err := issue(); !errors.Is(err, errCannotAct) {
		t.Errorf("a login's pair for the non-person: %v, want errCannotAct", err)
	}
	if _, err := m.Verify(ctx, p.access); err == nil {
		t.Error("the login's access token still authenticates")
	}
	if _, ok, err := m.browser(withCookie(cookie)); ok || err != nil {
		t.Errorf("the browser session: live %v, %v", ok, err)
	}
	if n := countWhere(t, pool, "token", "digest = $1 AND used_at > now() - interval '1 minute'", digest); n != 0 {
		t.Error("the use of the browser session was written")
	}
	codes := countWhere(t, pool, "token", "kind = 'code'")
	_, chal := pkce()
	if w := a.do("GET", authz(c, chal), nil); strings.Contains(w.Header().Get("Location"), "code=") {
		t.Errorf("/authorize from the browser session: %d %s", w.Code, w.Header().Get("Location"))
	}
	if n := countWhere(t, pool, "token", "kind = 'code'"); n != codes {
		t.Errorf("%d codes, were %d", n, codes)
	}
}
