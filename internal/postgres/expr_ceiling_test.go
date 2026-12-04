// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/storetest"
)

// The documented ceiling (docs/policy.md, "expressions"): a number past MaxDecimalText characters cannot be computed by the Go check, which
// get and a write use, while PostgreSQL computes on, so a list judges by the value. At the ceiling the two agree.
func TestTheCeilingOfANumberInGoAndInPostgreSQL(t *testing.T) {
	s := newStore(t, storetest.Resources())
	ctx := context.Background()
	rec := model.NewRecord(model.Record{}, model.Stamp{At: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)})
	if err := s.Do(ctx, func(tx model.Tx) error { return tx.Insert("specimen", rec) }); err != nil {
		t.Fatal(err)
	}
	lit := func(digits int) *model.Expr {
		return &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "1" + strings.Repeat("0", digits-1)}
	}
	for digits, goSays := range map[int]model.Tri{model.MaxDecimalText: model.TriTrue, model.MaxDecimalText + 1: model.TriUnknown} {
		// 10^(a-1) * 10^(b-1) has a+b-1 digits
		f := model.Where{Cmp: model.NotNull, Left: &model.Expr{Op: model.ExprMul, Args: []*model.Expr{lit(502), lit(digits - 501)}}}
		if err := s.View(ctx, func(tx model.Tx) error {
			got, err := model.Eval(tx, f, rec)
			if err != nil {
				return err
			}
			listed, err := tx.List("specimen", model.Query{Filters: []model.Where{f}, SortField: "created_at", SortType: model.Time, Limit: 10})
			if got != goSays || len(listed) != 1 {
				t.Errorf("%d digits: the Go check says %v (want %v), the list has %d records (want 1)", digits, got, goSays, len(listed))
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}
