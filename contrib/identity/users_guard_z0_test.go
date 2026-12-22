// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// guardRig is an app whose rows allow every write of a user (and the start runs: no table check refuses them), with ann signed up, her factor
// confirmed and the members of the module all set, so that every write below would change one.
func guardRig(t *testing.T) (r *tokRig, id, access string) {
	t.Helper()
	r = newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow))
	id, tk := r.user(t, "ann@example.com")
	access = s(tk, "access_token")
	r.confirmed(t, access)
	r.sql(t, `UPDATE users SET credentials_changed_at = '2000-01-01T00:00:00Z' WHERE id = $1`, id)
	return r, id, access
}

// snapshot is the whole record of the user id.
func (r *tokRig) snapshot(t *testing.T, id string) (md5 string) {
	t.Helper()
	if err := r.pool.QueryRow(context.Background(), `SELECT md5(u::text) FROM users u WHERE id = $1`, id).Scan(&md5); err != nil {
		t.Fatal(err)
	}
	return md5
}

// memberPatches are PATCHes of the members of a user that are the module's, each with the code the engine refuses it with: Immutable (only the
// module's actions change them) or HookSet (only the Hook stamps mfa_confirmed_at). The address goes with its key, which the Hook keeps.
var memberPatches = map[string]string{
	`{"email_verified_at":null}`:                                      "immutable",
	`{"email_verified_at":"2001-01-01T00:00:00Z"}`:                    "immutable",
	`{"mfa_confirmed_at":null}`:                                       "generated",
	`{"mfa_confirmed_at":"2001-01-01T00:00:00Z"}`:                     "generated",
	`{"recovery_codes_left":5}`:                                       "generated",
	`{"authenticator_confirm_until":"2030-01-01T00:00:00Z"}`:          "generated",
	`{"authenticator_locked_until":"2030-01-01T00:00:00Z"}`:           "generated", // a null would repeat the stored one: a replace may repeat what a get showed
	`{"credentials_changed_at":null}`:                                 "immutable",
	`{"credentials_changed_at":"2001-01-01T00:00:00Z"}`:               "immutable",
	`{"email":"victim@example.com","email_key":"victim@example.com"}`: "immutable",
	`{"disabled_at":"2001-01-01T00:00:00Z"}`:                          "immutable",
	`{"sessions_valid_after":"2001-01-01T00:00:00Z"}`:                 "immutable",
	`{"factors_reset_at":"2001-01-01T00:00:00Z"}`:                     "immutable",
	`{"person":false}`:                                                "immutable", // the kind (G-K1)
}

// actionBodies are the module's actions (the three of a person's own writes: the administrator's four are judged by the rows, see offboard_z0_test.go) as a
// request of the API would send them.
var actionBodies = map[string]string{
	"verify_email":         `{"email_verified_at":"2001-01-01T00:00:00Z","credentials_changed_at":"2001-01-01T00:00:00Z"}`,
	"confirm_email_change": `{"email":"victim@example.com","email_key":"victim@example.com","email_verified_at":"2001-01-01T00:00:00Z"}`,
}

// factorBodies are the two actions of the second factor that are the module's alone (Confirms) with the forged body of a request that names the
// stamp: the actions take no input, so a request refuses it (400, 403 or 404 without a key), whoever sends it.
var factorBodies = map[string]string{
	"confirm_authenticator": `{"mfa_confirmed_at":"2001-01-01T00:00:00Z"}`,
	"remove_authenticator":  `{"mfa_confirmed_at":null}`,
}

// The Q7 stop test, as 18.8-PK made the copy the database's (IdentityPredicates.factor_on_set): the actions confirm_authenticator and remove_authenticator
// write no mfa_confirmed_at, with no input; the column follows the rows of the factors alone (a confirmed authenticator here), whatever action
// is made (the control clear_on_remove_breaks: the old Hook cleared it on remove_authenticator while a factor was on).
func TestTheFactorActionsLeaveTheCopyToTheRows(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow))
	id, _ := r.user(t, "ann@example.com")
	ctx := r.app.Context(context.Background())
	copyOf := func() (null, fold bool) {
		t.Helper()
		if err := r.pool.QueryRow(ctx, `SELECT mfa_confirmed_at IS NULL, mfa_confirmed_at IS NOT DISTINCT FROM identity.factor_copy(id) FROM users WHERE id = $1`, id).Scan(&null, &fold); err != nil {
			t.Fatal(err)
		}
		return null, fold
	}
	if err := r.m.ActUser(ctx, id, "confirm_authenticator", nil); err != nil {
		t.Fatal(err)
	}
	if null, fold := copyOf(); !null || !fold {
		t.Errorf("confirm_authenticator with no authenticator: null %v, the fold %v", null, fold)
	}
	if _, err := r.pool.Exec(ctx, `INSERT INTO mfa (user_id, secret, confirmed_at) VALUES ($1, 'sealed', now())`, id); err != nil {
		t.Fatal(err)
	}
	if err := r.m.ActUser(ctx, id, "remove_authenticator", nil); err != nil {
		t.Fatal(err)
	}
	if null, fold := copyOf(); null || !fold {
		t.Errorf("remove_authenticator while an authenticator is on: null %v, the fold %v", null, fold)
	}
}

// mfa_confirmed_at is the database's alone (Generated): a person's PATCH of it and a create that names it are refused, and the record keeps it empty.
func TestAPersonCannotSetMfaConfirmedAt(t *testing.T) {
	t.Parallel()
	r, id, access := guardRig(t)
	before := r.snapshot(t, id)
	_, _, h := r.do(t, "GET", "/users/"+id, access, "")
	c, out, _ := r.do(t, "PATCH", "/users/"+id, access, `{"mfa_confirmed_at":"2001-01-01T00:00:00Z"}`, "If-Match", h.Get("ETag"))
	if c != 400 || !says(out, "generated") {
		t.Errorf("a PATCH naming mfa_confirmed_at: %d %v, want 400 generated", c, out)
	}
	c, out, _ = r.do(t, "POST", "/users", access, `{"email":"eve@example.com","email_key":"eve@example.com","mfa_confirmed_at":"2001-01-01T00:00:00Z"}`)
	if c < 400 || c >= 500 {
		t.Errorf("a create naming mfa_confirmed_at: %d %v, want a 4xx", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = 'eve@example.com'`); n != 0 || r.snapshot(t, id) != before {
		t.Errorf("a refused request left %d new users, or changed the record", n)
	}
}

// A person cannot prove their own address by the route: the action verify_email is the module's alone, so every row allowing it changes nothing.
func TestAPersonCannotProveTheirOwnAddressByTheRoute(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow))
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	r.sql(t, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, id)
	_, _, h := r.do(t, "GET", "/users/"+id, access, "")
	if c, out, _ := r.do(t, "POST", "/users/"+id+"/verify_email", access, `{"email_verified_at":"2001-01-01T00:00:00Z"}`, "If-Match", h.Get("ETag")); c != 403 {
		t.Errorf("ann proves her own address: %d %v, want 403", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_verified_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users verified by the route", n)
	}
}

// Rows that allow every write of a user do not let a request of the API, or a Do of the application, write a member of the module, whoever it is
// as: the person, an agent holding the person's token, a flow step (a Do of the principal the flow driver builds). The actions are the module's
// alone (403), a PATCH of a member is refused by the field (400), and the record stays as it was.
func TestNoDirectWriteOfAMemberOfTheModuleByAnyPrincipal(t *testing.T) {
	t.Parallel()
	r, id, access := guardRig(t)
	before := r.snapshot(t, id)
	for who, edit := range map[string]func(z0.Principal) z0.Principal{
		"the person": func(p z0.Principal) z0.Principal { return p },
		"an agent holding the person's token": func(p z0.Principal) z0.Principal {
			p.Kind, p.Via = z0.KindAgent, "an-agent"
			return p
		},
	} {
		r.edit.Store(edit)
		for action, body := range actionBodies {
			_, _, h := r.do(t, "GET", "/users/"+id, access, "")
			if c, out, _ := r.do(t, "POST", "/users/"+id+"/"+action, access, body, "If-Match", h.Get("ETag")); c != 403 {
				t.Errorf("%s makes %s: %d %v, want 403", who, action, c, out)
			}
		}
		for action, body := range factorBodies {
			_, _, h := r.do(t, "GET", "/users/"+id, access, "")
			if c, out, _ := r.do(t, "POST", "/users/"+id+"/"+action, access, body, "If-Match", h.Get("ETag")); c < 400 || c >= 500 {
				t.Errorf("%s makes %s with a forged stamp: %d %v, want a 4xx", who, action, c, out)
			}
		}
		for body, code := range memberPatches {
			_, _, h := r.do(t, "GET", "/users/"+id, access, "")
			if c, out, _ := r.do(t, "PATCH", "/users/"+id, access, body, "If-Match", h.Get("ETag")); c != 400 || !says(out, code) {
				t.Errorf("%s patches %s: %d %v, want 400 %s", who, body, c, out, code)
			}
		}
	}
	app := r.app.Context(context.Background())
	for as, p := range map[string]z0.Principal{
		"the person":            {Actor: id, Kind: z0.KindPerson},
		"an agent for them":     {Actor: id, Via: "an-agent", Kind: z0.KindAgent},
		"a flow step (service)": {Actor: "00000000-0000-4000-8000-0000000000f1", Via: id, Kind: z0.KindService, Claims: map[string]any{"token_kind": "run", "run_id": "r1"}},
	} {
		for action, body := range actionBodies {
			var set map[string]any
			_ = json.Unmarshal([]byte(body), &set)
			err := z0.Do(app, z0.As(p), func(tx z0.Tx) error { _, e := tx.Action("user", id, action, set); return e })
			if !errors.Is(err, z0.ErrForbidden) {
				t.Errorf("a Do of %s makes %s: %v, want ErrForbidden", as, action, err)
			}
		}
		for action := range factorBodies { // no input: the actions take none
			err := z0.Do(app, z0.As(p), func(tx z0.Tx) error { _, e := tx.Action("user", id, action, nil); return e })
			if !errors.Is(err, z0.ErrForbidden) {
				t.Errorf("a Do of %s makes %s: %v, want ErrForbidden", as, action, err)
			}
		}
		err := z0.Do(app, z0.As(p), func(tx z0.Tx) error { _, e := tx.Patch("user", id, map[string]any{"mfa_confirmed_at": nil}); return e })
		if err == nil {
			t.Errorf("a Do of %s patches mfa_confirmed_at", as)
		}
	}
	if after := r.snapshot(t, id); after != before {
		t.Errorf("the record of the user changed")
	}
}

// says reports whether the body of an answer names the code (quoted).
func says(out map[string]any, code string) bool {
	b, _ := json.Marshal(out)
	return strings.Contains(string(b), `"`+code+`"`)
}

// Every create of a user is the module's: a person's POST /users and a Do of the application as a person are refused under rows that allow it.
func TestEveryUserCreateNeedsTheHandlerMark(t *testing.T) {
	t.Parallel()
	r, _, access := guardRig(t)
	if c, out, _ := r.do(t, "POST", "/users", access, `{"email":"eve@example.com","email_key":"eve@example.com"}`); c != 403 {
		t.Errorf("a person's POST /users: %d %v, want 403", c, out)
	}
	err := z0.Do(r.app.Context(context.Background()), z0.As(z0.Principal{Actor: "00000000-0000-4000-8000-0000000000e1", Kind: z0.KindPerson}), func(tx z0.Tx) error {
		_, e := tx.Create("user", map[string]any{"email": "eve@example.com", "email_key": "eve@example.com"})
		return e
	})
	if !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("a Do as a person creates a user: %v, want ErrForbidden", err)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_key = 'eve@example.com'`); n != 0 {
		t.Errorf("%d users made outside the module", n)
	}
}

// A person sees no control of verify_email or confirm_email_change on their own user, though the rows allow every write: the controls ask the same judge, which
// refuses a client's own question of an action the module confirms. The factor's actions are the module's own routes (overrides, served to a
// person's own login): their controls are offered on the row's scope alone, never on that question (OverridePaths.mcp_as_rest), so the
// person sees confirm_authenticator and remove_authenticator, the routes they call.
func TestAPersonSeesTheFactorRoutesButNoProofOrChangeControl(t *testing.T) {
	t.Parallel()
	r, id, access := guardRig(t)
	c, out, _ := r.do(t, "GET", "/users/"+id, access, "", "Accept", "application/vnd.z0+json")
	controls, ok := out["_controls"].(map[string]any)
	if c != 200 || !ok {
		t.Fatalf("GET own: %d %v, want 200 with controls", c, out)
	}
	for _, a := range []string{"verify_email", "confirm_email_change"} {
		if _, ok := controls[a]; ok {
			t.Errorf("a person sees the control %s", a)
		}
	}
	for _, a := range []string{"confirm_authenticator", "remove_authenticator"} {
		if ctl, _ := controls[a].(map[string]any); ctl == nil || !strings.HasSuffix(ctl["href"].(string), "/users/"+id+"/"+a) {
			t.Errorf("the person's own route %s has no control on their user: %v", a, controls[a])
		}
	}
}

// swapOwner runs f once, before the statement that locks the user of a challenge is sent: between the read of the challenge's user and the Do.
type swapOwner struct{ f atomic.Pointer[func()] }

func (s *swapOwner) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "SELECT FROM users WHERE id = (SELECT coalesce(o.user_id") {
		if f := s.f.Swap(nil); f != nil {
			(*f)()
		}
	}
	return ctx
}
func (*swapOwner) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// the engine's writes go in a batch: the statements queued are tested before the batch is sent
func (s *swapOwner) TraceBatchStart(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	for _, q := range d.Batch.QueuedQueries {
		s.TraceQueryStart(ctx, c, pgx.TraceQueryStartData{SQL: q.SQL})
	}
	return ctx
}
func (*swapOwner) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (*swapOwner) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

// A challenge that was of one user when the proof read it and is of another when the Do judges it is refused (the same 401 as a wrong code), and
// nothing is changed: not the other user, not the one it was, and the code is not spent.
func TestAChallengeOfAnotherUserWhenTheDoJudgesItIsRefused(t *testing.T) {
	t.Parallel()
	tr := &swapOwner{}
	r := eventRig(t, &userEvents{}, tr)
	ch, code := r.signup(t, r.mails, r.email, r.pw)
	r.signup(t, r.mails, "bob@example.com", r.pw)
	ann, bob := r.userID(t, r.email), r.userID(t, "bob@example.com")
	swap := func() {
		r.sql(t, `UPDATE otp SET user_id = $2 WHERE user_id = $1 AND purpose = 'verify'`, ann, bob)
	}
	tr.f.Store(&swap)
	if c, out := r.prove(t, ch, r.email, "verify", code, ""); c != 401 {
		t.Fatalf("a challenge that changed hands: %d %v, want 401", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_verified_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users verified by a challenge that was not theirs", n)
	}
	if n := r.count(t, `SELECT count(*) FROM otp WHERE used_at IS NOT NULL OR attempts <> 0`); n != 0 {
		t.Errorf("%d challenges spent or counted by a refused proof", n)
	}
}

// A password reset is one patch of the user, the module's own confirmed fact (Handler.Confirms): the outbox row has no actor and no person kind; the
// record names the person.
func TestAResetPatchOfTheUserIsTheModulesOwnFactInTheOutbox(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	id, _ := r.signedUp(t)
	ch, code := r.ask(t, r.mails, r.email, "reset")
	before := len(r.userRows(t))
	if c, out := r.prove(t, ch, r.email, "reset", code, "a brand new password 9"); c != 200 {
		t.Fatalf("reset: %d %v", c, out)
	}
	r.newest(t, before, "patch", id, 3, "")
	if req := ev.last(t, z0.OpPatch); req.Actor != "" || req.Kind == z0.KindPerson || req.New["credentials_changed_at"] == nil || req.Old["credentials_changed_at"] != nil {
		t.Errorf("Match was given %+v", req)
	}
}
