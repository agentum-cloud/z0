// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

// The mail goes through the mail plugin (the record, the handler, the Transport): the ctx of a public route carries the settings, so the lookup
// finds the plugin; the answer for a known and an unknown address is the same; the mail exists only for the known one; an app that does not list
// the plugin sends nothing and answers the same.
func TestMailGoesThroughThePlugin(t *testing.T) {
	t.Parallel()
	got := make(chan mail.Message, 4)
	r := newMailRig(t, func(_ context.Context, m mail.Message) error { got <- m; return nil })
	if _, err := identity.AddUser(context.Background(), r.pool, "known@example.com", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	ask := func(r *tokRig, email string) (int, map[string]any) {
		c, out, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"`+email+`","purpose":"reset"}`)
		return c, out
	}
	c1, b1 := ask(r, "known@example.com")
	c2, b2 := ask(r, "nobody@example.com")
	if c1 != 202 || c2 != 202 || len(b1) != len(b2) {
		t.Fatalf("known %d %v, unknown %d %v", c1, b1, c2, b2)
	}
	select {
	case m := <-got:
		if m.To != "known@example.com" || m.Purpose != "reset" || len(m.Code) != 8 || m.ExpiresIn != 10*time.Minute || m.ID == "" {
			t.Fatalf("the Transport got %+v", m)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no mail reached the Transport")
	}
	select {
	case m := <-got:
		t.Fatalf("a second mail, for %s", m.To)
	case <-time.After(2 * time.Second):
	}
	none := newTokRig(t) // no mail plugin: nothing is sent and nothing errs
	if _, err := identity.AddUser(context.Background(), none.pool, "known@example.com", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if c, b := ask(none, "known@example.com"); c != 202 || len(b) != len(b1) {
		t.Fatalf("no plugin: %d %v", c, b)
	}
}
