// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
)

// ErrRunNotRunning is the refusal of a write whose token is a flow run's and whose run may not make it now: the run is gone, or its status does not
// take that call (docs/flow.md, "The run's token"). The API answers 422 hook_refused with the fault run_not_running, and the answer is never kept under the Idempotency-Key.
var ErrRunNotRunning = errors.New("z0: the run of this token is not running")

type txGuardKey struct{}

// TxGuard is a check a request's write runs inside its own transaction, after the answer kept under its Idempotency-Key is looked for (a replay is
// never checked) and before the write: an error refuses the write and rolls the transaction back, so nothing is kept.
type TxGuard = func(tx Tx) error

// WithTxGuard is ctx with the guard of the writes of the request. Only the root package sets it, for a principal whose token is a run's.
func WithTxGuard(ctx context.Context, g TxGuard) context.Context {
	return context.WithValue(ctx, txGuardKey{}, g)
}

// TxGuardFrom is the guard of the writes of ctx, nil when it has none.
func TxGuardFrom(ctx context.Context) TxGuard {
	g, _ := ctx.Value(txGuardKey{}).(TxGuard)
	return g
}

// ShareLocker is a Tx that can read a record and keep it from being changed until the transaction ends (SELECT ... FOR SHARE): a write that reads
// a row it must find as it read it, inside SERIALIZABLE, takes the row lock instead of a lock of its own. A Tx that has no concurrent writers
// (the memory store) reads it plainly.
type ShareLocker interface {
	GetForShare(resource, id string) (rec Record, ok bool, err error)
}

// GetShared reads the record as tx's Get does, locking it against writers when tx can.
func GetShared(tx Tx, resource, id string) (Record, bool, error) {
	if l, ok := tx.(ShareLocker); ok {
		return l.GetForShare(resource, id)
	}
	return tx.Get(resource, id)
}
