// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// An app that turns partitioning on over rows holds, until the rows are filled, records whose partition column is NULL (the column is
// nullable until the contract, and the start check can be waived). Such a record belongs to no partition, so nobody reaches it: not a
// person of a firm, not a person of none, not the owner of the tables, an agent, a service or an evaluation; not on a get, a list (the
// filter and the id_in too), an aggregate, or a write. A person cannot name it from a record they write either. This is the PostgreSQL
// store: the column of the memory store has no schema to be nullable in, and no request writes a record without its partition.
func TestARecordWithNoPartitionIsReachedByNobody(t *testing.T) {
	w := newPartition(t, "postgres")
	ctx := context.Background()
	db, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(ctx) }()
	inv := w.create(w.lan, "/invoices", fmt.Sprintf(`{"total":7,"firm_id":%q}`, w.A))
	line := w.create(w.lan, "/lines", fmt.Sprintf(`{"text":"nul","firm_id":%q,"invoice_id":%q}`, w.A, w.invA))
	for _, s := range []string{
		`ALTER TABLE invoices ALTER COLUMN firm_id DROP NOT NULL`,
		`ALTER TABLE lines ALTER COLUMN firm_id DROP NOT NULL`,
		`UPDATE invoices SET firm_id = NULL WHERE id = '` + inv + `'`,
		`UPDATE lines SET firm_id = NULL WHERE id = '` + line + `'`,
	} {
		if _, err := db.Exec(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	toks := map[string]string{"lan": w.lan, "mai": w.mai, "bea": w.bea, "zed": w.zed, "ann": worldOwner,
		"agent": "agent." + w.lan + "." + w.lan, "service": "service." + w.mai + "." + w.mai, "eval": "eval." + w.lan}
	for who, tok := range toks {
		for _, p := range []string{"/invoices/" + inv, "/lines/" + line} {
			for _, c := range [][]string{{"GET", ""}, {"PATCH", `{"total":1}`}, {"DELETE", ""}} {
				if code, out := w.Call(tok, c[0], p, c[1], "If-Match", `"x"`); code != 404 {
					t.Errorf("%s %s %s: %d %s, want 404", who, c[0], p, code, out)
				}
			}
		}
		for _, p := range []string{"/invoices", "/lines", "/invoices?firm_id=" + w.A, "/invoices?id_in=" + inv + "," + w.invA} {
			code, out := w.Call(tok, "GET", p+map[bool]string{true: "&", false: "?"}[strings.Contains(p, "?")]+"limit=200", "")
			if code == 200 && (strings.Contains(string(out), inv) || strings.Contains(string(out), line)) {
				t.Errorf("%s lists %s: the record with no partition is in it", who, p)
			}
		}
		if code, out := w.Call(tok, "POST", "/lines", fmt.Sprintf(`{"text":"y","invoice_id":%q}`, inv)); code == 201 {
			t.Errorf("%s writes a line that names the record with no partition: %s", who, out)
		}
	}
	// the aggregate a rule reads (the count of the invoices a person reaches) leaves it out
	cur := w.create(w.zed, "/currencies", `{"code":"cur"}`)
	for who, want := range map[string]int{"lan": 1, "mai": 2, "bea": 1, "zed": 0} {
		var got []int
		for k := range 5 {
			w.Put("currency", TableJSON(`"inputs":[{"name":"n","value":{"count":{"resource":"invoice"}}}],`, RowJSON("r", "allow", fmt.Sprintf(`{"field":"$input.n","eq":%d}`, k))))
			if code, _ := w.Call(toks[who], "GET", "/currencies/"+cur, ""); code == 200 {
				got = append(got, k)
			}
		}
		if !slices.Equal(got, []int{want}) {
			t.Errorf("the count of invoices %s reaches is %v, want %d", who, got, want)
		}
	}
}
