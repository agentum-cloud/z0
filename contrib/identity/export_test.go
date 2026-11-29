// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import "context"

// The helpers of the internal tests, for the external ones.
var NewDB = newDB

type Tokens = tokens

func (m *Module) ExportedAccount(ctx context.Context, key string) (Account, string, bool, error) {
	return m.account(ctx, key)
}

var AdminURL = adminURL
