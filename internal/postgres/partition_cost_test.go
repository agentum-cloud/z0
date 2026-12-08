// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/storetest"
	"github.com/jackc/pgx/v5"
)

// The write cost of a partition, split in two (docs/policy.md, "What a partition costs on a write"). It never runs in a suite:
// Z0_MEASURE=1 go test -run TestPartitionWriteCost -v -count=1 ./internal/postgres (Z0_MEASURE_N invoices, default 20000, five lines each).
//
// Four shapes of invoices and their lines, built by hand in four schemas of one scratch database and loaded in turns of 1,000 invoices,
// the order of the shapes rotating each turn, so a slow minute of the machine falls on every shape alike:
//
//	A today's tables: no partition column, the plain key of a line to its invoice;
//	B A plus the column on both tables, its key to the company and the index (company_id, created_at, id);
//	C B with the composite key (company_id, invoice_id) -> invoices (company_id, id) and UNIQUE (company_id, id) on invoices;
//	D the shape of B built a second time: the reference of the key, and the noise of B against D.
//
// An invoice with its lines is one transaction; every statement is timed alone (and the commit). The ids are UUID v4, made before the clock.
func TestPartitionWriteCost(t *testing.T) {
	if os.Getenv("Z0_MEASURE") != "1" {
		t.Skip("a measurement: Z0_MEASURE=1 to run it")
	}
	n := 20000
	if s := os.Getenv("Z0_MEASURE_N"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1000 || v%1000 != 0 {
			t.Fatalf("Z0_MEASURE_N=%q: a multiple of 1000", s)
		}
		n = v
	}
	const lines, companies, turn = 5, 100, 1000
	ctx := context.Background()
	dsn := testDSN()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		storetest.NoPostgres(t, dsn, err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })
	var tag [6]byte
	_, _ = rand.Read(tag[:])
	name := fmt.Sprintf("z0_test_cost_%x", tag)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)") })
	cfg := admin.Config().Copy()
	cfg.Database = name
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	var version string
	if err := conn.QueryRow(ctx, "SHOW server_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("PostgreSQL %s, %d invoices of %d lines, %d companies", version, n, lines, companies)

	type shape struct {
		name             string
		column, composit bool
		inv, line        string
		durInv, durLine  []float64
		durCommit, durTx []float64
	}
	shapes := []*shape{{name: "A"}, {name: "B", column: true}, {name: "C", column: true, composit: true}, {name: "D", column: true}}
	var cids [companies][16]byte
	for i := range cids {
		cids[i] = uuidV4()
	}
	for _, s := range shapes {
		sc := "s_" + s.name
		ddl := []string{
			"CREATE SCHEMA " + sc,
			"CREATE TABLE " + sc + ".companies (id uuid PRIMARY KEY, name text NOT NULL)",
		}
		invCol, lineCol := "", ""
		ddl = append(ddl, "CREATE TABLE "+sc+".invoices (id uuid PRIMARY KEY, "+map[bool]string{true: "company_id uuid NOT NULL REFERENCES " + sc + ".companies (id), ", false: ""}[s.column]+
			"number text NOT NULL, total bigint NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), deleted_at timestamptz)")
		if s.column {
			invCol, lineCol = "company_id, ", "company_id, "
			ddl = append(ddl,
				"CREATE UNIQUE INDEX invoices_company_id_number_key ON "+sc+".invoices (company_id, number) WHERE deleted_at IS NULL",
				"CREATE INDEX invoices_company_id_created_at_id_idx ON "+sc+".invoices (company_id, created_at, id) WHERE deleted_at IS NULL")
		} else {
			ddl = append(ddl, "CREATE UNIQUE INDEX invoices_number_key ON "+sc+".invoices (number) WHERE deleted_at IS NULL")
		}
		if s.composit {
			ddl = append(ddl, "ALTER TABLE "+sc+".invoices ADD CONSTRAINT invoices_company_id_id_key UNIQUE (company_id, id)")
		}
		key := "invoice_id uuid NOT NULL REFERENCES " + sc + ".invoices (id), "
		if s.column {
			key = "company_id uuid NOT NULL REFERENCES " + sc + ".companies (id), invoice_id uuid NOT NULL REFERENCES " + sc + ".invoices (id), "
		}
		if s.composit {
			key = "company_id uuid NOT NULL REFERENCES " + sc + ".companies (id), invoice_id uuid NOT NULL, FOREIGN KEY (company_id, invoice_id) REFERENCES " + sc + ".invoices (company_id, id), "
		}
		ddl = append(ddl,
			"CREATE TABLE "+sc+".lines (id uuid PRIMARY KEY, "+key+"sku text NOT NULL, qty int NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), deleted_at timestamptz)",
			"CREATE INDEX lines_invoice_id_created_at_id_idx ON "+sc+".lines (invoice_id, created_at, id) WHERE deleted_at IS NULL")
		if s.column {
			ddl = append(ddl, "CREATE INDEX lines_company_id_created_at_id_idx ON "+sc+".lines (company_id, created_at, id) WHERE deleted_at IS NULL")
		}
		for _, q := range ddl {
			if _, err := conn.Exec(ctx, q); err != nil {
				t.Fatalf("%s: %v\n%s", s.name, err, q)
			}
		}
		for i, id := range cids {
			if _, err := conn.Exec(ctx, "INSERT INTO "+sc+".companies (id, name) VALUES ($1, $2)", id, fmt.Sprint("company ", i)); err != nil {
				t.Fatal(err)
			}
		}
		if s.column {
			s.inv = "INSERT INTO " + sc + ".invoices (id, " + invCol + "number, total) VALUES ($1, $2, $3, $4)"
			s.line = "INSERT INTO " + sc + ".lines (id, " + lineCol + "invoice_id, sku, qty) VALUES ($1, $2, $3, $4, $5)"
		} else {
			s.inv = "INSERT INTO " + sc + ".invoices (id, number, total) VALUES ($1, $2, $3)"
			s.line = "INSERT INTO " + sc + ".lines (id, invoice_id, sku, qty) VALUES ($1, $2, $3, $4)"
		}
	}

	timed := func(dur *[]float64, f func() error) {
		t0 := time.Now()
		if err := f(); err != nil {
			t.Fatal(err)
		}
		*dur = append(*dur, float64(time.Since(t0).Microseconds()))
	}
	for i := 0; i < n; i += turn {
		for k := range shapes {
			s := shapes[(k+i/turn)%len(shapes)]
			for j := i; j < i+turn; j++ {
				company := cids[j%companies]
				invID := uuidV4()
				lineIDs := make([][16]byte, lines)
				for l := range lineIDs {
					lineIDs[l] = uuidV4()
				}
				txStart := time.Now()
				tx, err := conn.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				invArgs := []any{invID, strconv.Itoa(j), int64(j)}
				if s.column {
					invArgs = []any{invID, company, strconv.Itoa(j), int64(j)}
				}
				timed(&s.durInv, func() error {
					_, err := tx.Exec(ctx, s.inv, invArgs...)
					return err
				})
				for l, id := range lineIDs {
					lineArgs := []any{id, invID, "sku-" + strconv.Itoa(l), l + 1}
					if s.column {
						lineArgs = []any{id, company, invID, "sku-" + strconv.Itoa(l), l + 1}
					}
					timed(&s.durLine, func() error {
						_, err := tx.Exec(ctx, s.line, lineArgs...)
						return err
					})
				}
				timed(&s.durCommit, func() error { return tx.Commit(ctx) })
				s.durTx = append(s.durTx, float64(time.Since(txStart).Microseconds()))
			}
		}
	}
	p := func(d []float64, q float64) float64 {
		d = slices.Clone(d)
		slices.Sort(d)
		return d[int(q*float64(len(d)-1))]
	}
	for _, s := range shapes {
		for _, k := range []struct {
			what string
			d    []float64
		}{{"invoice insert", s.durInv}, {"line insert", s.durLine}, {"commit", s.durCommit}, {"invoice+lines+commit", s.durTx}} {
			t.Logf("M %s %-22s n=%-7d p50 %8.1f us  p95 %8.1f us", s.name, k.what, len(k.d), p(k.d, 0.5), p(k.d, 0.95))
		}
	}
	share := func(what string, pick func(*shape) []float64, a, b int) {
		t.Logf("S %-22s p50: %s against %s %+6.1f percent, p95 %+6.1f percent", what, shapes[a].name, shapes[b].name,
			100*(p(pick(shapes[a]), 0.5)/p(pick(shapes[b]), 0.5)-1), 100*(p(pick(shapes[a]), 0.95)/p(pick(shapes[b]), 0.95)-1))
	}
	for _, w := range []struct {
		what string
		pick func(*shape) []float64
	}{
		{"invoice insert", func(s *shape) []float64 { return s.durInv }},
		{"line insert", func(s *shape) []float64 { return s.durLine }},
		{"invoice+lines+commit", func(s *shape) []float64 { return s.durTx }},
	} {
		share(w.what, w.pick, 1, 0) // X: the column and its index
		share(w.what, w.pick, 2, 3) // Y: the key
		share(w.what, w.pick, 3, 1) // the noise
	}
}

func uuidV4() [16]byte {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return b
}
