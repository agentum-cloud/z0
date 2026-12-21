// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A Rated has two bounded Decimals: rate from 0 to 1, and price at least 0 beside a Check of its own.
type Rated struct{ Schema }

func (Rated) Fields() []Field {
	return []Field{Decimal("rate", 5, 4).Min(0).Max(1), Decimal("price", 10, 2).Min(0).Check(`{"field":"price","ne":"7.00"}`)}
}

func init() { rowsOf[reflect.TypeOf(Rated{})] = "[" + allowRow + "]" }

// 19.9 item 2: the Min and Max of a Decimal bound a write as an Int's do, compared exactly (one ten-thousandth past a bound is refused, the
// bound itself passes): 400 too_small or too_large, naming the field; OpenAPI and _fields show the bound; and the table holds them as a
// CHECK beside the field's own Check, so a write of the module's own SQL past them is refused by the database.
func TestADecimalMinAndMaxBoundAWriteAndTheTable(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Rated{}}
	opts := allowAllSeed(schemas)
	pool, err := pgxpool.New(context.Background(), pgDB(t, schemas, opts...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(opts, withTuning(tuneOf(t)), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	for _, c := range []struct {
		body   string
		status int
		want   []string
	}{
		{`{"rate":"0","price":"0"}`, 201, nil},
		{`{"rate":"1.0000","price":"0.00"}`, 201, nil},
		{`{"rate":"-0.0001","price":"1.00"}`, 400, []string{`"code":"too_small"`, `"field":"/rate"`}},
		{`{"rate":"1.0001","price":"1.00"}`, 400, []string{`"code":"too_large"`, `"field":"/rate"`}},
		{`{"rate":"0.5","price":"-0.01"}`, 400, []string{`"code":"too_small"`, `"field":"/price"`}},
		{`{"rate":"0.5","price":"7.00"}`, 422, []string{"rateds_price_check"}},
	} {
		code, b := asUser(a, "ann", "POST", "/rateds", c.body)
		if code != c.status {
			t.Errorf("%s: %d %s, want %d", c.body, code, b, c.status)
		}
		for _, w := range c.want {
			if !strings.Contains(b, w) {
				t.Errorf("%s: %s, want %s in it", c.body, b, w)
			}
		}
	}

	_, b := asUser(a, "ann", "GET", "/openapi.json", "")
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, s := range doc.Components.Schemas {
		if p, ok := s.Properties["rate"]; ok && p["minimum"] == 0.0 && p["maximum"] == 1.0 {
			shown = true
		}
	}
	if !shown {
		t.Errorf("OpenAPI shows no schema whose rate has minimum 0 and maximum 1")
	}
	_, b = asUser(a, "ann", "GET", "/rateds", "", "Accept", "application/vnd.z0+json")
	var list struct {
		Fields []map[string]any `json:"_fields"`
	}
	if err := json.Unmarshal([]byte(b), &list); err != nil {
		t.Fatal(err)
	}
	shown = false
	for _, f := range list.Fields {
		if f["name"] == "rate" && f["minimum"] == 0.0 && f["maximum"] == 1.0 {
			shown = true
		}
	}
	if !shown {
		t.Errorf("_fields: %v, want rate with minimum 0 and maximum 1", list.Fields)
	}

	for stmt, constraint := range map[string]string{
		`UPDATE rateds SET rate = 1.0001`: "rateds_rate_check",
		`UPDATE rateds SET rate = -1`:     "rateds_rate_check",
		`UPDATE rateds SET price = -0.01`: "rateds_price_check",
		`UPDATE rateds SET price = 7`:     "rateds_price_check",
	} {
		_, err := pool.Exec(context.Background(), stmt)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
			t.Errorf("%s: %v, want 23514 of %s", stmt, err, constraint)
		}
	}
	if _, err := pool.Exec(context.Background(), `UPDATE rateds SET rate = 1, price = 0`); err != nil {
		t.Errorf("a write on the bound: %v", err)
	}
}
