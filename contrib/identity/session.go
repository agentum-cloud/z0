// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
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
	"github.com/agentum-cloud/z0/internal/platform"
)

// A grant is what a pair of tokens carries; the refresh token carries all of it, the access token may name fewer audiences.
type grant struct {
	family, actor string
	scopes, aud   []string
	amr           []string
	authTime      *time.Time // nil: now, a login
	// who the tokens are for: kind is "person" for a login; via, client and grantID are "" when none (the row stores NULL)
	kind, via, client, grantID string
	// the parents the rows name besides the user: a login's session record (session, its family), a client's row (clientRow, "" for a client of a
	// metadata document, which has none)
	session, clientRow string
	sid                string   // a client's family made from a code: the session record of the browser session of the code ("" none)
	public             bool     // the client has no secret: its tokens live shorter
	narrowed           []string // a client's refresh that asked for fewer scopes: the access token carries these, the new refresh token keeps scopes (RFC 6749 6)
}

// pair is an access and a refresh token, as the client gets them; a refresh of a client's family that holds openid also knows its ID token (id,
// signed after the commit) and the family it ends when that cannot be signed.
type pair struct {
	access, refresh string
	expiresIn       time.Duration
	scopes          []string
	id              idInput
	family          string
}

// The issuing statements insert only for a user who can act (a person's login: who can log in, identity.can_login), at an instant above the user's cut S (see errCannotAct), and only while every parent
// the row names is live, read in the same statement (Reference.raw_put_preserves): a login's session record, a client's grant and
// its client's row. Under SERIALIZABLE an issue and a parent's delete (its cascade into token) conflict, and the one that runs again finds the
// other's commit. The answer with no row is errCannotAct (see wrote). created_at is the instant of the request (z0.At): the one clock of the marks,
// so a login right after a mark is above it whatever the database's clock says; expiry stays on now(). A refresh token ends at the idle limit, or,
// at the latest, absolute after the login (auth_time is copied by every refresh): its expiry is capped by both, and never NULL (the hypothesis
// hex of Tokens.erase_window_keeps_reuse: core's retention keeps the row until that expiry, so a reuse is still found).
const (
	// a login's pair: $4 its session record. The access token is whole: this statement alone writes the mark, for a login is issued with every
	// scope of the module and a refresh that asks for fewer is refused (rotate). A client's (insClientAccess) never names it.
	// Law: ReleaseScopes.login_judged_by_rules
	insAccess = `INSERT INTO token (digest, kind, family, actor_id, session_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, created_at, whole)
		SELECT $1, 'access', $2, $3, $4, $5, $6, COALESCE($7::timestamptz, now()), $8, now() + $9::float8 * interval '1 second', $10, NULLIF($11::text, ''), $12, true
		WHERE identity.can_login($3::uuid) AND $12::timestamptz > identity.cut('S', $3::uuid)
		  AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = $4::uuid AND s.deleted_at IS NULL)`
	insRefresh = `INSERT INTO token (digest, kind, family, actor_id, session_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, created_at)
		SELECT $1, 'refresh', $2, $3, $4, $5, $6, COALESCE($7::timestamptz, now()), $8,
		  LEAST(now() + $9::float8 * interval '1 second', COALESCE($7::timestamptz, now()) + $10::float8 * interval '1 second'), $11, NULLIF($12::text, ''), $13
		WHERE identity.can_login($3::uuid) AND $13::timestamptz > identity.cut('S', $3::uuid)
		  AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = $4::uuid AND s.deleted_at IS NULL)`
	// a client's pair (the provider's): $4 its grant and $5 its client's row, each NULL for none (client credentials have no grant, a client of a
	// metadata document no row); $13 the client's public id; the last parameter the sid of its code ("" none), which every rotation copies
	insClientAccess = `INSERT INTO token (digest, kind, family, actor_id, grant_id, oauth_client_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, created_at, sid)
		SELECT $1, 'access', $2, $3, $4, $5, $6, $7, COALESCE($8::timestamptz, now()), $9, now() + $10::float8 * interval '1 second', $11, NULLIF($12::text, ''), $13, $14, NULLIF($15::text, '')
		WHERE ` + clientActor + ` AND $14::timestamptz > identity.cut('S', $3::uuid) AND ` + parentsLive
	insClientRefresh = `INSERT INTO token (digest, kind, family, actor_id, grant_id, oauth_client_id, scopes, audience, auth_time, amr, expires_at, principal_kind, via, client_id, created_at, sid)
		SELECT $1, 'refresh', $2, $3, $4, $5, $6, $7, COALESCE($8::timestamptz, now()), $9,
		  LEAST(now() + $10::float8 * interval '1 second', COALESCE($8::timestamptz, now()) + $11::float8 * interval '1 second'), $12, NULLIF($13::text, ''), $14, $15, NULLIF($16::text, '')
		WHERE ` + clientActor + ` AND $15::timestamptz > identity.cut('S', $3::uuid) AND ` + parentsLive
	// clientActor is the actor ($3) of a client's pair: a person's login through a grant ($4) reads identity.can_login; client credentials (no
	// grant) are the machine's own sign-in, which reads identity.can_act
	clientActor = `CASE WHEN $4::uuid IS NULL THEN identity.can_act($3::uuid) ELSE identity.can_login($3::uuid) END`
	// parentsLive reads the grant ($4) and the client's row ($5) a client's token names, live
	parentsLive = `($4::uuid IS NULL OR EXISTS (SELECT 1 FROM oauth_grants g WHERE g.id = $4::uuid AND g.revoked_at IS NULL AND g.deleted_at IS NULL))
		  AND ($5::uuid IS NULL OR EXISTS (SELECT 1 FROM oauth_clients c WHERE c.id = $5::uuid AND c.deleted_at IS NULL))`
)

// endStamp is the stamp of a token's end, its soft delete: the instant, and who ended it (z0.actor of the transaction, NULL for none). A revoke, a
// rotation's use, a logout and the prune each write it, only on a row that is live (AND deleted_at IS NULL), so a second end writes nothing; no
// statement of the module clears it (a token is never restored).
// Law: IdentityPredicates.cascade_is_revoke
const endStamp = `deleted_at = now(), deleted_by = NULLIF(current_setting('z0.actor', true), '')`

const (
	// The rotation: ONE statement, so that of two that read the same token one writes. The parent is a live row (identity.session_live: not ended
	// or expired, its user can act, made above the user's cut S): a refresh whose parent is cut is refused, so a family never outlives a mark. Its
	// use ENDS it, in the same statement (Tokens.markUsed: used_at and deleted_at), and the new pair copies its family, session record, grant and
	// client.
	// It also checks the limits in force at its use, the browser's form: unused within $3 (the idle limit, seconds) and the login within $4 (the
	// absolute limit), each capped for a public client by rotate, which reads the settings and the client before this statement. Both read the
	// token row; a refused rotation writes nothing, so it revokes nothing, and expires_at stays the stored upper bound the prune and the reuse read.
	// Law: IdentityPredicates.rotate_ends_presented
	rotateSQL = `UPDATE token t SET used_at = now(), ` + endStamp + `
		WHERE t.digest = $1 AND t.kind = 'refresh' AND t.used_at IS NULL AND t.client_id IS NOT DISTINCT FROM NULLIF($2::text, '')
		  AND identity.session_live(t, NULL) AND identity.can_login(t.actor_id)
		  AND coalesce(t.used_at, t.created_at) > now() - $3::float8 * interval '1 second' AND t.auth_time + $4::float8 * interval '1 second' > now()
		RETURNING t.id::text, t.family, t.actor_id::text, t.scopes, t.audience, t.auth_time, t.amr,
		  t.principal_kind, coalesce(t.via, ''), coalesce(t.client_id, ''), coalesce(t.session_id::text, ''), coalesce(t.sid, '')`
	// rotateParents is what a client's rotated pair copies of its parent ($1 the id): the grant and the client's row (the provider's columns).
	rotateParents = `SELECT coalesce(grant_id::text, ''), coalesce(oauth_client_id::text, '') FROM token WHERE id = $1`
	// A token that is used and still unexpired was presented again: its family is stolen, or a client raced itself (RFC 9700 4.14.2, ASVS 5.0
	// V10.4.5). The row is read by its digest WHATEVER its end mark, since its use ended it (Tokens.found; a read as the verifiers read would never
	// see it: Tokens.use_deleted_blinds_reuse); a row ended with no use (its family revoked first) is not read. $2 is the grace in seconds, NULL
	// for none: only an authenticated confidential client has one (a request may be a lost answer it retries), and where there is none there is
	// no time comparison at all, so a reuse in the same instant revokes too.
	// Law: Tokens.reuse_revokes
	reuseSQL = `SELECT family FROM token
		WHERE digest = $1 AND kind = 'refresh' AND used_at IS NOT NULL AND ($2::float8 IS NULL OR used_at + $2::float8 * interval '1 second' < now())
		  AND expires_at > now() AND client_id IS NOT DISTINCT FROM NULLIF($3::text, '')`
	// revokeFamily is the ONE end of a family of tokens ($1): a reuse, a refused refresh, a dead grant, the revoke of a token that ends its family. The
	// trigger identity.session_settle ends the family's session record in the same transaction. A family ended already writes nothing.
	revokeFamily = `UPDATE token SET ` + endStamp + ` WHERE family = $1 AND deleted_at IS NULL`
)

// orNull is s, or NULL for "": an optional parent of a row.
func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// offlineConsented says the grant of a client's tokens holds offline_access: the ONE condition of a refresh token for a client. A grant holds it
// only (a) when a consent page that named it (the words "stay connected", with the refresh lifetimes) was approved, or (b) for a client the
// operator marked trusted, whose grant is written with no page (OpenID Connect Core 11: "unless other conditions for processing the request
// permitting offline access to the requested resources are in place"). In both the policy was asked with the scope (mayConsent), so a row may
// refuse it. A request that asks for no scope gets every scope the client may have, offline_access included, and is not an OpenID request
// (no openid); prompt=consent shows the page again for every client.
func offlineConsented(g grant) bool { return slices.Contains(g.scopes, "offline_access") }

// insertPair writes the two rows in tx. aud is what the access token names.
func (m *Identity) insertPair(ctx context.Context, tx pgx.Tx, g grant, aud []string) (pair, error) {
	return m.insertTokens(ctx, tx, g, aud, false)
}

func (m *Identity) insertTokens(ctx context.Context, tx pgx.Tx, g grant, aud []string, confirmation bool) (pair, error) {
	ttl := m.capped(ctx, m.accessTTL(ctx), g.public, m.life.publicAccess) // read once: the row and expires_in agree
	// Law: Review.bounded
	// No refresh credential survives an interrupted confirmation.
	if confirmation {
		ttl = min(ttl, time.Minute)
	}
	acc, accD := newToken(prefixAccess)
	accScopes := g.scopes
	if g.narrowed != nil {
		accScopes = g.narrowed
	}
	at := z0.At(ctx)
	var err error
	if g.client == "" {
		err = wrote(tx.Exec(ctx, insAccess, accD, g.family, g.actor, g.session, list(accScopes), list(aud), g.authTime, list(g.amr), ttl.Seconds(), g.kind, g.via, at))
	} else {
		err = wrote(tx.Exec(ctx, insClientAccess, accD, g.family, g.actor, orNull(g.grantID), orNull(g.clientRow), list(accScopes), list(aud), g.authTime, list(g.amr),
			ttl.Seconds(), g.kind, g.via, g.client, at, g.sid))
	}
	if err != nil {
		return pair{}, err
	}
	// A client's token comes with a refresh token only when the grant holds offline_access (RFC 9700 4.14.2, OIDC Core 11); an ordinary login's always does.
	if confirmation || (g.client != "" && !offlineConsented(g)) {
		return pair{access: acc, expiresIn: ttl, scopes: accScopes}, nil
	}
	ref, refD := newToken(prefixRefresh)
	idle, abs := m.capped(ctx, m.refreshIdle(ctx), g.public, m.life.publicIdle), m.capped(ctx, m.refreshAbsolute(ctx), g.public, m.life.publicAbsolute)
	if g.client == "" {
		err = wrote(tx.Exec(ctx, insRefresh, refD, g.family, g.actor, g.session, list(g.scopes), list(g.aud), g.authTime, list(g.amr), idle.Seconds(), abs.Seconds(), g.kind, g.via, at))
	} else {
		err = wrote(tx.Exec(ctx, insClientRefresh, refD, g.family, g.actor, orNull(g.grantID), orNull(g.clientRow), list(g.scopes), list(g.aud), g.authTime, list(g.amr),
			idle.Seconds(), abs.Seconds(), g.kind, g.via, g.client, at, g.sid))
	}
	if err != nil {
		return pair{}, err
	}
	return pair{access: acc, refresh: ref, expiresIn: ttl, scopes: accScopes}, nil
}

func (m *Identity) audiences() []string { return []string{m.cfg.Resource, m.cfg.Resource + "/mcp"} }

// loginPair issues the first pair of a family: every scope the module has, both audiences, amr ("pwd" or "email") as the way in. amr is a
// first factor: for a user with a second one it issues nothing and returns [pendingLogin]; for a user with none whom the rows of session
// refuse and would let in with one, it issues nothing and returns [enrolRequired] (the password), [errPasswordLogin] (any other first
// factor) or [errUnverified] (an address not verified). hash is the stored hash a password login checked ([Identity.issueLogin] reads it again),
// "" for none.
func (m *Identity) loginPair(ctx context.Context, actor, hash, amr string) (p pair, err error) {
	return m.loginTokens(ctx, actor, hash, amr, false)
}

func (m *Identity) loginTokens(ctx context.Context, actor, hash, amr string, confirmation bool) (p pair, err error) {
	write := m.loginWriter(newUUID(), &p, confirmation)
	var challenge, enrol string
	ttl := m.acct.loginTTL.Get(ctx) // once: the row and the answer say the same
	err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) (e error) {
		p = pair{}
		challenge, enrol, e = m.issueLogin(dtx, actor, hash, []string{amr}, ttl, write)
		return e
	})
	return p, loginIssued(challenge, enrol, ttl, err)
}

// loginIssued is what an issue of a login from a first factor ended with, as an error: err, else the second step's challenge ([pendingLogin]) or the
// enrolment's ([enrolRequired]) when the issue made one, else nil (the session or the tokens were made).
func loginIssued(challenge, enrol string, ttl time.Duration, err error) error {
	switch {
	case err != nil:
		return err
	case challenge != "":
		return pendingLogin{challenge, ttl}
	case enrol != "":
		return enrolRequired{enrol, ttl}
	}
	return nil
}

// passwordHeld reads, in the transaction that issues a password login, that the password the login checked is still the user's ($1): the live
// row holds the stored hash it compared ($2), or a rehash replaced that hash (rehashed_from is its SHA-256, [rehashSQL]). A change, a reset or the
// proof of an address that committed since the check set another hash and cleared rehashed_from, or deleted the row: the login issues nothing. Under
// SERIALIZABLE such a cut that commits while the issue runs makes a cycle with it (the issue reads the row the cut writes, the cut ends by predicate
// the token rows the issue inserts), and the one that runs again sees the other's commit.
// Law: CredTx.checked_before_cut_issues_nothing
const passwordHeld = `SELECT EXISTS (SELECT 1 FROM password WHERE user_id = $1 AND deleted_at IS NULL
	AND (hash = $2 OR rehashed_from = encode(sha256(convert_to($2, 'UTF8')), 'hex')))` // #nosec G101 -- a SQL query

// issueLogin is the one body of every login that issues from a first factor, in the transaction that issues. A password login (amr holds "pwd";
// hash, the stored hash its check compared) reads its password first ([passwordHeld]): not held is [errCannotAct], the same 401 as a wrong
// password, and nothing is written; a password login that names no hash is errCannotAct too, so the guard never fails open by its shape. Another
// first factor passes "" (its caller read its credential in this transaction already: a code of a mail is spent in it). Then the second step is
// asked (a challenge, and nothing else is written), then write makes the session or the tokens (it asks the rows of session first), and a refusal
// of the rows that a factor would lift is answered with the enrolment's challenge (enrolStep, whose other errors it returns).
func (m *Identity) issueLogin(dtx z0.Tx, user, hash string, amr []string, ttl time.Duration, write func(z0.Tx, string, []string) error) (challenge, enrol string, err error) {
	if hash == "" && slices.Contains(amr, amrPassword) {
		return "", "", errCannotAct
	}
	// Law: CredTx.cut_leaves_no_old_password_session
	if hash != "" {
		var held bool
		if err = platform.SQL(dtx).QueryRow(dtx.Context(), passwordHeld, user, hash).Scan(&held); err != nil || !held {
			return "", "", cmp.Or(err, errCannotAct)
		}
	}
	if challenge, err = m.pendingStep(dtx.Context(), platform.SQL(dtx), user, amr, "", ttl); err != nil || challenge != "" {
		return challenge, "", err
	}
	if err = write(dtx, user, amr); errors.Is(err, errSessionRefused) {
		enrol, err = m.enrolStep(dtx.Context(), platform.SQL(dtx), user, amr, "", err, ttl)
	}
	return "", enrol, err
}

// pairWriter is the write of a login that issues a pair of tokens of the family fam: the rows of session are asked first, then the record of
// the session is made (id = fam), then insertPair stores the pair in *p, naming the record, with every scope the module has and both audiences.
//
// Law: SessionRecord.record_only_by_issue
func (m *Identity) pairWriter(fam string, p *pair) func(dtx z0.Tx, actor string, amr []string) error {
	return m.loginWriter(fam, p, false)
}

func (m *Identity) loginWriter(fam string, p *pair, confirmation bool) func(z0.Tx, string, []string) error {
	return func(dtx z0.Tx, actor string, amr []string) (e error) {
		ctx, tx := dtx.Context(), platform.SQL(dtx)
		if e = m.askSession(ctx, tx, personAsk(actor, amr)); e != nil {
			return e
		}
		if e = recordSession(dtx, fam, actor, sessionLogin); e != nil {
			return e
		}
		g := grant{family: fam, session: fam, actor: actor, scopes: m.opt.scopes, aud: m.audiences(), amr: amr, kind: string(z0.KindPerson)}
		*p, e = m.insertTokens(ctx, tx, g, g.aud, confirmation)
		return e
	}
}

// recordSession makes the record of the session of the family fam, in the transaction that issues its tokens, before them: they name it
// (token.session_id), and the trigger identity.session_settle keeps it with them (their end, their methods; at the commit). The module's own
// row lets it (z0.Handler.Needs), and the Hook of Session refuses any other maker.
func recordSession(dtx z0.Tx, fam, user, kind string) error {
	//z0vet:clock the session record's auth_time: the request's instant, the one clock of the marks; the now() comparisons are of the token rows' auth_time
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
// one wins, and one after a revoke of its family writes nothing. refused is "" for a rotation, "invalid_grant", "invalid_target" or
// "invalid_scope". narrow is the scope of the request, empty for none: a client's may narrow the access token (RFC 6749 6), a login's must be the
// list its refresh token has. graced is whether the presenter authenticated as a confidential client: only then the reuse grace applies; for a public client and a login's family
// (nobody was authenticated) a used token presented again ends its family at once, a race of two refreshes included (the one that loses
// runs again after the 40001, finds the token used and revokes). A token past the idle or the absolute limit in force now (rotateSQL, the settings
// read here) is refused as a spent one is, with nothing written: it is not revoked, and a raised limit lets it rotate again until its expires_at.
func (m *Identity) rotate(ctx context.Context, refresh, resource, clientID string, narrow []string, graced bool) (p pair, refused string, err error) {
	d := z0.DigestOf(refresh)
	var grace *float64 // seconds; nil: none
	if s := m.reuseGrace(ctx).Seconds(); graced && s > 0 {
		grace = &s
	}
	var reused string // the family a spent token's second use ended
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		p, refused, reused = pair{}, "", ""
		var g grant
		var at time.Time
		var parent, scopes, aud, amr string
		// The limits of the use (RefreshLimits), read in this transaction before the statement: the settings, each capped for a public client by
		// the client's method now (the one reconsider reads below). A login's family has no client and is not public; a client that is not
		// found, or whose flag is not known, takes the capped limits (the stricter), never the uncapped ones.
		public := false
		if clientID != "" {
			c, found, e := m.client(ctx, tx, clientID)
			if e != nil {
				return e
			}
			public = !found || c.method == authNone
		}
		// Law: RefreshLimits.family_stays
		idle, abs := m.capped(ctx, m.refreshIdle(ctx), public, m.life.publicIdle), m.capped(ctx, m.refreshAbsolute(ctx), public, m.life.publicAbsolute)
		e := tx.QueryRow(ctx, rotateSQL, d, clientID, idle.Seconds(), abs.Seconds()).Scan(&parent, &g.family, &g.actor, &scopes, &aud, &at, &amr, &g.kind, &g.via, &g.client, &g.session, &g.sid)
		if e == nil && g.client != "" { // a client's family: its grant and its client's row, which the pair names as the parent did
			e = tx.QueryRow(ctx, rotateParents, parent).Scan(&g.grantID, &g.clientRow)
		}
		if e == nil {
			g.scopes, g.aud, g.amr = strings.Fields(scopes), strings.Fields(aud), strings.Fields(amr)
			g.authTime = &at // a refresh is not a login: the instant and the methods of the parent stay
			// A person's own login is the whole of the module's list, which grows with the application: its new pair has the list of today, which is what a
			// key made with it may have. A client's family is what was consented to, and is only ever cut (reconsider), never widened.
			// Law: ReleaseScopes.refresh_is_whole
			own := g.scopes
			if g.client == "" {
				g.scopes = m.opt.scopes
			}
			alg := "" // the client's algorithm of its ID tokens: a client's family is the one that gets one
			if g.grantID != "" {
				// A client's family is judged again, in THIS transaction, by what the client and the grant are now: the ceiling that was
				// lowered, a scope the client or the grant lost, a client or a grant that is gone. Nothing of the first issue is trusted.
				cur, live, e := m.reconsider(ctx, tx, &g)
				if e != nil {
					return e
				}
				alg = cmp.Or(cur.idAlg, rs256)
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
			// Here and not before: a spent token has ended its family by now, whatever it asked for, and so has a session the rows refuse.
			switch {
			case len(narrow) == 0:
			case g.client == "": // no login of a person is less than whole: a program that is to do less has a key, or is a client
				// Law: ReleaseScopes.fewer_list_refused
				if !sameScopes(narrow, own) {
					return errScope // rolls the use of the token back
				}
			default: // RFC 6749 6: a scope may only narrow what the token has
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
			if p, e = m.insertPair(ctx, tx, g, aud); e == nil && alg != "" && slices.Contains(p.scopes, "openid") {
				p.family = g.family
				p.id, e = m.refreshID(ctx, tx, g, alg)
			}
			return e
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		refused = "invalid_grant"
		var fam string
		switch e = tx.QueryRow(ctx, reuseSQL, d, grace, clientID).Scan(&fam); {
		case e == nil: // the revoke commits although the answer is a refusal; a family ended already writes nothing
			tag, e := tx.Exec(ctx, revokeFamily, fam)
			if tag.RowsAffected() > 0 {
				reused = fam
			}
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

// refreshSidSQL reads, in the transaction of a refresh, the instant of its ID token and whether that token carries the sid of its family's code
// ($1): the session record is not ended, its browser session is live (identity.session_live, $4 the idle limit), it is a session of the token's own
// user ($2) and it already lists the client ($3). A refresh never appends to client_ids: after the session ended its ID token has no sid.
// Law: Logout.refresh_appends_nothing
const refreshSidSQL = `SELECT now(), EXISTS (SELECT 1 FROM sessions s JOIN token b ON b.session_id = s.id AND b.kind = 'browser'
	WHERE s.id = NULLIF($1, '')::uuid AND s.deleted_at IS NULL AND s.user_id = $2::uuid AND $3 = ANY (string_to_array(coalesce(s.client_ids, ''), ' '))
	  AND identity.session_live(b, $4))`

// refreshID is what the ID token of a refresh of the client's family g says (OpenID Core 12.2): the subject, the client, the instant and the
// methods of the login (never rewritten), no nonce, and the sid of the code only while refreshSidSQL says so. It is signed after the commit.
// Law: Logout.refresh_survives_end
func (m *Identity) refreshID(ctx context.Context, tx pgx.Tx, g grant, alg string) (in idInput, err error) {
	var listed bool
	if err = tx.QueryRow(ctx, refreshSidSQL, g.sid, g.actor, g.client, m.idle(ctx)).Scan(&in.iat, &listed); err != nil {
		return idInput{}, err
	}
	// Law: Logout.refresh_after_end_no_sid
	if listed {
		in.sid = g.sid
	}
	in.sub, in.client, in.alg, in.authTime, in.amr = g.actor, g.client, alg, *g.authTime, g.amr
	return in, nil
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

// revoke is POST /revoke (POST {Prefix}/revoke without the provider), RFC 7009. A client authenticates as at /token (the same code and the
// same throttle of failures); a request that names no client is the holder of a login's token. It answers 200 for a token that is not one
// (§2.2), 400 invalid_request without a token, 400 unauthorized_client for a token issued to another party than the one that asks (§2.1: the
// request is refused and the token stays as it is), and 503 when it could not write. A client's requests that END NOTHING are counted by
// (client, address) in identity.revoke.rate (§5; a request that revokes a token is never refused for throttling, as a correct secret is accepted
// at /token whatever the counters say, so junk in the name of a public client cannot stop its real revoke); the failures of client authentication
// are counted by the throttle of /token. A request that names no client and ends nothing is counted by the address alone, in the bucket it
// shares with /token (identity.token.ip_rate); a logout ends something, so a stranger's requests never stop it.
func (m *Identity) revoke(w http.ResponseWriter, r *http.Request) {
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
// a client's failures at /token are counted where it authenticates), of no client by the address in identity.token.ip_rate, one bucket
// for /revoke and /token. It answers 429 over the limit, 503 when it cannot count, and returns false then.
func (m *Identity) countNothing(w http.ResponseWriter, r *http.Request, clientID string) bool {
	ctx := r.Context()
	window := m.thrSet.window.Get(ctx)
	k := keyed{keyOf("noclient", m.addr(r)), rule{int(m.thrSet.ipRate.Get(ctx)), window}}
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
func (m *Identity) revokeToken(ctx context.Context, token, clientID string) (ended bool, err error) {
	digest := z0.DigestOf(token)
	var find string // find reads (owner, what to end); revokeFamily ends it
	switch {
	case shaped(token, prefixRefresh), shaped(token, prefixAccess):
		find = `SELECT client_id, kind = 'access' AND client_id IS NOT NULL, family FROM token WHERE digest = $1`
	case shaped(token, prefixKey):
		return m.revokeKey(ctx, token, clientID)
	default:
		return false, nil
	}
	if found, err := m.hasRow(ctx, tokenRead, digest); err != nil || !found { // no such token: no transaction (answered 200 and counted by the caller, RFC 7009 2.2)
		return false, err
	}
	// SERIALIZABLE, never lower: at READ COMMITTED the family's end (revokeFamily, by family) misses the successor a concurrent rotation inserts,
	// and the family keeps a live row after a 200.
	// Law: Tokens.revocation_monotone
	// The control, the end at READ COMMITTED: Tokens.rc_family_end_misses_successor.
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
			tag, err = tx.Exec(ctx, `UPDATE token SET `+endStamp+` WHERE digest = $1 AND deleted_at IS NULL`, digest)
		} else {
			tag, err = tx.Exec(ctx, revokeFamily, what)
		}
		ended = tag.RowsAffected() > 0
		return err
	})
	return ended, err
}

// revokeKey deletes the key a holder presents (RFC 7009), as the handler (z0.Do: the Hook, the app's row for $request.handler = identity, the
// outbox row), and says whether it was live. A key that is deleted already changes nothing; a client's request for a key is errNotTheirs. A row of
// the app that refuses the delete is an error, and the key stays live.
func (m *Identity) revokeKey(ctx context.Context, token, clientID string) (ended bool, err error) {
	if found, err := m.hasRow(ctx, keyRead, z0.DigestOf(token)); err != nil || !found { // no such key: no transaction, as for a token
		return false, err
	}
	err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		ended = false
		var id string
		var live bool
		// a deleted key is found too (it is ended already: nothing changes); a pending key has no digest and is never found
		switch e := platform.SQL(tx).QueryRow(tx.Context(), `SELECT id::text, deleted_at IS NULL FROM api_keys WHERE digest = $1`, z0.DigestOf(token)).Scan(&id, &live); {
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

// revokeOthers revokes the access and refresh tokens of a user's other sessions and keeps the caller's family (familyID): a password change (which
// stamps credentials_changed_at and deletes the keys, consents and links of before, [Identity.cutRows]). The tokens of the applications are not touched
// here (end_other_sessions leaves the applications alone): a password change adds [revokeClientTokens] in its own transaction. The pending rows of the user (a second step, an enrolment) are other
// families and go too: a password change ends the challenges made with the old password. It answers how many live sessions it ended:
// the login families (access, refresh, browser) with a row that was live (identity.session_live, idle the browser's idle limit in seconds), the pending
// rows not counted.
func revokeOthers(ctx context.Context, tx pgx.Tx, userID, familyID string, idle float64) (ended int, err error) {
	err = tx.QueryRow(ctx, `WITH live AS (SELECT DISTINCT t.family FROM token t WHERE t.actor_id = $1 AND t.family <> $2 AND t.client_id IS NULL
			AND t.kind IN ('access', 'refresh', 'browser') AND identity.session_live(t, $3)),
		r AS (UPDATE token SET `+endStamp+` WHERE actor_id = $1 AND family <> $2 AND client_id IS NULL AND deleted_at IS NULL RETURNING 1)
		SELECT count(*) FROM live`, userID, familyID, idle).Scan(&ended)
	return ended, err
}

// revokeClientTokens revokes, in tx, every live token an application holds for a user (client_id set): a password change ends the consents, and with
// them every token an application holds, a code too (the grant delete of [Identity.cutRows] and its cascade into token only tidy what this already ended).
func revokeClientTokens(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `UPDATE token SET `+endStamp+` WHERE actor_id = $1 AND client_id IS NOT NULL AND deleted_at IS NULL`, userID)
	return err
}

// pruneBudget is how long a step of the prune that PostgreSQL could not serialize is run again: the module's startupBudget, as the rewrap has it. A
// request's write has two seconds (the client waits); the prune has no client, and one step alone may run longer than that on a loaded database: a
// try that has outlasted the budget is never run again, so a conflict with any other writer would end the whole prune.
const pruneBudget = startupBudget

// prune is the module's job, the Plugin.Prune of the app's hourly loop (core calls it on every instance, with the context of the app): it ends
// (soft-deletes) the tokens that have expired, found by their expiry (an index), deletes the authorization requests that have expired (consumed or not), the digests of the proofs of a door that have ended, the codes of a mail that have expired (at READ COMMITTED, codesToPrune), and deletes the keys that have expired or that a change of their owner's credentials left, the session records whose family has lapsed,
// and the registered clients nobody uses (as the module, through the engine, see pruneKeys and pruneClients; the rows stay, soft-deleted), erases the
// client metadata documents nothing stands on (deadDocuments: the cache's garbage, removed at once), one
// statement for each table of the module and one transaction for each resource, and returns how many; the
// windows are the settings of the module, and the scheduled rotation of the signing keys runs after it (rotateDue). It never ends a live token, and no
// token row leaves the table here: core's retention erases an ended row after erase_after@token. A provider's registered clients go through the engine, as the module
// (z0.Do, one outbox row each, the app's row for $request.handler = identity): a row of the app that refuses the delete makes prune return the
// error with the clients left, and the next hour tries again. The steps are independent: each runs whatever an earlier one returned (a row of the app
// that refuses the delete of one expired key must not stop the scheduled rotation, hour after hour), and the error is the join of the steps' own, each
// naming its step.
func (m *Identity) prune(ctx context.Context) (total int64, err error) {
	step := func(name string, f func() (int64, error)) {
		n, e := f()
		total += n
		if e != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", name, e))
		}
	}
	// the session records first: a record whose family lapsed is deleted through the engine (its outbox row), its cascade ending its expired
	// tokens; the tokens' own step after it ends the rest (a record that a token's end settles is ended with no outbox row)
	step("sessions", func() (int64, error) {
		return m.pruneLive(ctx, "sessions", "session", sessionsToPrune, m.prov.browserIdle.Get(ctx).Seconds())
	})
	rows := []struct{ name, query string }{
		// a token that expired is ended (soft-deleted), never removed: it leaves the table only by core's erase after erase_after@token, so a used
		// refresh row is kept for the reuse check until its own expires_at: core's retention never erases a Private row before it (law
		// Tokens.erase_window_keeps_reuse; TestAPrivateRowIsKeptUntilItsExpiresAt)
		{"tokens", `UPDATE token SET ` + endStamp + ` WHERE ctid = ANY (ARRAY (SELECT ctid FROM token WHERE expires_at <= now() AND deleted_at IS NULL LIMIT $1))`},
		// a proof of a door whose end has passed is refused by its own end: its digest is no more needed
		{"proofs", `DELETE FROM proof_used WHERE ctid = ANY (ARRAY (SELECT ctid FROM proof_used WHERE expires_at <= now() LIMIT $1))`},
	}
	if m.provider() {
		rows = append(rows, []struct{ name, query string }{
			{"authorization requests", `DELETE FROM auth_request WHERE ctid = ANY (ARRAY (SELECT ctid FROM auth_request WHERE expires_at <= now() LIMIT $1))`},
			// a client metadata document past its use stays while a grant or a live token stands on it: its redirect addresses are what a document that
			// returns is compared with; one nothing stands on is erased at once, and an evicted one waits for core's retention
			{"client metadata documents", deadDocuments},
			// who registered a client that is gone
			{"registrations", `DELETE FROM registration WHERE ctid = ANY (ARRAY (SELECT r.ctid FROM registration r
				WHERE NOT EXISTS (SELECT 1 FROM public.oauth_clients c WHERE c.client_id = r.client_id AND c.deleted_at IS NULL) LIMIT $1))`},
		}...)
	}
	for _, s := range rows {
		step(s.name, func() (int64, error) { return m.pruneRows(ctx, s.query) })
	}
	// Law: Passkey.prune_invisible_run
	step("passkey challenges", func() (int64, error) { return m.pruneRows(ctx, challengesToPrune, readCommittedTx()) })
	step("codes", func() (int64, error) { return m.pruneCodes(ctx) })
	step("keys", func() (int64, error) { return m.pruneKeys(ctx) })
	step("links", func() (int64, error) { return m.pruneLinks(ctx) })
	if m.provider() {
		step("grants", func() (int64, error) { return m.pruneLive(ctx, "oauth_grants", "oauth_grant", grantsToPrune) })
		// the pass of a client whose document changed that a chunk stopped (or a crash cut), resumed client by client: a step of its own (Offboard.prune_idle stays as stated)
		// then the marks that judge no grant any more (deadMarks), whatever the chunks of one client did: the predicate reads the grants itself
		step("marked grants", func() (int64, error) {
			n, err := m.resumeMarked(ctx)
			k, e := m.pruneRows(ctx, deadMarks)
			return n + k, errors.Join(err, e)
		})
	}
	step("clients", func() (int64, error) { return m.pruneClients(ctx) })
	step("scheduled rotation", func() (int64, error) { return 0, m.rotateDue(ctx) })
	return total, err
}

// challengesToPrune is one chunk of the prune of the passkey ceremonies' challenges past their end, never answered: each spend checks its own
// expires_at > now() already, so a pruned row is one no ceremony could spend. It runs at READ COMMITTED (readCommittedTx), alone in its transaction,
// with the database's now(), as the options' insert is. Anomaly ruled out: none that SERIALIZABLE would; its read decides no write but its own
// delete of the rows it read, and no statement moves expires_at. What SERIALIZABLE cost: a predicate read over the table, tracked by SSI beside every
// spend and every insert. A spend deletes the row it judges, so a chunk and a spend of one row are a write-write pair PostgreSQL orders at every
// level: a spend whose snapshot is older than the chunk's commit gets 40001 and runs again, one whose DELETE comes later finds no row. Admitted, as
// liveness only: a spend begun before its row's end whose DELETE comes after a chunk at or past that end is refused, a ceremony slower than its
// TTL (TestASpendBegunBeforeThePruneOfItsRowIsRefused). The fence is TestPasskeyChallengeIsReadByDigestOrByThePruneOnly.
// Law: Passkey.prune_commutes_later
const challengesToPrune = `DELETE FROM passkey_challenge WHERE ctid = ANY (ARRAY (SELECT ctid FROM passkey_challenge WHERE expires_at <= now() LIMIT $1))`

// pruneRows runs the statement q a chunk at a time, each chunk in a transaction of its own (SERIALIZABLE, or as opts say: challengesToPrune runs at
// READ COMMITTED) with the budget pruneBudget, and returns how many rows went. q writes the rows whose ctid its subselect picks, at most $1 (the
// chunk), so no transaction grows with the table; the pass ends at a chunk that writes fewer, and an error stops it with the chunks before it committed.
func (m *Identity) pruneRows(ctx context.Context, q string, opts ...z0.TxOption) (n int64, err error) {
	size := int64(cmp.Or(m.chunk, rowsPerChunk))
	opts = append(opts, z0.RetryFor(pruneBudget))
	for {
		var k int64
		if err = runTransaction(ctx, m.pool, func(tx pgx.Tx) error {
			tag, e := tx.Exec(ctx, q, size)
			k = tag.RowsAffected()
			return e
		}, opts...); err != nil {
			return n, err
		}
		if n += k; k < size {
			return n, nil
		}
	}
}

// rowsPerChunk is how many rows one chunk of pruneRows writes.
const rowsPerChunk = 1000

// codesToPrune deletes the codes of a mail past their end, used or not, of a user or of none (a stranger's /otp, the sign-up or the change to a
// taken address), whose address would otherwise stay for ever, out of reach of every erase: a hard delete, as the module's other deletes of a code.
// No guess is judged against such a code (judgeable reads expires_at <= now(), the complement). No code is kept for the client of a sign-up: the
// door a user came through is on the user's row (users.signup_client_id), so a verify asks the client's mode again whatever codes are left
// (Accounts.account_through_admitted_door). Two marks keep their own value (identity.mark_floor reads OLD for sessions_valid_after and
// factors_reset_at, Offboard.raise), and the stamp of a credential change reads its own (credentialsStamp): a code gone from issued_max lowers none.
const codesToPrune = `DELETE FROM otp o WHERE o.expires_at <= now()`

// pruneCodes runs codesToPrune at READ COMMITTED, one statement in a transaction of its own, and returns how many codes went. Anomaly ruled out: none
// that SERIALIZABLE would, since no read in it decides a write against a row another transaction changes unseen. A judge (a code's spend or
// its count) that updates a row first makes the delete wait, and PostgreSQL then checks expires_at <= now() again on the row's latest version
// (EvalPlanQual): the row was past its end at the prune's now(), so the judge that committed keeps its spend and the code goes; a judge after the
// delete finds no row, and that code was past its end, refused anyway. What SERIALIZABLE cost here was a relation-wide SIRead lock on otp (a scan),
// so every send, sign-up, judge and change of a code could be aborted with 40001 by the hourly prune, for nothing; the throttle's prune of attempt runs the same way.
func (m *Identity) pruneCodes(ctx context.Context) (n int64, err error) {
	err = m.readCommitted(ctx, func(tx pgx.Tx) error {
		tag, e := tx.Exec(ctx, codesToPrune)
		n = tag.RowsAffected()
		return e
	})
	return n, err
}

// keysToPrune picks the live keys the prune deletes: a key that has expired, and a key made at or before the last change of its owner's credentials
// (none, while every cut deletes its keys in its own transaction: a backstop, Offboard.prune_idle).
const keysToPrune = `(expires_at < now() OR created_at <= identity.cut('K', api_keys.actor_id))`

// pruneKeys deletes, as the module (see pruneLive), the keys that have expired and the keys at or below their owner's cut, and returns how many. The
// delete is a soft delete, as any delete of the engine. A row that refuses it is an error and the keys stay. It needs a ctx that is one of an app
// ([z0.App.Context]) only when such a key exists.
func (m *Identity) pruneKeys(ctx context.Context) (int64, error) {
	return m.pruneLive(ctx, "api_keys", "api_key", keysToPrune)
}

// linksToPrune picks the live links the prune deletes: one made at or before the last change of its user's credentials or factor reset (none, while every
// cut deletes its links: the backstop of a write path that missed the refusal at the cut).
const linksToPrune = `created_at <= identity.cut('K', login_identities.user_id)`

// grantsToPrune picks the live grants the prune deletes: one at or below the last change of its person's credentials or factor reset (the backstop, as for
// a key).
const grantsToPrune = `revoked_at IS NULL AND updated_at <= identity.cut('K', oauth_grants.actor_id)`

// sessionsToPrune picks the live session records Prune deletes: every one whose family has no live row (identity.session_live, $1 the browser's idle
// limit as the prune reads it): a family that lapsed, a browser session idle past its limit (then off the list) or whose rows
// the prune of the tokens ended. A family ended by a write has its record ended in that write's transaction (identity.session_settle); one that timed
// out or expired with no write stays on the resource's list, refused by every verifier, until this prune. A record a live token names is never
// deleted here.
// Law: IdentityPredicates.prune_leaves_live
const sessionsToPrune = `NOT EXISTS (SELECT 1 FROM token t WHERE t.session_id = sessions.id AND identity.session_live(t, $1))`

// pruneLinks is pruneKeys for the links a credential change left.
func (m *Identity) pruneLinks(ctx context.Context) (int64, error) {
	return m.pruneLive(ctx, "login_identities", "login_identity", linksToPrune)
}

// pruneLive deletes, as the module, a chunk at a time (the engine's set delete: the Hook, the app's row for $request.handler = identity, one outbox
// row each), the live rows of table (of the resource) that cond picks (args its parameters, the same for the whole pass), and returns how many. Each
// chunk is its own z0.Do that picks again, in its snapshot, at most a chunk of rows, so no transaction of the pass grows with the table; the pass ends
// at a chunk that picks fewer. A row that refuses one refuses its chunk and stops the pass: the chunks before it stay committed, and the next pass
// resumes from what is left.
// Law: Offboard.prune_idle
func (m *Identity) pruneLive(ctx context.Context, table, resource, cond string, args ...any) (n int64, err error) {
	var live bool
	if err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE deleted_at IS NULL AND `+cond+`)`, args...).Scan(&live); err != nil || !live {
		return 0, err
	}
	size := cmp.Or(m.chunk, idsPerSet)
	pick := `SELECT id::text FROM ` + table + ` WHERE deleted_at IS NULL AND ` + cond + ` LIMIT ` + strconv.Itoa(size)
	for {
		var k int64
		if err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) (e error) {
			k, e = deletePicked(tx, resource, pick, args...)
			return e
		}, z0.RetryFor(pruneBudget)); err != nil {
			return n, err
		}
		// Law: ClientMark.pass_converges
		if n += k; k < int64(size) {
			return n, nil
		}
	}
}

// idsPerSet is how many ids one set delete of deletePicked names (a filter's tree holds a few hundred conditions), and the chunk of a pass of
// pruneLive.
const idsPerSet = 200

// deletePicked deletes, in tx, through the engine's set delete, the records of resource whose ids the query pick (the module's own predicate) reads in
// the same snapshot, and says how many.
func deletePicked(tx z0.Tx, resource, pick string, args ...any) (n int64, err error) {
	rows, err := platform.SQL(tx).Query(tx.Context(), pick, args...)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	for part := range slices.Chunk(ids, idsPerSet) {
		eq := make([]z0.Filter, len(part))
		for i, id := range part {
			eq[i] = z0.Eq("id", id)
		}
		k, err := tx.DeleteWhere(resource, z0.Any(eq...))
		if n += int64(k); err != nil {
			return n, err
		}
	}
	return n, nil
}

// pruneClients deletes, as the module in one z0.Do (see pruneLive), the registered clients nobody holds a consent for, after the time the setting
// gives, and returns how many: each delete ends every grant of the client that is not deleted, a revoked one included (its cascade). The delete is a
// soft delete, as any delete of the engine (the row stays as the record of who the client was) and the trigger revokes what tokens are left. A refusal
// of the rows is an error, logged by z0, and the clients stay. A provider's prune needs a ctx that is one of an app ([App.Context]); a module that is no
// provider has no clients to delete.
func (m *Identity) pruneClients(ctx context.Context) (n int64, err error) {
	if !m.provider() {
		return 0, nil // the clients are the provider's: a module without an issuer has none, and its prune needs no app's context
	}
	unused := m.reg.dcrUnused.Get(ctx).Seconds()
	err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) (e error) {
		n, e = deletePicked(tx, "oauth_client", `SELECT c.id::text FROM public.oauth_clients c WHERE c.source = 'dynamic' AND c.deleted_at IS NULL
			AND c.created_at < now() - make_interval(secs => $1)
			AND NOT EXISTS (SELECT 1 FROM public.oauth_grants g WHERE g.client_id = c.client_id AND g.revoked_at IS NULL AND g.deleted_at IS NULL)`, unused)
		return e
	}, z0.RetryFor(pruneBudget))
	return n, err
}
