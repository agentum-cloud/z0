// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

var errFirstRun = errors.New("the first run rolls back")

// vanishing is a Store whose writes, once armed, run twice as after a serialization failure: the first run
// rolls back, the record is deleted by another transaction, then the second run is the one that commits.
type vanishing struct {
	model.Store
	armed bool
	id    string
}

func (s *vanishing) Do(ctx context.Context, fn func(model.Tx) error) error {
	if !s.armed {
		return s.Store.Do(ctx, fn)
	}
	if err := s.Store.Do(ctx, func(tx model.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		return errFirstRun
	}); !errors.Is(err, errFirstRun) {
		return err
	}
	if err := s.Store.Do(ctx, func(tx model.Tx) error {
		_, _, err := engine.OpDelete(ctx, tx, order, s.id, model.Stamp{}, 0)
		return err
	}); err != nil {
		return err
	}
	return s.Store.Do(ctx, fn)
}

// TestAWriteRunAgainForgetsTheFirstRun: the first run found the record, the second finds it gone; the
// answer is 404, not the first run's result for a change that was rolled back.
func TestAWriteRunAgainForgetsTheFirstRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ method, body string }{{"PATCH", `{"total":7}`}, {"PUT", `{"number":"B","total":7}`}, {"DELETE", ""}} {
		t.Run(tc.method, func(t *testing.T) {
			s := &vanishing{Store: testdb.NewStore(t, order)}
			h, err := Handler([]model.Resource{order}, s)
			if err != nil {
				t.Fatal(err)
			}
			h = versioned(h)
			w := do(h, "POST", "/orders", `{"number":"A","total":1}`)
			var rec model.Record
			unmarshal(t, w.Body.Bytes(), &rec)
			s.id, _ = rec["id"].(string)
			s.armed = true
			if w := do(h, tc.method, "/orders/"+s.id, tc.body); w.Code != http.StatusNotFound {
				t.Errorf("%s answered %d %s, not 404", tc.method, w.Code, w.Body)
			}
		})
	}
}
