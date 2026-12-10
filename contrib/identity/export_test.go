// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// The helpers of the internal tests, for the external ones.
var NewDB = newDB

// Spy tells f of each question the module puts to the rows itself: a mint's create of api_key (before the write) and a registration's
// create of oauth_client, with who asks. A test double that counts or watches; the rows alone answer.
func (m *Module) Spy(f func(z0.Request, z0.Principal)) { m.spy.Store(&f) }

// OptionsWithoutSeed is Options with no first table of session: an app built on it has none in force, so it is closed.
func (m *Module) OptionsWithoutSeed() []z0.Option { return m.options() }

// allowIssues is the double of the question of an issue to the table of session, for a module a unit test calls with no app: it says yes.
func allowIssues(m *Module) {
	m.allowed = func(context.Context, z0.Request, z0.Principal) error { return nil }
}

// SpyConsent tells f of who asks each question about the grants (the connected applications), then asks the rows as the module does.
func (m *Module) SpyConsent(f func(z0.Principal)) { m.consent = spyConsent{f} }

type spyConsent struct{ f func(z0.Principal) }

func (s spyConsent) MayConsent(ctx context.Context, bs bsession, c client, scopes, audience []string, at time.Time) (bool, error) {
	return allowedConsent{}.MayConsent(ctx, bs, c, scopes, audience, at)
}

func (s spyConsent) MayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) (bool, error) {
	s.f(who)
	return allowedConsent{}.MayManage(ctx, who, op, grant)
}

// SignIDToken signs claims as the module signs an ID token: the active key of the first algorithm, typ JWT.
func (m *Module) SignIDToken(ctx context.Context, claims []byte) (string, error) {
	return m.signWith(ctx, m.algs()[0], claims, "JWT")
}

// VerifiedBy says jws verifies with the JWKS body jwks.
func VerifiedBy(jwks []byte, jws string) bool {
	set, err := jose.ParseJWKS(jwks)
	if err != nil {
		return false
	}
	_, _, err = set.Verify(jws, "RS256")
	return err == nil
}

var HoldPasswordRow, WaitForLocks = holdPasswordRow, waitForLocks

func (m *Module) ExportedAccount(ctx context.Context, key string) (Account, string, bool, error) {
	return m.account(ctx, key)
}

var AdminURL = adminURL

// CountKeyDraws counts the private keys drawn until the test ends (a test that calls it is not parallel).
func CountKeyDraws(t interface{ Cleanup(func()) }) *atomic.Int64 {
	n, was := new(atomic.Int64), drawKey.Load()
	count := func(alg string) (*jose.Private, error) {
		n.Add(1)
		if was != nil {
			return (*was)(alg)
		}
		return jose.Generate(alg)
	}
	drawKey.Store(&count)
	t.Cleanup(func() { drawKey.Store(was) })
	return n
}

// MarkVerified is the proof of the address of the user id as the code of a verify makes it (win), in a transaction of its own, then the deletes of
// the keys after the commit: it reports whether the address was proved (a verified or an unknown user: no).
func (m *Module) MarkVerified(ctx context.Context, id string, signup bool) (changed bool, err error) {
	err = m.asPerson(ctx, id, func(tx z0.Tx) error {
		changed = false
		var key string
		if e := tx.SQL().QueryRow(ctx, `SELECT email_key FROM users WHERE id = $1`, id).Scan(&key); e != nil {
			return nil
		}
		out, _, e := m.win(ctx, tx, PurposeVerify, key, id, signup, "", nil)
		changed = out == proved
		return e
	})
	if err == nil && changed && !signup {
		m.endLeftKeys(ctx, id)
	}
	return changed, err
}

// ActUser makes the action of the user id as the module's own code does: in one Do of the module's handler for that person.
func (m *Module) ActUser(ctx context.Context, id, action string, set map[string]any) error {
	return m.asPerson(ctx, id, func(tx z0.Tx) error { return actUser(tx, id, action, set) })
}

// SetLeftKeysDeadline sets how long the deletes after a reset's commit may run (a test makes them fail with a nanosecond).
func (m *Module) SetLeftKeysDeadline(d time.Duration) { m.leftKeys = d }

// SetRegistration turns dynamic registration on or off and sets its throttle and its cap, before an app is built on the module.
func (m *Module) SetRegistration(on bool, rate, maxClients int) {
	m.reg.dcr.Default, m.reg.dcrRate.Default, m.reg.dcrMax.Default = on, rate, maxClients
}

// SetRegistrationPerAddress sets how many registered clients one address may have.
func (m *Module) SetRegistrationPerAddress(n int) { m.reg.dcrPerAddr.Default = n }

// SetRevokeClients sets identity.password_change.revoke_clients before an app is built on the module.
func (m *Module) SetRevokeClients(on bool) { m.prov.revokeClients.Default = on }

// Judge runs the judge of a second factor in a transaction of its own and, after the commit, tells a spent recovery code as every
// caller of secondFactor does (NIST SP 800-63B-4 4.2).
func (m *Module) Judge(ctx context.Context, userID, code, recovery string) (ok bool, err error) {
	var used string
	err = m.serializable(ctx, false, func(tx pgx.Tx) (e error) {
		j, e := m.secondFactor(ctx, tx, userID, code, recovery)
		ok, used = j.ok, j.used
		return e
	})
	if err == nil && used != "" {
		m.mail(Message{To: used, Purpose: PurposeRecoveryCodeUsed})
	}
	return ok, err
}

// TOTPCode is the code of a step, and TOTPStepSQL the step of the database's clock.
func TOTPCode(secret []byte, step int64) string { return hotp(secret, uint64(step), totpDigits) } // #nosec G115 -- a test's step

const TOTPStepSQL = totpStepSQL
