// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// The helpers of the internal tests, for the external ones.
var NewDB = newDB

// CaptureLogs is logs: what the module logs for the length of the test (serial).
var CaptureLogs = logs

// Spy tells f of each question the module puts to the rows itself: a mint's create of api_key (before the write), a registration's
// create of oauth_client and a consent's create or widen of oauth_grant, with who asks. A test double that counts or watches; the rows alone answer.
func (m *Module) Spy(f func(z0.Request, z0.Principal)) { m.spy.Store(&f) }

// MailSlots is the channel of the mails being queued: a test fills it to see the bound.
func MailSlots(m *Module) chan struct{} { return m.mailSlots }

// Self is the handle of the module's handler, for a test that acts as it (z0.AsHandlerFor).
func (m *Module) Self() z0.Handler { return m.self }

// OptionsWithoutSeed is Plugin with no first table of session: an app built on it has none in force, so it is closed.
func (m *Module) OptionsWithoutSeed() []z0.Option { return m.optionsWithStart() }

// optionsWithStart is the plugin with the start and no seed of session; options has neither (a test that runs an app with no table of
// session, or with no first key). Each registers the handler again, so the handle the module keeps is the one this option registers.
func (m *Module) optionsWithStart() []z0.Option { return m.variant(false, true) }
func (m *Module) options() []z0.Option          { return m.variant(false, false) }

func (m *Module) variant(seed, start bool) []z0.Option {
	p := m.plugin()
	if !seed {
		p.Seed = nil
	}
	if !start {
		p.Start = nil
	}
	h, o := z0.WithPlugin(p)
	m.self = h
	return []z0.Option{o}
}

// allowIssues is the double of the questions the module puts to the rows, for a module a unit test calls with no app: it says yes, but for
// the person's own grants, which go to the engine (z0.Allowed) as they do in an app.
func allowIssues(m *Module) {
	m.allowed = func(ctx context.Context, req z0.Request, who z0.Principal) error {
		if req.Resource == "oauth_grant" {
			return z0.Allowed(ctx, req, who)
		}
		return nil
	}
}

// FailIssues makes the question of an issue to the table of session fail with err (the rows cannot be read), before the app serves a request.
func (m *Module) FailIssues(err error) {
	m.allowed = func(context.Context, z0.Request, z0.Principal) error { return err }
}

// SpyConsent tells f of who asks each question about the grants (the connected applications), then asks the rows as the module does.
func (m *Module) SpyConsent(f func(z0.Principal)) {
	next := m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, who z0.Principal) error {
		if req.Resource == "oauth_grant" {
			f(who)
		}
		return next(ctx, req, who)
	}
}

// grantAsker is the double of the question about a person's own grants (MayManage, as the module's consent asker was).
type grantAsker interface {
	MayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) (bool, error)
}

// grantsBy answers the questions about oauth_grant with c (an error is the error, a no is z0.ErrForbidden); the rest goes where it went.
func (m *Module) grantsBy(c grantAsker) {
	next := m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, who z0.Principal) error {
		if req.Resource != "oauth_grant" {
			return next(ctx, req, who)
		}
		ok, err := c.MayManage(ctx, who, req.Op, req.Old)
		if err != nil {
			return err
		}
		if !ok {
			return z0.ErrForbidden
		}
		return nil
	}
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

// The fixtures of the tests that need a user or a client with no sign-up and no admin: one Do as the module (its handler), over pool, for the
// admin (adminActor) the rows of these tests name. The Do is an app's, the module's resources only; the rows in force in the database judge every write,
// and a refusal is the error of the call.
const adminActor = "00000000-0000-4000-8000-0000000000ad"

// ErrInvalidPassword is what AddUser returns for a password under 8 characters, over 1,024 bytes or among the most common ones.
var ErrInvalidPassword = errors.New("identity: " + passwordRule)

func asModule(ctx context.Context, pool *pgxpool.Pool, fn func(tx z0.Tx) error) error {
	h, opt := z0.WithPlugin(z0.Plugin{Name: moduleName})
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthClientSecret{}, OAuthGrant{}}, z0.WithPool(pool), opt)
	if err != nil {
		return err
	}
	defer app.Close()
	return z0.Do(app.Context(ctx), z0.AsHandlerFor(h, z0.Principal{Actor: adminActor, Kind: z0.KindPerson}), fn)
}

// AddClient makes a static client as the module and returns its id and, for a client that authenticates, its secret.
//
// A spec that names no Signup gets closed (a fixture of a test that is not about the sign-in mode: the mode is required of a deploy, which picks
// one; a test of the mode names its own, and TestStaticClientNeedsSignupMode goes through New).
func AddClient(ctx context.Context, pool *pgxpool.Pool, s ClientSpec) (id, secret string, err error) {
	if s.Signup == "" {
		s.Signup = modeClosed
	}
	id, secret, rec, err := clientRecord(s)
	if err != nil {
		return "", "", err
	}
	if err = asModule(ctx, pool, func(tx z0.Tx) error { return createClient(tx, rec, secret) }); err != nil {
		return "", "", err
	}
	return id, secret, nil
}

// AddUser makes a user with a verified address and a password, as the module.
func AddUser(ctx context.Context, pool *pgxpool.Pool, email, password string) (Account, error) {
	key, err := EmailKey(email)
	if err != nil {
		return Account{}, err
	}
	if !passwordOK(password) {
		return Account{}, ErrInvalidPassword
	}
	hash, err := newHasher().make(ctx, password) // before the Do: it can run many times
	if err != nil {
		return Account{}, err
	}
	newID := newUUID()
	var id string
	var made bool
	err = asModule(ctx, pool, func(tx z0.Tx) error {
		id, made = "", false
		var e error
		id, made, e = tx.CreateIfAbsentOn("user", "email_key", map[string]any{"id": newID, "email": email, "email_key": key, "email_verified_at": instant(tx)})
		if e != nil || !made {
			return e
		}
		_, e = tx.SQL().Exec(tx.Context(), `INSERT INTO identity.password (user_id, hash, changed_at) VALUES ($1, $2, now())`, id, hash)
		return e
	})
	if err != nil {
		return Account{}, err
	}
	if !made {
		return Account{}, ErrEmailTaken
	}
	return Account{ID: id, Email: email, EmailKey: key}, nil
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
	err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		changed = false
		var key string
		if e := tx.SQL().QueryRow(ctx, `SELECT email_key FROM users WHERE id = $1`, id).Scan(&key); e != nil {
			return nil
		}
		out, _, e := m.win(ctx, tx, PurposeVerify, key, id, signup, "", nil, proofOf{})
		changed = out == proved
		return e
	})
	if err == nil && changed && !signup {
		m.endLeftKeys(ctx, id)
	}
	return changed, err
}

// ActUser makes the action of the user id as the module's own code does: in one Do of the module itself (a confirmed fact needs no row).
func (m *Module) ActUser(ctx context.Context, id, action string, set map[string]any) error {
	return z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error { return actUser(tx, id, action, set) })
}

// Collect runs the module's collection of the garbage of an action of an administrator on the user id, as the outbox delivers it (a test runs it twice, or late).
func (m *Module) Collect(ctx context.Context, id, action string) error {
	return m.collect(ctx, nil, z0.Event{RecordID: id, Action: action})
}

// CallerTx runs callerTx as a route does, for the user and the access token given, as the module itself; fn is the route's own work.
func (m *Module) CallerTx(w http.ResponseWriter, r *http.Request, user, tokenID string, fn func(z0.Tx) error) {
	m.callerTx(w, r, caller{id: user, tokenID: tokenID}, false, "the test's write", z0.AsHandler(m.self), func(tx z0.Tx, _ tokenRow) (*factorNo, error) { return nil, fn(tx) })
}

// EndLeftKeys is the deletes after a reset's commit, run by a test on its own.
func (m *Module) EndLeftKeys(ctx context.Context, id string) { m.endLeftKeys(ctx, id) }

// SetLeftKeysDeadline sets how long the deletes after a reset's commit may run (a test makes them fail with a nanosecond).
func (m *Module) SetLeftKeysDeadline(d time.Duration) { m.leftKeys = d }

// SetRegistration turns dynamic registration on or off and sets its throttle and its cap, before an app is built on the module.
func (m *Module) SetRegistration(on bool, rate, maxClients int) {
	m.reg.dcr.Default, m.reg.dcrRate.Default, m.reg.dcrMax.Default = on, rate, maxClients
}

// SetRegistrationPerAddress sets how many registered clients one address may have.
func (m *Module) SetRegistrationPerAddress(n int) { m.reg.dcrPerAddr.Default = n }

// Judge runs the judge of a second factor in a bare transaction (many tests give it a context that is no app's, where a Do is refused) and,
// after the commit, tells a spent recovery code through the bounded mail, as the callers of secondFactor tell it in their own (NIST SP 800-63B-4 4.2).
func (m *Module) Judge(ctx context.Context, userID, code, recovery string) (ok bool, err error) {
	var used string
	err = m.serializable(ctx, false, func(tx pgx.Tx) (e error) {
		j, e := m.secondFactor(ctx, tx, userID, code, recovery)
		ok, used = j.ok, j.used
		return e
	})
	if err == nil && used != "" {
		m.mail(ctx, Message{To: used, Purpose: PurposeRecoveryCodeUsed})
	}
	return ok, err
}

// TOTPCode is the code of a step, and TOTPStepSQL the step of the database's clock.
func TOTPCode(secret []byte, step int64) string { return hotp(secret, uint64(step), totpDigits) } // #nosec G115 -- a test's step

const TOTPStepSQL = totpStepSQL
