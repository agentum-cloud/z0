// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package identity is the module of users, passwords, tokens and keys for a z0 application: the resource User, the eight routes under
// Prefix (POST signup, login, token, revoke, otp, otp/verify, password and email; a key is core's create at POST /api_keys), and the tables of the schema identity (see README.md).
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

// clientMetadataMigration is the file that moves the cache of the client metadata documents from identity.client_metadata to the resource
// public.client_metadata (an id, the columns of a record and the soft delete an eviction is): New refuses a provider's database without it.
const clientMetadataMigration = "20270102000000_identity_client_metadata_resource.sql"

// newestMigration is the newest file of Migrations() whose columns New looks for (a later file changes data only).
const newestMigration = marksMigration

// signupMigration is the file that adds the sign-in mode oauth_clients.signup and the pair of an identity proof, identity.otp.link_issuer and
// link_subject: New refuses a database without the pair columns.
const signupMigration = "20270101000001_identity_signup_mode.sql"

// doorProofMigration is the file that adds the table identity.proof_used (a proof of a door works once) and identity.otp.signup_client (the client a
// sign-up went through, whose mode the verify asks again): New refuses a database without them.
const doorProofMigration = "20270101000002_identity_door_proof.sql"

// edgesMigration is the file that makes the references of the tables edges: sessions.user_id, api_keys.actor_id, oauth_grants.actor_id and oauth_clients.actor_id
// (uuid, a foreign key to users), oauth_client_secrets.oauth_client_id, the foreign key of identity.token.grant_id, no oauth_clients.owner, and the
// functions identity.grant_ended, identity.issued_max and identity.key_minter_check on the new names: New refuses a database without them.
const edgesMigration = "20270101000003_identity_edges.sql"

// predicatesMigration is the file of the module's predicates (identity.cut, can_act, session_live, login_fresh, factor_on, holds_credential,
// session_listed, end_credentials) and of the trigger token_session_settle, which keeps a session record with its family (it raises the record's end
// with each token a refresh inserts, and ends the record when its family has no unrevoked row): New refuses a database without them.
const predicatesMigration = "20270103000000_identity_predicates.sql"

// keyMinterMigration is the file whose trigger function holds a key's scopes and audience within its minter's token at the mint, and at an
// activate asks only that the activator's token is live: core makes and activates the key, the Hook no longer checks it. New refuses a
// database that still has an earlier function (20261220000000, which holds nothing, or 20261231000003, which ties an activate to the key's actor).
const keyMinterMigration = "20261231000004_identity_key_activator_check.sql"

// loginMigration is the file that makes the table login_identities (the links of one account to the sign-ins of other providers), drops
// users.external_id, adds the purpose link to identity.otp and the links to identity.issued_max: New refuses a database without them.
const loginMigration = "20270101000000_identity_login_identity.sql"

// mfaFieldsMigration is the file after 20261231000005_identity_mfa_fields.sql that gives users the columns recovery_left, mfa_pending_until and
// mfa_locked_until, identity.mfa the columns locked_until and pending_until, and the trigger function that keeps them: New refuses a database without
// them, or the resource User reads columns that are not there.
const mfaFieldsMigration = "20261231000006_identity_mfa_pending_until.sql"

// sessionsMigration is the file that makes the table sessions and the triggers that end a family with its record (identity.session_deleted):
// New refuses a database without them, or a delete of a session would end nothing.
const sessionsMigration = "20261231000002_identity_sessions.sql"

// marksMigration is the file that adds users.sessions_valid_after and factors_reset_at, the function identity.issued_max and the trigger that floors the marks.
const marksMigration = "20261231000000_identity_user_marks.sql"

// mfaFailedAtMigration is the file that adds identity.mfa.failed_at, from which the count of wrong TOTP codes decays.
const mfaFailedAtMigration = "20261230000000_identity_mfa_failed_at.sql"

// credentialsMigration is the file that adds users.credentials_changed_at, which the verifier of a key reads.
const credentialsMigration = "20261222000000_identity_user_credentials_changed_at.sql"

// clientDeletedMigration is the file whose trigger function of a client's delete only revokes tokens: the Hook of the client ends its grants.
const clientDeletedMigration = "20261221000000_identity_client_deleted_tokens.sql"

// keyDigestMigration is the file that moves the digests of the keys into api_keys.digest and drops identity.key_digest.
const keyDigestMigration = "20261220000000_identity_key_digest_column.sql"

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
	mailSlots chan struct{}                                  // the mails being queued: at most cap(mailSlots) goroutines of otp.go mail
	cimdSlots chan struct{}                                  // the fetches in flight
	cimdNew   atomic.Int64                                   // of them, the fetches of a document that is not cached: at most cap(cimdSlots) minus the reserved ones
	spy       atomic.Pointer[func(z0.Request, z0.Principal)] // a test's double (export_test.go) told of each question the module puts to the rows; nil in an app
	opened    sync.Map                                       // kid -> *jose.Private: the private keys opened with the key encryption key
	live      atomic.Bool
	proofMu   sync.Mutex
	proofVs   []z0.Verifier                                         // every verifier of another provider [Module.Linked] was given (under proofMu): the action link verifies the identity proof with each in turn; none until the first
	allowed   func(context.Context, z0.Request, z0.Principal) error // z0.Allowed: the questions the module puts to the rows as the person (an issue and an end of session, their own grants, the get of a client); a unit test with no app sets a double
	enqueue   func(context.Context, Message)                        // a unit test's double of the mail plugin (the app has none); nil in an app
	self      z0.Handler                                            // the handle of z0.WithPlugin: the module's writes as itself (z0.AsHandler(m.self)); plug registers it
	plug      z0.Option
}

// probeSQL is the one probe of [New], thirteen booleans in the order of its Scan (the last three: the pair columns of identity.otp, the table of used
// proofs and the client column, then the edges of sessions and keys): the index of the newest migration of the module, valid (the earlier ones
// come before it, and the table users and api_keys, which its first file references, with them), the key trigger of 20261216000000 where the key
// table has one (the publication wait lives only there) and the column kind of the resource APIKey, which the app generates; then one flag for each
// later migration (the keys, the credential stamp, the marks, the sessions, the key minter, the second factor and the links).
const probeSQL = `SELECT
		EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('identity.token_expires') AND indisvalid)
		  AND to_regclass('identity.recovery') IS NOT NULL
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'mfa' AND column_name = 'failures')
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'mfa' AND column_name = 'challenge')		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'auth_request' AND column_name = 'acr_mfa')
		  AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = to_regclass('identity.token') AND conname = 'token_kind_check' AND convalidated)
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'mfa_confirmed_at')
		  AND (to_regproc('signing_key_life') IS NULL OR EXISTS (SELECT 1 FROM pg_proc WHERE oid = to_regproc('signing_key_life') AND prosrc LIKE '%max_age_ms%')),
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'api_keys' AND column_name = 'kind'),
		to_regclass('public.api_keys_digest_key') IS NOT NULL AND to_regclass('identity.key_digest') IS NULL
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'api_keys' AND column_name = 'status'),
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'credentials_changed_at'),
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'mfa' AND column_name = 'failed_at'),
		(SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'users' AND column_name IN ('sessions_valid_after', 'factors_reset_at')) = 2
		  AND to_regproc('identity.issued_max') IS NOT NULL
		  AND EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = to_regclass('public.users') AND tgname = 'users_marks' AND NOT tgisinternal),
		to_regclass('public.sessions') IS NOT NULL AND to_regproc('identity.session_deleted') IS NOT NULL
		  AND EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = to_regclass('public.sessions') AND tgname = 'sessions_deleted' AND NOT tgisinternal)
		  AND EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = to_regclass('public.users') AND tgname = 'users_cut_tokens' AND NOT tgisinternal),
		EXISTS (SELECT 1 FROM pg_proc WHERE oid = to_regproc('identity.key_minter_check') AND prosrc LIKE '%TG_OP%'),
		to_regproc('identity.mfa_fields') IS NOT NULL
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'mfa' AND column_name = 'locked_until')
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'mfa' AND column_name = 'pending_until')
		  AND (SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'users' AND column_name IN ('recovery_left', 'mfa_pending_until', 'mfa_locked_until')) = 3,
		to_regclass('public.login_identities') IS NOT NULL
		  AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = to_regclass('identity.otp') AND conname = 'otp_purpose_check' AND pg_get_constraintdef(oid) LIKE '%link%')
		  AND EXISTS (SELECT 1 FROM pg_proc WHERE oid = to_regproc('identity.issued_max') AND prosrc LIKE '%login_identities%'),
		(SELECT count(*) FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'otp' AND column_name IN ('link_issuer', 'link_subject')) = 2,
		to_regclass('identity.proof_used') IS NOT NULL
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'otp' AND column_name = 'signup_client'),
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'sessions' AND column_name = 'user_id' AND data_type = 'uuid')
		  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'api_keys' AND column_name = 'actor_id' AND data_type = 'uuid')
		  AND EXISTS (SELECT 1 FROM pg_proc WHERE oid = to_regproc('identity.key_minter_check') AND prosrc LIKE '%actor_id%')
		  AND EXISTS (SELECT 1 FROM pg_proc WHERE oid = to_regproc('identity.issued_max') AND prosrc LIKE '%actor_id%')
		  AND EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = to_regclass('identity.token') AND tgname = 'token_session_settle' AND NOT tgisinternal
		    AND tgenabled <> 'D' AND tgfoid = to_regproc('identity.session_settle'))
		  AND to_regprocedure('identity.holds_credential(uuid, float8)') IS NOT NULL AND to_regprocedure('identity.session_listed(public.sessions, float8)') IS NOT NULL`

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
	var migrated, keyKind, keyDigest, credentials, failedAt, marks, sessions, keyMinter, mfaFields, logins, signupPairs, doorProofs, edges bool
	if err := pool.QueryRow(ctx, probeSQL).Scan(&migrated, &keyKind, &keyDigest, &credentials, &failedAt, &marks, &sessions, &keyMinter, &mfaFields, &logins, &signupPairs, &doorProofs, &edges); err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	if !migrated {
		return nil, errors.New("identity: the schema identity is missing or old: copy identity.Migrations() into the migration directory and apply it (the newest file is " + newestMigration + ")")
	}
	if !keyKind {
		return nil, errors.New("identity: the column public.api_keys.kind does not exist: run z0 migrate diff and apply it (the resource APIKey has a field kind)")
	}
	if !keyDigest {
		return nil, errors.New("identity: the keys are still in identity.key_digest: apply " + keyDigestMigration + " of identity.Migrations() BEFORE z0 migrate diff writes api_keys.status and the unique index of api_keys.digest (diff first fails on the keys that exist; for a new database, after)")
	}
	if !credentials {
		return nil, errors.New("identity: the column public.users.credentials_changed_at does not exist: apply " + credentialsMigration + " of identity.Migrations() (or run z0 migrate diff: the resource User has the field), which the verifier of a key reads")
	}
	if !failedAt {
		return nil, errors.New("identity: the column identity.mfa.failed_at does not exist: apply " + mfaFailedAtMigration + " of identity.Migrations() (the count of wrong second-factor codes decays from it)")
	}
	if !marks {
		return nil, errors.New("identity: the columns public.users.sessions_valid_after and factors_reset_at, the function identity.issued_max or the trigger users_marks do not exist: apply " + marksMigration + " of identity.Migrations() (every verifier reads the marks the administrator's disable, end_sessions and factor_reset write)")
	}
	if !sessions {
		return nil, errors.New("identity: the table public.sessions, the function identity.session_deleted or the triggers sessions_deleted and users_cut_tokens do not exist: apply " + sessionsMigration + " of identity.Migrations() (a session is a stored record, and its delete ends the family)")
	}
	if !keyMinter {
		return nil, errors.New("identity: the function identity.key_minter_check is not the one that holds a key within its minter's token and lets a person activate it, which no code checks now: apply " + keyMinterMigration + " of identity.Migrations() (core makes the key; the trigger holds its scopes and audience within the minter's, and an activate asks only a live token)")
	}
	if !mfaFields {
		return nil, errors.New("identity: the columns public.users.recovery_left, mfa_pending_until and mfa_locked_until, identity.mfa.locked_until and pending_until or the function identity.mfa_fields do not exist: apply " + mfaFieldsMigration + " of identity.Migrations() (the second factor of a user reads them)")
	}
	if !logins {
		return nil, errors.New("identity: the table public.login_identities, the purpose link of identity.otp or the link in identity.issued_max do not exist: apply " + loginMigration + " of identity.Migrations() (a sign-in at another provider acts as the account a link names)")
	}
	if !signupPairs {
		return nil, errors.New("identity: the columns link_issuer and link_subject of identity.otp do not exist: apply " + signupMigration + " of identity.Migrations() (a sign-up with an identity proof keeps its pair until the code is verified)")
	}
	if !doorProofs {
		return nil, errors.New("identity: the table identity.proof_used or the column signup_client of identity.otp do not exist: apply " + doorProofMigration + " of identity.Migrations() (a proof of a sign-up or an accept works once, and a verify asks its client's mode again)")
	}
	if !edges {
		return nil, errors.New("identity: the columns public.sessions.user_id and public.api_keys.actor_id (uuid, edges to users), the functions identity.key_minter_check and identity.issued_max on them, the predicates of the module or the trigger token_session_settle of identity.token (the function identity.session_settle) do not exist: apply " + edgesMigration + " and " + predicatesMigration + " of identity.Migrations() (a session, a key, a grant and a client name their user by an edge; a user's delete ends what is theirs; a session record follows its family)")
	}
	if cfg.SignupOpen && cfg.Issuer != "" {
		return nil, errors.New("identity: Config.SignupOpen is the global switch of a module without the provider: with Config.Issuer the mode of each client (the field signup of oauth_clients, which a static client's seed record gives) decides who may sign up")
	}
	if len(opt.previousKEKs) > 0 && (!isKEK(opt.kek) || slices.ContainsFunc(opt.previousKEKs, notKEK)) {
		return nil, errors.New("identity: WithPreviousKeyEncryptionKeys needs WithKeyEncryptionKey, and every key is 32 bytes")
	}
	if cfg.Issuer != "" && !isKEK(opt.kek) {
		return nil, errors.New("identity: Config.Issuer needs WithKeyEncryptionKey, 32 random bytes kept outside the database: the module has no default key")
	}
	if cfg.Issuer != "" {
		var keys, prov, clientTrigger bool
		if err := pool.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM pg_constraint c WHERE c.conrelid = to_regclass('public.signing_keys') AND c.contype = 'x' AND c.condeferrable AND c.condeferred AND c.convalidated
			  AND pg_get_constraintdef(c.oid) LIKE 'EXCLUDE USING btree (alg WITH =, status WITH =) WHERE (%''active''%''next''%deleted_at IS NULL%') AND to_regclass('identity.signing_horizon') IS NOT NULL,
			to_regclass('identity.auth_request') IS NOT NULL AND to_regclass('public.client_metadata') IS NOT NULL AND to_regclass('public.oauth_clients') IS NOT NULL AND to_regproc('identity.client_deleted') IS NOT NULL
			  AND EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('identity.token_grant') AND indisvalid)
			  AND EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('public.oauth_grants_actor_id_client_id_audience_key') AND indisvalid)
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'auth_request' AND column_name = 'hint_sub')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'identity' AND table_name = 'auth_request' AND column_name = 'max_age')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'id_token_alg')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'resource')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'post_logout_redirect_uris')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'signup')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'client_metadata' AND column_name = 'deleted_at')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_grants' AND column_name = 'consent_amr')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_grants' AND column_name = 'consent_auth_time')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_grants' AND column_name = 'actor_id' AND data_type = 'uuid')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'actor_id' AND data_type = 'uuid')
			  AND NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'owner')
			  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_client_secrets' AND column_name = 'oauth_client_id' AND data_type = 'uuid')
			  AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = to_regclass('identity.token') AND conname = 'token_grant_id_fkey' AND convalidated)
			  AND EXISTS (SELECT 1 FROM pg_proc WHERE oid = to_regproc('identity.grant_ended') AND prosrc LIKE '%actor_id%'),
			EXISTS (SELECT 1 FROM pg_proc WHERE oid = to_regproc('identity.client_deleted') AND prosrc NOT LIKE '%oauth_grants%')`).Scan(&keys, &prov, &clientTrigger); err != nil {
			return nil, fmt.Errorf("identity: %w", err)
		}
		if !keys {
			return nil, errors.New("identity: the table signing_keys is missing or old: add identity.SigningKey to the schemas, run z0 migrate diff, then apply 20261203000003_identity_signing_keys.sql, 20261203000004_identity_signing_keys_index.sql, 20261212000000_identity_signing_key_fixed.sql, 20261213000000_identity_signing_key_deferred.sql and 20261214000000_identity_signing_horizon.sql of identity.Migrations()")
		}
		if !prov {
			return nil, errors.New("identity: the provider's tables are missing or old: add identity.OAuthClient and identity.OAuthGrant to the schemas, run z0 migrate diff, then apply 20261204000000_identity_provider.sql, 20261204000001_identity_token_grant_index.sql, 20261204000002_identity_oauth_grants_index.sql, 20261205000000_identity_client_metadata.sql, 20261206000000_identity_oidc.sql, 20261207000000_identity_logout.sql, 20261219000000 to 20261219000002 (a grant for each resource), 20261229000000_identity_grant_consent_login.sql (the columns consent_amr and consent_auth_time of oauth_grants), " + edgesMigration + " (the edges actor_id and oauth_client_id, no owner, the foreign key of identity.token.grant_id) and " + clientMetadataMigration + " (the cache of the client metadata documents, the resource ClientMetadata of the schema public) of identity.Migrations(), and the members id_token_alg, post_logout_redirect_uris and signup of OAuthClient (z0 migrate diff)")
		}
		if !clientTrigger {
			return nil, errors.New("identity: the trigger identity.client_deleted still ends the grants of a deleted client in SQL, which no row of the application judges: apply " + clientDeletedMigration + " of identity.Migrations() (the delete of a client then ends them through the engine)")
		}
	}
	m := &Module{pool: pool, cfg: cfg, opt: opt, life: newLifetimes(opt), keys: newKeySettings(opt), thrSet: newThrottleSettings(), acct: newAccountSettings(cfg, opt), prov: newProviderSettings(), reg: newRegistrationSettings(), fetch: newFetcher(), cimdSlots: make(chan struct{}, 8), mailSlots: make(chan struct{}, 64), allowed: z0.Allowed, hash: newHasher()}
	m.thr = &throttle{m: m}
	m.self, m.plug = z0.WithPlugin(m.plugin())
	dummy, err := m.hash.make(ctx, "dummy password never matched")
	if err != nil {
		return nil, err
	}
	m.dummy = dummy
	if m.provider() {
		// The keys that exist are opened BEFORE a new one is made (by the start of the app, which runs after the rows check: [Module.Plugin]):
		// with another key encryption key New refuses and nothing is written.
		if err := m.openKeys(ctx); err != nil {
			return nil, err
		}
	}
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
	if m.provider() {
		return []z0.Interface{User{}, APIKey{ttl: m.acct.maxKeyTTL}, Session{}, Invitation{ttl: m.acct.inviteTTL}, LoginIdentity{}, SigningKey{m: m}, OAuthClient{declared: m.declaredScopes(), algs: m.algs()}, OAuthClientSecret{}, OAuthGrant{}, ClientMetadata{}}
	}
	return []z0.Interface{User{}, APIKey{ttl: m.acct.maxKeyTTL}, Session{}, Invitation{ttl: m.acct.inviteTTL}, LoginIdentity{}}
}

// needs are the writes the module makes as itself, each of which the app must have a row for $request.handler = identity (the start of the
// app refuses naming the missing one; docs/identity.md "The rows the module needs"). A write of the module that goes through the
// engine as the module itself adds its Need here.
func (m *Module) needs() []z0.Need {
	own := []z0.Need{{Resource: "api_key", Op: z0.OpDelete}, {Resource: "user", Op: z0.OpCreate}, {Resource: "session", Op: z0.OpCreate}, // a revoked key, the keys a password reset ends after its commit, the hourly prune of the keys that expired; the create of a user (its proof, change and factor are Confirms: no row); the record of each login
		{Resource: "session", Op: z0.OpDelete},                                                       // the hourly prune of the records whose family lapsed
		{Resource: "user", Op: z0.OpGet},                                                             // check A of every write of the module that names a user (a session, a link, a consent, a machine client) reads the target as the module: the edge's target is read as itself
		{Resource: "user", Op: "factor_reset"},                                                       // the override of an administrator's factor reset, after the rows judged the administrator (z0.Allowed)
		{Resource: "login_identity", Op: z0.OpCreate}, {Resource: "login_identity", Op: z0.OpDelete}} // the link the action link makes; the links a credential change ends after its commit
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
		{Resource: "signing_key", Op: "rewrap"},     // the rewrap of the start: the sealed key sealed again under the current key encryption key (signingOnly)
	}...)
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
	only := slices.Concat(userOnly, inviteOnly, linkOnly)
	if m.provider() {
		only = slices.Concat(only, signingOnly, grantOnly)
	}
	p := z0.Plugin{
		Name:    moduleName,
		Schemas: m.Resources(), // the plugin declares its resources: the maker of a seed record is the plugin that declares the resource (an app that lists a type of them, or embeds it, replaces it)
		// Func deletes the open codes an administrator's disable, end_sessions or factor_reset ended, after its commit (useractions.go); Match gives it those three.
		Handler:      z0.Handler{Needs: m.needs(), Only: only, Confirms: slices.Concat(userConfirms, inviteOnly), Func: m.collect, Resources: []string{"user"}, Match: matchOffboard},
		OwnerKey:     ownerKey,
		OwnerResolve: m.resolveOwner,
		LoginMethods: loginMethods,
		Routes:       m.routes(),
		Settings:     slices.Concat(m.life.all(), []z0.AnySetting{m.keys.maxAge, m.keys.retired, m.keys.rotate}, m.thrSet.all(), m.acct.all(), m.prov.all(), m.reg.all()),
	}
	p.Seed = identitySeed
	p.Prune = func(ctx context.Context) error { _, err := m.prune(ctx); return err }
	if m.provider() {
		p.Start = m.start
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
	amrMFA      = "mfa"   // a login of two factors: a password and an authenticator
)

var loginMethods = []string{amrPassword, amrEmail, amrOTP, amrMFA}

// oidcScopes are the scopes of OpenID Connect the provider knows without the application declaring them.
var oidcScopes = []string{"openid", "email", "profile", "offline_access"}

// declaredScopes are the scopes a client of this provider may be allowed: the ones the application declares (WithScopes, normally
// z0.Scopes(schemas)) and the OIDC ones, which no operation asks for: a client token that holds only those is refused every operation,
// and /userinfo, which is no resource operation, still answers it. A client's scopes are cut to them at the Hook of its row and again
// at every issue.
func (m *Module) declaredScopes() []string { return slices.Concat(m.opt.scopes, oidcScopes) }
