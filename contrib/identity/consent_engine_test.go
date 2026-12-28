// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// A consent is ONE z0.Do as the person: the grant is created, or its scopes widened, by the engine (the rows of oauth_grant for the person, the
// Hook, the outbox row), never by a statement of the module.

const (
	// the rows of an app that lets a person consent for themselves at any kind (a client's ceiling lowers the kind of the consent: the rig's
	// rows of testdata/tables.json name person only)
	personCreates = `{"key":"person-creates","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	personPatches = `{"key":"person-widens","when":{"all":[{"field":"$request.action","eq":"widen"},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	allowEveryOne = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
)

// consentRig is a provider with ann signed in, an app whose consent rows of oauth_grant are rows (in place of the rig's consent), and a
// handler that hears every write of a grant.
func consentRig(t *testing.T, rows ...string) (m *Identity, pool *pgxpool.Pool, uid string, c cfx) {
	t.Helper()
	m, pool, _ = pm(t)
	uid = signed(t, m, "ann@example.com", goodPassword, true)
	servedWith(m, platformtest.Fixture([]byte(grantRows(rows...))), grantsHeard())
	return m, pool, uid, newClient(t, pool, nil)
}

func TestAConsentLeavesTheOutboxRowOfTheCreateAndOfTheWidening(t *testing.T) {
	t.Parallel()
	m, pool, uid, c := consentRig(t, personCreates, personPatches)
	a := browse(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("the first consent: %d %v", w.Code, w.Header())
	}
	rows := `SELECT count(*) FROM z0_outbox o JOIN oauth_grants g ON g.id = o.record_id WHERE o.resource = 'oauth_grant' AND o.op = $1 AND o.handler = 'grants'
		AND o.actor = $2 AND g.actor_id::text = $2 AND g.version = $3`
	if n := countRows(t, pool, rows, "create", uid, 1); n != 1 {
		t.Errorf("%d outbox rows of the create by the person, want 1", n)
	}
	if code, w := a.code(c, "ann@example.com", chal, "scope", "notes:write"); code == "" {
		t.Fatalf("the widening: %d %v", w.Code, w.Header())
	}
	if n := countRows(t, pool, rows, "patch", uid, 2); n != 1 {
		t.Errorf("%d outbox rows of the widening by the person, want 1", n)
	}
	if got := grants(t, pool, uid); len(got) != 1 || got[0] != c.id+" "+apiRes+" notes:read notes:write" {
		t.Errorf("the grants: %q", got)
	}
}

// With no row that lets the person create (or widen) a grant the consent fails loudly: a 403 page, a log line, no grant written, no code, no outbox row.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAConsentTheRowsRefuseFailsLoudly(t *testing.T) {
	for name, tc := range map[string]struct {
		rows   []string
		first  bool   // the first consent is made before the one that is refused
		op     string // the op that is refused
		scopes string
	}{
		"no row for the create": {nil, false, "create", "notes:read"},
		"no row for the widen":  {[]string{personCreates}, true, "widen", "notes:write"},
	} {
		t.Run(name, func(t *testing.T) {
			m, pool, uid, c := consentRig(t, tc.rows...)
			a := browse(t, m)
			_, chal := pkce()
			if tc.first {
				if code, w := a.code(c, "ann@example.com", chal); code == "" {
					t.Fatalf("the first consent: %d %v", w.Code, w.Header())
				}
			}
			out := logInto(t)
			code, w := a.code(c, "ann@example.com", chal, "scope", tc.scopes)
			if code != "" || w.Code != http.StatusForbidden {
				t.Errorf("a refused consent: code %q, %d, want no code and 403", code, w.Code)
			}
			want := 0
			if tc.first {
				want = 1
			}
			if got := grants(t, pool, uid); len(got) != want || want == 1 && got[0] != c.id+" "+apiRes+" notes:read" {
				t.Errorf("the grants after a refusal: %q", got)
			}
			if n := countRows(t, pool, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_grant' AND op = $1`, tc.op); n != 0 {
				t.Errorf("%d outbox rows of a %s after a refusal", n, tc.op)
			}
			if got := out.String(); !strings.Contains(got, "oauth_grant") || !strings.Contains(got, tc.op) {
				t.Errorf("the refusal is not logged with the resource and the op:\n%s", got)
			}
		})
	}
}

// Whoever the rows let, a write of a grant is the consent page's: a person's own Do (as their API call would be) is refused by Only (the
// handler's alone), for the create and for the widen, and the grant stays as it was.
func TestAPersonsOwnWriteOfAGrantIsRefusedByOnly(t *testing.T) {
	t.Parallel()
	m, pool, uid, c := consentRig(t, allowEveryOne)
	a := browse(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatalf("the consent: %d %v", w.Code, w.Header())
	}
	var gid string
	if err := pool.QueryRow(t.Context(), `SELECT id::text FROM oauth_grants WHERE actor_id = $1`, uid).Scan(&gid); err != nil {
		t.Fatal(err)
	}
	who := z0.Principal{Actor: uid, Kind: z0.KindPerson}
	err := z0.Do(appCtx(m), z0.As(who), func(tx z0.Tx) error {
		_, e := tx.Create("oauth_grant", map[string]any{"actor_id": uid, "client_id": "other", "scopes": "notes:read", "audience": apiRes, "consent_kind": "person"})
		return e
	})
	if !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("a person's own create of a grant: %v, want forbidden", err)
	}
	err = z0.Do(appCtx(m), z0.As(who), func(tx z0.Tx) error {
		_, e := tx.Action("oauth_grant", gid, "widen", map[string]any{"scopes": "notes:read notes:write", "consent_kind": "person"})
		return e
	})
	if !errors.Is(err, z0.ErrForbidden) {
		t.Error("a person's own widening of a grant was admitted")
	}
	if got := grants(t, pool, uid); len(got) != 1 || got[0] != c.id+" "+apiRes+" notes:read" {
		t.Errorf("the grants after the refused writes: %q", got)
	}
}

// Two consents of one person for one client and resource at once make one grant that holds both: the one that loses the race runs again, finds the
// grant, and widens it.
func TestTwoConsentsAtOnceMakeOneGrant(t *testing.T) {
	t.Parallel()
	m, pool, uid, c := consentRig(t, personCreates, personPatches)
	a := browse(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal), nil)
	if w = a.login(reqID(w), "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("the login: %d", w.Code)
	}
	bs := a.bs()
	cl, ok, err := m.client(t.Context(), pool, c.id)
	if err != nil || !ok {
		t.Fatalf("the client: %v %v", ok, err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, scope := range []string{"notes:read", "notes:write"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = m.writeGrant(appCtx(m), bs, cl, []string{scope}, []string{apiRes})
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("the consents: %v, %v", errs[0], errs[1])
	}
	if got := grants(t, pool, uid); len(got) != 1 || got[0] != c.id+" "+apiRes+" notes:read notes:write" {
		t.Errorf("the grants: %q", got)
	}
}
