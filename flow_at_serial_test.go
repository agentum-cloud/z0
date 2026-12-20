// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
)

// TestAtScanPagesAreSerialReadOnly (FlowAt P5): every page of a scan is read at SERIALIZABLE READ ONLY, the second of two as the first (the store's
// side, View under the flag, is TestViewSerialRead); the read of the next due that ends the pass is not, at READ COMMITTED (19.5 (a)).
func TestAtScanPagesAreSerialReadOnly(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		_, vid, began := w.atFlow("pages", "due_at", "")
		for range 201 {
			w.invoice("due_at", atDue(began, 0), "")
		}
		var mu sync.Mutex
		var pages []bool
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			if tappedScan(r) && r.Method == http.MethodGet && r.URL.Path == "/receipts" {
				mu.Lock()
				pages = append(pages, postgres.SerialRead(r.Context()))
				mu.Unlock()
			}
			next.ServeHTTP(rw, r)
		})
		w.setNow(atDue(began, 0).Add(time.Hour))
		var wait *outbox.WaitError
		if err := w.scanMarked(vid); !errors.As(err, &wait) {
			t.Fatalf("the pass answered %v, want RetryAt", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(pages, []bool{true, true, false}) {
			t.Fatalf("the reads SERIALIZABLE READ ONLY: %v, want the two pages, then the next due's read at READ COMMITTED", pages)
		}
	})
}
