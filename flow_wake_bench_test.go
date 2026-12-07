// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var benchWake = flag.Bool("bench-wake", false, "run TestWakeRouteBench, a measurement and no gate")

// TestWakeRouteBench measures what the wake costs the writes (docs/flow.md, "Waiting": the two ways to wake): 8 writers patch random refunds of
// 1,000 for 15 s while 2 registrars start runs that wait for random ones of the same, once with the wake off (the baseline) and once with it on.
// It prints the writes per second and the window of each run; the 40001 and 40P01 that z0 ran again are the "could not serialize" and "deadlock
// detected" lines of the server's log in that window (docker logs --since --until on the hub's PostgreSQL), counted by the one who runs it
// (xact_rollback is no measure: every refused settle is a rollback too). Not a gate: run it with
// go test . -run TestWakeRouteBench -bench-wake -v -count=1
func TestWakeRouteBench(t *testing.T) {
	if !*benchWake {
		t.Skip("a measurement: go test . -run TestWakeRouteBench -bench-wake")
	}
	onBothStores(t, func(t *testing.T, mk appMaker) {
		if strings.HasSuffix(t.Name(), "/memory") {
			t.Skip("PostgreSQL only")
		}
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("approve", waitDef(noteOK, "1h"))
		w.rows(fid)
		recs := make([]string, 1000)
		for i := range recs {
			recs[i] = w.refund(`{"amount":1,"note":"x"}`)
		}
		var started atomic.Int64
		for _, wake := range []bool{false, true} {
			flowNoWake.Store(!wake)
			var writes atomic.Int64
			from := time.Now().UTC()
			stop := time.Now().Add(15 * time.Second)
			var wg sync.WaitGroup
			for range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for time.Now().Before(stop) {
						id := recs[rand.IntN(len(recs))]
						_, h, _ := hdo(t, "GET", w.base+"/refunds/"+id, "")
						if code, _, _ := hdo(t, "PATCH", w.base+"/refunds/"+id, fmt.Sprintf(`{"note":"n%d"}`, rand.IntN(1e8)), "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code == 200 {
							writes.Add(1)
						}
					}
				}()
			}
			for range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ctx := w.app.carry(t.Context())
					for time.Now().Before(stop) {
						id := recs[rand.IntN(len(recs))]
						body := fmt.Sprintf(`{"flow_id":%q,"flow_version_id":%q,"started_by":"bob","record_id":%q,"trigger_key":"b%d","one_per_record":false,"input":{"id":%q}}`, fid, vid, id, started.Add(1), id)
						apiReq(ctx, w.app.engineAPI, "POST", "/flow_runs", body)
						time.Sleep(20 * time.Millisecond)
					}
				}()
			}
			wg.Wait()
			n := writes.Load()
			t.Logf("wake %-5v: %5.0f writes/s (%d writes, %d runs started so far); the database log from %s to %s", wake, float64(n)/15, n, started.Load(), from.Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano))
		}
		flowNoWake.Store(false)
	})
}
