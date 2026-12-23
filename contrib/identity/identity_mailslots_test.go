// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"
)

// The mails being queued are bounded by New to 64 (docs/identity.md): the 64th takes the last slot, the 65th goroutine finds none and its code is
// lost (a request for a code still answers 202), and the next one is delivered once a slot is free. The count is the literal 64, not cap(slots):
// a bound that grew or shrank would pass a test that reads it from the channel.
func TestNewBoundsTheMailsInFlightAt64(t *testing.T) {
	t.Parallel()
	got := make(chan mail.Message, 4)
	r := newMailRig(t, func(_ context.Context, m mail.Message) error { got <- m; return nil })
	if _, err := identity.AddUser(context.Background(), r.pool, "cap@example.com", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	ask := func() {
		t.Helper()
		if c, out, _ := r.do(t, "POST", "/auth/otp", "", `{"email":"cap@example.com","purpose":"reset"}`); c != 202 {
			t.Fatalf("otp: %d %v", c, out)
		}
	}
	slots := identity.MailSlots(r.m)
	for i := range 64 {
		select {
		case slots <- struct{}{}:
		default:
			t.Fatalf("slot %d of 64 is not there: the bound is less than 64", i+1)
		}
	}
	select {
	case slots <- struct{}{}:
		t.Fatal("a 65th slot: the bound is more than 64")
	default:
	}
	ask() // the 65th mail in flight
	select {
	case m := <-got:
		t.Fatalf("a mail reached the Transport with 64 in flight: %+v", m)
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
