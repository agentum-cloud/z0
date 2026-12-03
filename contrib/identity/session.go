// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// A grant is what a pair of tokens carries; the refresh token carries all of it, the access token may name fewer audiences.
type grant struct {
	family, actor string
	scopes, aud   []string
	amr           []string
	authTime      *time.Time // nil: now, a login
	// who the tokens are for: kind is "person" for a login; via, client and grantID are "" when none (the row stores NULL)
	kind, via, client, grantID string
}

// pair is an access and a refresh token, as the client gets them.
type pair struct {
	access, refresh string
	expiresIn       time.Duration
	scopes          []string
}

const (
	insAccess = `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, grant_id)
		VALUES ($1, gen_random_uuid(), 'access', $2, $3, $4, $5, COALESCE($6::timestamptz, now()), $7, now() + $8::float8 * interval '1 second',
		  $9, NULLIF($10::text, ''), NULLIF($11::text, ''), NULLIF($12::text, '')::uuid)`
	// The refresh token ends at the idle limit, or, at the latest, absolute after the login (auth_time is copied by every refresh).
	insRefresh = `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, grant_id)
		VALUES ($1, gen_random_uuid(), 'refresh', $2, $3, $4, $5, COALESCE($6::timestamptz, now()), $7,
		  LEAST(now() + $8::float8 * interval '1 second', COALESCE($6::timestamptz, now()) + $9::float8 * interval '1 second'),
		  $10, NULLIF($11::text, ''), NULLIF($12::text, ''), NULLIF($13::text, '')::uuid)`
	// The rotation: ONE statement, so that of two that read the same token one writes. It also needs the family alive and the user active.
	rotateSQL = `UPDATE identity.token t SET used_at = now()
		WHERE t.digest = $1 AND t.kind = 'refresh' AND t.used_at IS NULL AND t.revoked_at IS NULL AND t.expires_at > now()
		  AND EXISTS (SELECT 1 FROM users u WHERE u.id = t.actor AND u.disabled_at IS NULL AND u.deleted_at IS NULL)
		RETURNING t.family::text, t.actor::text, t.scopes, t.audience, t.auth_time, t.amr,
		  t.principal_kind, coalesce(t.via, ''), coalesce(t.client_id, ''), coalesce(t.grant_id::text, '')`
	// A token that is used, still live and used longer ago than the grace was presented again: its family is stolen.
	reuseSQL = `SELECT family::text FROM identity.token
		WHERE digest = $1 AND kind = 'refresh' AND used_at IS NOT NULL AND used_at + $2::float8 * interval '1 second' < now()
		  AND revoked_at IS NULL AND expires_at > now()`
	revokeFamily = `UPDATE identity.token SET revoked_at = now() WHERE family = $1 AND revoked_at IS NULL`
)

// insertPair writes the two rows in tx. aud is what the access token names.
func (m *Module) insertPair(ctx context.Context, tx pgx.Tx, g grant, aud []string) (pair, error) {
	ttl := m.accessTTL(ctx) // read once: the row and expires_in agree
	acc, accD, err := newToken(prefixAccess)
	if err != nil {
		return pair{}, err
	}
	ref, refD, err := newToken(prefixRefresh)
	if err != nil {
		return pair{}, err
	}
	if _, err = tx.Exec(ctx, insAccess, accD, g.family, g.actor, g.scopes, aud, g.authTime, g.amr, ttl.Seconds(), g.kind, g.via, g.client, g.grantID); err != nil {
		return pair{}, err
	}
	if _, err = tx.Exec(ctx, insRefresh, refD, g.family, g.actor, g.scopes, g.aud, g.authTime, g.amr, m.refreshIdle(ctx).Seconds(), m.refreshAbsolute(ctx).Seconds(),
		g.kind, g.via, g.client, g.grantID); err != nil {
		return pair{}, err
	}
	return pair{acc, ref, ttl, g.scopes}, nil
}

func (m *Module) audiences() []string { return []string{m.cfg.Resource, m.cfg.Resource + "/mcp"} }

// loginPair issues the first pair of a family: every scope the module has, both audiences, amr ("pwd" or "otp") as the way in.
func (m *Module) loginPair(ctx context.Context, actor, amr string) (p pair, err error) {
	fam, err := newUUID()
	if err != nil {
		return p, err
	}
	g := grant{family: fam, actor: actor, scopes: m.opt.scopes, aud: m.audiences(), amr: []string{amr}, kind: string(z0.KindPerson)}
	err = m.serializable(ctx, false, func(tx pgx.Tx) (e error) { p, e = m.insertPair(ctx, tx, g, g.aud); return e })
	return p, err
}

// newUUID is a UUID v4.
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

var errTarget = errors.New("identity: the resource is not an audience of the token")

// rotate turns a refresh token into a new pair of its family. It is ONE transaction that reads and writes: of several rotations of one token
// one wins, and one after a revoke of its family writes nothing. refused is "" for a rotation, "invalid_grant" or "invalid_target".
func (m *Module) rotate(ctx context.Context, refresh, resource string) (p pair, refused string, err error) {
	d := digestOf(refresh)
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		p, refused = pair{}, ""
		var g grant
		var at time.Time
		e := tx.QueryRow(ctx, rotateSQL, d).Scan(&g.family, &g.actor, &g.scopes, &g.aud, &at, &g.amr, &g.kind, &g.via, &g.client, &g.grantID)
		if e == nil {
			g.authTime = &at // a refresh is not a login: the instant and the methods of the parent stay
			aud := g.aud
			if resource != "" {
				if !slices.Contains(aud, resource) {
					return errTarget // rolls the use of the token back
				}
				aud = []string{resource}
			}
			p, e = m.insertPair(ctx, tx, g, aud)
			return e
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		refused = "invalid_grant"
		var fam string
		switch e = tx.QueryRow(ctx, reuseSQL, d, m.reuseGrace(ctx).Seconds()).Scan(&fam); {
		case e == nil: // the revoke commits although the answer is a refusal
			_, e = tx.Exec(ctx, revokeFamily, fam)
			return e
		case errors.Is(e, pgx.ErrNoRows):
			return nil
		}
		return e
	})
	if errors.Is(err, errTarget) {
		return pair{}, "invalid_target", nil
	}
	return p, refused, err
}

// oauthError answers as RFC 6749 §5.2 says.
func oauthError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, status, map[string]string{"error": code})
}

func unavailable(w http.ResponseWriter, err error) {
	slog.Error("identity: the token endpoint could not decide", "error", err)
	w.Header().Set("Retry-After", "5")
	oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable")
}

// form reads the application/x-www-form-urlencoded body of /token and /revoke (at most 16 KiB; the query is never read).
func form(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	if ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || ct != "application/x-www-form-urlencoded" {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return nil, false
	}
	return r.PostForm, true
}

// token is POST {Prefix}/token: grant_type=refresh_token&refresh_token=...[&resource=...].
func (m *Module) token(w http.ResponseWriter, r *http.Request) {
	f, ok := form(w, r)
	if !ok {
		return
	}
	if len(f["grant_type"]) != 1 || len(f["refresh_token"]) != 1 || len(f["resource"]) > 1 {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if f.Get("grant_type") != "refresh_token" {
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	rt := f.Get("refresh_token")
	if !shaped(rt, prefixRefresh) { // an access token or a key here is not a refresh token
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	p, refused, err := m.rotate(r.Context(), rt, f.Get("resource"))
	switch {
	case err != nil:
		unavailable(w, err)
	case refused != "":
		oauthError(w, http.StatusBadRequest, refused)
	default:
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, http.StatusOK, p.json())
	}
}

func (p pair) json() map[string]any {
	return map[string]any{"access_token": p.access, "token_type": "Bearer", "expires_in": int(p.expiresIn / time.Second),
		"refresh_token": p.refresh, "scope": strings.Join(p.scopes, " ")}
}

// revoke is POST {Prefix}/revoke: token=... It answers 200 for any token, known or not (RFC 7009 §2.2), and 503 when it could not write.
func (m *Module) revoke(w http.ResponseWriter, r *http.Request) {
	f, ok := form(w, r)
	if !ok {
		return
	}
	if len(f["token"]) != 1 {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if err := m.revokeToken(r.Context(), f.Get("token")); err != nil {
		unavailable(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// revokeToken revokes the family of an access or a refresh token, or deletes a key (a deleted key stays deleted: nothing restores it).
func (m *Module) revokeToken(ctx context.Context, token string) error {
	var q string
	switch {
	case shaped(token, prefixAccess), shaped(token, prefixRefresh):
		q = `UPDATE identity.token SET revoked_at = now()
			WHERE family = (SELECT family FROM identity.token WHERE digest = $1) AND revoked_at IS NULL`
	case shaped(token, prefixKey):
		q = softDeleteKeys + `id = (SELECT key_id FROM identity.key_digest WHERE digest = $1)`
	default:
		return nil
	}
	return m.serializable(ctx, false, func(tx pgx.Tx) error { _, e := tx.Exec(ctx, q, digestOf(token)); return e })
}

// revokeAllOf revokes every token of a user, access, refresh and keys, in tx: a password reset (the lost password may have been used).
func revokeAllOf(ctx context.Context, tx pgx.Tx, userID string) error {
	if _, err := tx.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE actor = $1 AND revoked_at IS NULL`, userID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, softDeleteKeys+`actor = $1`, userID)
	return err
}

// softDeleteKeys deletes live api_keys the way a z0 delete does (the key is its own deleter); the caller appends the condition.
const softDeleteKeys = `UPDATE api_keys SET deleted_at = now(), deleted_by = actor, updated_by = actor, updated_at = now(), version = version + 1
	WHERE deleted_at IS NULL AND `

// revokeOthers revokes the access and refresh tokens of a user's other sessions and keeps the keys and the caller's family (familyID):
// a password change.
func revokeOthers(ctx context.Context, tx pgx.Tx, userID, familyID string) error {
	_, err := tx.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE actor = $1 AND family <> $2 AND revoked_at IS NULL`, userID, familyID)
	return err
}

const (
	pruneBatch = 1000
	prunePause = 100 * time.Millisecond // between two full batches: a backlog of dead rows does not hold the database
)

// Prune deletes the tokens that have expired, found by their expiry (an index), and the keys that have expired, pruneBatch rows a
// statement with a short pause after a full one, and returns how many. It never deletes a live token: a token is live until its
// expires_at, a refresh token that was used stays until then so that its reuse is still seen, and a revoked token stays until its own
// expiry. Call it now and then (a cron, a timer): nothing runs it for you.
func (m *Module) Prune(ctx context.Context) (int64, error) {
	var total int64
	for _, q := range []string{
		`DELETE FROM identity.token WHERE digest IN (SELECT digest FROM identity.token WHERE expires_at <= now() LIMIT $1)`,
		`DELETE FROM api_keys WHERE id IN (SELECT id FROM api_keys WHERE expires_at < now() LIMIT $1)`,
	} {
		for {
			var n int64
			err := m.serializable(ctx, false, func(tx pgx.Tx) error {
				tag, e := tx.Exec(ctx, q, pruneBatch)
				n = tag.RowsAffected()
				return e
			})
			if err != nil {
				return total, err
			}
			total += n
			if n < pruneBatch {
				break
			}
			select {
			case <-ctx.Done():
				return total, ctx.Err()
			case <-time.After(prunePause):
			}
		}
	}
	return total, nil
}
