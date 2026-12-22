// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// G5e: what belongs to a person points to the account and goes with it. A user's delete ends their sessions, links, keys and grants, each judged by its own
// rows (Reference.cascade_is_chain, SessionRecord.user_delete_ends_records), and the module reads the user its writes name as itself (the Need {user, get}).

// anyAdminRow lets the user id do the action on every record of the resource whatever token carries it (an OAuth client's token, which has a Via, as a
// login): adminRow of the offboarding tests refuses a token with a Via.
func anyAdminRow(key, id, actions string) string {
	return `{"key":"` + key + `","when":{"all":[{"field":"$request.action","in":[` + actions + `]},{"field":"$actor.id","eq":"` + id + `"}]},"then":{"effect":"allow"}}`
}

// startWith is an app of a non-provider module on the shipped tables, the table of user with its rows edited as given, and the error z0.New answered.
func startWith(t *testing.T, userEdit ...func([]identity.Row) []identity.Row) error {
	t.Helper()
	pool := identity.NewDB(t, nil)
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	app, err := identity.NewApp(m.Resources(), append([]z0.Option{m.Plugin()}, z0.WithPool(pool), z0.WithAuth(resource, m.Verify, m.Issuer()),
		z0.WithSeed([]byte(identity.ShippedSeed(m, nil, map[string][]func([]identity.Row) []identity.Row{"user": userEdit}))))...)
	if err == nil {
		app.Close()
	}
	return err
}

// The module reads the user its writes name (a session, a link, a consent, a machine client) as itself: check A of the write reads the edge's target
// under the writer's get, so {user, get} is a Need of the start. An app whose table of user has no row for the module's get does not start, and the
// refusal names the resource and the get; with the row (identity-reads-users) it starts. Law: RefScope.checkA_iff.
func TestTheStartNeedsTheModulesGetOfUser(t *testing.T) {
	t.Parallel()
	err := startWith(t, identity.Drop("identity-reads-users"))
	if err == nil || !strings.Contains(err.Error(), "user") || !strings.Contains(err.Error(), "get") || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("the start with no row for the module's get of a user: %v, want a refusal naming the handler, the resource user and the get", err)
	}
	denyGet := `{"key":"no-module-get","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"deny"}}`
	if err := startWith(t, identity.Before(denyGet)); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Errorf("the start with a row that denies the module's get: %v, want the refusal", err)
	}
	if err := startWith(t); err != nil {
		t.Errorf("the start with the row of the module's get: %v", err)
	}
}

// A link needs no row of the person's own record: the module's get of the user (identity-reads-users) is what check A of the link's create asks, so an
// app whose table of user has no own-record row still links (F2 asked the person's get, and was 403).
func TestALinkNeedsNoOwnRecordRow(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, identity.ShippedEntry("user", identity.Drop("own-record")))
	d, _ := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	nonce := r.startLink(t, id, access)
	if c, out := r.link(t, id, access, d.token(idpIssuer, "s1", nonce)); c != 201 {
		t.Fatalf("link with no own-record row: %d %v, want 201", c, out)
	}
	if n := r.liveLinks(t, id); n != 1 {
		t.Errorf("%d links, want 1", n)
	}
}

// deleteRig is a provider with ann (two sessions, a link, a key, a consent with its tokens, a token issued to a client) and bob, the administrator whose
// rows let him delete a user, a key and a grant. Every write is heard by a handler, so each delete leaves its outbox row.
type deleteWorld struct {
	l                              *leaving
	lv                             z0.Verifier
	linkTok, lid, key, grantAccess string
	second, clientTok              string
}

func newDeleteWorld(t *testing.T) *deleteWorld { t.Helper(); return newTracedDeleteWorld(t, nil) }

// newTracedDeleteWorld is newDeleteWorld on a pool whose statements tr sees (nil: none).
func newTracedDeleteWorld(t *testing.T, tr pgx.QueryTracer) *deleteWorld {
	t.Helper()
	heard := identity.WithHandler(z0.Handler{Name: "heard", Func: func(context.Context, http.Handler, z0.Event) error { return nil }})
	l := newLeavingOwn(t, tr, nil, []z0.Option{heard})
	w := &deleteWorld{l: l}
	d, lv := linkWorld(l.r)
	w.lv = lv
	admin := func(key string) string { return anyAdminRow(key, l.bob, `"get","list","delete"`) }
	setTable(t, l.r.srv.URL, "user", rowsTable("", ownUserRow, moduleWritesUser, moduleReadsUsers, moduleEndsOthers, adminReads(l.bob), anyAdminRow("admin-deletes-users", l.bob, `"delete"`)))
	setTable(t, l.r.srv.URL, "api_key", rowsTable("", ownKeyReads, ownKeyWrites, personMints, personActivates, loginRequiredKeyRow, moduleEndsKeys, admin("admin-ends-keys")))
	setTable(t, l.r.srv.URL, "oauth_grant", rowsTable("", ownGrants, moduleEndsGrants, admin("admin-ends-grants")))
	_, w.second = l.r.do2(t, "ann@example.com")
	w.lid = l.r.linked(t, d, l.ann, l.annTok, "ann-sub")
	w.linkTok = d.token(idpIssuer, "ann-sub", "")
	w.key = s(l.r.mint(t, l.annTok, `{"name":"k","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201), "key")
	_, w.grantAccess, _ = l.grant(t, l.ann)
	w.clientTok = l.orphan(t, l.ann, l.client)
	l.r.mustAddPasskey(t, l.ann, l.annTok, webauthntest.New(webauthntest.ES256, handleOf(t, l.ann))) // last: a factor is on from here
	return w
}

// bearers are the credentials of ann by name.
func (w *deleteWorld) bearers() map[string]string {
	return map[string]string{"login": w.l.annTok, "second login": w.second, "key": w.key, "consent": w.grantAccess, "client token": w.clientTok}
}

// works says the bearer still opens the notes.
func (w *deleteWorld) works(t *testing.T, token string) bool {
	t.Helper()
	c, _, _ := w.l.r.do(t, "GET", "/notes", token, "")
	return c == http.StatusOK
}

// clientTokenOf is a live access token of user issued to the client with the scopes given (no grant), as the client_credentials of a machine whose actor is
// the person leaves it: it carries a Via (the client) and is never a fresh login.
func (w *deleteWorld) clientTokenOf(t *testing.T, user, scopes string) string {
	t.Helper()
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok := "z0at_" + base64.RawURLEncoding.EncodeToString(b)
	w.l.r.exec(t, `INSERT INTO token (digest, kind, family, actor_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id)
		VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), 'access', gen_random_uuid()::text, $2::uuid, $3, $4, now() - interval '1 hour', '', now() + interval '1 hour',
		'person', $5, $5)`, tok, user, strings.ReplaceAll(scopes, ",", " "), resource, w.l.client)
	return tok
}

// The administrator whose rows let them delete a user deletes one who has sessions, a link, a key, a grant and a passkey (18.8-PK review M3: the
// passkey's Hook asks nothing of the deleter of a gone user's passkey): 204, and every kid is deleted by its own delete,
// judged by its own rows, with an outbox row whose actor is the administrator. Ann's tokens (both logins, the key, the consent's, the client's) are 401,
// her Linked sign-in acts as nobody, and the link keeps who made it. Run twice: with the administrator's own fresh login, and with a token issued to an
// OAuth client (not fresh, with a Via): the step-up of a session's delete is for a record of a live user, and the user is gone when the record is judged.
// Law: SessionRecord.user_delete_ends_records
// Law: Reference.cascade_is_chain
func TestAUsersDeleteEndsWhatIsTheirs(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"a fresh login", "a client token"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			w := newDeleteWorld(t)
			l := w.l
			for name, tok := range w.bearers() {
				if !w.works(t, tok) {
					t.Fatalf("%s does not open the notes before the delete: the test would prove nothing", name)
				}
			}
			kids := map[string]int{"session": 2, "login_identity": 1, "api_key": 1, "oauth_grant": 1, "passkey": 1}
			live := map[string]string{"session": `SELECT count(*) FROM sessions WHERE user_id = $1 AND deleted_at IS NULL`, "login_identity": `SELECT count(*) FROM login_identities WHERE user_id = $1 AND deleted_at IS NULL`,
				"api_key": `SELECT count(*) FROM api_keys WHERE actor_id = $1 AND deleted_at IS NULL`, "oauth_grant": `SELECT count(*) FROM oauth_grants WHERE actor_id = $1 AND deleted_at IS NULL`,
				"passkey": `SELECT count(*) FROM passkeys WHERE user_id = $1 AND deleted_at IS NULL`}
			count := func(q string) (n int) {
				if err := l.r.pool.QueryRow(context.Background(), q, l.ann).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			for res, want := range kids {
				if n := count(live[res]); n != want {
					t.Fatalf("%d live %s of ann before the delete, want %d", n, res, want)
				}
			}
			token := l.bobTok
			if mode == "a client token" {
				token = w.clientTokenOf(t, l.bob, "users:read,users:delete")
			}
			if c := l.del(t, token, "/users/"+l.ann); c != http.StatusNoContent {
				t.Fatalf("the administrator's delete of ann with %s: %d, want 204", mode, c)
			}
			for res := range kids {
				if n := count(live[res]); n != 0 {
					t.Errorf("%d live %s of ann after her delete", n, res)
				}
				want := kids[res] // one row each, for the handler that hears every write
				if res == "passkey" {
					want++ // and the module's own, which tells the person of a deleted passkey (it finds the user gone and tells nobody)
				}
				var outbox int
				if err := l.r.pool.QueryRow(context.Background(), `SELECT count(*) FROM z0_outbox WHERE resource = $1 AND op = 'delete' AND actor = $2`, res, l.bob).Scan(&outbox); err != nil || outbox != want {
					t.Errorf("%d outbox rows of the %s deletes made by the administrator (%v), want %d", outbox, res, err, want)
				}
			}
			for name, tok := range w.bearers() {
				if c, _, _ := l.r.do(t, "GET", "/notes", tok, ""); c != http.StatusUnauthorized {
					t.Errorf("%s of a deleted user: %d, want 401", name, c)
				}
			}
			if actsAs(t, w.lv, w.linkTok, l.ann) {
				t.Error("her sign-in at the other provider still acts as her")
			}
			var by, deletedBy string
			if err := l.r.pool.QueryRow(context.Background(), `SELECT created_by, deleted_by FROM login_identities WHERE id = $1`, w.lid).Scan(&by, &deletedBy); err != nil || by != l.ann || deletedBy != l.bob {
				t.Errorf("the link was made by %q and deleted by %q (%v), want ann and bob", by, deletedBy, err)
			}
		})
	}
}

// While the user lives the row ends-with-user opens nothing: bob's DELETE of ann's link and of ann's session is a 404 (a record he may not get), and
// both stay live. Law: SessionRecord.user_delete_ends_records.
func TestEndsWithUserOpensNothingWhileTheUserLives(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, _ := linkWorld(r)
	ann, annTk := r.user(t, "ann@example.com")
	_, bobTk := r.user(t, "bob@example.com")
	lid := r.linked(t, d, ann, s(annTk, "access_token"), "s1")
	fam := r.family(t, s(annTk, "access_token"))
	bob := s(bobTk, "access_token")
	for name, path := range map[string]string{"link": "/login_identities/" + lid, "session": "/sessions/" + fam} {
		_, _, h := r.do(t, "GET", path, bob, "")
		if c, out, _ := r.do(t, "DELETE", path, bob, "", "If-Match", cmpOr(h.Get("ETag"), `"1"`)); c != http.StatusNotFound {
			t.Errorf("bob's delete of ann's %s: %d %v, want 404", name, c, out)
		}
	}
	if n := r.liveLinks(t, ann); n != 1 {
		t.Errorf("%d live links of ann after bob's delete, want 1", n)
	}
	if n := r.count(t, `SELECT count(*) FROM sessions WHERE id = '`+fam+`' AND deleted_at IS NULL`); n != 1 {
		t.Errorf("ann's session is gone (%d live)", n)
	}
	if c, _, _ := r.do(t, "GET", "/users/"+ann, s(annTk, "access_token"), ""); c != http.StatusOK {
		t.Errorf("ann's login after bob's attempts: %d, want 200", c)
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Prune ends the session records whose family has lapsed, so a user's delete never meets more of them than one Do holds: a lapsed record (its last live
// token revoked: a logout) is deleted (with its outbox row), a live one stays, and so does the record of a family that refreshes still, whose first
// window has passed: each refresh raises the record to the end of the new refresh token (G5e review H1), so the family is not revoked under its user.
func TestPruneEndsLapsedSessionRecords(t *testing.T) {
	t.Parallel()
	heard := identity.WithHandler(z0.Handler{Name: "heard", Func: func(context.Context, http.Handler, z0.Event) error { return nil }})
	r := newAppRig(t, nil, nil, []z0.Option{heard})
	_, first := r.user(t, "ann@example.com")
	_, second := r.do2(t, "ann@example.com")
	_, refreshing := r.user(t, "bob@example.com")
	lapsed, kept, refreshed := r.family(t, s(first, "access_token")), r.family(t, second), r.family(t, s(refreshing, "access_token"))
	r.exec(t, `UPDATE token SET expires_at = now() - interval '1 second' WHERE family = $1`, lapsed) // its tokens lapsed with no write: the prune ends it (a revoke ends its record at once)
	r.exec(t, `UPDATE sessions SET expires_at = now() - interval '1 hour' WHERE id = $1`, refreshed) // the first window of the login has passed, its refresh token is live
	next := r.rotate(t, s(refreshing, "refresh_token"))
	if next == nil {
		t.Fatal("the refresh of a live family was refused")
	}
	if n := r.count(t, `SELECT count(*) FROM sessions WHERE id = '`+refreshed+`' AND expires_at > now() + interval '1 day'`); n != 1 {
		t.Errorf("the refresh did not raise the record to the end of the family (%d)", n)
	}
	if _, err := r.m.Prune(r.app.Context(context.Background())); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if n := r.count(t, `SELECT count(*) FROM sessions WHERE id = '`+lapsed+`' AND deleted_at IS NOT NULL`); n != 1 {
		t.Errorf("the lapsed record is not deleted (%d)", n)
	}
	if n := r.count(t, `SELECT count(*) FROM sessions WHERE id IN ('`+kept+`', '`+refreshed+`') AND deleted_at IS NULL`); n != 2 {
		t.Errorf("a live record was deleted (%d of 2 live)", n)
	}
	if r.rotate(t, s(next, "refresh_token")) == nil {
		t.Error("the refreshed family was revoked by Prune: the next refresh was refused")
	}
	if n := r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'session' AND op = 'delete' AND record_id = '`+lapsed+`'`); n != 1 {
		t.Errorf("%d outbox rows of the lapsed record's delete, want 1", n)
	}
}
