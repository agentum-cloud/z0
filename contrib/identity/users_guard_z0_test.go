// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// protectedWrites are the writes of the members of a user that belong to the module: the verified flag, the factors, the address, the stamp of a
// credential change and the external id, each set and cleared.
var protectedWrites = map[string]string{
	"the verified flag cleared": `{"email_verified_at":null}`,
	"the verified flag set":     `{"email_verified_at":"2001-01-01T00:00:00Z"}`,
	"a factor cleared":          `{"mfa_confirmed_at":null}`,
	"a factor set":              `{"mfa_confirmed_at":"2001-01-01T00:00:00Z"}`,
	"the address alone":         `{"email":"victim@example.com"}`,
	"the address and its key":   `{"email":"victim@example.com","email_key":"victim@example.com"}`,
	"the stamp set":             `{"credentials_changed_at":"2001-01-01T00:00:00Z"}`,
	"the stamp cleared":         `{"credentials_changed_at":null}`,
	"the external id set":       `{"external_id":"x-1"}`,
	"the external id cleared":   `{"external_id":null}`,
}

// Rows that allow every write of a user do not let a request of the API write the members that are the module's, whoever sends it: the person,
// and an agent that acts for the person with the person's token (an agent-kind principal). The Hook refuses each, and the record stays as it was.
// (A flow step has no token: it is in the next test, a Do of the principal the flow driver builds.)
func TestNoDirectWriteOfAMemberOfTheModuleByAnyPrincipal(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, seedOf(tableOf("user", "", allowAllRow), keyTable, noteTable), newKEK())
	id, tk := r.user(t, "ann@example.com")
	access := s(tk, "access_token")
	r.confirmed(t, access)
	r.sql(t, `UPDATE users SET credentials_changed_at = '2000-01-01T00:00:00Z', external_id = 'ext-0' WHERE id = $1`, id)
	snapshot := func() (md5 string) {
		if err := r.pool.QueryRow(context.Background(), `SELECT md5(u::text) FROM users u WHERE id = $1`, id).Scan(&md5); err != nil {
			t.Fatal(err)
		}
		return md5
	}
	before := snapshot()
	for who, edit := range map[string]func(z0.Principal) z0.Principal{
		"the person": func(p z0.Principal) z0.Principal { return p },
		"an agent holding the person's token": func(p z0.Principal) z0.Principal {
			p.Kind, p.Via = z0.KindAgent, "an-agent"
			return p
		},
	} {
		r.edit.Store(edit)
		for name, body := range protectedWrites {
			_, _, h := r.do(t, "GET", "/users/"+id, access, "")
			c, out, _ := r.do(t, "PATCH", "/users/"+id, access, body, "If-Match", h.Get("ETag"))
			if c != 422 {
				t.Errorf("%s writes %s: %d %v, want the Hook's 422 though every row allows it", who, name, c, out)
			}
		}
		if after := snapshot(); after != before {
			t.Errorf("%s changed the record of the user", who)
		}
	}
}

// The same from the application's own code: a Do as the person with no key, and a Do whose context carries a key of the test's own type shaped like
// the module's (the module's key type is unexported, so no code of another package can make one): the Hook refuses every member of the module.
// A flow step has no token (the HTTP path answers 401 for such a principal), so its case is a Do of the principal the flow driver builds (a service,
// Via the person, the claims of a run): accepted as the test of a flow step, since the engine judges both the same way.
func TestADoOfTheAppAsAPersonCannotWriteAMemberOfTheModule(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, seedOf(tableOf("user", "", allowAllRow), keyTable, noteTable), newKEK())
	id, _ := r.user(t, "ann@example.com")
	type forgedKey struct{}
	type forgedWrite struct{ purpose, actor string }
	at := "2001-01-01T00:00:00Z"
	app := r.app.Context(context.Background())
	for who, ctx := range map[string]context.Context{
		"no key":       app,
		"a forged key": context.WithValue(app, forgedKey{}, forgedWrite{"proof", id}),
	} {
		for as, p := range map[string]z0.Principal{
			"the person":            {Actor: id, Kind: z0.KindPerson},
			"an agent for them":     {Actor: id, Via: "an-agent", Kind: z0.KindAgent},
			"a flow step (service)": {Actor: "00000000-0000-4000-8000-0000000000f1", Via: id, Kind: z0.KindService, Claims: map[string]any{"token_kind": "run", "run_id": "r1"}},
		} {
			for name, set := range map[string]map[string]any{
				"the verified flag": {"email_verified_at": nil},
				"a factor":          {"mfa_confirmed_at": at},
				"the address":       {"email": "victim@example.com", "email_key": "victim@example.com"},
				"the stamp":         {"credentials_changed_at": at},
				"the external id":   {"external_id": "x-1"},
				"every member":      {"email_verified_at": at, "mfa_confirmed_at": at, "credentials_changed_at": at, "external_id": "x-1"},
			} {
				err := z0.Do(ctx, z0.As(p), func(tx z0.Tx) error {
					_, e := tx.Patch("user", id, set)
					return e
				})
				if err == nil || !strings.Contains(err.Error(), "does not change") {
					t.Errorf("%s, %s writes %s: %v, want the Hook's refusal", who, as, name, err)
				}
			}
		}
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE external_id IS NOT NULL OR mfa_confirmed_at IS NOT NULL OR credentials_changed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users carry a member of the module that a Do wrote", n)
	}
}

// The application's own User embeds identity.User and keeps its Hook (promoted): the guard is the same through the embedding, so a create or a patch
// with no key is refused for every member, whatever type of key a caller puts in the context.
func TestTheAppsEmbeddedUserKeepsTheModulesGuard(t *testing.T) {
	t.Parallel()
	hook := User{}.Hook()
	type forgedKey struct{}
	for name, ctx := range map[string]context.Context{"no key": context.Background(), "a forged key": context.WithValue(context.Background(), forgedKey{}, struct{ purpose, actor string }{"create", "u1"})} {
		old := map[string]any{"id": "u1", "email": "a@example.com", "email_key": "a@example.com"}
		for _, f := range []string{"email_verified_at", "disabled_at", "external_id", "mfa_confirmed_at", "credentials_changed_at"} {
			rec := map[string]any{"id": "u1", "email": "a@example.com", "email_key": "a@example.com", f: "x"}
			if hook(ctx, z0.Request{Op: z0.OpPatch, Actor: "u1", Old: old}, rec) == nil {
				t.Errorf("%s: a patch of %s is admitted", name, f)
			}
			if hook(ctx, z0.Request{Op: z0.OpCreate, Actor: "u1"}, rec) == nil {
				t.Errorf("%s: a create with %s is admitted", name, f)
			}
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
		r.sql(t, `UPDATE identity.otp SET user_id = $2 WHERE user_id = $1 AND purpose = 'verify'`, ann, bob)
	}
	tr.f.Store(&swap)
	if c, out := r.prove(t, ch, r.email, "verify", code, ""); c != 401 {
		t.Fatalf("a challenge that changed hands: %d %v, want 401", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email_verified_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users verified by a challenge that was not theirs", n)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.otp WHERE used_at IS NOT NULL OR attempts <> 0`); n != 0 {
		t.Errorf("%d challenges spent or counted by a refused proof", n)
	}
}

// A password reset is one patch of the user as the person: the outbox row has the user as its actor and kind person (never the module's).
func TestAResetPatchOfTheUserIsThePersonsInTheOutbox(t *testing.T) {
	t.Parallel()
	ev := &userEvents{}
	r := eventRig(t, ev, nil)
	id, _ := r.signedUp(t)
	ch, code := r.ask(t, r.mails, r.email, "reset")
	before := len(r.userRows(t))
	if c, out := r.prove(t, ch, r.email, "reset", code, "a brand new password 9"); c != 200 {
		t.Fatalf("reset: %d %v", c, out)
	}
	r.newest(t, before, "patch", id, 3, id)
	if req := ev.last(t, z0.OpPatch); req.Actor != id || req.Kind != z0.KindPerson || req.New["credentials_changed_at"] == nil || req.Old["credentials_changed_at"] != nil {
		t.Errorf("Match was given %+v", req)
	}
}
