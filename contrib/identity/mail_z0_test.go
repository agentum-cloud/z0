// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"strings"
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
		if m.To != "known@example.com" || m.Purpose != "reset" || len(m.Code) != 8 || m.ExpiresIn <= 9*time.Minute+50*time.Second || m.ExpiresIn > 10*time.Minute || m.ID == "" {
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

// T4: the mails being queued are bounded. With every slot taken, a request for a code still answers 202 and queues nothing (logged); once a
// slot is free the next one is delivered.
func TestMailSlotsBound(t *testing.T) {
	t.Parallel()
	got := make(chan mail.Message, 4)
	r := newMailRig(t, func(_ context.Context, m mail.Message) error { got <- m; return nil })
	if _, err := identity.AddUser(context.Background(), r.pool, "slots@example.com", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	ask := func() {
		t.Helper()
		if c, out, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"slots@example.com","purpose":"reset"}`); c != 202 {
			t.Fatalf("otp: %d %v", c, out)
		}
	}
	slots := identity.MailSlots(r.m)
	if cap(slots) != 64 {
		t.Fatalf("%d slots", cap(slots))
	}
	for range cap(slots) {
		slots <- struct{}{}
	}
	ask()
	select {
	case m := <-got:
		t.Fatalf("a mail reached the Transport with no slot free: %+v", m)
	case <-time.After(2 * time.Second):
	}
	<-slots
	ask()
	select {
	case <-got:
	case <-time.After(15 * time.Second):
		t.Fatal("no mail after a slot was freed")
	}
}

// T5: a mail the rows refuse (no row lets the module create a mail) is an error in the log that names the row, not a warning: every mail of the
// app is lost until it is there.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARefusedMailIsAnError(t *testing.T) {
	out := identity.CaptureLogs(t)
	_, plug := mail.New(func(context.Context, mail.Message) error { return nil })
	r := newAppRig(t, nil, nil, append(ownSeed(noteTable, tableOf("mail", "", mailEnds)), plug))
	if _, err := identity.AddUser(context.Background(), r.pool, "refused@example.com", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if c, body, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"refused@example.com","purpose":"reset"}`); c != 202 {
		t.Fatalf("otp: %d %v", c, body)
	}
	for end := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "level=ERROR") && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
	}
	if l := out.String(); !strings.Contains(l, "level=ERROR") || !strings.Contains(l, "$request.handler = identity") {
		t.Fatalf("the log: %s", l)
	}
}
