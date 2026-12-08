// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A unique over one edge to a record of a partition (an invoice has one receipt) holds the partition only because a receipt cannot name an
// invoice of another firm: the write is refused first, with the answer for an id that names nothing, so the clash of the unique never says
// that a record of another partition exists.

// receipt posts a receipt of the firm for the invoice as tok.
func (w *ptWorld) receipt(tok, firm, invoice, number string) (int, []byte) {
	w.T.Helper()
	return w.Call(tok, "POST", "/receipts", fmt.Sprintf(`{"number":%q,"firm_id":%q,"invoice_id":%q}`, number, firm, invoice))
}

func TestAOneToOneUniqueIsNoExistenceOracle(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		spare := w.create(w.lan, "/invoices", fmt.Sprintf(`{"total":3,"firm_id":%q}`, w.A)) // an invoice of A that holds no receipt
		// each partition keeps a receipt of its own invoice, whatever the other holds
		if code, out := w.receipt(w.lan, w.A, w.invA, "1"); code != 201 {
			t.Fatalf("lan records the receipt of an invoice of A: %d %s", code, out)
		}
		if code, out := w.receipt(w.bea, w.B, w.invB, "1"); code != 201 {
			t.Errorf("bea records the receipt of an invoice of B: %d %s, want 201", code, out)
		}
		if code, out := w.receipt(w.lan, w.A, w.invA, "2"); code != 409 {
			t.Errorf("a second receipt of the same invoice of A: %d %s, want 409", code, out)
		}
		// a receipt of B that names an invoice of A is the answer for an id that names nothing, whether A's invoice holds a receipt or not
		wantCode, wantBody := w.receipt(w.bea, w.B, model.NewID(), "x")
		if wantCode != 400 || !strings.Contains(string(wantBody), model.CodeUnknownReference) || !strings.Contains(string(wantBody), `"/invoice_id"`) {
			t.Fatalf("an invoice that does not exist: %d %s", wantCode, wantBody)
		}
		for _, c := range []struct {
			who, tok, firm, invoice, what string
		}{
			{"bea", w.bea, w.B, w.invA, "an invoice of A that holds a receipt"},
			{"bea", w.bea, w.B, spare, "an invoice of A that holds none"},
			{"mai (A and B)", w.mai, w.B, w.invA, "an invoice of A that holds a receipt"},
			{"mai (A and B)", w.mai, w.B, spare, "an invoice of A that holds none"},
			{"lan", w.lan, w.A, w.invB, "an invoice of B that holds a receipt"},
		} {
			if code, out := w.receipt(c.tok, c.firm, c.invoice, "y"); code != wantCode || cutIDs(out) != cutIDs(wantBody) {
				t.Errorf("%s records a receipt that names %s: %d %s, want the answer for an absent id: %d %s", c.who, c.what, code, out, wantCode, wantBody)
			}
		}
		// the same in a batch: it is refused as a batch that names an absent invoice, and nothing of it is kept
		spareB := w.create(w.bea, "/invoices", fmt.Sprintf(`{"total":4,"firm_id":%q}`, w.B)) // an invoice of B that holds no receipt
		batch := func(invoice string) (int, string) {
			ok := fmt.Sprintf(`{"resource":"receipts","op":"create","body":{"number":"b1","firm_id":%q,"invoice_id":%q}}`, w.B, spareB)
			bad := fmt.Sprintf(`{"resource":"receipts","op":"create","body":{"number":"b2","firm_id":%q,"invoice_id":%q}}`, w.B, invoice)
			code, out := w.Call(w.mai, "POST", "/batch", `{"operations":[`+ok+","+bad+`]}`)
			return code, cutIDs(out)
		}
		absentCode, absentBody := batch(model.NewID())
		if code, body := batch(w.invA); code != absentCode || body != absentBody {
			t.Errorf("a batch with a receipt for an invoice of A: %d %s, want the answer for an absent id: %d %s", code, body, absentCode, absentBody)
		}
		if got := w.listed(w.bea, "/receipts"); len(got) != 1 {
			t.Errorf("bea lists the receipts %v after the refused ones, want its own", got)
		}
		if strings.HasSuffix(t.Name(), "/postgres") { // the index of the database is over every partition: only the write above keeps it from saying so
			err := execSQL(t, fmt.Sprintf(`INSERT INTO receipts (id, version, created_at, updated_at, number, firm_id, invoice_id) VALUES (gen_random_uuid(), 1, now(), now(), 'raw', '%s', '%s')`, w.B, w.invA))
			if err == nil || !strings.Contains(err.Error(), "receipts_invoice_id_key") {
				t.Errorf("a receipt of B for the invoice of A, around the API: %v, want the unique index of the invoice", err)
			}
		}
	})
}
