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
	"html/template"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// handlerName is the name the handler is registered with (z0.WithPlugin): $request.handler of the writes it makes as itself, which the rows of the
// application admit one by one (docs/identity.md "The rows of the module").
const handlerName = "identity"

// Identity is the identity plugin of one application. It is safe for concurrent use. Close stops its pruning goroutine.
type Identity struct {
	pool      *pgxpool.Pool
	cfg       Config
	opt       options
	hash      *hasher
	thr       *throttle
	dummy     string
	ownPool   bool       // New was given the pool: bind keeps it
	binding   sync.Mutex // guards stop and done: a bind and a Close
	stop      context.CancelFunc
	done      chan struct{}
	app       atomic.Pointer[context.Context] // the context of the app that started last: the settings in force, for the pruning goroutine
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
	invites   sync.Map                                       // the client_ids MailText was given: through one of them whoever is invited joins ([Identity.nobodyJoins])
	opened    sync.Map                                       // kid -> *jose.Private: the private keys opened with the key encryption key
	mcpOff    bool
	mcpOther  bool
	paged     atomic.Bool         // the application's pages have the module's session (Session): the login takes a return address
	uses      map[string]scopeUse // what each scope of the application lets, for its pages: made by bind, and only read after
	tmpl      *template.Template  // the module's pages, with its words (templates)
	proofMu   sync.Mutex
	proofVs   []z0.Verifier                                                 // every verifier of another provider [Identity.Linked] was given (under proofMu): the action link verifies the identity proof with each in turn; none until the first
	allowed   func(context.Context, z0.Request, z0.Principal) error         // z0.Allowed: the questions the module puts to the rows as the person outside a transaction of its own (an end of session, their own grants, the get of a client); a unit test with no app sets a double
	askIn     func(context.Context, pgx.Tx, z0.Request, z0.Principal) error // allowedIn: the question of an issue, read through the issuing transaction (askSession); a test sets a double
	enqueue   func(context.Context, Message)                                // a unit test's double of the mail plugin (the app has none); nil in an app
	self      z0.Handler                                                    // the handle of z0.WithPlugin: the handler's writes as itself (z0.AsHandler(m.self)); plug registers it
	plug      z0.Option
	chunk     int // the rows one chunk of a pass writes (pruneLive, pruneRows); 0 is the pass's own (a test sets 1)
}

// New makes the module. pool is nil for the application's own pool, which the module is given when the application opens (z0.Plugin.Bind); an
// application whose pool is not the primary gives one that is, for the throttle counts its own commits. New touches no database: the app checks at
// its start that the tables of the module (its resources) and its SQL file ([SQL]) are there, and the module works from then on.
func New(ctx context.Context, pool *pgxpool.Pool, cfg Config, opts ...Option) (*Identity, error) {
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
	for _, origin := range opt.related {
		slog.Info("identity: passkeys work at another site too, named in WithPasskeys, as long as this file answers: whoever can write a page there can sign in as anybody who uses a passkey there",
			"origin", origin, "file", "https://"+opt.rpID+relatedOriginsPath)
	}
	if opt.ownClient && (cfg.Issuer == "" || !ownClientID.MatchString(opt.pagesClient)) {
		return nil, errors.New("identity: WithOwnClient needs an Issuer and a client id of 1 to 64 letters, digits, - or _")
	}
	if cfg.SignupOpen && cfg.Issuer != "" {
		return nil, errors.New("identity: Config.SignupOpen is the global switch of a module without the provider: with Config.Issuer the mode of each client (the field signup of oauth_clients) decides who may sign up")
	}
	m := &Identity{pool: pool, ownPool: pool != nil, cfg: cfg, opt: opt, life: newLifetimes(opt), keys: newKeySettings(opt), thrSet: newThrottleSettings(), acct: newAccountSettings(cfg, opt), prov: newProviderSettings(), reg: newRegistrationSettings(), fetch: newFetcher(), cimdSlots: make(chan struct{}, 8), mailSlots: make(chan struct{}, 64), allowed: z0.Allowed, askIn: allowedIn, hash: newHasher()}
	m.thr, m.tmpl = &throttle{m: m}, m.templates()
	m.self, m.plug = z0.WithPlugin(m.plugin())
	dummy, err := m.hash.make(ctx, "dummy password never matched")
	if err != nil {
		return nil, err
	}
	m.dummy = dummy // the signing keys that exist are opened by the start of the app (start), before a new one is made: through core, which holds the key encryption key
	return m, nil
}

// bind takes from the application that opens what New was not given (z0.Plugin.Bind): its pool, and with no [WithScopes] the names of its scopes, those of
// every plugin among them; then it starts the pruning goroutine. The two names of /userinfo are left out: who holds openid has them (userinfoScopes), and nobody else.
// An application that was refused later in its start may be made again with the same module, so a second bind takes the place of the first.
func (m *Identity) bind(h z0.Host) error {
	m.binding.Lock()
	defer m.binding.Unlock()
	m.halt()
	m.mcpOff = h.MCPDisabled
	m.mcpOther = h.Resource != m.cfg.Resource || !slices.Contains(h.AuthorizationServers, m.cfg.Issuer)
	if !m.ownPool {
		m.pool = platform.Pool(h)
	}
	if !m.opt.scopesGiven {
		m.opt.scopes = slices.DeleteFunc(slices.Clone(h.Scopes), func(s string) bool { return slices.Contains(userinfoScopes, s) })
	}
	if m.provider() { // only its pages say what a scope lets
		m.uses = scopeUses(platform.ScopeDefinitions(h), m.opt.scopes, m.appName())
	}
	ctx, stop := context.WithCancel(context.Background())
	m.stop, m.done = stop, make(chan struct{})
	go func(done chan struct{}) { defer close(done); m.thr.prune(ctx, time.Minute) }(m.done)
	return nil
}

// errNotOpen is the answer of a module that was given no pool before an application has bound it.
var errNotOpen = errors.New("identity: the application has not opened yet: with no pool given to New the module has a database once z0.New, or the start of z0.Run, has bound it")

// halt ends the pruning goroutine of the bind before, when there was one.
func (m *Identity) halt() {
	if m.stop != nil {
		m.stop()
		<-m.done
	}
}

// Close stops what the start of the application began in the module, the pruning goroutine; call it before you close the application or the pool. It
// leaves the pool open. A program that ends with z0.Run needs none.
func (m *Identity) Close() {
	m.binding.Lock()
	defer m.binding.Unlock()
	m.halt()
}

// Resources are the schema types the module declares. [Identity.Plugin] brings them to the app (z0.Plugin.Schemas), so the app need not list them; one
// it lists, or declares as its own User that embeds [User], is the app's and replaces the module's.
func (m *Identity) Resources() []z0.Interface {
	own := []z0.Interface{User{}, APIKey{issuer: m, ttl: m.acct.maxKeyTTL}, Session{}, Invitation{ttl: m.acct.inviteTTL, barred: m.nobodyJoins}, LoginIdentity{}, Passkey{}}
	if m.provider() {
		n := m.scopeLen()
		own = append(own, SigningKey{m: m}, OAuthClient{issuer: m.cfg.Issuer, declared: m.declaredScopes, describe: m.describeScopes, scopeLen: n, algs: m.algs()}, OAuthClientSecret{}, OAuthGrant{scopeLen: n}, ClientMetadata{scopeLen: n})
	}
	return append(own, m.privateSchemas()...)
}

// needs are the writes the handler makes as itself, each of which the app must have a row for $request.handler = identity (the start of the
// app refuses naming the missing one; docs/identity.md "The rows the module needs"). A write of the module that goes through the
// engine as the handler itself adds its Need here.
func (m *Identity) needs() []z0.Need {
	own := []z0.Need{{Resource: "api_key", Op: z0.OpDelete}, {Resource: "user", Op: z0.OpCreate}, {Resource: "session", Op: z0.OpCreate}, // a revoked key, the keys a password reset ends in its transaction, the hourly prune of the keys that expired; the create of a user (its actions of userConfirms are Confirms: no row); the record of each login
		{Resource: "session", Op: z0.OpDelete},                                                       // the hourly prune of the records whose family lapsed
		{Resource: "user", Op: z0.OpGet},                                                             // check A of every write of the module that names a user (a session, a link, a consent, a machine client) reads the target as the module: the edge's target is read as itself
		{Resource: "user", Op: userActionResetFactors},                                               // the override of an administrator's factor reset, after the rows judged the administrator (z0.Allowed)
		{Resource: "login_identity", Op: z0.OpCreate}, {Resource: "login_identity", Op: z0.OpDelete}, // the link the action link makes; the links a credential change ends in its transaction
		{Resource: "passkey", Op: z0.OpDelete}} // the passkeys a cut deletes (a factor reset, the proof of an address)
	if !m.provider() {
		return own // the grants and the rest are the provider's
	}
	// grantOnly is not here: a consent is the person's (the row names the person, and no start probe stands for one), and an app with no row
	// for it refuses every consent at run time, as it did before Only. Nor is the create of oauth_client: the table in force
	// judges the create of the client of the pages if the provider needs to make it.
	return slices.Concat(own, metadataNeeds, []z0.Need{ // metadataNeeds: the fetch, the refresh and the failure of the client metadata documents (cimd.go)
		{Resource: "oauth_grant", Op: z0.OpDelete},            // RevokeGrant: the operator or the host ends a grant, no end user acting
		{Resource: "oauth_client", Op: z0.OpDelete},           // a registration that makes room, and the hourly prune: a registered client nobody holds a consent for goes
		{Resource: "oauth_client", Op: z0.OpGet},              // check A of the consent's grant (its edge oauth_client_id) and the account page read the client as the module
		{Resource: "signing_key", Op: z0.OpCreate},            // the scheduled rotation's next key
		{Resource: "signing_key", Op: signingKeyActionRotate}, // the scheduled rotation
		{Resource: "signing_key", Op: signingKeyActionRetire}, // the retire of the active key that the Hook of a rotate queues
	}) // the read of the private keys (readKeys) is a raw read of the handler's Do: core opens private_enc for the plugin that declares signing_key, and asks no row
}

// Plugin is what the application passes to z0.New or z0.Run next to its schemas, z0.Run(schema.All, m.Plugin()): the module's handler named
// identity (the handle m keeps for its writes as itself), the routes (and the settings of the token lifetimes, and the lookup of the owners
// the deploy declares: an address is its user, made unverified with no password when there is none), the first table of each resource (tables.go) and, for a provider,
// the start. The person's own writes of a user are routes, overrides of the actions of the user (POST /users/{id}/change_password,
// request_email_change, enrol_authenticator, confirm_authenticator, remove_authenticator, regenerate_recovery_codes and end_other_sessions); the
// administrator's are core's POST /users/{id}/{action}, but reset_factors, an override too. The paths of a person's sessions (GET /sessions, GET and DELETE
// /sessions/{id}) are not listed here: they are the resource session's. The module's own routes, public or behind the token, are declared in
// [Identity.routes]: each its operationId, its OpenAPI entry and its way of authenticating.
func (m *Identity) Plugin() z0.Option { return m.plug }

// plugin is the [z0.Plugin] of the module: with the first tables of its resources (tables.go) and, for a
// provider, with the start (the first key of each algorithm, after the app checked the rows of the module, before it serves) and with
// the Prune of the hourly loop (the expired rows, the scheduled rotation of the keys). The start of every module warns of an owner set that names no
// live person. A test that runs an app with no table of session, or with no first key, clears them (export_test.go).
func (m *Identity) plugin() z0.Plugin {
	only := slices.Concat(userOnly, inviteOnly, linkOnly, passkeyOnly)
	if m.provider() {
		only = slices.Concat(only, grantOnly, metadataOnly)
	}
	p := z0.Plugin{
		Name:    handlerName,
		Schemas: m.Resources(),
		// Func deletes the open codes an administrator's disable, end_sessions or reset_factors ended, after its commit (useractions.go), and tells the
		// person a passkey they deleted (passkey.go), and mails a new invitation (invitation.go); Match gives it those. It also delivers the back-channel logouts (backchannel.go), whose rows the
		// end of a session record writes itself (identity.session_ended): Resources names no session, so no engine write of one leaves a second
		// row. A provider's handler has bclRunners deliveries at once, so a client that hangs holds one for a try's time limit and delays neither
		// another client nor the notices until that many hang at once.
		Handler:      z0.Handler{Needs: m.needs(), Only: only, Confirms: slices.Concat(userConfirms, inviteOnly), Func: m.collect, Resources: []string{"user", "passkey", "invitation"}, Match: matchOffboard},
		OwnerKey:     ownerKey,
		OwnerResolve: m.resolveOwner,
		OwnerCheck:   m.checkOwners,
		LoginMethods: loginMethods,
		Routes:       m.routes(),
		Settings:     slices.Concat(m.life.all(), []z0.AnySetting{m.keys.maxAge, m.keys.retired, m.keys.rotate}, m.thrSet.all(), m.acct.all(), m.prov.all(), m.reg.all()),
	}
	p.Rules = platform.Of(m.seed(), "user")
	p.Bind = m.bind
	p.SQL = SQL
	p.Prune = func(ctx context.Context) error { _, err := m.prune(ctx); return err }
	p.Start = m.start // the warning of an owner set with no live person; for a provider, the keys
	if m.provider() {
		p.Handler.Runners = bclRunners
	}
	return p
}

// serializable runs fn by [runTransaction]: in a transaction at SERIALIZABLE (a read, with readOnly, at REPEATABLE READ READ ONLY: one
// snapshot, no predicate locks, it cannot abort and waits for nothing: the throttle law needs only that the count's snapshot is taken after
// the insert's COMMIT returned, and it is; SERIALIZABLE would fill PostgreSQL's SSI conflict pool under a flood, SQLSTATE 53200, and DEFERRABLE
// would wait for every open serializable write of the server), again after a serialization failure or a deadlock and once after a unique or
// exclusion violation, with the budget of core's own writes. fn must not hash, sleep or call out: it can run many times. The errors are
// z0's: ErrContention when the budget or the request's deadline is spent (PostgreSQL's error inside), ErrOutcomeUnknown for a COMMIT whose
// answer was lost. The writes of a request that was authenticated carry its actor as z0.actor; the public routes have none (nobody is signed
// in yet).
func (m *Identity) serializable(ctx context.Context, readOnly bool, fn func(pgx.Tx) error) error {
	return m.serializableWithin(ctx, 0, readOnly, fn)
}

// readCommitted runs fn by [runTransaction] at READ COMMITTED ([readCommittedTx]): one statement that reads nothing it decides by, or one
// conditional statement on a row it names (PostgreSQL checks its WHERE again on the row's latest version). A deadlock (40P01) is run again: a
// token's end or use also runs the deferred trigger identity.session_settle at COMMIT, which locks the session's record after the token row,
// so a writer that locks the record first and the token after (core's DELETE /sessions/{id}, the prune) can deadlock with it. Each caller
// names the anomaly its choice rules out and has a test (iso_rc_test.go).
func (m *Identity) readCommitted(ctx context.Context, fn func(pgx.Tx) error) error {
	return runTransaction(ctx, m.pool, fn, readCommittedTx())
}

// startupBudget is the budget of the writes that contend like the start's but are reached outside it (Rewrap, the rotate of a signing key, the client-id metadata
// document); the writes of the start have it from its context. PostgreSQL reports a deadlock only after deadlock_timeout
// (1 s by default), so a budget of 2 s holds one try after the first report. Replicas that start together deadlock on the unique index and each
// try that is a victim costs that timeout; the owner's rule is that 40001 and 40P01 are retried, so the window is several timeouts long. Twenty
// replicas that start together on a loaded machine took more than 15 s (each commit makes the others' snapshots stale): it is a bound, not a wait.
const startupBudget = time.Minute

// serializableWithin is serializable with the time budget of its retries given (0 is core's).
func (m *Identity) serializableWithin(ctx context.Context, budget time.Duration, readOnly bool, fn func(pgx.Tx) error) error {
	opts := []z0.TxOption{z0.RetryFor(budget)}
	if readOnly {
		opts = append(opts, readOnlyTx())
	}
	return runTransaction(ctx, m.pool, fn, opts...)
}

// The methods of a login the handler writes into the amr of its tokens (RFC 8176): the ONE list. The writers use these names and options() declares
// them to core (z0.Plugin.LoginMethods), so a row of a permission table that names another method is refused at save.
const (
	amrPassword = "pwd"   // the password
	amrEmail    = "email" // a code mailed to the address
	amrOTP      = "otp"   // a one-time code of an authenticator, or a recovery code: the second factor
	amrMFA      = "mfa"   // a login of two factors: a password and an authenticator, or a passkey with its user verified
	amrHWK      = "hwk"   // a passkey: the proof of a key an authenticator holds
)

var loginMethods = []string{amrPassword, amrEmail, amrOTP, amrMFA, amrHWK}

// oidcScopes are the scopes of OpenID Connect the provider knows without the application declaring them. profile is not one: the module keeps
// no profile claim, so it neither advertises nor grants it (OpenID Core 5.4: a scope granted asks for its claims at /userinfo).
var oidcScopes = []string{"openid", "email", "offline_access"}

// declaredScopes are the scopes a client of this provider may be allowed: the application's (all of them, from the bind on, or those of WithScopes)
// and the OIDC ones, which no operation asks for: a client token that holds only those is refused every operation,
// and /userinfo, which is no resource operation, still answers it. A client's scopes are cut to them at the Hook of its row and again
// at every issue.
func (m *Identity) declaredScopes() []string { return slices.Concat(m.opt.scopes, oidcScopes) }

// These functions are installed by z0 before identity initializes.
var (
	allowedIn       = platform.AllowedIn.(func(context.Context, pgx.Tx, z0.Request, z0.Principal) error)
	readOnlyTx      = platform.ReadOnlyTx.(func() z0.TxOption)
	readCommittedTx = platform.ReadCommittedTx.(func() z0.TxOption)
	runTransaction  = platform.Serializable.(func(context.Context, *pgxpool.Pool, func(pgx.Tx) error, ...z0.TxOption) error)
)
