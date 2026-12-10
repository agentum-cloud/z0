// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// seenOrders is a Match that tags a write with the number of orders its own transaction holds when it runs, read through the Reader its
// context carries: the write's own record is stored by then. A failed read fails the write, as a database error does.
func seenOrders(ctx context.Context, _ model.Request) []string {
	items, err := model.ReaderFrom(ctx).List("order", 100)
	if err != nil {
		panic(err)
	}
	return []string{strconv.Itoa(len(items))}
}

// MatchReadsInTx, MatchReaderIsReadOnly and MatchRerunsOnRetry run one test each on the Store mk returns, so that a Store's package
// names them as tests of its own.
func MatchReadsInTx(t *testing.T, mk func(*testing.T, []model.Resource) model.Store) {
	matchReadsInTx(t, mk(t, Resources()))
}

func MatchReaderIsReadOnly(t *testing.T, mk func(*testing.T, []model.Resource) model.Store) {
	matchReaderIsReadOnly(t, mk(t, Resources()))
}

func MatchRerunsOnRetry(t *testing.T, mk func(*testing.T, []model.Resource) model.Store) {
	matchRerunsOnRetry(t, mk(t, Resources()))
}

// matchReadsInTx: a /batch creates A and then B; the Match of B's write reads A, which no one has committed yet, through the Reader of
// the transaction, and the rows hold the counts 1 and 2.
func matchReadsInTx(t *testing.T, s model.Store) {
	h := apiMatch(t, s, model.OutboxHandler{Name: "seen", Match: seenOrders})
	ops := `{"operations":[{"resource":"orders","op":"create","body":{"number":"A"}},{"resource":"orders","op":"create","body":{"number":"B"}}]}`
	if r := call(h, "POST", "/batch", ops); r.code != 200 {
		t.Fatalf("batch: %d %s", r.code, r.body)
	}
	var got []string
	for _, m := range rowsOfHandler(t, s, "seen") {
		got = append(got, m.Tags...)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"1", "2"}) {
		t.Errorf("the tags of the two rows are %v, want [1 2]: the Match of B reads A in the transaction", got)
	}
}

// matchReaderIsReadOnly: what a Match reads through is a Reader, and the Writer of its context is the one of any context outside a
// hook, which answers ErrNoWriter: a Match that tries to write fails the write, and nothing of it is committed.
func matchReaderIsReadOnly(t *testing.T, s model.Store) {
	h := apiMatch(t, s, model.OutboxHandler{Name: "w", Match: func(ctx context.Context, _ model.Request) []string {
		if _, ok := model.ReaderFrom(ctx).(model.Writer); ok {
			panic("the Reader of a Match is a Writer")
		}
		if _, err := model.WriterFrom(ctx).Create("order", map[string]any{"number": "FROM-MATCH"}); err != nil {
			panic(err) // ErrNoWriter: the write is refused
		}
		return []string{"t"}
	}})
	if r := call(h, "POST", "/orders", `{"number":"A"}`); r.code != 500 {
		t.Errorf("a Match that writes: the write answered %d %s, want 500", r.code, r.body)
	}
	if r := call(h, "GET", "/orders?limit=100", ""); r.code != 200 || len(anyItems(r.rec)) != 0 {
		t.Errorf("nothing may be committed: %d %s", r.code, r.body)
	}
	if rows := rowsOfHandler(t, s, "w"); len(rows) != 0 {
		t.Errorf("the failed write left %d rows", len(rows))
	}
}

// matchRerunsOnRetry: a write the Store runs twice (the first run rolled back, as on a 40001) calls a Match that reads again, and the
// committed row has the tag of the last run, which read the transaction of that run.
func matchRerunsOnRetry(t *testing.T, s model.Store) {
	calls := 0
	h := apiMatch(t, Rerun(s), model.OutboxHandler{Name: "n", Match: func(ctx context.Context, req model.Request) []string {
		calls++
		return []string{fmt.Sprintf("call-%d/%s", calls, seenOrders(ctx, req)[0])}
	}})
	mustCreate(t, h, "orders", `{"number":"A"}`)
	mustCreate(t, h, "orders", `{"number":"B"}`)
	var got []string
	for _, m := range rowsOfHandler(t, s, "n") {
		got = append(got, m.Tags...)
	}
	slices.Sort(got)
	if calls != 4 || !slices.Equal(got, []string{"call-2/1", "call-4/2"}) {
		t.Errorf("%d calls, tags %v, want 4 calls and [call-2/1 call-4/2]: the tag of the run that committed", calls, got)
	}
}
