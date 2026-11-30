// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// The helpers of the internal tests, for the external ones.
var NewDB = newDB

type Tokens = tokens

func (m *Module) ExportedAccount(ctx context.Context, key string) (Account, string, bool, error) {
	return m.account(ctx, key)
}

var AdminURL = adminURL

// MarkVerified runs markVerified in a transaction of its own.
func (m *Module) MarkVerified(ctx context.Context, id string, signup bool) (changed bool, err error) {
	err = m.serializable(ctx, false, func(tx pgx.Tx) (e error) { changed, e = markVerified(ctx, tx, id, signup); return e })
	return changed, err
}
