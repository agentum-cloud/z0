// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"fmt"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A seat revoked while a write is in flight. The write read the seat in its own SERIALIZABLE transaction, before the revoke committed, so it
// is ordered before the revoke and may commit after it (it is the promise: every write is ordered before or after the revoke, and one
// ordered after is refused). A write that starts after the revoke is committed, and every read, finds the seat gone.
func TestAMembershipRevokedMidWriteSerializes(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		postgresOnly(t)
		entered, release := make(chan struct{}), make(chan struct{})
		var gated bool
		seat := w.seatOf(t, w.mai, w.B)
		w.Spy("invoice", func(next model.Rule) model.Rule {
			return func(ctx context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
				if gated || req.Actor != w.mai || req.Op != model.OpCreate {
					return next(ctx, rd, req)
				}
				gated = true
				if _, _, err := rd.Get("seat", seat); err != nil { // the transaction reads the seat: its snapshot is taken here
					t.Error(err)
				}
				close(entered)
				<-release
				return next(ctx, rd, req)
			}
		})
		type result struct {
			code int
			out  []byte
		}
		first := make(chan result, 1)
		go func() {
			code, out := w.Call(w.mai, "POST", "/invoices", fmt.Sprintf(`{"total":5,"firm_id":%q}`, w.B))
			first <- result{code, out}
		}()
		<-entered
		tag := w.etagOf(worldOwner, "/seats/"+seat)
		if code, out := w.Call(worldOwner, "DELETE", "/seats/"+seat, "", "If-Match", tag); code != 204 && code != 200 {
			t.Fatalf("the seat of mai in B is revoked: %d %s", code, out)
		}
		close(release)
		r := <-first
		inB := 1 // the invoice of bea
		switch r.code {
		case 201: // ordered before the revoke
			inB++
		case 403, 404, 409:
		default:
			t.Errorf("the write in flight when the seat was revoked: %d %s, want 201 (ordered before it) or a refusal", r.code, r.out)
		}
		// a write that starts after the revoke is committed is refused, and so is every read of B
		if code, out := w.Call(w.mai, "POST", "/invoices", fmt.Sprintf(`{"total":6,"firm_id":%q}`, w.B)); code != 403 {
			t.Errorf("a write of mai in B after the revoke: %d %s, want 403", code, out)
		}
		if code := w.status(w.mai, "GET", "/invoices/"+w.invB, ""); code != 404 {
			t.Errorf("mai gets an invoice of B after the revoke: %d, want 404", code)
		}
		if got := w.listed(w.bea, "/invoices"); len(got) != inB {
			t.Errorf("B holds %d invoices, want %d (the write after the revoke made none)", len(got), inB)
		}
	})
}

// seatOf is the id of the seat of the person in the firm.
func (w *ptWorld) seatOf(t *testing.T, person, firm string) string {
	t.Helper()
	seats := w.listed(worldOwner, "/seats?firm_id="+firm+"&user_id="+person)
	if len(seats) != 1 {
		t.Fatalf("the seats of %s in %s: %v", person, firm, seats)
	}
	return seats[0]
}
