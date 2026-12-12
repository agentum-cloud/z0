// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// chosen is a UUID version 4 in lower case: an id a client may name on a create of any other resource.
const chosen = "0b9e1c6a-4d3f-4a5e-8f21-3c7a9d5e6b10"

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// The id of a user and of a key becomes an actor (a token's Actor, an agent's Via): z0 draws it. A create through the API that names one is 400
// invalid_id, rows that allow every write notwithstanding, and nothing is stored; sign-up, where the module draws the id itself, still works and
// makes the user as itself.
func TestUserAndKeyTakeNoChosenID(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, seedOf(tableOf("user", "", allowAllRow), tableOf("api_key", "", allowAllRow), noteTable), newKEK())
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
		{"/api_keys", `{"id":"` + chosen + `","name":"k","actor":"` + id + `","scopes":"x","audience":"y"}`},
	} {
		code, out, _ := r.do(t, "POST", c.path, access, c.body)
		if b := fmt.Sprint(out); code != 400 || !strings.Contains(b, "invalid_id") {
			t.Errorf("POST %s %s: %d %v, want 400 invalid_id", c.path, c.body, code, out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM users`) + r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d rows after the refusals, want ann alone", n)
	}
}
