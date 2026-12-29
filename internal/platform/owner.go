// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// OwnerCheck asks once more about the people that identity resolved. It counts only beside Rules that are given, which no other module can make.
// Law: Duties.raw_callback
type OwnerCheck func(context.Context, pgx.Tx, map[string]string) error
