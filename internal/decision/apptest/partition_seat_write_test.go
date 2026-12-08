// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A write of a seat changes who may enter a firm from that write on: the item of a /batch after it, and the write a Hook of the seat asks
// for, are judged with the seats as the write left them.

func (w *ptWorld) batch(tok string, ops ...string) (int, string) {
	w.T.Helper()
	body := `{"operations":[`
	for i, op := range ops {
		if i > 0 {
			body += ","
		}
		body += op
	}
	code, out := w.Call(tok, "POST", "/batch", body+"]}")
	return code, cutIDs(out)
}

func (w *ptWorld) invoiceOp(firm string) string {
	return fmt.Sprintf(`{"resource":"invoices","op":"create","body":{"total":1,"firm_id":%q}}`, firm)
}

// A seat written earlier in a batch is seen by the next item, though the list was read by an item before it.
func TestASeatWrittenEarlierInABatchAdmitsTheNextItem(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		c := model.NewID()
		code, out := w.batch(w.mai,
			fmt.Sprintf(`{"resource":"firms","op":"create","body":{"id":%q,"name":"C"}}`, c),
			w.invoiceOp(w.A), // reads and keeps the list of mai
			fmt.Sprintf(`{"resource":"seats","op":"create","body":{"user_id":%q,"firm_id":%q}}`, w.mai, c),
			w.invoiceOp(c))
		if code != 200 {
			t.Errorf("a firm, an invoice of A, my seat in the firm, an invoice in the firm: %d %s, want 200", code, out)
		}
	})
}

// A seat deleted earlier in a batch is seen by the next item: it is refused, and the whole batch is undone.
func TestASeatDeletedEarlierInABatchRefusesTheNextItem(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		before := w.listed(w.mai, "/invoices")
		code, out := w.batch(w.mai,
			w.invoiceOp(w.A), // reads and keeps the list of mai
			fmt.Sprintf(`{"resource":"seats","op":"delete","id":%q,"if_match":1}`, w.seatOf(t, w.mai, w.A)), // written once: version 1
			w.invoiceOp(w.A))
		if code != 403 {
			t.Errorf("an invoice of A, my seat in A deleted, an invoice of A: %d %s, want 403", code, out)
		}
		if got := w.listed(w.mai, "/invoices"); len(got) != len(before) {
			t.Errorf("a refused batch kept invoices: %v, was %v", got, before)
		}
	})
}

// A Hook of the seat that writes an invoice of the firm as the actor of a delete is judged without the seat that write deleted: refused (403),
// the delete undone. The same batch with a seat whose Hook writes nothing is admitted.
func TestAHookOfARevokedSeatIsJudgedWithoutIt(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		seat := w.seatOf(t, w.lan, w.A)
		revoke := fmt.Sprintf(`{"resource":"seats","op":"delete","id":%q,"if_match":2}`, seat) // written, then titled: version 2
		if code, out := w.Call(worldOwner, "PATCH", "/seats/"+seat, `{"title":"revoke-writes"}`, "If-Match", w.etagOf(worldOwner, "/seats/"+seat)); code != 200 {
			t.Fatalf("title the seat: %d %s", code, out)
		}
		code, out := w.batch(w.lan, w.invoiceOp(w.A), revoke) // the first item reads and keeps the list of lan
		if code != 403 {
			t.Errorf("an invoice of A, then my seat in A deleted whose Hook writes an invoice of A: %d %s, want 403", code, out)
		}
		if got := w.listed(w.lan, "/invoices"); len(got) != 1 || got[0] != w.invA {
			t.Errorf("a refused batch kept invoices: %v, want [%s]", got, w.invA)
		}
		if got := w.listed(worldOwner, "/seats?user_id="+w.lan); len(got) != 1 {
			t.Errorf("a refused delete removed the seat: %v", got)
		}
	})
}

// A Hook of the seat that writes an invoice of the firm when the seat is granted is judged with the new seat, though the list was read before.
func TestAHookOfAGrantedSeatIsJudgedWithIt(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		c := model.NewID()
		code, out := w.batch(w.mai,
			fmt.Sprintf(`{"resource":"firms","op":"create","body":{"id":%q,"name":"C"}}`, c),
			w.invoiceOp(w.A), // reads and keeps the list of mai
			fmt.Sprintf(`{"resource":"seats","op":"create","body":{"user_id":%q,"firm_id":%q,"title":"grant-writes"}}`, w.mai, c))
		if code != 200 {
			t.Fatalf("a firm, an invoice of A, my seat in the firm whose Hook writes an invoice of it: %d %s, want 200", code, out)
		}
		if got := w.listed(w.mai, "/invoices?firm_id="+c); len(got) != 1 {
			t.Errorf("the invoices the Hook of my seat wrote in the new firm: %v, want one", got)
		}
	})
}
