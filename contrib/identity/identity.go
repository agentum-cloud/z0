// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package identity is the module of users, passwords, tokens and keys for a z0 application: the resource User, the nine routes under
// Prefix (POST signup, login, token, revoke, otp, otp/verify, keys, password and email), and the tables of the schema identity (see README.md).
//
// The throttle and the hash are units of their own; the handler only calls them in order: throttle, then hash, then the
// database, so a refused attempt costs no hash and a hash never runs inside a retried transaction.
package identity

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// newestMigration is the newest file of Migrations() whose columns New looks for (a later file changes data only).
const newestMigration = "20261218000004_identity_mfa_challenge.sql"

//go:embed migrations/*.sql
var migrations embed.FS

// Migrations are the SQL files of the schema identity, the root of the file system. Copy them into the migration directory of the
// application under names that sort after the migration that creates users, then run "migrate hash".
func Migrations() fs.FS {
	sub, _ := fs.Sub(migrations, "migrations")
	return sub
}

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
	cimdSlots chan struct{}                                  // the fetches in flight
	cimdNew   atomic.Int64                                   // of them, the fetches of a document that is not cached: at most cap(cimdSlots) minus the reserved ones
	consent   consentAsker                                   // the one question of a consent to the policy (the engine, z0.Allowed; a test double stands in for it in unit tests)
	spy       atomic.Pointer[func(z0.Request, z0.Principal)] // a test's double (export_test.go) told of each question the module puts to the rows; nil in an app
	opened    sync.Map                                       // kid -> *jose.Private: the private keys opened with the key encryption key
	live      atomic.Bool
	allowed   func(context.Context, z0.Request, z0.Principal) error // z0.Allowed: the question of an issue to the table of session; a unit test with no app sets a double
	wrote     func(context.Context, pgx.Tx, z0.Request) error       // z0.Wrote: the outbox rows of a write of users (users_events.go); nil leaves none (AddUser, a unit test with no app)
	bg        context.Context                                       // ends at Close: the context of a Sender call
	slots     chan struct{}                                         // the Sender calls in flight
}

// New checks that the tables exist in the database of pool (the table users and the schema identity: see [Migrations]) and
// starts the module. pool must be the primary: the throttle counts its own commits.
func New(ctx context.Context, pool *pgxpool.Pool, cfg Config, opts ...Option) (*Module, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	cfg.Resource = normalResource(cfg.Resource)
	opt, err := newOptions(opts)
	if err != nil {
		return nil, err
	}
	// One probe: the index of the newest migration of the module, valid (the earlier ones come before it, and the table users and api_keys,
	// which its first file references, with them), the key trigger of 20261216000000 where the key table has one (the publication wait
	// lives only there) and the column kind of the resource APIKey, which the app generates.
	var migrated, keyKind bool
	if err := pool.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('identity.token_expires') AND indisvalid)
		  AND to_regclass('identity.recovery') IS NOT NULL
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'mfa' AND column_name = 'failures')
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'mfa' AND column_name = 'challenge')
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'auth_request' AND column_name = 'acr_mfa')
		  AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = to_regclass('identity.token') AND conname = 'token_kind_check' AND convalidated)
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'mfa_confirmed_at')
		  AND (to_regproc('signing_key_life') IS NULL OR EXISTS (SELECT 1 FROM pg_proc WHERE oid = to_regproc('signing_key_life') AND prosrc LIKE '%max_age_ms%')),
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'api_keys' AND column_name = 'kind')`).Scan(&migrated, &keyKind); err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	if !migrated {
		return nil, errors.New("identity: the schema identity is missing or old: copy identity.Migrations() into the migration directory and apply it (the newest file is " + newestMigration + ")")
	}
	if !keyKind {
		return nil, errors.New("identity: the column public.api_keys.kind does not exist: run z0 migrate diff and apply it (the resource APIKey has a field kind)")
	}
	if len(opt.previousKEKs) > 0 && (!isKEK(opt.kek) || slices.ContainsFunc(opt.previousKEKs, notKEK)) {
		return nil, errors.New("identity: WithPreviousKeyEncryptionKeys needs WithKeyEncryptionKey, and every key is 32 bytes")
	}
	if cfg.Issuer != "" && !isKEK(opt.kek) {
		return nil, errors.New("identity: Config.Issuer needs WithKeyEncryptionKey, 32 random bytes kept outside the database: the module has no default key")
	}
	if cfg.Issuer != "" {
		var keys, prov bool
		if err := pool.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('public.signing_keys_one_live') AND indisvalid) AND to_regclass('identity.signing_horizon') IS NOT NULL,
			to_regclass('identity.auth_request') IS NOT NULL AND to_regclass('identity.client_metadata') IS NOT NULL AND to_regclass('public.oauth_clients') IS NOT NULL AND to_regproc('identity.client_deleted') IS NOT NULL
			  AND EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('identity.token_grant') AND indisvalid)
			  AND EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('public.oauth_grants_actor_client_id_audience_key') AND indisvalid)
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'auth_request' AND column_name = 'hint_sub')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'auth_request' AND column_name = 'max_age')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'id_token_alg')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'resource')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'post_logout_redirect_uris')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'client_metadata' AND column_name = 'post_logout_redirect_uris')`).Scan(&keys, &prov); err != nil {
			return nil, fmt.Errorf("identity: %w", err)
		}
		if !keys {
			return nil, errors.New("identity: the table signing_keys is missing or old: add identity.SigningKey to the schemas, run z0 migrate diff, then apply 20261203000003_identity_signing_keys.sql, 20261203000004_identity_signing_keys_index.sql, 20261212000000_identity_signing_key_fixed.sql, 20261213000000_identity_signing_key_deferred.sql and 20261214000000_identity_signing_horizon.sql of identity.Migrations()")
		}
		if !prov {
			return nil, errors.New("identity: the provider's tables are missing or old: add identity.OAuthClient and identity.OAuthGrant to the schemas, run z0 migrate diff, then apply 20261204000000_identity_provider.sql, 20261204000001_identity_token_grant_index.sql, 20261204000002_identity_oauth_grants_index.sql and 20261205000000_identity_client_metadata.sql, 20261206000000_identity_oidc.sql, 20261207000000_identity_logout.sql and 20261219000000 to 20261219000002 (a grant for each resource) of identity.Migrations(), and the members id_token_alg and post_logout_redirect_uris of OAuthClient (z0 migrate diff)")
		}
	}
	m := &Module{pool: pool, cfg: cfg, opt: opt, life: newLifetimes(opt), keys: newKeySettings(opt), thrSet: newThrottleSettings(), acct: newAccountSettings(cfg, opt), prov: newProviderSettings(), reg: newRegistrationSettings(), fetch: newFetcher(), cimdSlots: make(chan struct{}, 8), consent: allowedConsent{}, allowed: z0.Allowed, wrote: z0.Wrote, hash: newHasher(), slots: make(chan struct{}, mailSlots)}
	m.thr = &throttle{m: m}
	dummy, err := m.hash.make(ctx, "dummy password never matched")
	if err != nil {
		return nil, err
	}
	m.dummy = dummy
	if m.provider() {
		// The keys that exist are opened BEFORE a new one is made: with another key encryption key the start is refused and writes nothing.
		if err := m.openKeys(ctx); err != nil {
			return nil, err
		}
		for _, alg := range m.algs() {
			if err := m.ensureActive(ctx, alg); err != nil {
				return nil, fmt.Errorf("identity: the first signing key: %w", err)
			}
		}
	}
	pctx, stop := context.WithCancel(context.Background())
	m.bg = pctx
	m.stop, m.done = stop, make(chan struct{})
	go func() { defer close(m.done); m.thr.prune(pctx, time.Minute) }()
	m.live.Store(true)
	return m, nil
}

// Close stops the pruning goroutine and cancels the context of the Sender calls still running (it does not wait for them). It leaves the
// pool open.
func (m *Module) Close() {
	if m.live.Swap(false) {
		m.stop()
		<-m.done
	}
}

// Resources are the schema types the module declares: add them to the list given to z0.New or z0.Run, or declare your own User
// that embeds [User] instead.
func (m *Module) Resources() []z0.Interface {
	if m.provider() {
		return []z0.Interface{User{}, APIKey{}, Session{}, SigningKey{m: m}, OAuthClient{declared: m.declaredScopes(), algs: m.algs()}, OAuthGrant{}}
	}
	return []z0.Interface{User{}, APIKey{}, Session{}}
}

// Options are what the application passes to z0.New or z0.Run for the routes (and the settings of the token lifetimes, and the lookup of `init --owner`: an address
// is the verified user, made when there is none): z0.WithPublic and z0.WithDocs for the routes that need
// no token, and z0.WithMiddleware for POST {Prefix}/keys, /password and /email, GET {Prefix}/sessions and DELETE {Prefix}/sessions/{id} and the routes of {Prefix}/mfa, which need one (so they are not in the OpenAPI document, which
// describes public routes only).
func (m *Module) Options() []z0.Option {
	return append(m.options(), z0.WithSeed([]byte(sessionSeed))) // the first table of session (session_ask.go); an app's own seed may not name that resource
}

// options is Options without the seed of session (a test that runs an app with no table of it).
func (m *Module) options() []z0.Option {
	var cross []string // what a script of another origin may call; each of these judges the origin itself (cors.go)
	if m.provider() {
		cross = []string{tokenPath, revokePath, userinfoPath, authorizePath, endSessionPath} // the last two answer a POST with a 303 to their own GET and read no cookie
	}
	// the routes that authenticate a client themselves, by the Basic header too (tokenendpoint.go); no other route sees an Authorization
	clientAuth := []string{m.cfg.Prefix + "/token", m.cfg.Prefix + "/revoke"}
	if m.provider() {
		clientAuth = append(clientAuth, tokenPath, revokePath, introspectPath)
	}
	return []z0.Option{z0.WithOwnerLookup(m.ownerLookup), z0.WithCrossOrigin(cross...), z0.WithPublic(m.Public(), m.PublicPaths()...), z0.WithPublicAuthorization(clientAuth...), z0.WithLoginMethods(loginMethods...), z0.WithDocs(m.docs()), z0.WithMiddleware(m.bearerRoutes), z0.WithSettings(slices.Concat(m.life.all(), []z0.AnySetting{m.keys.maxAge, m.keys.retired}, m.thrSet.all(), m.acct.all(), m.prov.all(), m.reg.all())...)}
}

// PublicPaths are the exact paths of the routes of the module that need no token.
func (m *Module) PublicPaths() []string {
	p := m.cfg.Prefix
	paths := append([]string{p + "/signup", p + "/login", p + "/login/mfa", p + "/login/mfa/enrol", p + "/login/mfa/enrol/confirm", p + "/token", p + "/revoke", p + "/otp", p + "/otp/verify"}, m.providerPaths()...)
	if m.provider() {
		paths = append(paths, authorizePath, loginPath, mfaPath, mfaPath+"/enrol", consentPath, logoutPath, tokenPath, revokePath, registerPath, introspectPath, endSessionPath, accountPath, accountRevoke, accountEnd)
	}
	return paths
}

// Public is the handler of those paths.
func (m *Module) Public() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+m.cfg.Prefix+"/signup", m.signup)
	mux.HandleFunc("POST "+m.cfg.Prefix+"/login", m.login)
	mux.HandleFunc("POST "+m.cfg.Prefix+"/login/mfa", m.loginMFA)
	mux.HandleFunc("POST "+m.cfg.Prefix+"/login/mfa/enrol", m.loginEnrol)
	mux.HandleFunc("POST "+m.cfg.Prefix+"/login/mfa/enrol/confirm", m.loginEnrolConfirm)
	mux.HandleFunc("POST "+m.cfg.Prefix+"/token", m.logged("token", true, m.token))
	mux.HandleFunc("POST "+m.cfg.Prefix+"/revoke", m.logged("revoke", false, m.revoke))
	mux.HandleFunc("POST "+m.cfg.Prefix+"/otp", m.otp)
	mux.HandleFunc("POST "+m.cfg.Prefix+"/otp/verify", m.otpVerify)
	if m.provider() {
		m.providerRoutes(mux)
		for _, p := range m.providerPaths() { // public documents: a script of any origin reads them
			h := m.serveMetadata
			if p == jwksPath {
				h = m.jwks
			}
			mux.HandleFunc("GET "+p, publicDocument(h))
			mux.HandleFunc("OPTIONS "+p, preflight("GET", "*"))
		}
	}
	return mux
}

// retryBudget is how long serializable runs fn again after a serialization failure or a deadlock, counted from its first run and never
// past the deadline of the request: the time budget of internal/postgres (Store.run), written again because a module does not import
// internal/: change one, change the other.
const retryBudget = 2 * time.Second

// serializable runs fn in a transaction at SERIALIZABLE, again after a serialization failure or a deadlock (while retryBudget lasts, with
// a short random wait) and once after a unique or exclusion violation (23505, 23P01: the other writer that made it abort has
// committed, so the run sees it), and commits it. fn must not hash, sleep or call out: it can run many times. When the budget or the
// request's deadline is spent the error is errContention (with PostgreSQL's error inside); a COMMIT whose answer was lost is
// errOutcomeUnknown and is never run again.
func (m *Module) serializable(ctx context.Context, readOnly bool, fn func(pgx.Tx) error) error {
	return m.serializableWithin(ctx, retryBudget, readOnly, fn)
}

// startupBudget is the budget of the writes of the start (the first signing key): PostgreSQL reports a deadlock only after deadlock_timeout
// (1 s by default), so a budget of 2 s holds one try after the first report. Replicas that start together deadlock on the unique index and each
// try that is a victim costs that timeout; the owner's rule is that 40001 and 40P01 are retried, so the window is several timeouts long.
const startupBudget = 15 * time.Second

// serializableWithin is serializable with the time budget of its retries given.
func (m *Module) serializableWithin(ctx context.Context, budget time.Duration, readOnly bool, fn func(pgx.Tx) error) error {
	mode := pgx.ReadWrite
	if readOnly {
		mode = pgx.ReadOnly
	}
	deadline := time.Now().Add(budget)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	conflicted := false
	for serial := 1; ; serial++ {
		err := m.once(ctx, mode, fn)
		if !retryable(err) {
			if conflicted || !conflict(err) {
				return err
			}
			conflicted, serial = true, serial-1 // the one run again after a unique violation is not a serialization failure
			continue
		}
		pause := time.Duration(rand.IntN(1<<min(serial, 6))+1) * time.Millisecond // #nosec G404 -- retry jitter, not a secret
		if !time.Now().Add(pause).Before(deadline) {
			return fmt.Errorf("%w: %w", errContention, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

func (m *Module) once(ctx context.Context, mode pgx.TxAccessMode, fn func(pgx.Tx) error) error {
	opts := pgx.TxOptions{IsoLevel: pgx.Serializable, AccessMode: mode}
	if mode == pgx.ReadOnly {
		// A read here is REPEATABLE READ READ ONLY: one snapshot, no predicate locks, it cannot abort, and it waits for nothing. The
		// throttle law needs only that the count's snapshot is taken after the insert's COMMIT returned, and it is: the count's
		// transaction begins after. SERIALIZABLE would fill PostgreSQL's SSI conflict pool under a flood (SQLSTATE 53200), and
		// DEFERRABLE would wait for every open serializable write of the whole server. Every write stays SERIALIZABLE.
		opts.IsoLevel = pgx.RepeatableRead
	}
	tx, err := m.pool.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}
	err = tx.Commit(ctx)
	var pe *pgconn.PgError
	isPg := errors.As(err, &pe)
	if err != nil && mode == pgx.ReadWrite && !errors.Is(err, pgx.ErrTxCommitRollback) && !pgconn.SafeToRetry(err) && (!isPg || lostConn(pe)) {
		// No answer to COMMIT (the connection dropped, or the request ended), or the server or the pooler said the connection is
		// gone: the transaction may be written, so it is never run again. Any other answer is final.
		return fmt.Errorf("%w: %w", errOutcomeUnknown, err)
	}
	return err
}

// The methods of a login the module writes into the amr of its tokens (RFC 8176): the ONE list. The writers use these names and options() declares
// them to core (z0.WithLoginMethods), so a row of a permission table that names another method is refused at save.
const (
	amrPassword = "pwd"   // the password
	amrEmail    = "email" // a code mailed to the address
	amrOTP      = "otp"   // a one-time code of an authenticator, or a recovery code: the second factor
	amrMFA      = "mfa"   // a login of two factors: a password and an authenticator
)

var loginMethods = []string{amrPassword, amrEmail, amrOTP, amrMFA}

// oidcScopes are the scopes of OpenID Connect the provider knows without the application declaring them.
var oidcScopes = []string{"openid", "email", "profile", "offline_access"}

// declaredScopes are the scopes a client of this provider may be allowed: the ones the application declares (WithScopes) and the OIDC ones.
// A client's scopes are cut to them at the Hook of its row and again at every issue.
func (m *Module) declaredScopes() []string { return slices.Concat(m.opt.scopes, oidcScopes) }
