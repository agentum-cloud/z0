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
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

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
	public                     bool     // the client has no secret: its tokens live shorter
	narrowed                   []string // a refresh that asked for fewer scopes: the access token carries these, the new refresh token keeps scopes (RFC 6749 6)
}

// pair is an access and a refresh token, as the client gets them.
type pair struct {
	access, refresh string
	expiresIn       time.Duration
	scopes          []string
}

// The two issuing statements insert only for a user who can act (canActSQL): the answer with no row is errCannotAct (see issued).
var (
	// created_at is the instant of the request (z0.At, $13 and $14): the one clock of the marks, so a login right after a mark is above it whatever
	// the database's clock says; expiry stays on now().
	insAccess = `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, grant_id, created_at)
		SELECT $1, gen_random_uuid(), 'access', $2, $3, $4, $5, COALESCE($6::timestamptz, now()), $7, now() + $8::float8 * interval '1 second',
		  $9, NULLIF($10::text, ''), NULLIF($11::text, ''), NULLIF($12::text, '')::uuid, $13 WHERE ` + canActSQL("$3")
	// The refresh token ends at the idle limit, or, at the latest, absolute after the login (auth_time is copied by every refresh).
	insRefresh = `INSERT INTO identity.token (digest, id, kind, family, actor, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, grant_id, created_at)
		SELECT $1, gen_random_uuid(), 'refresh', $2, $3, $4, $5, COALESCE($6::timestamptz, now()), $7,
		  LEAST(now() + $8::float8 * interval '1 second', COALESCE($6::timestamptz, now()) + $9::float8 * interval '1 second'),
		  $10, NULLIF($11::text, ''), NULLIF($12::text, ''), NULLIF($13::text, '')::uuid, $14 WHERE ` + canActSQL("$3")
)

var (
	// The rotation: ONE statement, so that of two that read the same token one writes. It also needs the family alive, the user active and the
	// parent made after the last mark of the user (cutS): a refresh whose parent is cut is refused, so a family never outlives a mark.
	rotateSQL = `UPDATE identity.token t SET used_at = now()
		WHERE t.digest = $1 AND t.kind = 'refresh' AND t.used_at IS NULL AND t.revoked_at IS NULL AND t.expires_at > now()
		  AND t.client_id IS NOT DISTINCT FROM NULLIF($2::text, '')
		  AND EXISTS (SELECT 1 FROM users u WHERE u.id = t.actor AND u.disabled_at IS NULL AND u.deleted_at IS NULL)
		  AND t.created_at > ` + cutS("t.actor") + `
		RETURNING t.family::text, t.actor::text, t.scopes, t.audience, t.auth_time, t.amr,
		  t.principal_kind, coalesce(t.via, ''), coalesce(t.client_id, ''), coalesce(t.grant_id::text, '')`
	// A token that is used and still live was presented again: its family is stolen, or a client raced itself (RFC 9700 4.14.2, ASVS 5.0
	// V10.4.5). $2 is the grace in seconds, NULL for none: only an authenticated confidential client has one (a request may be a lost answer
	// it retries), and where there is none there is no time comparison at all, so a reuse in the same instant revokes too.
	reuseSQL = `SELECT family::text FROM identity.token
		WHERE digest = $1 AND kind = 'refresh' AND used_at IS NOT NULL AND ($2::float8 IS NULL OR used_at + $2::float8 * interval '1 second' < now())
		  AND revoked_at IS NULL AND expires_at > now() AND client_id IS NOT DISTINCT FROM NULLIF($3::text, '')`
	revokeFamily = `UPDATE identity.token SET revoked_at = now() WHERE family = $1 AND revoked_at IS NULL`
)

// offlineConsented says the grant of a client's tokens holds offline_access: the ONE condition of a refresh token for a client. A grant holds it
// only (a) when a consent page that named it (the words "stay connected", with the refresh lifetimes) was approved, or (b) for a client the
// operator marked trusted, whose grant is written with no page (OpenID Connect Core 11: "unless other conditions for processing the request
// permitting offline access to the requested resources are in place"). In both the policy was asked with the scope (mayConsent), so a row may
// refuse it. A request that asks for no scope gets every scope the client may have, offline_access included, and is not an OpenID request
// (no openid); prompt=consent shows the page again for every client.
func offlineConsented(g grant) bool { return slices.Contains(g.scopes, "offline_access") }

// insertPair writes the two rows in tx. aud is what the access token names.
func (m *Module) insertPair(ctx context.Context, tx pgx.Tx, g grant, aud []string) (pair, error) {
	ttl := m.capped(ctx, m.accessTTL(ctx), g.public, m.life.publicAccess) // read once: the row and expires_in agree
	acc, accD := newToken(prefixAccess)
	accScopes := g.scopes
	if g.narrowed != nil {
		accScopes = g.narrowed
	}
	if err := wrote(tx.Exec(ctx, insAccess, accD, g.family, g.actor, accScopes, aud, g.authTime, g.amr, ttl.Seconds(), g.kind, g.via, g.client, g.grantID, z0.At(ctx))); err != nil {
		return pair{}, err
	}
	// A client's token comes with a refresh token only when the grant holds offline_access (RFC 9700 4.14.2, OIDC Core 11); a login's always does.
	if g.client != "" && !offlineConsented(g) {
		return pair{acc, "", ttl, accScopes}, nil
	}
	ref, refD := newToken(prefixRefresh)
	idle, abs := m.capped(ctx, m.refreshIdle(ctx), g.public, m.life.publicIdle), m.capped(ctx, m.refreshAbsolute(ctx), g.public, m.life.publicAbsolute)
	if err := wrote(tx.Exec(ctx, insRefresh, refD, g.family, g.actor, g.scopes, g.aud, g.authTime, g.amr, idle.Seconds(), abs.Seconds(),
		g.kind, g.via, g.client, g.grantID, z0.At(ctx))); err != nil {
		return pair{}, err
	}
	return pair{acc, ref, ttl, accScopes}, nil
}

func (m *Module) audiences() []string { return []string{m.cfg.Resource, m.cfg.Resource + "/mcp"} }

// loginPair issues the first pair of a family: every scope the module has, both audiences, amr ("pwd" or "email") as the way in. amr is a
// first factor: for a user with a second one it issues nothing and returns [pendingLogin]; for a user with none whom the rows of session
// refuse and would let in with one, it issues nothing and returns [enrolRequired] (the password), [errPasswordLogin] (any other first
// factor) or [errNoMFA] (no key encryption key).
func (m *Module) loginPair(ctx context.Context, actor, amr string) (p pair, err error) {
	write := m.pairWriter(newUUID(), &p)
	var challenge, enrol string
	ttl := m.acct.pendingTTL.Get(ctx) // once: the row and the answer say the same
	err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) (e error) {
		p = pair{}
		challenge, enrol, e = m.issueLogin(dtx, actor, []string{amr}, ttl, write)
		return e
	})
	switch {
	case err == nil && challenge != "":
		err = pendingLogin{challenge, ttl}
	case err == nil && enrol != "":
		err = enrolRequired{enrol, ttl}
	}
	return p, err
}

// issueLogin is the one body of every login that issues from a first factor, in the transaction that issues: the second step is asked first
// (a challenge, and nothing is written), then write makes the session or the tokens (it asks the rows of session first), and a refusal of
// the rows that a factor would lift is answered with the enrolment's challenge (enrolStep, whose other errors it returns).
func (m *Module) issueLogin(dtx z0.Tx, user string, amr []string, ttl time.Duration, write func(z0.Tx, string, []string) error) (challenge, enrol string, err error) {
	if challenge, err = m.pendingStep(dtx.Context(), dtx.SQL(), user, amr, ttl); err != nil || challenge != "" {
		return challenge, "", err
	}
	if err = write(dtx, user, amr); errors.Is(err, errSessionRefused) {
		enrol, err = m.enrolStep(dtx.Context(), dtx.SQL(), user, amr, err, ttl)
	}
	return "", enrol, err
}

// pairWriter is the write of a login that issues a pair of tokens of the family fam: the rows of session are asked first, then insertPair
// stores the pair in *p, with every scope the module has and both audiences, then the record of the session is made (id = fam).
//
// Law: Session.record_only_by_issue
func (m *Module) pairWriter(fam string, p *pair) func(dtx z0.Tx, actor string, amr []string) error {
	return func(dtx z0.Tx, actor string, amr []string) (e error) {
		ctx, tx := dtx.Context(), dtx.SQL()
		if e = m.askSession(ctx, tx, personAsk(actor, amr)); e != nil {
			return e
		}
		g := grant{family: fam, actor: actor, scopes: m.opt.scopes, aud: m.audiences(), amr: amr, kind: string(z0.KindPerson)}
		if *p, e = m.insertPair(ctx, tx, g, g.aud); e != nil {
			return e
		}
		return recordSession(dtx, fam, actor, sessionLogin)
	}
}

// recordSession makes the record of the session of the family fam, in the transaction that issued its tokens (the trigger of the table reads
// them). The module's own row lets it (z0.Handler.Needs), and the Hook of Session refuses any other maker.
func recordSession(dtx z0.Tx, fam, user, kind string) error {
	//z0vet:clock the session record's auth_time: the request's instant, the one clock of the marks; the now() comparisons are of identity.token's auth_time
	_, err := dtx.Create("session", map[string]any{"id": fam, "user_id": user, "kind": kind, "auth_time": z0.At(dtx.Context()).UTC().Format(time.RFC3339Nano)})
	return err
}

// newUUID is a UUID v4.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (Go 1.24)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

var (
	errUndecided = errors.New("identity: no row of session decided the refresh") // rolls the use of the token back: nothing is revoked
	errTarget    = errors.New("identity: the resource is not an audience of the token")
	errScope     = errors.New("identity: the scope is not one the token has")
)

// rotate turns a refresh token into a new pair of its family. It is ONE transaction that reads and writes: of several rotations of one token
// one wins, and one after a revoke of its family writes nothing. refused is "" for a rotation, "invalid_grant" or "invalid_target". graced is
// whether the presenter authenticated as a confidential client: only then the reuse grace applies; for a public client and a login's family
// (nobody was authenticated) a used token presented again ends its family at once, a race of two refreshes included (the one that loses
// runs again after the 40001, finds the token used and revokes).
func (m *Module) rotate(ctx context.Context, refresh, resource, clientID string, narrow []string, graced bool) (p pair, refused string, err error) {
	d := digestOf(refresh)
	var grace *float64 // seconds; nil: none
	if s := m.reuseGrace(ctx).Seconds(); graced && s > 0 {
		grace = &s
	}
	var reused string // the family a spent token's second use ended
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		p, refused, reused = pair{}, "", ""
		var g grant
		var at time.Time
		e := tx.QueryRow(ctx, rotateSQL, d, clientID).Scan(&g.family, &g.actor, &g.scopes, &g.aud, &at, &g.amr, &g.kind, &g.via, &g.client, &g.grantID)
		if e == nil {
			g.authTime = &at // a refresh is not a login: the instant and the methods of the parent stay
			if g.grantID != "" {
				// A client's family is judged again, in THIS transaction, by what the client and the grant are now: the ceiling that was
				// lowered, a scope the client or the grant lost, a client or a grant that is gone. Nothing of the first issue is trusted.
				_, live, e := m.reconsider(ctx, tx, &g)
				if e != nil {
					return e
				}
				if !live { // the family is dead: it is revoked, and the answer is a refusal that commits
					refused = "invalid_grant"
					_, e = tx.Exec(ctx, revokeFamily, g.family)
					return e
				}
			}
			// A refresh is an issue and is asked again, with the login's own age and methods (never rewritten): a session made before a row
			// that requires more is cut here, within one access TTL. A refusal ends the family and commits; "no row decided" ends nothing.
			if e = m.askSession(ctx, tx, sessionAsk{actor: g.actor, user: g.actor, client: g.client, kind: z0.ParseKind(g.kind), amr: g.amr, authTime: g.authTime}); e != nil {
				switch {
				case errors.Is(e, z0.ErrUndetermined):
					return errUndecided
				case errors.Is(e, errSessionRefused):
					refused = "invalid_grant"
					_, e = tx.Exec(ctx, revokeFamily, g.family)
				}
				return e
			}
			if len(narrow) > 0 { // RFC 6749 6: a scope may only narrow what the token has
				if slices.ContainsFunc(narrow, func(sc string) bool { return !slices.Contains(g.scopes, sc) }) {
					return errScope // rolls the use of the token back
				}
				g.narrowed = slices.Clone(narrow)
			}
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
		switch e = tx.QueryRow(ctx, reuseSQL, d, grace, clientID).Scan(&fam); {
		case e == nil: // the revoke commits although the answer is a refusal
			reused = fam
			_, e = tx.Exec(ctx, revokeFamily, fam)
			return e
		case errors.Is(e, pgx.ErrNoRows):
			return nil
		}
		return e
	})
	if err == nil && reused != "" {
		slog.Warn("identity: a spent refresh token was presented again: its family is ended", "event", "refresh_reuse", "family", reused, "client_id", clientID)
	}
	if errors.Is(err, errUndecided) {
		return pair{}, "invalid_grant", nil
	}
	if errors.Is(err, errTarget) {
		return pair{}, "invalid_target", nil
	}
	if errors.Is(err, errScope) {
		return pair{}, "invalid_scope", nil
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
	w.Header().Set("Retry-After", "5") // a database that could not answer: no setting knows when it will, so a short fixed wait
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

func (p pair) json() map[string]any {
	out := map[string]any{"access_token": p.access, "token_type": "Bearer", "expires_in": int(p.expiresIn / time.Second), "scope": strings.Join(p.scopes, " ")}
	if p.refresh != "" {
		out["refresh_token"] = p.refresh
	}
	return out
}

// revoke is POST /revoke (and POST {Prefix}/revoke, the same handler), RFC 7009. A client authenticates as at /token (the same code and the
// same throttle of failures); a request that names no client is the holder of a login's token. It answers 200 for a token that is not one
// (§2.2), 400 invalid_request without a token, 400 unauthorized_client for a token issued to another party than the one that asks (§2.1: the
// request is refused and the token stays as it is), and 503 when it could not write. A client's requests that END NOTHING are counted by
// (client, address) in identity.revoke.rate (§5; a request that revokes a token is never refused for throttling, as a correct secret is accepted
// at /token whatever the counters say, so junk in the name of a public client cannot stop its real revoke); the failures of client authentication
// are counted by the throttle of /token. A request that names no client and ends nothing is counted by the address alone, in the bucket it
// shares with /token (identity.token.address_rate); a logout ends something, so a stranger's requests never stop it.
func (m *Module) revoke(w http.ResponseWriter, r *http.Request) {
	f, ok := form(w, r)
	if !ok || !checkForm(w, f, revokeForm) {
		return
	}
	if len(f["token"]) != 1 || f.Get("token") == "" || len(f["token_type_hint"]) > 1 { // an empty parameter counts as omitted (RFC 6749 3.2)
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	clientID := ""
	if m.provider() { // without the provider there are no clients: a client_id in the form is not read
		c, ok := m.authenticate(w, r, f, "revoke")
		if !ok {
			return
		}
		if c != nil {
			clientID = c.id
		}
	}
	ctx := r.Context()
	ended, err := m.revokeToken(ctx, f.Get("token"), clientID)
	if err != nil && !errors.Is(err, errNotTheirs) {
		unavailable(w, err)
		return
	}
	if !ended && !m.countNothing(w, r, clientID) { // only a request that ended nothing is counted: one that revokes is never refused (a public client's id is public)
		return
	}
	if err != nil {
		oauthError(w, http.StatusBadRequest, "unauthorized_client")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{})
}

// countNothing counts a request that ended and issued nothing: of a client by (client, address) in identity.revoke.rate (POST /revoke only;
// a client's failures at /token are counted where it authenticates), of no client by the address in identity.token.address_rate, one bucket
// for /revoke and /token. It answers 429 over the limit, 503 when it cannot count, and returns false then.
func (m *Module) countNothing(w http.ResponseWriter, r *http.Request, clientID string) bool {
	ctx := r.Context()
	window := m.thrSet.window.Get(ctx)
	k := keyed{keyOf("noclient", m.addr(r)), rule{int(m.thrSet.addressRate.Get(ctx)), window}}
	if clientID != "" {
		k = keyed{keyOf("revoke", "client", clientID, m.addr(r)), rule{int(m.thrSet.revokeRate.Get(ctx)), window}}
	}
	switch ok, retry, err := m.thr.pass(ctx, k); {
	case err != nil:
		unavailable(w, err)
	case !ok:
		w.Header().Set("Retry-After", retryAfter(retry))
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable")
	default:
		return true
	}
	return false
}

// errNotTheirs is a token that exists and was issued to another party than the one that asks to revoke it (RFC 7009 2.1).
var errNotTheirs = errors.New("identity: the token was issued to another client")

// revokeToken revokes a token of the client clientID ("" is a login's), or deletes a key (a deleted key stays deleted: nothing restores it).
// The prefix says what the token is; a hint is not read. A refresh token ends its family (its other refresh tokens and every access token
// made from them); an access token of a client ends that token only (the client asked to be rid of it; ending the grant is the person's
// act, in the connected applications), and one of a login ends its family (a logout). A token that is none, or unknown, changes nothing
// and is answered as any other. A token or a key that exists and is not the asker's (another client's, a login's asked by a client, a
// client's asked by a login, a key asked by a client) changes nothing and is errNotTheirs: the token is 256 bits and only an
// authenticated client or the holder of a login can ask, so the answer tells a guesser nothing it can use.
func (m *Module) revokeToken(ctx context.Context, token, clientID string) (ended bool, err error) {
	var digest any = digestOf(token)
	var find, then string // find reads (owner, what to end); then ends it
	switch {
	case shaped(token, prefixRefresh), shaped(token, prefixAccess):
		find = `SELECT client_id, kind = 'access' AND client_id IS NOT NULL, family::text FROM identity.token WHERE digest = $1`
		then = `UPDATE identity.token SET revoked_at = now() WHERE revoked_at IS NULL AND family = $1::uuid`
	case shaped(token, prefixKey):
		return m.revokeKey(ctx, token, clientID)
	default:
		return false, nil
	}
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		ended = false
		var owner *string
		var one bool
		var what string
		switch err := tx.QueryRow(ctx, find, digest).Scan(&owner, &one, &what); {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return err
		}
		if (owner == nil) != (clientID == "") || (owner != nil && *owner != clientID) {
			return errNotTheirs
		}
		var tag pgconn.CommandTag
		var err error
		if one {
			tag, err = tx.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE digest = $1 AND revoked_at IS NULL`, digest)
		} else {
			tag, err = tx.Exec(ctx, then, what)
		}
		ended = tag.RowsAffected() > 0
		return err
	})
	return ended, err
}

// revokeKey deletes the key a holder presents (RFC 7009), as the module (z0.Do: the Hook, the app's row for $request.handler = identity, the
// outbox row), and says whether it was live. A key that is deleted already changes nothing; a client's request for a key is errNotTheirs. A row of
// the app that refuses the delete is an error, and the key stays live.
func (m *Module) revokeKey(ctx context.Context, token, clientID string) (ended bool, err error) {
	err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		ended = false
		var id string
		var live bool
		// a deleted key is found too (it is ended already: nothing changes); a pending key has no digest and is never found
		switch e := tx.SQL().QueryRow(tx.Context(), `SELECT id::text, deleted_at IS NULL FROM api_keys WHERE digest = $1`, z0.DigestOf(token)).Scan(&id, &live); {
		case errors.Is(e, pgx.ErrNoRows):
			return nil
		case e != nil:
			return e
		}
		if clientID != "" {
			return errNotTheirs
		}
		if !live {
			return nil
		}
		if _, e := tx.Delete("api_key", id); e != nil {
			return e
		}
		ended = true
		return nil
	})
	return ended, err
}

// keysPerDo is how many keys one Do of the module ends: z0 caps the writes of a Do (a thousand, the writes of the Hooks included).
const keysPerDo = 500

// endLiveRows deletes, as the module (tx: the Hook, the app's row, one outbox row each), the live rows of table (api_keys of the resource api_key, or
// oauth_grants of oauth_grant) that cond picks (a condition on it with the args as $1...), at most keysPerDo, and says whether more were left. The
// first refusal of a row is the error and nothing is deleted.
func endLiveRows(tx z0.Tx, table, resource, cond string, args ...any) (n int64, more bool, err error) {
	rows, err := tx.SQL().Query(tx.Context(), `SELECT id::text FROM `+table+` WHERE deleted_at IS NULL AND `+cond+` ORDER BY id LIMIT `+strconv.Itoa(keysPerDo+1), args...)
	if err != nil {
		return 0, false, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, false, err
	}
	if more = len(ids) > keysPerDo; more {
		ids = ids[:keysPerDo]
	}
	for _, id := range ids {
		if _, err := tx.Delete(resource, id); err != nil {
			return 0, false, err
		}
	}
	return int64(len(ids)), more, nil
}

// revokeTokensOf revokes every access and refresh token of a user, in tx: a password reset (the lost password may have been used). The pending rows
// of the user (a second step, an enrolment) are tokens of the actor and go with them. The keys are not here: the patch of the user that stamps
// credentials_changed_at, in the same transaction, stops every key made before it at the commit, whatever their number, and [Module.endLeftKeys]
// deletes them after it.
func revokeTokensOf(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE actor = $1 AND revoked_at IS NULL`, userID)
	return err
}

// endLeftKeys deletes, after the commit of a reset (or of the proof of an address that had a password), the live keys of the user, keysPerDo a Do, as
// the module through the engine (the Hook, the app's row for the module, one outbox row each). The keys stopped authenticating at that commit
// (credentials_changed_at), so this only deletes them: it runs on a context that outlives the request (its values kept, its cancellation not)
// with a deadline, and a failure (a row of the app that refuses the delete, a crash, the deadline) is logged at error level with the user and the
// count of live keys left, never answered: the reset has committed. What is left is ended by the next hourly prune.
func (m *Module) endLeftKeys(ctx context.Context, userID string) {
	ctx = context.WithoutCancel(ctx)
	// the keys, and, for a provider, the grants (a grant older than the stamp is refused at its use already, and a connected-applications list
	// would still show it)
	tables := [][3]string{{"api_keys", "api_key", `actor_id = $1 AND created_at <= ` + cutK("$1::uuid")}, {"login_identities", "login_identity", `user_id = $1 AND created_at <= ` + cutK("$1::uuid")}}
	if m.provider() {
		tables = append(tables, [3]string{"oauth_grants", "oauth_grant", `actor_id = $1 AND revoked_at IS NULL AND updated_at <= ` + cutK("$1::uuid")})
	}
	if live, err := m.liveKeys(ctx, userID); err == nil && live == 0 {
		return
	}
	deadline := m.leftKeys
	if deadline <= 0 {
		deadline = 30 * time.Second
	}
	dctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	var err error
	for _, t := range tables { // a table that fails does not hold the next one back: each failure is joined and logged below
		for more := true; more; {
			e := z0.Do(dctx, z0.AsHandler(m.self), func(tx z0.Tx) (e error) { _, more, e = endLiveRows(tx, t[0], t[1], t[2], userID); return e }) // the request's budget: a client waits (the prune's minute is for Prune alone)
			if e != nil {
				err = errors.Join(err, e)
				break
			}
		}
	}
	if err == nil {
		return
	}
	cctx, stop := context.WithTimeout(ctx, 5*time.Second) // counted on a context of its own: the deadline may be what failed
	defer stop()
	left, e := m.liveKeys(cctx, userID)
	if e != nil {
		left = -1
	}
	slog.Error("identity: keys of a user whose credentials changed are not deleted yet: they do not authenticate and the next hourly prune deletes them", "user", userID, "left", left, "error", err)
}

// liveKeys counts the live keys of a user and, for a provider, the live grants: two plain SELECTs, so z0vet sees each statement.
func (m *Module) liveKeys(ctx context.Context, userID string) (n int64, err error) {
	if m.provider() {
		err = m.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM api_keys WHERE actor_id = $1 AND deleted_at IS NULL) + (SELECT count(*) FROM oauth_grants WHERE actor_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL)
			+ (SELECT count(*) FROM login_identities WHERE user_id = $1::uuid AND deleted_at IS NULL)`, userID).Scan(&n)
		return n, err
	}
	err = m.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM api_keys WHERE actor_id = $1 AND deleted_at IS NULL) + (SELECT count(*) FROM login_identities WHERE user_id = $1::uuid AND deleted_at IS NULL)`, userID).Scan(&n)
	return n, err
}

// revokeOthers revokes the access and refresh tokens of a user's other sessions and keeps the caller's family (familyID): a password change (which
// stamps credentials_changed_at, so the keys, consents and links of before end by their own cut). The tokens of the applications are not touched
// here (end_other_sessions leaves the applications alone): a password change adds [revokeClientTokens] in its own transaction. The pending rows of the user (a second step, an enrolment) are other
// families and go too: a password change ends the challenges made with the old password (SET2 S07). It answers how many live sessions it ended:
// the login families (access, refresh, browser) with a token that was live after the last mark, the pending rows not counted.
func revokeOthers(ctx context.Context, tx pgx.Tx, userID, familyID string) (ended int, err error) {
	err = tx.QueryRow(ctx, `WITH r AS (UPDATE identity.token SET revoked_at = now() WHERE actor = $1 AND family::text <> $2 AND client_id IS NULL AND revoked_at IS NULL
		RETURNING family, kind, client_id, expires_at, created_at)
		SELECT count(DISTINCT family) FROM r WHERE client_id IS NULL AND kind IN ('access', 'refresh', 'browser') AND expires_at > now() AND created_at > `+cutS("$1::uuid"),
		userID, familyID).Scan(&ended)
	return ended, err
}

// revokeClientTokens revokes, in tx, every live token an application holds for a user (client_id set): a password change ends the consents, and the
// cut must hold at the commit, not after it, so the tokens do not wait for the deletes of [Module.endLeftKeys] (the grant delete and its trigger
// grant_ended only tidy what this already ended).
func revokeClientTokens(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `UPDATE identity.token SET revoked_at = now() WHERE actor = $1 AND client_id IS NOT NULL AND revoked_at IS NULL`, userID)
	return err
}

const (
	pruneBatch = 1000
	prunePause = 100 * time.Millisecond // between two full batches: a backlog of dead rows does not hold the database
	// pruneBudget is how long a batch of the prune that PostgreSQL could not serialize is run again (the prune's own runs only: [Module.endLeftKeys] runs inside
	// a request and keeps the request's budget): the module's startupBudget, as the rewrap has it. A request's write has two seconds (the client waits);
	// The prune has no client, and one batch (a thousand rows, or clients with the grants of each, up to the cap of a Do) alone may run longer than that
	// on a loaded database: a try that has outlasted the budget is never run again, so a conflict with any other writer would end the whole prune.
	pruneBudget = startupBudget
)

// prune is the module's job, the Plugin.Prune of the app's hourly loop (core calls it on every instance, with the context of the app): it deletes
// the tokens that have expired, found by their expiry (an index), the authorization requests that have expired (consumed or not), the digests of the proofs of a door that have ended, and deletes the keys that have expired or that a change of their owner's credentials left, the session records whose family has lapsed (so a user's delete never meets more of
// them than one Do holds), and the registered clients nobody uses (as the module, through the engine, see pruneKeys and
// pruneClients; the rows stay, soft-deleted), pruneBatch rows a statement with a short pause after a full one, and returns how many; the
// windows are the settings of the module, and the scheduled rotation of the signing keys runs after it (rotateDue). It never deletes a live token: a token is live until its
// expires_at, a refresh token that was used stays until then so that its reuse is still seen, and a revoked token stays until its own
// expiry. A provider's registered clients go through the engine, as the module
// (z0.Do, one outbox row each, the app's row for $request.handler = identity): a row of the app that refuses the delete makes prune return the
// error with the clients left, and the next hour tries again. The steps are independent: each runs whatever an earlier one returned (a row of the app
// that refuses the delete of one expired key must not stop the scheduled rotation, hour after hour), and the error is the join of the steps' own, each
// naming its step.
func (m *Module) prune(ctx context.Context) (total int64, err error) {
	step := func(name string, f func() (int64, error)) {
		n, e := f()
		total += n
		if e != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", name, e))
		}
	}
	for _, s := range []struct{ name, query string }{
		{"tokens", `DELETE FROM identity.token WHERE digest IN (SELECT digest FROM identity.token WHERE expires_at <= now() LIMIT $1)`},
		{"authorization requests", `DELETE FROM identity.auth_request WHERE digest IN (SELECT digest FROM identity.auth_request WHERE expires_at <= now() LIMIT $1)`},
		// a proof of a door whose end has passed is refused by its own end: its digest is no more needed
		{"proofs", `DELETE FROM identity.proof_used WHERE digest IN (SELECT digest FROM identity.proof_used WHERE expires_at <= now() LIMIT $1)`},
		// a client metadata document past its use stays while a grant or a live token stands on it: its redirect addresses are what a document that
		// returns is compared with
		{"client metadata documents", deadDocuments},
		// who registered a client that is gone
		{"registrations", `DELETE FROM identity.registration WHERE client_id IN (SELECT r.client_id FROM identity.registration r WHERE NOT EXISTS
			(SELECT 1 FROM public.oauth_clients c WHERE c.client_id = r.client_id AND c.deleted_at IS NULL) LIMIT $1)`},
	} {
		step(s.name, func() (int64, error) { return m.pruneRows(ctx, s.query) })
	}
	step("keys", func() (int64, error) { return m.pruneKeys(ctx) })
	step("links", func() (int64, error) { return m.pruneLinks(ctx) })
	step("sessions", func() (int64, error) { return m.pruneLive(ctx, "sessions", "session", sessionsToPrune) })
	if m.provider() {
		step("grants", func() (int64, error) { return m.pruneLive(ctx, "oauth_grants", "oauth_grant", grantsToPrune) })
	}
	step("clients", func() (int64, error) { return m.pruneClients(ctx) })
	step("scheduled rotation", func() (int64, error) { return 0, m.rotateDue(ctx) })
	return total, err
}

// pruneRows runs the delete q ($1 is pruneBatch) in transactions of its own until a batch is not full, with the pause after a full one, and returns how many
// rows went.
func (m *Module) pruneRows(ctx context.Context, q string) (int64, error) {
	var total int64
	for {
		var n int64
		err := m.serializableWithin(ctx, pruneBudget, false, func(tx pgx.Tx) error {
			tag, e := tx.Exec(ctx, q, pruneBatch)
			n = tag.RowsAffected()
			return e
		})
		if err != nil {
			return total, err
		}
		total += n
		if n < pruneBatch {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(prunePause):
		}
	}
}

// keysToPrune picks the live keys the prune deletes: a key that has expired, and a key made before the last change of its owner's credentials (the
// verifier refuses it already, at the stamp itself too; a reset that had more keys than one Do ends leaves such keys).
var keysToPrune = `(expires_at < now() OR created_at <= ` + cutK("api_keys.actor_id") + `)`

// pruneKeys deletes, as the module (z0.Do, keysPerDo a Do with the pause of the other statements after a full one, the Hook, the app's row for
// $request.handler = identity, one outbox row each), the keys that have expired and the keys a credential change left (made before the
// owner's credentials_changed_at), and returns how many. The delete is a soft delete, as any delete of the engine. A row that refuses it is an
// error and the keys stay. It needs a ctx that is one of an app ([z0.App.Context]) only when such a key exists.
func (m *Module) pruneKeys(ctx context.Context) (int64, error) {
	return m.pruneLive(ctx, "api_keys", "api_key", keysToPrune)
}

// linksToPrune picks the live links the prune deletes: one made before the last change of its user's credentials or factor reset (selLinked refuses it
// already: a crash or a deadline between the commit of a change and [Module.endLeftKeys] leaves such a link, which would hold its pair, a 409 to
// any account that links it, until its person deleted it).
var linksToPrune = `created_at <= ` + cutK("login_identities.user_id")

// grantsToPrune picks the live grants the prune deletes: one at or below the last change of its person's credentials or factor reset (it is dead for
// every reader already, as a key is; the deletes after the commit of the change that failed or were cut short left it).
var grantsToPrune = `revoked_at IS NULL AND updated_at <= ` + cutK("oauth_grants.actor_id")

// sessionsToPrune picks the live session records Prune deletes: one whose family has lapsed (expires_at is the longest of its tokens, raised by each refresh
// (the trigger identity.session_extend) and lowered to the instant the last live one was revoked). A record is never deleted otherwise, and the cascade of a user's delete ends at most the writes one Do
// holds (writesPerDo): without this a user with more logins than that could never be deleted.
const sessionsToPrune = `expires_at <= now()`

// writesPerDo is the cap of the writes one Do holds (z0 caps them at a thousand, the writes of the Hooks and of a cascade included).
const writesPerDo = 1000

// pruneLinks is pruneKeys for the links a credential change left.
func (m *Module) pruneLinks(ctx context.Context) (int64, error) {
	return m.pruneLive(ctx, "login_identities", "login_identity", linksToPrune)
}

// pruneLive deletes, as the module (see pruneKeys), the live rows of table (of the resource) that cond picks, and returns how many.
func (m *Module) pruneLive(ctx context.Context, table, resource, cond string) (int64, error) {
	var live bool
	if err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE deleted_at IS NULL AND `+cond+`)`).Scan(&live); err != nil || !live {
		return 0, err
	}
	var total int64
	for {
		var n int64
		var more bool
		err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) (e error) { n, more, e = endLiveRows(tx, table, resource, cond); return e }, z0.RetryFor(pruneBudget))
		if err != nil {
			return total, err
		}
		total += n
		if !more {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(prunePause):
		}
	}
}

// pruneClientsBatch is how many clients one Do of pruneClients deletes: z0 caps the writes of one Do (a thousand, the writes of the Hooks included).
const pruneClientsBatch = 500

// pruneClients deletes, as the module (z0.AsHandler: the Hook, the row of the app for $request.handler = identity, the outbox row of each delete),
// the registered clients nobody holds a consent for, after the time the setting gives, pruneClientsBatch a Do with the pause of the other
// statements after a full one, and returns how many. The delete is a soft delete, as any delete of the engine (the row stays as the record of who the
// client was) and the trigger revokes what tokens are left. A refusal of the rows is an error, logged by z0, and the clients stay. A provider's prune
// needs a ctx that is one of an app ([App.Context]); a module that is no provider has no clients to delete.
func (m *Module) pruneClients(ctx context.Context) (int64, error) {
	if !m.provider() {
		return 0, nil // the clients are the provider's: a module without an issuer has none, and its prune needs no app's context
	}
	var total int64
	unused := m.reg.dcrUnused.Get(ctx).Seconds()
	for {
		var n int
		var more bool
		err := z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
			n = 0 // the function runs again after a serialization failure: the count is of the run that commits
			// The Hook of a client's delete ends every grant of it that is not deleted, a revoked one included (a release before the engine ended
			// them left such grants), and those writes count against the cap of the Do: take clients while their deletes and grants fit.
			rows, err := tx.SQL().Query(tx.Context(), `SELECT c.id::text, (SELECT count(*) FROM public.oauth_grants g WHERE g.client_id = c.client_id AND g.deleted_at IS NULL)
				FROM public.oauth_clients c WHERE c.source = 'dynamic' AND c.deleted_at IS NULL
				AND c.created_at < now() - make_interval(secs => $2)
				AND NOT EXISTS (SELECT 1 FROM public.oauth_grants g WHERE g.client_id = c.client_id AND g.revoked_at IS NULL AND g.deleted_at IS NULL) ORDER BY c.created_at LIMIT $1`,
				pruneClientsBatch, unused)
			if err != nil {
				return err
			}
			type candidate struct {
				id     string
				grants int
			}
			cands, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (c candidate, err error) { return c, r.Scan(&c.id, &c.grants) })
			if err != nil {
				return err
			}
			more = len(cands) == pruneClientsBatch
			writes := 0
			for _, c := range cands {
				if writes += 1 + c.grants; writes > writesPerDo && n > 0 { // the first client always goes: one that alone is over the cap fails, loudly (409 referenced)
					more = true
					break
				}
				if _, err := tx.Delete("oauth_client", c.id); err != nil {
					return err
				}
				n++
			}
			return nil
		}, z0.RetryFor(pruneBudget))
		if err != nil {
			return total, err
		}
		total += int64(n)
		if !more {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(prunePause):
		}
	}
}
