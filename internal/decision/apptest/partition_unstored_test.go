// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0"
)

// inApp runs f inside the app of w, where z0.Allowed is asked: GET /ask runs the function that was set last.
type inApp struct {
	w   *ptWorld
	ask *atomic.Pointer[func(context.Context)]
}

// unstoredEach runs f on a partition world of both stores that has the route /ask.
func unstoredEach(t *testing.T, f func(t *testing.T, a inApp)) {
	t.Helper()
	for _, store := range stores() {
		t.Run(store, func(t *testing.T) {
			ask := &atomic.Pointer[func(context.Context)]{}
			asking := func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if f := ask.Load(); f != nil && r.URL.Path == "/ask" {
						(*f)(r.Context())
						return
					}
					next.ServeHTTP(w, r)
				})
			}
			f(t, inApp{newPartition(t, store, z0.WithMiddleware(asking)), ask})
		})
	}
}

// run calls f in the app, once.
func (a inApp) run(f func(ctx context.Context)) {
	a.w.T.Helper()
	a.ask.Store(&f)
	if code, out := a.w.Call(a.w.lan, "GET", "/ask", ""); code != 200 {
		a.w.T.Fatalf("ask: %d %s", code, out)
	}
}

// allowed says whether the person tok may do op to a memo that is not stored and holds rec.
func allowed(ctx context.Context, person string, op z0.Op, rec map[string]any) error {
	req := z0.Request{Resource: "memo", Op: op}
	if op == z0.OpCreate {
		req.New = rec
	} else {
		req.Old = rec
	}
	return z0.Allowed(ctx, req, z0.Principal{Actor: person, Kind: z0.KindPerson})
}

// An Unstored resource that says nothing is partitioned: the record a module hands to z0.Allowed holds the text field firm_id that z0 adds,
// and the judge reads it as it reads the column of a stored record, so a person entitled to firm A is refused a memo of firm B, whichever
// operation is asked, and a person of both firms is refused neither.
func TestAnUnstoredRecordOfAnotherPartitionIsRefused(t *testing.T) {
	unstoredEach(t, func(t *testing.T, a inApp) {
		w := a.w
		a.run(func(ctx context.Context) {
			for _, c := range []struct {
				who, firm string
				yes       bool
			}{{w.lan, w.A, true}, {w.lan, w.B, false}, {w.bea, w.A, false}, {w.bea, w.B, true}, {w.mai, w.A, true}, {w.mai, w.B, true}, {w.zed, w.A, false}, {w.zed, w.B, false}} {
				for _, op := range []z0.Op{z0.OpGet, z0.OpCreate} {
					err := allowed(ctx, c.who, op, map[string]any{"text": "x", "firm_id": c.firm})
					if err != nil && !errors.Is(err, z0.ErrForbidden) || (err == nil) != c.yes {
						t.Errorf("%s of firm %s by %s: %v, want allowed %v", op, c.firm, c.who, err, c.yes)
					}
				}
			}
		})
	})
}

// A memo that names no firm has no partition: the judge refuses it to everyone, a person of every firm included (a NULL is no partition
// anyone is entitled to).
func TestAnUnstoredRecordWithoutThePartitionIsRefused(t *testing.T) {
	unstoredEach(t, func(t *testing.T, a inApp) {
		w := a.w
		a.run(func(ctx context.Context) {
			for _, rec := range []map[string]any{{"text": "x"}, {"text": "x", "firm_id": nil}} {
				for _, who := range []string{w.lan, w.mai, w.bea, w.zed} {
					for _, op := range []z0.Op{z0.OpGet, z0.OpCreate} {
						if err := allowed(ctx, who, op, rec); !errors.Is(err, z0.ErrForbidden) {
							t.Errorf("%s of %v by %s: %v, want forbidden", op, rec, who, err)
						}
					}
				}
			}
		})
	})
}
