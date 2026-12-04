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
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// SigningKey is the resource of the keys the module signs with (the table signing_keys). The API reads its public side: kid, alg,
// public_jwk, status, not_before and retire_at, as the rows of the policy allow; private_enc, the private key sealed with the key
// encryption key, is a Secret and is in no answer. No write comes through the API: the module makes and rotates the keys through its own
// pool ([Module.AddNextKey], [Module.Rotate]) and the Hook refuses every other write.
//
// A key is `next` (published in the JWKS, not yet signing), `active` (signs; one for each algorithm) or `retired` (in the JWKS until
// retire_at, so that what it signed can still be verified, then dropped). A key goes next, active, retired and never back.
type SigningKey struct{ z0.Schema }

// Fields: kid is the RFC 7638 thumbprint of the public key.
func (SigningKey) Fields() []z0.Field {
	return []z0.Field{
		z0.String("kid").MaxLen(64).Unique().Comment("The id of the key: the thumbprint of its public key."),
		z0.String("alg").MaxLen(10).Filter().Comment("RS256 or ES256."),
		z0.JSON("public_jwk").Comment("The public key as a JWK: what the JWKS lists."),
		z0.String("private_enc").MaxLen(4000).Secret().Comment("The private key, sealed with the key encryption key; never in an answer."),
		z0.Enum("status").Values("next", "active", "retired").Default("next").Filter().Comment("next: published and not signing; active: signing; retired: only verifies."),
		z0.Time("not_before").Comment("A next key becomes active no earlier than this: the time clients and resource servers had to fetch it."),
		z0.Time("retire_at").Optional().Comment("Of a retired key: when it leaves the JWKS."),
	}
}

// Hook refuses every write through the API: the module writes the keys through its own pool, which runs no Hook.
func (SigningKey) Hook() z0.Hook {
	return func(context.Context, z0.Request, map[string]any) error {
		return errors.New("a signing key is made and rotated by the identity module, not through the API")
	}
}

// Errors of the key life.
var (
	ErrNoNextKey         = errors.New("identity: there is no next key of this algorithm: add one with AddNextKey and wait for it to be published")
	ErrKeyNotPublished   = errors.New("identity: the next key has not been published long enough: clients may not have fetched it yet")
	ErrNextKeyExists     = errors.New("identity: a next key of this algorithm already exists")
	ErrNoSigningKey      = errors.New("identity: there is no active signing key")
	errNoProvider        = errors.New("identity: the provider is off: set Config.Issuer and WithKeyEncryptionKey")
	errUnsupportedAlgSet = errors.New("identity: WithSigningAlgorithms takes RS256 and ES256 only")
)

// WithKeyEncryptionKey is the 32-byte key that seals the private signing keys at rest (AES-256-GCM). It is required when Config.Issuer is
// set: the module refuses to start without it, and has no default. Keep it out of the database and out of the backups of it (an
// environment variable, a file, a secret manager).
// To change it, give the old one to [WithPreviousKeyEncryptionKeys] and run [Rewrap] (docs/identity.md, "Changing the key encryption key").
func WithKeyEncryptionKey(key []byte) Option {
	return func(o *options) { o.kek = slices.Clone(key) }
}

// WithPreviousKeyEncryptionKeys are key encryption keys of 32 bytes that only open: what one of them sealed is still read, and everything
// new is sealed with the key of [WithKeyEncryptionKey], which they need. Drop them once [Rewrap] reports nothing left.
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

// keySettings are the settings of the keys: how long a client may cache the JWKS, and how long a retired key stays in it. Both are high
// impact: a longer window keeps a key trusted that an operator wanted gone.
type keySettings struct{ maxAge, retired *z0.Setting[time.Duration] }

func newKeySettings(o options) keySettings {
	set := func(key, doc string, def, lo, hi time.Duration) *z0.Setting[time.Duration] {
		return &z0.Setting[time.Duration]{Key: key, Default: def, Min: min(lo, def), Max: max(hi, def), Live: true, HighImpact: true, Doc: doc}
	}
	return keySettings{
		maxAge:  set("identity.keys.jwks_max_age", "How long a client may keep the JWKS (Cache-Control max-age); a next key signs no earlier than this after it was published.", o.jwksAge, 0, 24*time.Hour),
		retired: set("identity.keys.retired_window", "How long a retired signing key stays in the JWKS: at least the life of the longest token it signed.", o.retiredWindow, time.Minute, 30*24*time.Hour),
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
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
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
type keyRow struct {
	kid, alg, jwk, sealed, status string
	publish                       time.Duration // how long after now the key may sign; the database's clock counts it, as it counts Rotate's
}

func (m *Module) newRow(alg, status string, publish time.Duration) (keyRow, error) {
	p, err := jose.Generate(alg)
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
	return keyRow{p.KID, alg, string(jwk), sealed, status, publish}, nil
}

const insertKey = `INSERT INTO signing_keys (id, version, created_at, updated_at, kid, alg, public_jwk, private_enc, status, not_before)
	VALUES (gen_random_uuid(), 1, now(), now(), $1, $2, $3::jsonb, $4, $5, now() + $6 * interval '1 millisecond')`

// ensureActive makes the first key of alg when there is none. Replicas that start together each make one in their own transaction, and the
// unique index (one active key for each algorithm) lets one of them commit: the others find it on their retry and write nothing.
func (m *Module) ensureActive(ctx context.Context, alg string) error {
	has := func(tx pgx.Tx) (ok bool, err error) {
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM signing_keys WHERE alg = $1 AND status = 'active' AND deleted_at IS NULL)`, alg).Scan(&ok)
		return
	}
	var ok bool
	if err := m.serializable(ctx, true, func(tx pgx.Tx) (e error) { ok, e = has(tx); return }); err != nil || ok {
		return err
	}
	row, err := m.newRow(alg, "active", 0)
	if err != nil {
		return err
	}
	return m.serializable(ctx, false, func(tx pgx.Tx) error {
		if ok, err := has(tx); err != nil || ok {
			return err
		}
		_, err := tx.Exec(ctx, insertKey, row.kid, row.alg, row.jwk, row.sealed, row.status, row.publish.Milliseconds())
		return err
	})
}

// AddNextKey makes a key of alg and publishes it in the JWKS as `next`, to sign no earlier than the JWKS max-age (setting
// identity.keys.jwks_max_age) from now: [Module.Rotate] refuses before. It returns the kid. ErrNextKeyExists: one next key at a time.
func (m *Module) AddNextKey(ctx context.Context, alg string) (string, error) {
	if !m.provider() {
		return "", errNoProvider
	}
	if !slices.Contains(m.algs(), alg) {
		return "", fmt.Errorf("identity: %s is not one of the signing algorithms of this module", alg)
	}
	row, err := m.newRow(alg, "next", m.keys.maxAge.Get(ctx))
	if err != nil {
		return "", err
	}
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertKey, row.kid, row.alg, row.jwk, row.sealed, row.status, row.publish.Milliseconds())
		return err
	})
	if conflict(err) {
		return "", ErrNextKeyExists
	}
	return row.kid, err
}

// Rotate makes the next key of alg the active one and the active one retired, in one transaction: a signer sees one or the other, never
// none. The retired key stays in the JWKS for the retired window (setting identity.keys.retired_window). It refuses without a next key
// (ErrNoNextKey) and before the next key has been published for the JWKS max-age (ErrKeyNotPublished): until then a client holding the
// old JWKS could not verify what the new key signs. It returns the kid that now signs.
func (m *Module) Rotate(ctx context.Context, alg string) (string, error) {
	if !m.provider() {
		return "", errNoProvider
	}
	window := m.keys.retired.Get(ctx)
	var kid string
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		var ready bool
		switch err := tx.QueryRow(ctx, `SELECT kid, not_before <= now() FROM signing_keys WHERE alg = $1 AND status = 'next' AND deleted_at IS NULL`, alg).Scan(&kid, &ready); {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNoNextKey
		case err != nil:
			return err
		case !ready:
			return ErrKeyNotPublished
		}
		if _, err := tx.Exec(ctx, `UPDATE signing_keys SET status = 'retired', retire_at = now() + $2 * interval '1 millisecond', version = version + 1, updated_at = now()
			WHERE alg = $1 AND status = 'active' AND deleted_at IS NULL`, alg, window.Milliseconds()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE signing_keys SET status = 'active', version = version + 1, updated_at = now() WHERE kid = $1 AND status = 'next'`, kid)
		return err
	})
	return kid, err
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
		der, err := m.open(r.kid, r.alg, r.sealed)
		if err == nil {
			var p *jose.Private
			if p, err = jose.ParsePrivate(der, r.alg, r.kid); err == nil {
				m.opened.Store(r.kid, p)
			}
		}
		if err != nil {
			return fmt.Errorf("identity: the key encryption key does not open signing key %s: %w", r.kid, err)
		}
	}
	return nil
}

// Keys are the public keys of the JWKS now: the active and next ones, and the retired ones whose window has not ended.
func (m *Module) Keys(ctx context.Context) ([]jose.Public, error) {
	var out []jose.Public
	err := m.serializable(ctx, true, func(tx pgx.Tx) error {
		out = out[:0]
		rows, err := tx.Query(ctx, `SELECT kid, alg, public_jwk::text FROM signing_keys WHERE deleted_at IS NULL
			AND (status IN ('active', 'next') OR (status = 'retired' AND retire_at > now())) ORDER BY created_at, kid`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var kid, alg, jwk string
			if err := rows.Scan(&kid, &alg, &jwk); err != nil {
				return err
			}
			k, err := jose.ParseJWK([]byte(jwk))
			if err != nil || k.KID != kid || k.Alg != alg {
				return fmt.Errorf("identity: the signing key %s has a public_jwk that is not its own", kid)
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, err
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

// jwks serves the public keys. A client may cache it for the setting identity.keys.jwks_max_age; the ETag is the digest of the body.
func (m *Module) jwks(w http.ResponseWriter, r *http.Request) {
	keys, err := m.Keys(r.Context())
	if err == nil {
		var body []byte
		if body, err = jose.JWKS(keys); err == nil {
			sum := sha256.Sum256(body)
			etag := `"` + base64.RawURLEncoding.EncodeToString(sum[:16]) + `"`
			w.Header().Set("Cache-Control", "public, max-age="+strconv.Itoa(int(m.keys.maxAge.Get(r.Context()).Seconds())))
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
