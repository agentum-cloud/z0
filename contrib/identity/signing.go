// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// SigningKey is the resource of the keys the module signs with (the table signing_keys). The API reads its public side: kid, alg,
// public_jwk, status, not_before and retire_at, as the rows of the policy allow; private_enc, the private key sealed with the key
// encryption key, is a Secret and is in no answer. Two writes come through the API, each judged by the rows: a create (POST with {"alg"}
// only) adds the next key, which the Hook makes and seals, and the action rotate (next to active) makes it the signing one and retires the
// active key in the same transaction by a queued action retire, which the rows must allow too. The module also makes and rotates keys itself
// (the scheduled rotation, [Module.addNextKey] and [Module.rotateKey]), through the same engine as the module: the app writes its rows for $request.handler = identity
// (create, rotate and retire), and the start refuses to run without them. Every other write is refused.
//
// A key is `next` (published in the JWKS, not yet signing), `active` (signs; one for each algorithm) or `retired` (in the JWKS until
// retire_at, so that what it signed can still be verified, then dropped). A key goes next, active, retired and never back.
type SigningKey struct {
	z0.Schema
	m *Module // the module that signs: nil for a SigningKey listed by hand, which serves the module's own Do only (moduleKey) and refuses every other write
}

// Fields: kid is the RFC 7638 thumbprint of the public key.
func (SigningKey) Fields() []z0.Field {
	return []z0.Field{
		z0.String("kid").MaxLen(64).Unique().HookSet().Immutable().Comment("The id of the key: the thumbprint of its public key."),
		z0.String("alg").MaxLen(10).Filter().Immutable().Comment("RS256 or ES256."),
		z0.JSON("public_jwk").HookSet().Immutable().Comment("The public key as a JWK: what the JWKS lists."),
		z0.String("private_enc").MaxLen(4000).Secret().HookSet().Comment("The private key, sealed with the key encryption key; never in an answer."),
		z0.Enum("status").Values("next", "active", "retired").Default("next").Strict().Filter().Comment("next: published and not signing; active: signing; retired: only verifies."),
		z0.Time("not_before").HookSet().Immutable().Comment("A next key becomes active no earlier than this: the time clients and resource servers had to fetch it."),
		z0.Time("retire_at").Optional().Comment("Of a retired key: when it leaves the JWKS."),
	}
}

// Indexes: one active and one next key for each algorithm, checked at the commit, so that a rotate retires the active key and
// activates the next one in a transaction that passes through two active keys. The migrations make it by hand, as the constraint
// signing_keys_one_live; the start of the module and `migrate check` find it by what it enforces, not by its name. A database that
// `migrate diff` made holds the declared one, signing_keys_alg_status_key, and 20261219000003 drops the hand one there.
func (SigningKey) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("alg", "status").WhereIn("status", "active", "next").Deferred()}
}

// Actions: rotate makes the next key the signing one; retire is the step rotate queues for the active key, and no request makes it alone;
// rewrap seals the private key again under the current key encryption key, the module's alone (signingOnly). It has no Input: the one
// member it changes is private_enc, which is HookSet, so no body writes it and the Hook re-seals it; a HookSet change is no edit of the
// request, so the engine asks the rows for the rewrap alone, not for a patch beside it. As an Input, private_enc would be an Only Input,
// which a person's create could not set, and the create's Hook seals it.
func (SigningKey) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("rotate").Sets("status", "active").From("next").Comment("Make the next key the signing one; the active key is retired in the same transaction."),
		z0.Act("retire").Sets("status", "retired").From("active").Input("retire_at").Comment("Retire the active key: only as the step of a rotate."),
		z0.Act("rewrap").Comment("Seal the private key again under the current key encryption key: the identity handler's alone."),
	}
}

// signingOnly are the writes of a signing key the module alone makes (z0.Handler.Only): the rewrap.
var signingOnly = []z0.Need{{Resource: "signing_key", Op: "rewrap"}}

// moduleKey is the context key under which the module gives itself to the Do of its own key writes (the start, the scheduled rotation, the rewrap), so
// that a SigningKey listed by hand (the declaration `ddl` and `migrate` need before any module exists, m == nil) can still serve the module's
// own Do. Only the module sets it; a request of the API, a flow, MCP or another module's Hook inside a Do never carries it.
type moduleKey struct{}

// signing is the context the module gives z0.Do for a write of a signing key.
func (m *Module) signing(ctx context.Context) context.Context {
	return context.WithValue(ctx, moduleKey{}, m)
}

// module is the module the key serves: its own, or, for a SigningKey listed by hand, the module of the context, and only for the module's own Do
// (the AsHandler handle sets the handler); a write from any other source gets nil, and the provider is off for it.
func (s SigningKey) module(ctx context.Context, req z0.Request) *Module {
	if s.m != nil {
		return s.m
	}
	if req.Handler != moduleName {
		return nil
	}
	m, _ := ctx.Value(moduleKey{}).(*Module)
	return m
}

// Hook judges the key life of the writes that come through the API; the module's own pool runs no Hook.
func (s SigningKey) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		switch {
		case req.Op == z0.OpCreate:
			return s.addNext(ctx, req, rec)
		case req.Action == "rotate":
			return s.rotate(ctx, req, rec)
		case req.Action == "retire":
			if o := req.Outer; o == nil || o.Resource != req.Resource || o.Action != "rotate" || o.Old["alg"] != req.Old["alg"] {
				return errors.New("a key is retired by the rotate that makes another one active, never by itself")
			}
			return keepsKey(req, rec, "retire_at")
		case req.Action == "rewrap": // the module's alone: Only refuses any other request, but after this Hook, so the Hook refuses it first and never opens the key
			if req.Handler != moduleName {
				return z0.ErrAsRule // a plain 403 where the rows allow: the 403 Only gives, before the Hook opens the key
			}
			return s.rewrap(ctx, req, rec)
		}
		return errors.New("a signing key is added and rotated, nothing else: it is never edited or deleted")
	}
}

// rewrap is the action rewrap, the module's own (kek.go: rewrap): the body is empty and the Hook seals the private key again under
// the current key encryption key. Nothing else of the key changes, its status included.
func (s SigningKey) rewrap(ctx context.Context, req z0.Request, rec map[string]any) error {
	m := s.module(ctx, req)
	if m == nil {
		return errNoProvider
	}
	if err := keepsKey(req, rec, "private_enc"); err != nil {
		return err
	}
	if fmt.Sprint(req.Old["status"]) != fmt.Sprint(rec["status"]) {
		return errors.New("status: a key never changes but by its life")
	}
	kid, alg, sealed := fmt.Sprint(req.Old["kid"]), fmt.Sprint(req.Old["alg"]), fmt.Sprint(req.Old["private_enc"])
	plain, err := m.open(kid, alg, sealed)
	if err != nil {
		return err
	}
	if rec["private_enc"], err = m.seal(kid, alg, plain); err != nil {
		return err
	}
	return nil
}

// keepsKey refuses a write that changes anything of the key but status and the fields named in free; kid, alg, public_jwk and not_before
// are Immutable, which the engine holds after the Hook.
func keepsKey(req z0.Request, rec map[string]any, free ...string) error {
	for _, k := range []string{"private_enc", "retire_at"} {
		if !slices.Contains(free, k) && fmt.Sprint(req.Old[k]) != fmt.Sprint(rec[k]) {
			return fmt.Errorf("%s: a key never changes but by its life", k)
		}
	}
	return nil
}

// addNext is the create: the body is {"alg"} alone; the key, its public JWK, its sealed private key and not_before are the module's.
// The rows are asked first: a caller they refuse gets their answer (z0.ErrAsRule) before any work, and draws no key. The module's own create
// (Module.addNextKey) is no caller of that kind (it has no actor and no kind): the Do that carries it judges it by the rows of the module, after
// this Hook.
func (s SigningKey) addNext(ctx context.Context, req z0.Request, rec map[string]any) error {
	if req.Handler != moduleName {
		p, ok := z0.PrincipalFrom(ctx)
		if !ok { // an app without WithAuth
			p = z0.Principal{Actor: req.Actor, Kind: req.Kind, Via: req.Via}
		}
		if err := z0.Allowed(ctx, z0.Request{Resource: req.Resource, Op: z0.OpCreate, New: rec, At: req.At}, p); errors.Is(err, z0.ErrForbidden) {
			return z0.ErrAsRule
		} else if err != nil {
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
	case rec["status"] != "next" || rec["retire_at"] != nil:
		return errors.New("a key is created next, with no retire_at")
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
	if req.Handler == moduleName {
		// The first key of an algorithm is published to nobody yet: the start rotates it at once, in the second transaction of firstKey, so it
		// proposes no wait. (The trigger honours the proposal only while no sight of the max-age is recorded: with one, the key waits for it.)
		act, err := z0.ReaderFrom(ctx).List(req.Resource, 1, z0.Eq("alg", alg), z0.Eq("status", "active"))
		if err != nil {
			return err
		}
		if len(act) == 0 {
			age = 0
		}
	}
	// One next key at a time is the deferred exclusion constraint of SigningKey.Indexes: a second create fails at its commit and core
	// answers 409, as for any unique clash.
	row, err := m.newRow(alg, "next")
	if err != nil {
		return err
	}
	var jwk map[string]any
	if err := json.Unmarshal([]byte(row.jwk), &jwk); err != nil {
		return err
	}
	rec["kid"], rec["public_jwk"], rec["private_enc"] = row.kid, jwk, row.sealed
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
	act, err := z0.ReaderFrom(ctx).List(req.Resource, 1, z0.Eq("alg", req.Old["alg"]), z0.Eq("status", "active"))
	if err != nil || len(act) == 0 {
		return err
	}
	return z0.WriterFrom(ctx).Patch(req.Resource, fmt.Sprint(act[0]["id"]), map[string]any{ //z0vet:clock the retired key stays in the JWKS for hours past the request's instant; a skew moves that end by the skew alone
		"status": "retired", "retire_at": stamp(req.At.Add(m.keys.retired.Get(ctx)))})
}

// Errors of the key life.
var (
	ErrNoNextKey         = errors.New("identity: there is no next key of this algorithm: POST a signing key (or set identity.keys.rotate_every) and wait for it to be published")
	ErrKeyNotPublished   = errors.New("identity: the next key has not been published long enough: clients may not have fetched it yet")
	ErrNextKeyExists     = errors.New("identity: a next key of this algorithm already exists")
	ErrNoSigningKey      = errors.New("identity: there is no active signing key")
	errNoProvider        = errors.New("identity: the provider is off: set Config.Issuer and WithKeyEncryptionKey")
	errUnsupportedAlgSet = errors.New("identity: WithSigningAlgorithms takes RS256 and ES256 only")
)

// WithKeyEncryptionKey is the 32-byte key that seals the private signing keys at rest (AES-256-GCM). It is required when Config.Issuer is
// set: the module refuses to start without it, and has no default. Keep it out of the database and out of the backups of it (an
// environment variable, a file, a secret manager).
// To change it, give the old one to [WithPreviousKeyEncryptionKeys] and start the app: the start seals again what the old one sealed (docs/identity.md, "Changing the key encryption key").
func WithKeyEncryptionKey(key []byte) Option {
	return func(o *options) { o.kek = slices.Clone(key) }
}

// WithPreviousKeyEncryptionKeys are key encryption keys of 32 bytes that only open: what one of them sealed is still read, and everything
// new is sealed with the key of [WithKeyEncryptionKey], which they need. Drop them once the start has sealed everything again (the log line "identity: rewrap at the start" says how many rows it did).
func WithPreviousKeyEncryptionKeys(keys ...[]byte) Option {
	return func(o *options) {
		for _, k := range keys {
			o.previousKEKs = append(o.previousKEKs, slices.Clone(k))
		}
	}
}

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
		maxAge:  dur("identity.keys.jwks_max_age", "How long a client may keep the JWKS (Cache-Control max-age); a next key signs no earlier than this after it was published.", o.jwksAge, 0, 24*time.Hour),
		retired: dur("identity.keys.retired_window", "How long a retired signing key stays in the JWKS: at least the life of the longest token it signed.", o.retiredWindow, time.Minute, 30*day),
		rotate:  dur("identity.keys.rotate_every", "How old the active signing key of an algorithm may get before the hourly prune publishes a next key, and rotates it in once the JWKS max-age has passed: 0 is off (the keys rotate when an administrator rotates them through the API).", 0, 0, 3650*day),
	}
}

// WithJWKSMaxAge is the default of the setting identity.keys.jwks_max_age (10 minutes): how long a client may cache the JWKS, and the
// time a next key is published before it may sign.
func WithJWKSMaxAge(d time.Duration) Option { return func(o *options) { o.jwksAge = d } }

// WithRetiredKeyWindow is the default of the setting identity.keys.retired_window (24 hours): how long a retired key stays in the JWKS.
func WithRetiredKeyWindow(d time.Duration) Option { return func(o *options) { o.retiredWindow = d } }

// seal and open: AES-256-GCM, a random nonce for each row, and the kid and the algorithm as additional data, so a sealed key moved to
// another row (another kid or algorithm) does not open. The first byte is the version of the format. seal uses the current key encryption
// key; open tries it and then the previous ones (the authentication tag tells which one sealed, so a row names no key).
const sealV1 = 1

func (m *Module) seal(kid, alg string, plain []byte) (string, error) {
	g, err := gcm(m.opt.kek)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize(), g.NonceSize()+1+len(plain)+g.Overhead())
	_, _ = rand.Read(nonce) // never fails (Go 1.24)
	out := append([]byte{sealV1}, nonce...)
	out = g.Seal(out, nonce, plain, []byte(kid+"\x00"+alg))
	return base64.StdEncoding.EncodeToString(out), nil
}

func (m *Module) open(kid, alg, sealed string) ([]byte, error) {
	g, err := gcm(m.opt.kek)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < 1+g.NonceSize()+g.Overhead() || raw[0] != sealV1 {
		return nil, errors.New("identity: a sealed secret is not sealed as this module seals it")
	}
	nonce, box, aad := raw[1:1+g.NonceSize()], raw[1+g.NonceSize():], []byte(kid+"\x00"+alg)
	plain, err := g.Open(nil, nonce, box, aad)
	for i := 0; err != nil && i < len(m.opt.previousKEKs); i++ {
		if g, err = gcm(m.opt.previousKEKs[i]); err == nil {
			plain, err = g.Open(nil, nonce, box, aad)
		}
	}
	if err != nil {
		return nil, errors.New("identity: a sealed secret does not open with any key encryption key given (wrong key, or the row was moved)")
	}
	return plain, nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errNoProvider
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func (m *Module) algs() []string { return m.opt.algs }

// insertKey writes a new key row in tx. The private key is sealed before the transaction (it can run many times).
type keyRow struct{ kid, alg, jwk, sealed, status string }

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

func (m *Module) newRow(alg, status string) (keyRow, error) {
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
	sealed, err := m.seal(p.KID, alg, der)
	if err != nil {
		return keyRow{}, err
	}
	return keyRow{p.KID, alg, string(jwk), sealed, status}, nil
}

// start is the Plugin.Start of the module: the first key of each algorithm that has no active one, then the rewrap under the current key encryption key. The app has checked the rows of the
// module before it runs, on every start (a restart under rows that refuse the module fails there, naming them).
func (m *Module) start(ctx context.Context) error {
	for _, alg := range m.algs() {
		if err := m.firstKey(ctx, alg); err != nil {
			return fmt.Errorf("identity: the first signing key: %w", err)
		}
	}
	if len(m.opt.previousKEKs) > 0 { // the sealed rows of an older key encryption key are sealed again under the current one, as the module
		if n, unopened, err := m.rewrap(ctx); err != nil {
			return fmt.Errorf("identity: rewrap at the start: %w", err)
		} else if n > 0 || len(unopened) > 0 {
			slog.Info("identity: rewrap at the start", "resealed", n, "unopened", unopened)
		}
	}
	return nil
}

// rotateDue is the schedule of the signing keys (the setting identity.keys.rotate_every, 0 is off), run by [Module.prune]: for each algorithm, a
// next key is rotated in once the JWKS max-age has passed since it was published (ErrKeyNotPublished is "not yet"), and when there is none and the
// active key is older than the period, one is published. Nothing is made while the setting is 0. ctx is the context of an app.
func (m *Module) rotateDue(ctx context.Context) error {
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
// the key active. Nothing falls back to another algorithm's key.
func (m *Module) firstKey(ctx context.Context, alg string) error {
	lock := func(tx z0.Tx) error {
		// The writers of this key queue on the transaction-scoped advisory lock of its constraint, taken before any other lock, so they cannot form a
		// deadlock cycle on the unique index; the later ones find the key on their one run again.
		_, err := tx.SQL().Exec(tx.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "identity.signing_keys.active:"+alg)
		return err
	}
	live := func(tx z0.Tx, status string) (id string, err error) { // the id of the key of that status ("" none)
		err = tx.SQL().QueryRow(tx.Context(), `SELECT id::text FROM signing_keys WHERE alg = $1 AND status = $2 AND deleted_at IS NULL`, alg, status).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return id, err
	}
	var active bool
	err := z0.Do(m.signing(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error { // the start's context carries a minute of retries: a deadlock is reported only after deadlock_timeout
		active = false
		if err := lock(tx); err != nil {
			return err
		}
		if id, err := live(tx, "active"); err != nil || id != "" {
			active = id != ""
			return err
		}
		if id, err := live(tx, "next"); err != nil || id != "" {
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
		if id, err := live(tx, "active"); err != nil || id != "" { // another replica rotated it
			return err
		}
		id, err := live(tx, "next")
		if err != nil {
			return err
		}
		if id == "" {
			return ErrNoNextKey
		}
		_, err = tx.Action("signing_key", id, "rotate", nil)
		return err
	})
	if notPublished(err) {
		var at time.Time // what the trigger compares the move with: the later of the key's not_before and the horizon
		if err := m.pool.QueryRow(ctx, `SELECT GREATEST(k.not_before, coalesce(h.horizon, k.not_before)) FROM signing_keys k LEFT JOIN identity.signing_horizon h ON true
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
// The one row is written only when the value changes. It runs in tx.
func (m *Module) horizon(ctx context.Context, tx pgx.Tx, age time.Duration) (err error) {
	ms := age.Milliseconds()
	var seen int64
	var h *time.Time
	switch err = tx.QueryRow(ctx, `SELECT max_age_ms, horizon FROM identity.signing_horizon`).Scan(&seen, &h); {
	case err == nil && seen == ms:
		return nil
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO identity.signing_horizon AS s (max_age_ms, horizon) VALUES ($1::bigint, now() + $1::bigint * interval '1 millisecond')
		ON CONFLICT (id) DO UPDATE SET horizon = GREATEST(s.horizon, now() + s.max_age_ms * interval '1 millisecond'), max_age_ms = $1::bigint`, ms)
	return err
}

// addNextKey makes a key of alg and publishes it in the JWKS as `next`, to sign no earlier than the JWKS max-age (setting
// identity.keys.jwks_max_age) from now: [Module.rotateKey] refuses before. It returns the kid. ErrNextKeyExists: one next key at a time.
//
// It is the module's own create of a signing key (the scheduled rotation's; a person's is POST /signing_keys), through the engine as the module ([z0.AsHandler]): the Hook of the key, the rows of the app for
// $request.handler = identity (docs/identity.md "The rows the module needs") and the outbox row of the write. ctx is the context of an app
// ([z0.App.Context], or a request's). A row the app removed since its start, or one that denies, is an error that matches [z0.ErrForbidden] and is
// logged; nothing is written then. (A create that the Hook of another module's resource, or the constraint of one next key, refuses is an error too.)
func (m *Module) addNextKey(ctx context.Context, alg string) (kid string, err error) {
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
	err = z0.Do(m.signing(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error {
		if err := m.horizon(tx.Context(), tx.SQL(), age); err != nil { // the sight of the max-age comes before the key: the trigger reads it
			return err
		}
		if _, err := tx.Create("signing_key", map[string]any{"alg": alg}); err != nil {
			return err
		}
		return tx.SQL().QueryRow(tx.Context(), `SELECT kid FROM signing_keys WHERE alg = $1 AND status = 'next' AND deleted_at IS NULL`, alg).Scan(&kid)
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
// none. The retired key stays in the JWKS for the retired window (setting identity.keys.retired_window). It refuses without a next key
// (ErrNoNextKey) and before the next key has been published for the JWKS max-age (ErrKeyNotPublished): until then a client holding the
// old JWKS could not verify what the new key signs. It returns the kid that now signs.
//
// It is the module's own action rotate through the engine as the module ([z0.AsHandler]), as [Module.addNextKey] is its create: the Hook of the key
// queues the retire of the active key, which the rows of the app must admit too, and each write leaves its outbox row. A refusal is an error and is
// logged, and both keys stay as they were: it matches [z0.ErrForbidden], or [z0.ErrNotFound] when the rows do not let the module see the key (as
// a person is told).
func (m *Module) rotateKey(ctx context.Context, alg string) (kid string, err error) {
	if !m.provider() {
		return "", errNoProvider
	}
	age, err := m.keys.maxAge.Committed(ctx)
	if err != nil {
		return "", err
	}
	err = z0.Do(m.signing(ctx), z0.AsHandler(m.self), func(tx z0.Tx) error {
		if err := m.horizon(tx.Context(), tx.SQL(), age); err != nil { // the trigger holds the move until the later of not_before and the horizon
			return err
		}
		var id string
		switch err := tx.SQL().QueryRow(tx.Context(), `SELECT id::text, kid FROM signing_keys WHERE alg = $1 AND status = 'next' AND deleted_at IS NULL`, alg).Scan(&id, &kid); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNoNextKey
		case err != nil:
			return err
		}
		_, err = tx.Action("signing_key", id, "rotate", nil)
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

// notPublished says err is the refusal of the trigger for a rotate to a key that is not published yet.
func notPublished(err error) bool {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pe.Code == "P0001" && pe.Message == ErrKeyNotPublished.Error()
}

// private opens the sealed private key kid of alg with the key encryption key and parses it.
func (m *Module) private(kid, alg, sealed string) (*jose.Private, error) {
	der, err := m.open(kid, alg, sealed)
	if err != nil {
		return nil, err
	}
	return jose.ParsePrivate(der, alg, kid)
}

// openKeys opens every active and next key with the key encryption key, and keeps them for Sign. A key that does not open (another key
// encryption key, a row moved to another kid) refuses the start: a module that went on would seal the next key under a key the others
// cannot open, and the first rotation would leave every signer without a key.
func (m *Module) openKeys(ctx context.Context) error {
	type row struct{ kid, alg, sealed string }
	var rows []row
	err := m.serializable(ctx, true, func(tx pgx.Tx) error {
		rows = rows[:0]
		rs, err := tx.Query(ctx, `SELECT kid, alg, private_enc FROM signing_keys WHERE status IN ('active', 'next') AND deleted_at IS NULL`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.kid, &r.alg, &r.sealed); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	for _, r := range rows {
		p, err := m.private(r.kid, r.alg, r.sealed)
		if err != nil {
			return fmt.Errorf("identity: the key encryption key does not open signing key %s: %w", r.kid, err)
		}
		m.opened.Store(r.kid, p)
	}
	return nil
}

// Keys are the public keys of the JWKS now: the active and next ones, and the retired ones whose window has not ended.
func (m *Module) Keys(ctx context.Context) (out []jose.Public, err error) {
	err = m.serializable(ctx, true, func(tx pgx.Tx) (e error) { out, e = keysIn(ctx, tx); return })
	return out, err
}

func keysIn(ctx context.Context, tx pgx.Tx) ([]jose.Public, error) {
	rows, err := tx.Query(ctx, `SELECT kid, alg, public_jwk::text FROM signing_keys WHERE deleted_at IS NULL
		AND (status IN ('active', 'next') OR (status = 'retired' AND retire_at > now())) ORDER BY created_at, kid`)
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
// (at+jwt, for example): JWT, and no typ, are refused, because JWT is the typ of the module's ID tokens and no application token may pass for one
// (RFC 8725 3.12). The key is read from its row at each call (no write), opened with the key encryption key, and kept in memory by kid.
func (m *Module) Sign(ctx context.Context, claims []byte, typ string) (string, error) {
	if !m.provider() {
		return "", errNoProvider
	}
	if t := strings.TrimPrefix(strings.ToLower(typ), "application/"); t == "" || t == "jwt" {
		return "", errors.New("identity: an application token needs a typ of its own (at+jwt, for example): JWT is the ID token's")
	}
	return m.signWith(ctx, m.algs()[0], claims, typ)
}

// jwks serves the public keys. A client may cache it for the setting identity.keys.jwks_max_age; the ETag is the digest of the body. The
// stored value (its one row, not this instance's snapshot) is seen before it is announced, a 304 included (the 304 renews the client's
// answer for the max-age it gives), in the transaction that reads the keys: a key committed after that read waits for the value seen.
func (m *Module) jwks(w http.ResponseWriter, r *http.Request) {
	var keys []jose.Public
	age, err := m.keys.maxAge.Committed(r.Context())
	if err == nil {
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
