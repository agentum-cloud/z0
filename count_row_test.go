// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/pgtest"
)

// RT106 item 4a (G1): a count row over the last 24 hours, the budget an AI employee's module relies on, holds against two concurrent writes. The
// deny row two-a-day refuses a create when the actor made two refunds in the last day; two creates at one, at once, leave two: the count and the
// insert are one SERIALIZABLE transaction, so the loser is run again (40001) and counts the winner's row. A refund older than a day counts nothing.
// Law: CountRow.count_row_bounds
func TestACountRowOverADayHoldsAgainstTwoConcurrentWrites(t *testing.T) {
	t.Parallel()
	recent := `[{"name":"recent","value":{"count":{"resource":"refund","where":{"all":[{"field":"created_by","eq":{"ref":"$actor.id"}},{"field":"created_at","gte":{"now":"-24h"}}]}}}}]`
	limit := `{"key":"two-a-day","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$input.recent","gte":2}]},"then":{"effect":"deny"}}`
	tb := tableOf("[" + allowRow + "," + limit + "]")
	tb["inputs"] = json.RawMessage(recent)
	seed, _ := json.Marshal([]map[string]any{{"name": "refunds", "resource": "refund", "table": tb}})
	schemas := []Interface{Refund{}}
	opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com"), WithSeed(seed)}
	var pool *pgxpool.Pool
	a, err := newEnv(os.Getenv, schemas, append([]Option{pgStore(t, schemas, opts...), func(c *config) { pool = c.pool }}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	f := &apFix{t, a}
	for i := range 5 {
		tok := "n-r" + strconv.Itoa(i) + ".person"
		old := f.make(tok, "/refunds", `{"amount":1}`)
		if _, err := pool.Exec(t.Context(), `UPDATE refunds SET created_at = now() - interval '25 hours' WHERE id = $1`, old); err != nil {
			t.Fatal(err)
		}
		f.make(tok, "/refunds", `{"amount":1}`) // the one of the day
		var wg sync.WaitGroup
		got, bodies := make([]int, 2), make([]string, 2)
		start := make(chan struct{})
		for j := range 2 {
			wg.Go(func() {
				<-start
				// a 503 is the bounded refusal of a write PostgreSQL could not serialize within the retry budget (a loaded machine): sent again
				for end := time.Now().Add(pgtest.Patience); ; {
					if got[j], bodies[j] = f.do(tok, "POST", "/refunds", `{"amount":1}`); got[j] != http.StatusServiceUnavailable || time.Now().After(end) {
						return
					}
				}
			})
		}
		close(start)
		wg.Wait()
		if slices.Sort(got); !slices.Equal(got, []int{201, 403}) || !strings.Contains(bodies[0]+bodies[1], "two-a-day") {
			t.Errorf("round %d: two creates at one of the day answered %v %v, want one 201 and one 403 two-a-day", i, got, bodies)
		}
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM refunds WHERE created_by = $1 AND created_at > now() - interval '24 hours'`, "n-r"+strconv.Itoa(i)).Scan(&n); err != nil || n != 2 {
			t.Errorf("round %d: %d refunds of the day (%v), want 2", i, n, err)
		}
	}
}
