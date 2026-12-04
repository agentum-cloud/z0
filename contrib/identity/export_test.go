// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// The helpers of the internal tests, for the external ones.
var NewDB = newDB

var HoldPasswordRow, WaitForLocks = holdPasswordRow, waitForLocks

func (m *Module) ExportedAccount(ctx context.Context, key string) (Account, string, bool, error) {
	return m.account(ctx, key)
}

var AdminURL = adminURL

// MarkVerified runs markVerified in a transaction of its own.
func (m *Module) MarkVerified(ctx context.Context, id string, signup bool) (changed bool, err error) {
	err = m.serializable(ctx, false, func(tx pgx.Tx) (e error) { changed, e = markVerified(ctx, tx, id, signup); return e })
	return changed, err
}

// SetRegistration turns dynamic registration on or off and sets its throttle and its cap, before an app is built on the module.
func (m *Module) SetRegistration(on bool, rate, maxClients int) {
	m.reg.dcr.Default, m.reg.dcrRate.Default, m.reg.dcrMax.Default = on, rate, maxClients
}

// SetRegistrationPerAddress sets how many registered clients one address may have.
func (m *Module) SetRegistrationPerAddress(n int) { m.reg.dcrPerAddr.Default = n }

// SetRevokeClients sets identity.password_change.revoke_clients before an app is built on the module.
func (m *Module) SetRevokeClients(on bool) { m.prov.revokeClients.Default = on }
