// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// The rows of the operator name the actor cli, so no verifier of the module may yield it: the actor of every principal the module builds is
// the id of a user row (a UUID v4 that z0 made), whatever a person called themselves, an external id, an address, a client's name or a
// stored column says. Each path of the Verifier is tried with the word cli where a word could be taken for the actor.
func TestNoVerifierOfTheModuleYieldsTheActorCli(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newTokRig(t)
	uid, tk := r.user(t, "cli@example.com") // a person whose address and name are cli
	access := s(tk, "access_token")
	key := s(r.mint(t, access, `{"name":"cli","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201), "key")

	// an access token and a key: the actor is the user's id, an external id of cli is not it
	if _, err := r.pool.Exec(ctx, `UPDATE users SET external_id = 'cli', email_key = 'cli@example.com' WHERE id::text = $1`, uid); err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]string{"session or access token": access, "key": key} {
		p, err := r.m.Verify(ctx, tok)
		if err != nil || p.Actor != uid || !uuidShape.MatchString(p.Actor) || p.Actor == "cli" || p.Via == "cli" {
			t.Errorf("%s of a user whose address and external id are cli: actor %q via %q (%v), want %q", name, p.Actor, p.Via, err, uid)
		}
	}
	// a column that holds the word cli instead of an id cannot be made for a token or a user (uuid), and a key row that holds it (text) is
	// no principal: the verifier reads the user of the key as a uuid and returns an error, never the actor
	for _, q := range []string{`UPDATE identity.token SET actor = 'cli'`, `UPDATE users SET id = 'cli'`} {
		if _, err := r.pool.Exec(ctx, q); err == nil || !strings.Contains(err.Error(), "uuid") {
			t.Errorf("%s: %v, want the refusal of the uuid type", q, err)
		}
	}
	if _, err := r.pool.Exec(ctx, `UPDATE api_keys SET actor = 'cli'`); err != nil {
		t.Fatal(err)
	}
	if p, err := r.m.Verify(ctx, key); err == nil || p.Actor != "" {
		t.Errorf("a key row whose actor is cli: %+v %v, want no principal", p, err)
	}
	// the machine whose actor is cli: a client with an actor needs a live user's id (checked by the operator's AddClient, see the internal test)
}
