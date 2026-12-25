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
	"github.com/agentum-cloud/z0/pgtest"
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
	case <-time.After(pgtest.Patience):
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

// L3 of the review of W5-M: expires_in of the mail is what is left of the code's life when the row is made, not the whole life: a create that
// waits (a table lock held for 3 s, as a loaded database would) is told to the Transport as the time left of the code, not of the row.
func TestMailExpiresInCountsFromTheCodesIssue(t *testing.T) {
	t.Parallel()
	got := make(chan mail.Message, 4)
	r := newMailRig(t, func(_ context.Context, m mail.Message) error { got <- m; return nil })
	if _, err := identity.AddUser(context.Background(), r.pool, "late@example.com", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	lock, err := r.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(context.Background()) }()
	if _, err := lock.Exec(context.Background(), `LOCK TABLE mails IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	if c, out, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"late@example.com","purpose":"reset"}`); c != 202 {
		t.Fatalf("otp: %d %v", c, out)
	}
	time.Sleep(3 * time.Second) //testhygiene:ok the test measures that 3 s held between the code's issue and its row are not counted again
	if err := lock.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if m.ExpiresIn <= 9*time.Minute+50*time.Second || m.ExpiresIn > 9*time.Minute+57*time.Second {
			t.Fatalf("the code was issued 3 s before the row, its time left is %v", m.ExpiresIn)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("no mail reached the Transport")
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
	case <-time.After(pgtest.Patience):
		t.Fatal("no mail after a slot was freed")
	}
}

// M2 of the review of W5-M: a notice of a change the signed-in user made is a row of mail in the transaction of the change, so it never waits
// for one of the 64 slots of the codes. With every slot taken (a flood of requests for codes) the change still tells the person; a code is lost.
func TestSecurityNoticeNeedsNoSlot(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newMailRig(t, mails.send)
	_, tk := r.user(t, "ann@example.com")
	<-mails // the mail of the signup
	slots := identity.MailSlots(r.m)
	for range cap(slots) {
		slots <- struct{}{}
	}
	access := s(tk, "access_token")
	if c, out, _ := r.do(t, "POST", "/auth/password", access, `{"current":"correct horse battery","new":"a brand new password"}`); c != 204 {
		t.Fatalf("change: %d %v", c, out)
	}
	if m := mails.next(t); m.Purpose != identity.PurposePasswordChanged || m.To != "ann@example.com" || m.Code != "" {
		t.Fatalf("the notice with no slot free: %+v", m)
	}
}

// T5: a mail the rows refuse (no row lets the module create a mail) is an error in the log that names the row, not a warning: every mail of the
// app is lost until it is there.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARefusedMailIsAnError(t *testing.T) {
	out := identity.CaptureLogs(t)
	r := newAppRig(t, nil, func(context.Context, mail.Message) error { return nil }, nil)
	narrow(t, r.srv.URL, tableOf("mail", "", mailEnds)) // the rows of mail refuse the module's create
	if _, err := identity.AddUser(context.Background(), r.pool, "refused@example.com", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if c, body, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"refused@example.com","purpose":"reset"}`); c != 202 {
		t.Fatalf("otp: %d %v", c, body)
	}
	for end := time.Now().Add(pgtest.Patience); !strings.Contains(out.String(), "level=ERROR") && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
	}
	if l := out.String(); !strings.Contains(l, "level=ERROR") || !strings.Contains(l, "$request.handler = identity") {
		t.Fatalf("the log: %s", l)
	}
}
