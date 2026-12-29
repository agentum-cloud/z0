// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
	"github.com/agentum-cloud/z0/internal/platform"
)

// SigningKey is the resource of the keys the module signs with (the table signing_keys). The API reads its public side: kid, alg,
// public_jwk, status, not_before and published_until, as the rows of the policy allow; private_enc, the private key, is a Secret: core seals it at
// rest with the app's key encryption key (z0.WithKeyEncryptionKey), bound to the record, and it is in no answer. The module reads it through
// core, in a z0.Do as its own handler: core opens it for the code of the plugin that declares signing_key (this module) and for no other, and
// the module never sees the key encryption key. Two writes come through the API, each judged by the rows: a create (POST with {"alg"}
// only) adds the next key, which the Hook makes and seals, and the action rotate (next to active) makes it the signing one and retires the
// active key in the same transaction by a queued action retire, which the rows must allow too. The module also makes and rotates keys itself
// (the scheduled rotation, [Identity.addNextKey] and [Identity.rotateKey]), through the same engine as the handler: by the row for $request.handler = identity
// (create, rotate and retire), and the start refuses to run without them. Every other write is refused.
//
// A key is `next` (published in the JWKS, not yet signing), `active` (signs; one for each algorithm) or `retired` (in the JWKS until
// published_until, so that what it signed can still be verified, then dropped). A key goes next, active, retired and never back.
type SigningKey struct {
	z0.Schema
	m *Identity // the module that signs: nil for a SigningKey listed by hand, which serves the module's own Do only (moduleKey) and refuses every other write
}

// The status of a signing key, and its actions.
const (
	signingKeyStatusNext    = "next"
	signingKeyStatusActive  = "active"
	signingKeyStatusRetired = "retired"

	signingKeyActionRotate = "rotate"
	signingKeyActionRetire = "retire"
)

// Fields: kid is the RFC 7638 thumbprint of the public key.
func (SigningKey) Fields() []z0.Field {
	return []z0.Field{
		z0.String("kid").MaxLen(64).Unique().HookSet().Immutable().Comment("The id of the key: the thumbprint of its public key."),
		z0.String("alg").MaxLen(10).Filter().Immutable().Comment("RS256 or ES256."),
		z0.JSON("public_jwk").HookSet().Immutable().Comment("The public key as a JWK: what the JWKS lists."),
		z0.String("private_enc").MaxLen(4000).Secret().HookSet().Comment("The private key (its DER, in base64), sealed at rest by core with the key encryption key of the app; never in an answer."), //mutant:equivalent const-swap the DER of an RS256 or ES256 key in base64 is under 2,500 characters: no key reaches 4000 or 4001
		z0.Enum("status").Values(signingKeyStatusNext, signingKeyStatusActive, signingKeyStatusRetired).Default(signingKeyStatusNext).Strict().Filter().Comment("next: published and not signing; active: signing; retired: only verifies."),
		z0.Time("not_before").HookSet().Immutable().Comment("A next key becomes active no earlier than this: the time clients and resource servers had to fetch it."),
		z0.Time("published_until").Optional().Comment("Of a retired key: when it leaves the JWKS."),
	}
}

// Indexes: one active and one next key for each algorithm, checked at the commit, so that a rotate retires the active key and
// activates the next one in a transaction that passes through two active keys. The migrations make it by hand, as the constraint
// signing_keys_one_live; the start of the module and `migrate check` find it by what it enforces, not by its name. A database that
// `migrate diff` made holds the declared one, signing_keys_alg_status_key, and 20261219000003 drops the hand one there.
func (SigningKey) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("alg", "status").WhereIn("status", signingKeyStatusActive, signingKeyStatusNext).Deferred()}
}

// Actions: rotate makes the next key the signing one; retire is the step rotate queues for the active key, and no request makes it alone. A
// change of the key encryption key is core's rewrap (z0's `rewrap` command), which seals private_enc again in place: no action of the module.
func (SigningKey) Actions() []z0.Action {
	return []z0.Action{
		z0.Act(signingKeyActionRotate).Sets("status", signingKeyStatusActive).From(signingKeyStatusNext).Comment("Make the next key the signing one; the active key is retired in the same transaction."),
		z0.Act(signingKeyActionRetire).Sets("status", signingKeyStatusRetired).From(signingKeyStatusActive).Input("published_until").Comment("Retire the active key: only as the step of a rotate."),
	}
}

// moduleKey is the context key under which the module gives itself to the Do of its own key writes and reads (the start, the scheduled rotation), so
// that a SigningKey listed by hand (the declaration `ddl` and `migrate` need before any module exists, m == nil) can still serve the module's
// own Do. Only the module sets it; a request of the API, a flow, MCP or another module's Hook inside a Do never carries it.
type moduleKey struct{}

// signing is the context the module gives z0.Do for a write of a signing key.
func (m *Identity) signing(ctx context.Context) context.Context {
	return context.WithValue(ctx, moduleKey{}, m)
}

// drawnKey is the context key of the key the module drew for its own create (firstKey, addNextKey) before the transaction: an RSA key takes up
// to a second to draw, which no transaction (nor the start's advisory lock) waits through, and a retry of the transaction stores the same key.
type drawnKey struct{}

// signingDrawn is signing with a key of alg drawn now, for the create of the Do.
func (m *Identity) signingDrawn(ctx context.Context, alg string) (context.Context, error) {
	row, err := m.newRow(alg, signingKeyStatusNext)
	if err != nil {
		return nil, err
	}
	return context.WithValue(m.signing(ctx), drawnKey{}, row), nil
}

// module is the module the key serves: its own, or, for a SigningKey listed by hand, the module of the context, and only for the module's own Do
// (the AsHandler handle sets the handler); a write from any other source gets nil, and the provider is off for it.
func (s SigningKey) module(ctx context.Context, req z0.Request) *Identity {
	if s.m != nil {
		return s.m
	}
	if req.Handler != handlerName {
		return nil
	}
	m, _ := ctx.Value(moduleKey{}).(*Identity)
	return m
}

// NoRestore: a key goes next, active, retired and never back; it has no restore to ask for.
func (SigningKey) NoRestore() bool { return true }

// Hook judges the key life of the writes that come through the API; the module's own pool runs no Hook.
func (s SigningKey) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch {
		case req.Op == z0.OpCreate:
			return s.addNext(ctx, req, rec)
		case req.Action == signingKeyActionRotate:
			return s.rotate(ctx, req, rec)
		case req.Action == signingKeyActionRetire:
			if o := req.Outer; o == nil || o.Resource != req.Resource || o.Action != signingKeyActionRotate || o.Old["alg"] != req.Old["alg"] {
				return errors.New("a key is retired by the rotate that makes another one active, never by itself")
			}
			return keepsKey(req, rec, "published_until")
		}
		return errors.New("a signing key is added and rotated, nothing else: it is never edited or deleted")
	}
}

// keepsKey refuses a write that changes anything of the key but status and the fields named in free; kid, alg, public_jwk and not_before
// are Immutable, which the engine holds after the Hook.
func keepsKey(req z0.Request, rec map[string]any, free ...string) error {
	for _, k := range []string{"private_enc", "published_until"} {
		if !slices.Contains(free, k) && fmt.Sprint(req.Old[k]) != fmt.Sprint(rec[k]) {
			return fmt.Errorf("%s: a key never changes but by its life", k)
		}
	}
	return nil
}

// rowsAllowCreate asks the rows, in the Hook of a create, before the Hook says what it knows of other records: whom they refuse gets their answer
// (z0.ErrAsRule), and learns nothing else.
func rowsAllowCreate(ctx context.Context, req z0.Request, rec map[string]any) error {
	p, ok := z0.PrincipalFrom(ctx)
	if !ok { // an app without WithAuth
		p = z0.Principal{Actor: req.Actor, Kind: req.Kind, Via: req.Via}
	}
	err := z0.Allowed(ctx, z0.Request{Resource: req.Resource, Op: z0.OpCreate, New: rec, At: req.At}, p)
	if errors.Is(err, z0.ErrForbidden) {
		return z0.ErrAsRule
	}
	return err
}

// addNext is the create: the body is {"alg"} alone; the key, its public JWK, its sealed private key and not_before are the module's.
// The rows are asked first: a caller they refuse gets their answer (z0.ErrAsRule) before any work, and draws no key. The module's own create
// (Module.addNextKey) is no caller of that kind (it has no actor and no kind): the Do that carries it judges it by the rows of the module, after
// this Hook.
func (s SigningKey) addNext(ctx context.Context, req z0.Request, rec map[string]any) error {
	if req.Handler != handlerName {
		if err := rowsAllowCreate(ctx, req, rec); err != nil {
			return err
		}
	}
	alg, _ := rec["alg"].(string)
	m := s.module(ctx, req)
	switch {
	case m == nil || !m.provider():
		return errNoProvider
	case !slices.Contains(m.algs(), alg):
		return fmt.Errorf("alg: %s is not one of the signing algorithms of this module", alg)
	case rec["status"] != signingKeyStatusNext || rec["published_until"] != nil:
		return errors.New("a key is created next, with no published_until")
	}
	// The database sets not_before (the trigger of 20261216000000): the later of its clock at the insert plus the max-age the JWKS last
	// announced and the horizon. What is proposed here counts only while no sight is recorded yet, and then only when it is later than that
	// clock: a key that waits nothing proposes the epoch, so its not_before is the database's clock, never this host's (a host clock ahead of
	// the database's would hold the first key past the rotate of the start, which the database judges on its own clock); a wait is proposed
	// from the request's instant, which a lead of the host only lengthens.
	age, err := m.keys.maxAge.Committed(ctx)
	if err != nil {
		return err
	}
	if req.Handler == handlerName {
		// The first key of an algorithm is published to nobody yet: the start rotates it at once, in the second transaction of firstKey, so it
		// proposes no wait. (The trigger honours the proposal only while no sight of the max-age is recorded: with one, the key waits for it.)
		act, err := z0.ReaderFrom(ctx).List(req.Resource, 1, z0.Eq("alg", alg), z0.Eq("status", signingKeyStatusActive))
		if err != nil {
			return err
		}
		if len(act) == 0 {
			age = 0
		}
	}
	// One next key at a time is the deferred exclusion constraint of SigningKey.Indexes: a second create fails at its commit and core
	// answers 409, as for any unique clash. The module's own create brings the key it drew before its transaction (drawnKey).
	row, drawn := ctx.Value(drawnKey{}).(keyRow)
	if !drawn || row.alg != alg {
		if row, err = m.newRow(alg, signingKeyStatusNext); err != nil {
			return err
		}
	}
	var jwk map[string]any
	if err := json.Unmarshal([]byte(row.jwk), &jwk); err != nil {
		return err
	}
	rec["kid"], rec["public_jwk"], rec["private_enc"] = row.kid, jwk, row.private // core seals private_enc in the write
	notBefore := time.Unix(0, 0)
	if age > 0 {
		notBefore = req.At.Add(age)
	}
	rec["not_before"] = stamp(notBefore) //z0vet:clock a wait proposed from the request's instant (age > 0): the trigger takes the later of it and clock_timestamp(), so a host ahead only lengthens it
	return nil
}

// rotate makes the next key active and queues the retirement of the active key of its algorithm. The database refuses the move before
// the later of the key's not_before and the horizon, on its clock (the trigger of 20261216000000; the answer says ErrKeyNotPublished's words).
func (s SigningKey) rotate(ctx context.Context, req z0.Request, rec map[string]any) error {
	if err := keepsKey(req, rec); err != nil {
		return err
	}
	m := s.module(ctx, req)
	if m == nil {
		return errNoProvider
	}
	act, err := z0.ReaderFrom(ctx).List(req.Resource, 1, z0.Eq("alg", req.Old["alg"]), z0.Eq("status", signingKeyStatusActive))
	if err != nil || len(act) == 0 {
		return err
	}
	now, err := z0.NowFrom(ctx) // the JWKS compares published_until with now(): the window is counted on that clock
	if err != nil {
		return err
	}
	return z0.WriterFrom(ctx).Patch(req.Resource, fmt.Sprint(act[0]["id"]), map[string]any{
		"status": signingKeyStatusRetired, "published_until": stamp(now.Add(m.keys.retired.Get(ctx)))})
}

// Errors of the key life.
var (
	ErrNoNextKey         = errors.New("identity: there is no next key of this algorithm: POST a signing key (or set identity.signing_key.rotate_every) and wait for it to be published")
	ErrKeyNotPublished   = errors.New("identity: the next key has not been published long enough: clients may not have fetched it yet")
	ErrNextKeyExists     = errors.New("identity: a next key of this algorithm already exists")
	ErrNoSigningKey      = errors.New("identity: there is no active signing key")
	errNoProvider        = errors.New("identity: the provider is off: set Config.Issuer")
	errUnsupportedAlgSet = errors.New("identity: WithSigningAlgorithms takes RS256 and ES256 only")
)

// WithSigningAlgorithms lists the algorithms the module signs with, the first one first (default RS256 alone, which every OpenID client
// must accept). ES256 may be added. Each has its own active key.
func WithSigningAlgorithms(algs ...string) Option {
	return func(o *options) { o.algs = slices.Clone(algs) }
}

// keySettings are the settings of the keys: how long a client may cache the JWKS, and how long a retired key stays in it. A longer window
// keeps a key trusted that an operator wanted gone.
type keySettings struct{ maxAge, retired, rotate *z0.Setting[time.Duration] }

func newKeySettings(o options) keySettings {
	return keySettings{
		maxAge:  dur("identity.signing_key.jwks_max_age", "How long other applications may keep their copy of the public keys with which they check a sign-in made here. A new key is used only after this time, so that everyone has it. Longer: fewer requests, and a change of keys takes longer.", o.jwksAge, 0, 24*time.Hour),
		retired: dur("identity.signing_key.retired_window", "How long other applications can still check a sign-in with an old key after a new one has taken its place. Too short: they refuse people who signed in just before the change. Longer: a stolen old key can be used for longer.", o.retiredWindow, time.Minute, 30*day),
		rotate:  dur("identity.signing_key.rotate_every", "How old the key gets that signs what this app tells other applications, before the app replaces it by itself. 0: never by itself; an administrator replaces it by hand. People notice nothing of a change.", 0, 0, 3650*day),
	}
}

// WithJWKSMaxAge is the default of the setting identity.signing_key.jwks_max_age (10 minutes): how long a client may cache the JWKS, and the
// time a next key is published before it may sign.
func WithJWKSMaxAge(d time.Duration) Option { return func(o *options) { o.jwksAge = d } }

// WithRetiredKeyWindow is the default of the setting identity.signing_key.retired_window (24 hours): how long a retired key stays in the JWKS.
func WithRetiredKeyWindow(d time.Duration) Option { return func(o *options) { o.retiredWindow = d } }

func (m *Identity) algs() []string { return m.opt.algs }

// keyRow is a new key: its kid, its algorithm, its public JWK and its private key (the DER in base64, which core seals in the write).
type keyRow struct{ kid, alg, jwk, private, status string }

// drawKey, when a test stores a function in it, draws the private keys of the module over pool in place of jose.Generate (the tests draw one
// key per run for every database's first, and count the draws through it). Atomic: the requests of a module another test started go on drawing.
var drawKey atomic.Pointer[func(pool *pgxpool.Pool, alg string) (*jose.Private, error)]

// generateKey draws a new private key for the module over pool.
func generateKey(pool *pgxpool.Pool, alg string) (*jose.Private, error) {
	if f := drawKey.Load(); f != nil {
		return (*f)(pool, alg)
	}
	return jose.Generate(alg)
}

func (m *Identity) newRow(alg, status string) (keyRow, error) {
	p, err := generateKey(m.pool, alg)
	if err != nil {
		return keyRow{}, err
	}
	der, err := p.Marshal()
	if err != nil {
		return keyRow{}, err
	}
	jwk, err := p.Public().JWK()
	if err != nil {
		return keyRow{}, err
	}
	m.opened.Store(p.KID, p) // the key this instance drew signs without a read: a kid that is never committed is never looked up
	return keyRow{p.KID, alg, string(jwk), base64.StdEncoding.EncodeToString(der), status}, nil
}

// start is the Plugin.Start of the module: the context of the app for the prune of the throttle, the warning of an owner set with no live person ([Identity.warnNoOwner]), then, for a provider, the keys
// that exist are opened first (with another key encryption key the start fails, and nothing
// is written), then the first key of each algorithm that has no active one. The app has checked the rows of the module before it runs, on every
// start (a restart under rows that refuse the module fails there, naming them). The secrets of the second factors are core's to seal again
// (App.Rewrap): they are a Secret field of mfa.
func (m *Identity) start(ctx context.Context) error {
	m.app.Store(&ctx)
	if err := m.warnNoOwner(ctx); err != nil {
		return err
	}
	if !m.provider() {
		return nil
	}
	if m.opt.ownClient {
		if err := m.makeOwnClient(ctx); err != nil {
			return fmt.Errorf("identity: the client of the application %q: %w", m.opt.pagesClient, err)
		}
	}
	if err := m.openKeys(ctx); err != nil {
		return err
	}
	for _, alg := range m.algs() {
		if err := m.firstKey(ctx, alg); err != nil {
			return fmt.Errorf("identity: the first signing key: %w", err)
		}
	}
	return nil
}

// rotateDue is the schedule of the signing keys (the setting identity.signing_key.rotate_every, 0 is off), run by [Identity.prune]: for each algorithm, a
// next key is rotated in once the JWKS max-age has passed since it was published (ErrKeyNotPublished is "not yet"), and when there is none and the
// active key is older than the period, one is published. Nothing is made while the setting is 0. ctx is the context of an app.
func (m *Identity) rotateDue(ctx context.Context) error {
	every := m.keys.rotate.Get(ctx)
	if !m.provider() || every <= 0 {
		return nil
	}
	for _, alg := range m.algs() {
		var hasNext, old bool
		if err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM signing_keys WHERE alg = $1 AND status = 'next' AND deleted_at IS NULL),
			EXISTS (SELECT 1 FROM signing_keys WHERE alg = $1 AND status = 'active' AND deleted_at IS NULL AND created_at <= now() - make_interval(secs => $2))`,
			alg, every.Seconds()).Scan(&hasNext, &old); err != nil {
			return err
		}
		var err error
		switch {
		case hasNext:
			_, err = m.rotateKey(ctx, alg)
			if errors.Is(err, ErrKeyNotPublished) || errors.Is(err, ErrNoNextKey) {
				err = nil
			}
		case old:
			_, err = m.addNextKey(ctx, alg)
			if errors.Is(err, ErrNextKeyExists) {
				err = nil
			}
		}
		if err != nil {
			return fmt.Errorf("identity: the scheduled rotation of %s: %w", alg, err)
		}
	}
	return nil
}

// firstKey makes the first key of alg when none is active, through the engine as the module, in two transactions: a create of the next key (the
// Hook proposes no wait for it), then the move rotate, so the key is active when the start ends. The database guards the move by its own clock
// (the trigger of 20261216000000 compares not_before with the now() of the moving transaction), so the two cannot be one. Replicas that start
// together queue on the advisory lock of the constraint (one active and one next key for each algorithm) and the later ones find the key made: a
// next key left by a replica that stopped between the two is the one the move takes, and a key that is already active ends the start as it is.
// The first key of an algorithm added to an app that runs (the horizon row exists) cannot sign yet: the wait of the max-age already announced
// holds the move. The start then ends OK with that key made and published as `next`, as every next key is before it signs, and logs the algorithm
// and the instant it can sign; an issue with the algorithm fails with [ErrNoSigningKey] until the rotation (the operator's or the schedule's) makes
// the key active. Nothing falls back to another algorithm's key. The key is drawn before the transactions (drawnKey).
func (m *Identity) firstKey(ctx context.Context, alg string) error {
	lock := func(tx z0.Tx) error {
		// The writers of this key queue on the transaction-scoped advisory lock of its constraint, taken before any other lock, so they cannot form a
		// deadlock cycle on the unique index; the later ones find the key on their one run again.
		_, err := platform.SQL(tx).Exec(tx.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "identity.signing_keys.active:"+alg)
		return err
	}
	live := func(tx z0.Tx, status string) (id string, err error) { // the id of the key of that status ("" none)
		err = platform.SQL(tx).QueryRow(tx.Context(), `SELECT id::text FROM signing_keys WHERE alg = $1 AND status = $2 AND deleted_at IS NULL`, alg, status).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return id, err
	}
	// The key is drawn before the transaction, and only when the database has neither an active nor a next key of alg: a restart draws none, and
	// a replica that loses the race drew one for nothing. A key that appears between this read and the transaction is found there, under the lock.
	var active, next bool
	if err := m.pool.QueryRow(ctx, `SELECT coalesce(bool_or(status = 'active'), false), coalesce(bool_or(status = 'next'), false) FROM signing_keys
		WHERE alg = $1 AND deleted_at IS NULL`, alg).Scan(&active, &next); err != nil || active {
		return err
	}
	dctx := m.signing(ctx)
	if !next {
		var err error
		if dctx, err = m.signingDrawn(ctx, alg); err != nil {
			return err
		}
	}
	err := z0.Do(dctx, z0.AsHandler(m.self), func(tx z0.Tx) error { // the start's context carries a minute of retries: a deadlock is reported only after deadlock_timeout
		active = false
		if err := lock(tx); err != nil {
			return err
		}
		if id, err := live(tx, signingKeyStatusActive); err != nil || id != "" {
			active = id != ""
			return err
		}
		if id, err := live(tx, signingKeyStatusNext); err != nil || id != "" {
			return err
		}
		_, err := tx.Create("signing_key", map[string]any{"alg": alg})
		return err
	})
	if err != nil || active {
		return err
	}
	err = z0.Do(m.signing(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error {
		if err := lock(tx); err != nil {
			return err
		}
		if id, err := live(tx, signingKeyStatusActive); err != nil || id != "" { // another replica rotated it
			return err
		}
		id, err := live(tx, signingKeyStatusNext)
		if err != nil {
			return err
		}
		if id == "" {
			return ErrNoNextKey
		}
		_, err = tx.Action("signing_key", id, signingKeyActionRotate, nil)
		return err
	})
	if notPublished(err) {
		var at time.Time // what the trigger compares the move with: the later of the key's not_before and the horizon
		if err := m.pool.QueryRow(ctx, `SELECT GREATEST(k.not_before, coalesce(h.horizon, k.not_before)) FROM signing_keys k LEFT JOIN signing_horizon h ON true
			WHERE k.alg = $1 AND k.status = 'next' AND k.deleted_at IS NULL`, alg).Scan(&at); err != nil {
			return err
		}
		slog.Warn("identity: the first key of a signing algorithm is published and cannot sign yet: tokens of that algorithm are refused until it is rotated in",
			"alg", alg, "can_sign_at", at.UTC())
		return nil
	}
	return err
}

// horizon is the instant before which no next key may sign (nil: none), after it has seen the stored max-age as the JWKS is about to
// announce it. A client may hold an answer for the max-age it announced, so a lowering of the setting frees a new key only when the
// answers sent before it have expired: when the value seen differs from the last one seen, the horizon becomes the later of itself and now
// plus the last value (a bound on the instant of the change, which is no later than now). Every JWKS answer asks first, in the transaction
// that reads its keys, so an answer that announced a value is preceded by the sight of it; addNextKey and rotateKey ask too. The trigger of
// signing_keys reads the row (the value last seen and the horizon) to give a next key its not_before and to hold a rotate. The first
// sight (the table is new) starts the horizon at now plus the value seen: the answers sent before the table existed announced it too.
// The one row is written only when the value changes. It runs in tx, which must be SERIALIZABLE, and before it writes it reads the keys a
// fetch lists (keysIn, the same predicate), whatever its caller reads: the read-only fetch of jwks relies on it, and it is the one writer of the
// row (TestEveryWriterOfTheHorizonIsSerializableAndReadsTheKeys). So a create of a key of any algorithm (POST /signing_keys, firstKey) that
// read the old horizon and this write cannot both commit: the cycle is on the predicate the law names, not on the granularity of a lock.
// Law: SigningKeys.signs_after_published
func (m *Identity) horizon(ctx context.Context, tx pgx.Tx, age time.Duration) (err error) {
	ms := age.Milliseconds()
	var seen int64
	var h *time.Time
	switch err = tx.QueryRow(ctx, `SELECT max_age_ms, horizon FROM signing_horizon`).Scan(&seen, &h); {
	case err == nil && seen == ms:
		return nil
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	if _, err = keysIn(ctx, tx); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO signing_horizon AS s (singleton, max_age_ms, horizon) VALUES ('one', $1::bigint, now() + $1::bigint * interval '1 millisecond')
		ON CONFLICT (singleton) DO UPDATE SET horizon = GREATEST(s.horizon, now() + s.max_age_ms * interval '1 millisecond'), max_age_ms = $1::bigint, version = s.version + 1, updated_at = now()`, ms)
	return err
}

// addNextKey makes a key of alg and publishes it in the JWKS as `next`, to sign no earlier than the JWKS max-age (setting
// identity.signing_key.jwks_max_age) from now: [Identity.rotateKey] refuses before. It returns the kid. ErrNextKeyExists: one next key at a time.
//
// It is the handler's own create of a signing key (the scheduled rotation's; a person's is POST /signing_keys), through the engine as the handler ([z0.AsHandler]): the Hook of the key, the rows of the app for
// $request.handler = identity (docs/identity.md "The rows the module needs") and the outbox row of the write. ctx is the context of an app
// ([z0.App.Context], or a request's). A row the app removed since its start, or one that denies, is an error that matches [z0.ErrForbidden] and is
// logged; nothing is written then. (A create that the Hook of another module's resource, or the constraint of one next key, refuses is an error too.)
func (m *Identity) addNextKey(ctx context.Context, alg string) (kid string, err error) {
	if !m.provider() {
		return "", errNoProvider
	}
	if !slices.Contains(m.algs(), alg) {
		return "", fmt.Errorf("identity: %s is not one of the signing algorithms of this module", alg)
	}
	age, err := m.keys.maxAge.Committed(ctx)
	if err != nil {
		return "", err
	}
	dctx, err := m.signingDrawn(ctx, alg)
	if err != nil {
		return "", err
	}
	err = z0.Do(dctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		if err := m.horizon(tx.Context(), platform.SQL(tx), age); err != nil { // the sight of the max-age comes before the key: the trigger reads it
			return err
		}
		if _, err := tx.Create("signing_key", map[string]any{"alg": alg}); err != nil {
			return err
		}
		return platform.SQL(tx).QueryRow(tx.Context(), `SELECT kid FROM signing_keys WHERE alg = $1 AND status = 'next' AND deleted_at IS NULL`, alg).Scan(&kid)
	})
	if conflict(err) {
		return "", ErrNextKeyExists
	}
	if err != nil {
		return "", err
	}
	return kid, nil
}

// rotateKey makes the next key of alg the active one and the active one retired, in one transaction: a signer sees one or the other, never
// none. The retired key stays in the JWKS for the retired window (setting identity.signing_key.retired_window). It refuses without a next key
// (ErrNoNextKey) and before the next key has been published for the JWKS max-age (ErrKeyNotPublished): until then a client holding the
// old JWKS could not verify what the new key signs. It returns the kid that now signs.
//
// It is the handler's own action rotate through the engine as the handler ([z0.AsHandler]), as [Identity.addNextKey] is its create: the Hook of the key
// queues the retire of the active key, which the rows of the app must admit too, and each write leaves its outbox row. A refusal is an error and is
// logged, and both keys stay as they were: it matches [z0.ErrForbidden], or [z0.ErrNotFound] when the rows do not let the module see the key (as
// a person is told).
func (m *Identity) rotateKey(ctx context.Context, alg string) (kid string, err error) {
	if !m.provider() {
		return "", errNoProvider
	}
	age, err := m.keys.maxAge.Committed(ctx)
	if err != nil {
		return "", err
	}
	err = z0.Do(m.signing(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error {
		if err := m.horizon(tx.Context(), platform.SQL(tx), age); err != nil { // the trigger holds the move until the later of not_before and the horizon
			return err
		}
		var id string
		switch err := platform.SQL(tx).QueryRow(tx.Context(), `SELECT id::text, kid FROM signing_keys WHERE alg = $1 AND status = 'next' AND deleted_at IS NULL`, alg).Scan(&id, &kid); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNoNextKey
		case err != nil:
			return err
		}
		_, err = tx.Action("signing_key", id, signingKeyActionRotate, nil)
		return err
	})
	if notPublished(err) {
		return "", ErrKeyNotPublished
	}
	if err != nil {
		return "", err
	}
	return kid, nil
}

// notPublished says err is the refusal of the trigger for a rotate to a key that is not published yet: its code.
func notPublished(err error) bool {
	code, _ := ruleCode(err)
	return code == ruleSigningKeyNotPublished
}

// readKeys reads the signing keys of status (active or next; of alg alone when alg is not "") through core, in a z0.Do as the module's own
// handler: the store opens private_enc with the app's key encryption key, and core hands it to the Do of the plugin that declares signing_key
// alone, so the module gets the private key and never the key encryption key. The read is raw and asks no row. ctx is a context of the app (a
// request's, or the start's). A value that does not open (another key encryption key, a value moved from another record) fails the read, naming
// the record.
// Law: Sealed.moved_row_refused
func (m *Identity) readKeys(ctx context.Context, alg string, status ...string) ([]*jose.Private, error) {
	var recs []map[string]any
	err := z0.Do(m.signing(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error {
		recs = recs[:0]
		for _, s := range status {
			conds := []z0.Filter{z0.Eq("status", s)}
			if alg != "" {
				conds = append(conds, z0.Eq("alg", alg))
			}
			got, err := tx.List("signing_key", 200, conds...)
			if err != nil {
				return err
			}
			recs = append(recs, got...)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("identity: the signing keys: %w", err)
	}
	out := make([]*jose.Private, 0, len(recs))
	for _, rec := range recs {
		kid, alg, enc := fmt.Sprint(rec["kid"]), fmt.Sprint(rec["alg"]), fmt.Sprint(rec["private_enc"])
		der, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			return nil, fmt.Errorf("identity: the private key of signing key %s is not base64", kid)
		}
		p, err := jose.ParsePrivate(der, alg, kid)
		if err != nil {
			return nil, fmt.Errorf("identity: signing key %s: %w", kid, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// openKeys opens every active and next key and keeps them for Sign. A key that does not open (another key encryption key, a value moved to
// another record) refuses the start: a module that went on would leave the first rotation without a key that signs.
func (m *Identity) openKeys(ctx context.Context) error {
	keys, err := m.readKeys(ctx, "", signingKeyStatusActive, signingKeyStatusNext)
	if err != nil {
		return err
	}
	for _, p := range keys {
		m.opened.Store(p.KID, p)
	}
	return nil
}

// Keys are the public keys of the JWKS now: the active and next ones, and the retired ones whose window has not ended.
func (m *Identity) Keys(ctx context.Context) (out []jose.Public, err error) {
	err = m.serializable(ctx, true, func(tx pgx.Tx) (e error) { out, e = keysIn(ctx, tx); return })
	return out, err
}

func keysIn(ctx context.Context, tx pgx.Tx) ([]jose.Public, error) {
	rows, err := tx.Query(ctx, `SELECT kid, alg, public_jwk::text FROM signing_keys WHERE deleted_at IS NULL
		AND (status IN ('active', 'next') OR (status = 'retired' AND published_until > now())) ORDER BY created_at, kid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []jose.Public
	for rows.Next() {
		var kid, alg, jwk string
		if err := rows.Scan(&kid, &alg, &jwk); err != nil {
			return nil, err
		}
		k, err := jose.ParseJWK([]byte(jwk))
		if err != nil || k.KID != kid || k.Alg != alg {
			return nil, fmt.Errorf("identity: the signing key %s has a public_jwk that is not its own", kid)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// Sign makes the compact JWS of claims (JSON) with the active key of the first signing algorithm. typ is required and is the application's own
// (at+jwt, for example): JWT, logout+jwt and no typ are refused, because JWT is the typ of the module's ID tokens and logout+jwt of its logout
// tokens, and no application token may pass for one (RFC 8725 3.12). The key is read from its row at each call (no write), opened with the key
// encryption key, and kept in memory by kid.
func (m *Identity) Sign(ctx context.Context, claims []byte, typ string) (string, error) {
	if !m.provider() {
		return "", errNoProvider
	}
	if t := strings.TrimPrefix(strings.ToLower(typ), "application/"); t == "" || t == "jwt" || t == logoutTyp {
		return "", errors.New("identity: an application token needs a typ of its own (at+jwt, for example): JWT is the ID token's, logout+jwt the logout token's")
	}
	return m.signWith(ctx, m.algs()[0], claims, typ)
}

// jwks serves the public keys. A client may cache it for the setting identity.signing_key.jwks_max_age; the ETag is the digest of the body. The
// stored value (its one row, not this instance's snapshot) is seen before it is announced, a 304 included (the 304 renews the client's
// answer for the max-age it gives), in the transaction that reads the keys: a key committed after that read waits for the value seen.
//
// When the stored value is the one announced, the fetch writes nothing: the horizon row and the keys are read in ONE REPEATABLE READ READ ONLY
// snapshot (no predicate lock, no abort; a public GET adds no SERIALIZABLE committer). Otherwise the SERIALIZABLE transaction writes the horizon
// and then reads the keys. The read-only fetch is sound because every writer of signing_horizon is SERIALIZABLE and reads the keys a fetch lists
// (horizon, its one writer, reads them itself; it is called by this fetch's second branch, addNextKey and rotateKey), and every key insert reads the horizon in its transaction (the
// trigger signing_key_life): a create that read the old horizon and a horizon write that missed the create's key cannot both commit, so no
// snapshot sees the new horizon without that key (TestEveryWriterOfTheHorizonIsSerializableAndReadsTheKeys).
func (m *Identity) jwks(w http.ResponseWriter, r *http.Request) {
	var keys []jose.Public
	age, err := m.keys.maxAge.Committed(r.Context())
	var seen bool // the stored max-age is the one announced: the read-only fetch has the keys
	if err == nil {
		err = m.serializable(r.Context(), true, func(tx pgx.Tx) error {
			var ms int64
			switch e := tx.QueryRow(r.Context(), `SELECT max_age_ms FROM signing_horizon`).Scan(&ms); {
			case errors.Is(e, pgx.ErrNoRows):
				seen = false
				return nil
			case e != nil:
				return e
			}
			if seen = ms == age.Milliseconds(); !seen {
				return nil
			}
			var e error
			keys, e = keysIn(r.Context(), tx)
			return e
		})
	}
	if err == nil && !seen {
		err = m.serializable(r.Context(), false, func(tx pgx.Tx) error {
			if err := m.horizon(r.Context(), tx, age); err != nil {
				return err
			}
			var err error
			keys, err = keysIn(r.Context(), tx)
			return err
		})
	}
	if err == nil {
		var body []byte
		if body, err = jose.JWKS(keys); err == nil {
			sum := sha256.Sum256(body)
			etag := `"` + base64.RawURLEncoding.EncodeToString(sum[:16]) + `"`
			w.Header().Set("Cache-Control", "public, max-age="+strconv.Itoa(int(age.Seconds())))
			w.Header().Set("ETag", etag)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/jwk-set+json")
			_, _ = w.Write(body)
			return
		}
	}
	busy(w, "the keys could not be read", err)
}
