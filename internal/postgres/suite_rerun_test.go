// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"

	"github.com/agentum-cloud/z0/internal/model"
)

var errRunAgain = errors.New("storetest: run again")

type rerun struct{ model.Store }

// Rerun wraps s so that every Do runs its function twice: the first run is rolled back, as the PostgreSQL Store
// does on a serialization failure, and the second is the one that commits. A function that keeps state between
// runs (a flag set outside the transaction, a body changed in place) then gives another answer than it would once.
func Rerun(s model.Store) model.Store { return rerun{s} }

func (s rerun) Do(ctx context.Context, fn func(model.Tx) error) error {
	err := s.Store.Do(ctx, func(tx model.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		return errRunAgain
	})
	if !errors.Is(err, errRunAgain) {
		return err
	}
	return s.Store.Do(ctx, fn)
}
