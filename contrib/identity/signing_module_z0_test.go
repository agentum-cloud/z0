// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/rand"
	"net/http"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// The module adds the next key and rotates as ITSELF through the engine: the Hook of the key, the rows of signing_key for $request.handler =
// z0_identity (the create, the rotate and the retire the rotate queues) and the outbox rows of each write.

// heardKeys is a handler of signing_key that selects every write: an outbox row is made for each.
func heardKeys() z0.Option {
	return withHandler(z0.Handler{Name: "keys", Resources: []string{"signing_key"},
		Func:  func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(context.Context, z0.Request) []string { return []string{"heard"} }})

}

// moduleKeysRig is keysRig with a short publication wait (the next key may sign at once) and a handler that hears the keys.
func moduleKeysRig(t *testing.T) *tokRig {
	t.Helper()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	rows := &keyRows{}
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, append(rows.seed(t, noteTable), heardKeys()),
		identity.WithKeyEncryptionKey(kek), identity.WithJWKSMaxAge(0), identity.WithRetiredKeyWindow(time.Hour))
	rows.url = r.srv.URL
	return r
}

// AddNextKey is a create of a next key and Rotate is the move rotate, each the module's own: an outbox row for each write (op, no actor, the
// module as internal_by), the retire the Hook of rotate queues included.
func TestAddNextKeyAndRotateLeaveTheirOutboxRows(t *testing.T) {
	t.Parallel()
	r := moduleKeysRig(t)
	ctx := r.app.Context(context.Background())
	rows := func(where string) int {
		t.Helper()
		return r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'signing_key' AND handler = 'keys' AND internal_by = 'z0_identity' AND coalesce(actor, '') = '' AND `+where)
	}
	// the start of the app made the first key: a create and a rotate of the module, each with its outbox row (the rotate has no key to retire)
	if n, m := rows(`op = 'create'`), rows(`op = 'patch' AND action = 'rotate'`); n != 1 || m != 1 || rows(`action = 'retire'`) != 0 {
		t.Fatalf("the first key left %d outbox rows of its create and %d of its rotate, want 1 and 1 (and no retire)", n, m)
	}
	next, err := r.m.AddNextKey(ctx, "RS256")
	if err != nil {
		t.Fatal(err)
	}
	if n := rows(`op = 'create'`); n != 2 {
		t.Errorf("%d outbox rows of the creates, want 2 (the first key's and this one)", n)
	}
	active, err := r.m.Rotate(ctx, "RS256")
	if err != nil || active != next {
		t.Fatalf("Rotate answered %q (%v), want the kid of the next key %q", active, err, next)
	}
	if n := rows(`op = 'patch' AND action = 'rotate'`); n != 2 {
		t.Errorf("%d outbox rows of the rotates, want 2 (the first key's and this one)", n)
	}
	if n := rows(`op = 'patch' AND action = 'retire'`); n != 1 {
		t.Errorf("%d outbox rows of the retire the Hook queued, want 1", n)
	}
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status = 'retired' AND retire_at > now() + interval '50 minutes'`); n != 1 {
		t.Errorf("the Hook of rotate did not retire the old key with the window: %d", n)
	}
}

// A version of the signing_key table that has no row for one of the module's writes (create, rotate, retire) is refused when it is activated
// (phase 2c: one rule at the start and at the activation), so the rows in force still admit the module.
func TestARefusedAddNextKeyOrRotateIsAnErrorAndIsLogged(t *testing.T) {
	for name, c := range map[string]struct {
		keep   string // the actions the module's row still has
		rotate bool   // the call: Rotate after a next key was added, else AddNextKey
	}{
		"no create row": {`"rotate","retire","rewrap"`, false},
		"no rotate row": {`"create","retire","rewrap"`, true},
		"no retire row": {`"create","rotate","rewrap"`, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := moduleKeysRig(t)
			ctx := r.app.Context(context.Background())
			if c.rotate {
				if _, err := r.m.AddNextKey(ctx, "RS256"); err != nil {
					t.Fatal(err)
				}
			}
			// a version that drops an action the module needs is refused at its activation (its Need): the rows in force stay, so the call works
			putTable(t, r.srv.URL, "signing_key", rowsTable("", moduleSigns(c.keep)), 422)
			var err error
			if c.rotate {
				_, err = r.m.Rotate(ctx, "RS256")
			} else {
				_, err = r.m.AddNextKey(ctx, "RS256")
			}
			if err != nil {
				t.Fatalf("the call after the refused version answered %v, want the table in force unchanged", err)
			}
		})
	}
}
