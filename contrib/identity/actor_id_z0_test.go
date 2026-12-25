// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// chosen is a UUID version 4 in lower case: an id a client may name on a create of any other resource.
const chosen = "0b9e1c6a-4d3f-4a5e-8f21-3c7a9d5e6b10"

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// The id of a user and of a key becomes an actor (a token's Actor, an agent's Via): z0 draws it. A create through the API that names one is 400
// invalid_id, rows that allow every write notwithstanding, and nothing is stored; sign-up, where the module draws the id itself, still works and
// makes the user as itself.
func TestUserAndKeyTakeNoChosenID(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, nil, newKEK())
	narrow(t, r.srv.URL, tableOf("user", "", allowAllRow), tableOf("api_key", "", allowAllRow))
	id, tk := r.user(t, "ann@example.com") // sign-up: the module's own draw
	access := s(tk, "access_token")
	if !uuidV4.MatchString(id) {
		t.Errorf("the id of a signed-up user is %q, want a UUID v4", id)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE id = '`+id+`' AND created_by = '`+id+`'`); n != 1 {
		t.Errorf("the user is not made as itself: %d", n)
	}
	for _, c := range []struct{ path, body string }{
		{"/users", `{"id":"` + chosen + `","email":"eve@example.com","email_key":"eve@example.com"}`},
		{"/users", `{"id":"` + id + `","email":"eve@example.com","email_key":"eve@example.com"}`}, // the id of an existing user
		{"/api_keys", `{"id":"` + chosen + `","name":"k","actor_id":"` + id + `","scopes":"x","audience":"y"}`},
	} {
		code, out, _ := r.do(t, "POST", c.path, access, c.body)
		if b := fmt.Sprint(out); code != 400 || !strings.Contains(b, "invalid_id") {
			t.Errorf("POST %s %s: %d %v, want 400 invalid_id", c.path, c.body, code, out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM users`) + r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d rows after the refusals, want ann alone", n)
	}

	// an app's own z0.Do as a person carries no handler mark: Create and CreateIfAbsent name no id of a user, a key or a flow either
	ctx := r.app.Context(context.Background())
	as := z0.As(z0.Principal{Actor: id, Kind: z0.KindPerson})
	userRec := func() map[string]any {
		return map[string]any{"id": chosen, "email": "eve@example.com", "email_key": "eve@example.com"}
	}
	for name, f := range map[string]func(z0.Tx) error{
		"user Create": func(tx z0.Tx) error { _, err := tx.Create("user", userRec()); return err },
		"user CreateIfAbsent": func(tx z0.Tx) error {
			_, _, err := tx.CreateIfAbsentOn("user", "email_key", userRec())
			return err
		},
		"api_key Create": func(tx z0.Tx) error {
			_, err := tx.Create("api_key", map[string]any{"id": chosen, "name": "k", "scopes": "x", "audience": "y"}) // the actor is the Hook's (HookSet): a record that names it is refused for that too
			return err
		},
	} {
		if err := z0.Do(ctx, as, f); !errors.Is(err, z0.ErrInvalid) || !strings.Contains(err.Error(), "cannot be written") {
			t.Errorf("%s: %v, want ErrInvalid: the id cannot be written", name, err)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM users`) + r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d rows after the refused Do, want ann alone", n)
	}

	// the module's own CreateUser (a handler's Do) draws its id and makes the user as itself
	bob, err := r.m.CreateUser(ctx, "bob@example.com", true)
	if err != nil {
		t.Fatal(err)
	}
	if !uuidV4.MatchString(bob.ID) {
		t.Errorf("the id of CreateUser is %q, want a UUID v4", bob.ID)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE id = '`+bob.ID+`' AND created_by = '`+bob.ID+`'`); n != 1 {
		t.Errorf("CreateUser did not make the user as itself: %d", n)
	}
}
