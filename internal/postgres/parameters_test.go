// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// A scope at the bound of its tree (327 nodes of 200 values) and a filter of 200 values more bind over 65,535 parameters: the Store refuses
// the read, naming the count, before it sends the statement; PostgreSQL's own error of the protocol never reaches the caller.
func TestAStatementOfMoreThan65535ParametersIsRefusedBeforeItIsSent(t *testing.T) {
	t.Parallel()
	rs := GuardResources()
	doc := rs[1]
	s := newStore(t, rs).(*postgres.Store)
	s.IdleTimeout = time.Minute // under -race on a slow machine the text of 65,401 parameters takes longer than the 5 seconds of a request
	values := func(from int) []any {
		vs := make([]any, model.MaxIn)
		for i := range vs {
			vs[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", from*model.MaxIn+i)
		}
		return vs
	}
	var conds []model.Cond
	for n := range model.MaxScopeNodes {
		conds = append(conds, model.CondIn("id", values(n)...))
	}
	scope, err := doc.Scope(conds)
	if err != nil {
		t.Fatal(err)
	}
	filter, err := doc.Scope([]model.Cond{model.CondIn("id", values(model.MaxScopeNodes)...)})
	if err != nil {
		t.Fatal(err)
	}
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 10}
	read := func(fs []model.Where) error {
		q.Filters = fs
		return s.View(t.Context(), func(tx model.Tx) error { _, err := tx.List("doc", q); return err })
	}
	if err := read(scope); err != nil { // 65,401 parameters: still sent
		t.Fatalf("the scope alone: %v", err)
	}
	var many *model.TooManyParameters
	err = read(append(scope, filter...))
	if !errors.As(err, &many) || many.N != (model.MaxScopeNodes+1)*model.MaxIn+1 { // and the limit
		t.Fatalf("scope and filter: %v, want TooManyParameters of %d", err, (model.MaxScopeNodes+1)*model.MaxIn+1)
	}
}
