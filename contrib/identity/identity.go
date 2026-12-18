// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package identity is the module of users, passwords, tokens and keys for a z0 application: the resource User, the eight routes under
// Prefix (POST signup, login, token, revoke, otp, otp/verify, password and email; a key is core's create at POST /api_keys), its Private
// tables (private.go) and its one SQL file (identity.sql, [SQL]), which `<app> migrate diff` writes into the app's migrations (see README.md).
//
// The throttle and the hash are units of their own; the handler only calls them in order: throttle, then hash, then the
// database, so a refused attempt costs no hash and a hash never runs inside a retried transaction.
package identity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// moduleName is the name the module is registered with (z0.WithHandler): $request.handler of the writes it makes as itself, which the rows of the
// application admit one by one (docs/identity.md "The rows of the module").
const moduleName = "identity"

// Module is the identity module of one application. It is safe for concurrent use. Close stops its pruning goroutine.
type Module struct {
	pool      *pgxpool.Pool
	cfg       Config
	opt       options
	hash      *hasher
	thr       *throttle
	dummy     string
	stop      context.CancelFunc
	done      chan struct{}
	life      lifetimes
	keys      keySettings
	thrSet    throttleSettings
	acct      accountSettings
	prov      providerSettings
	reg       registrationSettings
	fetch     *fetcher                                       // the one fetch of a client metadata document (cimdfetch.go)
	mailSlots chan struct{}                                  // the mails being queued: at most cap(mailSlots) goroutines of otp.go mail
	cimdSlots chan struct{}                                  // the fetches in flight
	cimdNew   atomic.Int64                                   // of them, the fetches of a document that is not cached: at most cap(cimdSlots) minus the reserved ones
	spy       atomic.Pointer[func(z0.Request, z0.Principal)] // a test's double (export_test.go) told of each question the module puts to the rows; nil in an app
	opened    sync.Map                                       // kid -> *jose.Private: the private keys opened with the key encryption key
	live      atomic.Bool
	proofMu   sync.Mutex
	proofVs   []z0.Verifier                                                 // every verifier of another provider [Module.Linked] was given (under proofMu): the action link verifies the identity proof with each in turn; none until the first
	allowed   func(context.Context, z0.Request, z0.Principal) error         // z0.Allowed: the questions the module puts to the rows as the person outside a transaction of its own (an end of session, their own grants, the get of a client); a unit test with no app sets a double
	askIn     func(context.Context, pgx.Tx, z0.Request, z0.Principal) error // z0.AllowedIn: the question of an issue, read through the issuing transaction (askSession); a test sets a double
	enqueue   func(context.Context, Message)                                // a unit test's double of the mail plugin (the app has none); nil in an app
	self      z0.Handler                                                    // the handle of z0.WithPlugin: the module's writes as itself (z0.AsHandler(m.self)); plug registers it
	plug      z0.Option
}

// New starts the module over the database of pool: the app checks at its start that the tables of the module (its resources) and its SQL file
// ([SQL]) are there. pool must be the primary: the throttle counts its own commits.
func New(ctx context.Context, pool *pgxpool.Pool, cfg Config, opts ...Option) (*Module, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	cfg.Resource = normalResource(cfg.Resource)
	opt, err := newOptions(opts)
	if err != nil {
		return nil, err
	}
	if err := opt.passkeyParty(cmp.Or(cfg.Issuer, cfg.Resource)); err != nil {
		return nil, err
	}
	if cfg.SignupOpen && cfg.Issuer != "" {
		return nil, errors.New("identity: Config.SignupOpen is the global switch of a module without the provider: with Config.Issuer the mode of each client (the field signup of oauth_clients, which a static client's seed record gives) decides who may sign up")
	}
	m := &Module{pool: pool, cfg: cfg, opt: opt, life: newLifetimes(opt), keys: newKeySettings(opt), thrSet: newThrottleSettings(), acct: newAccountSettings(cfg, opt), prov: newProviderSettings(), reg: newRegistrationSettings(), fetch: newFetcher(), cimdSlots: make(chan struct{}, 8), mailSlots: make(chan struct{}, 64), allowed: z0.Allowed, askIn: z0.AllowedIn, hash: newHasher()}
	m.thr = &throttle{m: m}
	own, err := m.ownScopes()
	if err != nil {
		return nil, err
	}
	m.opt.scopes = append(m.opt.scopes, slices.DeleteFunc(own, func(s string) bool { return slices.Contains(m.opt.scopes, s) })...)
	m.self, m.plug = z0.WithPlugin(m.plugin())
	dummy, err := m.hash.make(ctx, "dummy password never matched")
	if err != nil {
		return nil, err
	}
	m.dummy = dummy // the signing keys that exist are opened by the start of the app (start), before a new one is made: through core, which holds the key encryption key
	pctx, stop := context.WithCancel(context.Background())
	m.stop, m.done = stop, make(chan struct{})
	go func() { defer close(m.done); m.thr.prune(pctx, time.Minute) }()
	m.live.Store(true)
	return m, nil
}

// Close stops the pruning goroutine and ends the throttle. It leaves the
// pool open.
func (m *Module) Close() {
	if m.live.Swap(false) {
		m.stop()
		<-m.done
	}
}

// Resources are the schema types the module declares. [Module.Plugin] brings them to the app (z0.Plugin.Schemas), so the app need not list them; one
// it lists, or declares as its own User that embeds [User], is the app's and replaces the module's.
func (m *Module) Resources() []z0.Interface {
	own := []z0.Interface{User{}, APIKey{ttl: m.acct.maxKeyTTL}, Session{}, Invitation{ttl: m.acct.inviteTTL}, LoginIdentity{}, Passkey{}}
	if m.provider() {
		own = append(own, SigningKey{m: m}, OAuthClient{declared: m.declaredScopes(), algs: m.algs()}, OAuthClientSecret{}, OAuthGrant{}, ClientMetadata{})
	}
	return append(own, m.privateSchemas()...)
}

// needs are the writes the module makes as itself, each of which the app must have a row for $request.handler = identity (the start of the
// app refuses naming the missing one; docs/identity.md "The rows the module needs"). A write of the module that goes through the
// engine as the module itself adds its Need here.
func (m *Module) needs() []z0.Need {
	own := []z0.Need{{Resource: "api_key", Op: z0.OpDelete}, {Resource: "user", Op: z0.OpCreate}, {Resource: "session", Op: z0.OpCreate}, // a revoked key, the keys a password reset ends after its commit, the hourly prune of the keys that expired; the create of a user (its proof, change and factor are Confirms: no row); the record of each login
		{Resource: "session", Op: z0.OpDelete},                                                       // the hourly prune of the records whose family lapsed
		{Resource: "user", Op: z0.OpGet},                                                             // check A of every write of the module that names a user (a session, a link, a consent, a machine client) reads the target as the module: the edge's target is read as itself
		{Resource: "user", Op: "factor_reset"},                                                       // the override of an administrator's factor reset, after the rows judged the administrator (z0.Allowed)
		{Resource: "login_identity", Op: z0.OpCreate}, {Resource: "login_identity", Op: z0.OpDelete}, // the link the action link makes; the links a credential change ends after its commit
		{Resource: "passkey", Op: z0.OpDelete}} // the passkeys a cut deletes (a factor reset, a password change or reset, the proof of an address)
	if !m.provider() {
		return own // the grants and the rest are the provider's
	}
	// grantOnly is not here: a consent is the person's (the row names the person, and no start probe stands for one), and an app with no row
	// for it refuses every consent at run time, as it did before Only. Nor is the create of oauth_client: a static client is a seed record, which
	// the seed tables of the app judge at the first install, and the start probes nothing for it.
	return append(own, []z0.Need{
		{Resource: "oauth_grant", Op: z0.OpDelete},  // RevokeGrant: the operator or the host ends a grant, no end user acting
		{Resource: "oauth_client", Op: z0.OpDelete}, // a registration that makes room, and the hourly prune: a registered client nobody holds a consent for goes
		{Resource: "oauth_client", Op: z0.OpGet},    // check A of the consent's grant (its edge oauth_client_id) and the account page read the client as the module
		{Resource: "signing_key", Op: z0.OpCreate},  // the scheduled rotation's next key
		{Resource: "signing_key", Op: "rotate"},     // the scheduled rotation
		{Resource: "signing_key", Op: "retire"},     // the retire of the active key that the Hook of a rotate queues
	}...) // the read of the private keys (readKeys) is a raw read of the module's Do: core opens private_enc for the plugin that declares signing_key, and asks no row
}

// Plugin is what the application passes to z0.New or z0.Run next to its schemas, z0.Run(schema.All, m.Plugin()): the module's handler named
// identity (the handle m keeps for its writes as itself), the routes (and the settings of the token lifetimes, and the lookup of the owners
// the deploy declares: an address is its user, made unverified with no password when there is none), the first table of session and, for a provider,
// the start. The person's own writes of a user are routes, overrides of the actions of the user (POST /users/{id}/change_password, change_email,
// enrol_factor, confirm_factor, remove_factor, regenerate_recovery and end_other_sessions); the administrator's are core's POST /users/{id}/{action}, but
// factor_reset, an override too. The paths of a person's sessions (GET /sessions, GET and DELETE
// /sessions/{id}) are not listed here: they are the resource session's. The module's own routes, public or behind the token, are declared in
// [Module.routes]: each its operationId, its OpenAPI entry and its way of authenticating.
func (m *Module) Plugin() z0.Option { return m.plug }

// plugin is the [z0.Plugin] of the module: with the seed of session (session_ask.go; an app's own seed may not name that resource) and, for a
// provider, with the start (the first key of each algorithm and the rewrap, after the app checked the rows of the module, before it serves) and with
// the Prune of the hourly loop (the expired rows, the scheduled rotation of the keys). A test that runs an app with no table of session, or with no first key, clears them (export_test.go).
func (m *Module) plugin() z0.Plugin {
	only := slices.Concat(userOnly, inviteOnly, linkOnly, passkeyOnly)
	if m.provider() {
		only = slices.Concat(only, grantOnly, metadataOnly)
	}
	p := z0.Plugin{
		Name:    moduleName,
		Schemas: m.Resources(), // the plugin declares its resources: the maker of a seed record is the plugin that declares the resource (an app that lists a type of them, or embeds it, replaces it)
		// Func deletes the open codes an administrator's disable, end_sessions or factor_reset ended, after its commit (useractions.go), and tells the
		// person a passkey they deleted (passkey.go); Match gives it those. It also delivers the back-channel logouts (backchannel.go), whose rows the
		// end of a session record writes itself (identity.session_ended): Resources names no session, so no engine write of one leaves a second
		// row. A provider's handler has bclRunners deliveries at once, so a client that hangs holds one for a try's time limit and delays neither
		// another client nor the notices until that many hang at once.
		Handler:      z0.Handler{Needs: m.needs(), Only: only, Confirms: slices.Concat(userConfirms, inviteOnly), Func: m.collect, Resources: []string{"user", "passkey"}, Match: matchOffboard},
		OwnerKey:     ownerKey,
		OwnerResolve: m.resolveOwner,
		LoginMethods: loginMethods,
		Routes:       m.routes(),
		Settings:     slices.Concat(m.life.all(), []z0.AnySetting{m.keys.maxAge, m.keys.retired, m.keys.rotate}, m.thrSet.all(), m.acct.all(), m.prov.all(), m.reg.all()),
	}
	p.Seed = identitySeed
	p.SQL = SQL
	p.Prune = func(ctx context.Context) error { _, err := m.prune(ctx); return err }
	if m.provider() {
		p.Start = m.start
		p.Handler.Runners = bclRunners
	}
	return p
}

// serializable runs fn by [z0.Serializable]: in a transaction at SERIALIZABLE (a read, with readOnly, at REPEATABLE READ READ ONLY: one
// snapshot, no predicate locks, it cannot abort and waits for nothing: the throttle law needs only that the count's snapshot is taken after
// the insert's COMMIT returned, and it is; SERIALIZABLE would fill PostgreSQL's SSI conflict pool under a flood, SQLSTATE 53200, and DEFERRABLE
// would wait for every open serializable write of the server), again after a serialization failure or a deadlock and once after a unique or
// exclusion violation, with the budget of core's own writes. fn must not hash, sleep or call out: it can run many times. The errors are
// z0's: ErrContention when the budget or the request's deadline is spent (PostgreSQL's error inside), ErrOutcomeUnknown for a COMMIT whose
// answer was lost. The writes of a request that was authenticated carry its actor as z0.actor; the public routes have none (nobody is signed
// in yet).
func (m *Module) serializable(ctx context.Context, readOnly bool, fn func(pgx.Tx) error) error {
	return m.serializableWithin(ctx, 0, readOnly, fn)
}

// readCommitted runs fn by [z0.Serializable] at READ COMMITTED ([z0.ReadCommittedTx]): one statement that reads nothing it decides by, or one
// conditional statement on a row it names (PostgreSQL checks its WHERE again on the row's latest version). A deadlock (40P01) is run again: a
// token's end or use also runs the deferred trigger identity.session_settle at COMMIT, which locks the session's record after the token row,
// so a writer that locks the record first and the token after (core's DELETE /sessions/{id}, the prune) can deadlock with it. Each caller
// names the anomaly its choice rules out and has a test (iso_rc_test.go).
func (m *Module) readCommitted(ctx context.Context, fn func(pgx.Tx) error) error {
	return z0.Serializable(ctx, m.pool, fn, z0.ReadCommittedTx())
}

// startupBudget is the budget of the writes that contend like the start's but are reached outside it (Rewrap, Rotate, the client-id metadata
// document); the writes of the start have it from its context. PostgreSQL reports a deadlock only after deadlock_timeout
// (1 s by default), so a budget of 2 s holds one try after the first report. Replicas that start together deadlock on the unique index and each
// try that is a victim costs that timeout; the owner's rule is that 40001 and 40P01 are retried, so the window is several timeouts long. Twenty
// replicas that start together on a loaded machine took more than 15 s (each commit makes the others' snapshots stale): it is a bound, not a wait.
const startupBudget = time.Minute

// serializableWithin is serializable with the time budget of its retries given (0 is core's).
func (m *Module) serializableWithin(ctx context.Context, budget time.Duration, readOnly bool, fn func(pgx.Tx) error) error {
	opts := []z0.TxOption{z0.RetryFor(budget)}
	if readOnly {
		opts = append(opts, z0.ReadOnlyTx())
	}
	return z0.Serializable(ctx, m.pool, fn, opts...)
}

// The methods of a login the module writes into the amr of its tokens (RFC 8176): the ONE list. The writers use these names and options() declares
// them to core (z0.WithLoginMethods), so a row of a permission table that names another method is refused at save.
const (
	amrPassword = "pwd"   // the password
	amrEmail    = "email" // a code mailed to the address
	amrOTP      = "otp"   // a one-time code of an authenticator, or a recovery code: the second factor
	amrMFA      = "mfa"   // a login of two factors: a password and an authenticator, or a passkey with its user verified
	amrHWK      = "hwk"   // a passkey: the proof of a key an authenticator holds
)

var loginMethods = []string{amrPassword, amrEmail, amrOTP, amrMFA, amrHWK}

// oidcScopes are the scopes of OpenID Connect the provider knows without the application declaring them.
var oidcScopes = []string{"openid", "email", "profile", "offline_access"}

// declaredScopes are the scopes a client of this provider may be allowed: the ones the application declares (WithScopes, normally
// z0.Scopes(schemas)) and the OIDC ones, which no operation asks for: a client token that holds only those is refused every operation,
// and /userinfo, which is no resource operation, still answers it. A client's scopes are cut to them at the Hook of its row and again
// at every issue.
func (m *Module) declaredScopes() []string { return slices.Concat(m.opt.scopes, oidcScopes) }

// ownScopes are the scope names of the module's own resources and of its routes behind the token, as z0 derives them (z0.Operations: one name
// for each operation, routes:<ID> for a route that overrides no action), in the order of the operations. [New] adds them to the scopes of
// WithScopes (by the founding rule one action is one scope, so a resource of the module whose names no login holds is a gap), never the names
// of the app's resources or of core's, which the module cannot know: those come by WithScopes alone.
func (m *Module) ownScopes() ([]string, error) {
	own := map[string]bool{}
	for _, s := range m.Resources() {
		own[z0.ResourceName(s)] = true
	}
	_, routes := z0.WithPlugin(z0.Plugin{Name: moduleName, Routes: m.routes()}) // a probe: only its routes are read, never given to an app
	ops, err := z0.Operations(m.Resources(), routes)
	if err != nil {
		return nil, fmt.Errorf("identity: the scopes of the module's resources: %w", err)
	}
	var out []string
	for _, o := range ops {
		if (o.Route || own[o.Resource]) && o.Scope != "" && !slices.Contains(out, o.Scope) {
			out = append(out, o.Scope)
		}
	}
	return out, nil
}
