// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Private marks a table written only through an internal database handle.
type Private bool

// Trail registers the audit module’s read-only check for start and check.
var Trail any

// z0 sets these once at initialization. Only identity and the trail use them.
// The concrete types belong to z0, which imports this package.
var (
	SQL                                                  func(tx any) pgx.Tx
	Pool                                                 func(host any) *pgxpool.Pool
	AllowedIn, Serializable, ReadOnlyTx, ReadCommittedTx any
	Seal, Open                                           func(tx any, resource, field, id, value string) (string, error)
)
