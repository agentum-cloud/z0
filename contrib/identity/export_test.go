// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The helpers of the internal tests, for the external ones.
var NewDB = newDB
var NewDBWith = newDBWith

// RaceScale is raceScale: 1, or 5 under the race detector.
const RaceScale = raceScale

// AppKEK is the key encryption key of the apps the tests build (z0.WithKeyEncryptionKey): a provider's signing_key.private_enc and the mail
// plugin's code are Secret fields, sealed at rest by core, so such an app needs one to start.
var AppKEK = bytes.Repeat([]byte{0x5a}, 32)

// NewApp is z0.New with AppKEK: every app of the tests is built by it.
func NewApp(schemas []z0.Interface, opts ...z0.Option) (*z0.App, error) {
	return z0.New(schemas, append(slices.Clip(opts), z0.WithKeyEncryptionKey(AppKEK))...)
}

// coreAEAD is AES-256-GCM under AppKEK, as core seals and opens a Secret value (docs/schema.md, "Secret").
func coreAEAD() cipher.AEAD {
	b, err := aes.NewCipher(AppKEK)
	if err != nil {
		panic(err)
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		panic(err)
	}
	return g
}

// AnySeal has the form of a seal and opens under no key: the least that a sealed column takes.
const AnySeal = "AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// SealAsCore is the stored form core gives the Secret value v at the address resource, field and id under AppKEK (docs/schema.md, "Secret"): the
// base64 of the version byte 1, a fresh 12-byte nonce and the AES-256-GCM box of the JSON of v, with resource NUL field NUL id as the additional
// data. The rig that puts a signing key in by SQL, with no app, writes it so: the app's start then opens it as core opens its own.
func SealAsCore(resource, field, id string, v any) (string, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	g := coreAEAD()
	out := make([]byte, 1+g.NonceSize())
	out[0] = 1
	_, _ = rand.Read(out[1:])
	return base64.StdEncoding.EncodeToString(g.Seal(out, out[1:], plain, []byte(resource+"\x00"+field+"\x00"+id))), nil
}

// OpenAsCore is the value core reads from the stored form at the address under AppKEK: the way back of SealAsCore, a test's look at a column.
func OpenAsCore(resource, field, id, stored string) (any, error) {
	raw, err := base64.StdEncoding.DecodeString(stored)
	g := coreAEAD()
	if err != nil || len(raw) < 1+g.NonceSize()+g.Overhead() || raw[0] != 1 {
		return nil, errors.New("not a seal of core")
	}
	plain, err := g.Open(nil, raw[1:1+g.NonceSize()], raw[1+g.NonceSize():], []byte(resource+"\x00"+field+"\x00"+id))
	if err != nil {
		return nil, err
	}
	var v any
	return v, json.Unmarshal(plain, &v)
}

// ForgetKeys drops the private keys the module holds in memory, as a replica that has not signed yet: its next signature reads its key through core.
func (m *Identity) ForgetKeys() { m.opened.Clear() }

// OpenKeys is the read of the active and next keys the start makes, through core; ctx is the app's.
func (m *Identity) OpenKeys(ctx context.Context) error { return m.openKeys(ctx) }

// WithHandler and Heard are the doubles of a handler, for the external tests: one set.
var WithHandler, Heard = withHandler, heard

// CaptureLogs is logs: what the module logs for the length of the test (serial).
var CaptureLogs = logs

// BrowserFor makes a browser session of the user as a login of the pages does, in a Do on ctx (the app's), and returns its cookie and its family.
func (m *Identity) BrowserFor(ctx context.Context, uid string) (cookie, family string, err error) {
	write, set := m.newBrowser(httptest.NewRequest("GET", "/", nil).WithContext(ctx))
	if err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) error { return write(dtx, uid, []string{amrPassword}) }); err != nil {
		return "", "", err
	}
	w := httptest.NewRecorder()
	set(w)
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieSession {
			cookie = c.Value
		}
	}
	err = m.pool.QueryRow(ctx, `SELECT family FROM token WHERE digest = $1`, z0.DigestOf(cookie)).Scan(&family)
	return cookie, family, err
}

// Spy tells f of each question the module puts to the rows itself: a mint's create of api_key (before the write), a registration's
// create of oauth_client and a consent's create or widen of oauth_grant, with who asks. A test double that counts or watches; the rows alone answer.
func (m *Identity) Spy(f func(z0.Request, z0.Principal)) { m.spy.Store(&f) }

// MailSlots is the channel of the mails being queued: a test fills it to see the bound.
func MailSlots(m *Identity) chan struct{} { return m.mailSlots }

// Self is the handle of the module's handler, for a test that acts as it (z0.AsHandlerFor).
func (m *Identity) Self() z0.Handler { return m.self }

// OptionsWithoutSeed is Plugin with no first table of session: an app built on it has none in force, so it is closed.
func (m *Identity) OptionsWithoutSeed() []z0.Option { return m.optionsWithStart() }

// optionsWithStart is the plugin with the start and no seed of session; options has neither (a test that runs an app with no table of
// session, or with no first key). Each keeps the tables of the Private resources (a parent's cascade is judged by them: with none, every delete
// of a parent that has a child is refused) and registers the handler again, so the handle the module keeps is the one this option registers.
func (m *Identity) optionsWithStart() []z0.Option { return m.variant(false, true) }
func (m *Identity) options() []z0.Option          { return m.variant(false, false) }

func (m *Identity) variant(seed, start bool) []z0.Option {
	p := m.plugin()
	if !seed {
		p.Rules = platform.Of([]byte("["+privateSeed()+"]"), "user")
	}
	if !start {
		p.Start = nil
	}
	h, o := z0.WithPlugin(p)
	m.self = h
	return []z0.Option{o}
}

// askTheRows puts the questions of the module back to the rows of the app (z0.Allowed), after a test double took them (grantsBy).
func askTheRows(m *Identity) { m.allowed, m.askIn = z0.Allowed, allowedIn }

// FailIssues makes the question of an issue to the table of session fail with err (the rows cannot be read), before the app serves a request.
func (m *Identity) FailIssues(err error) {
	m.askIn = func(context.Context, pgx.Tx, z0.Request, z0.Principal) error { return err }
}

// HookIssues lets a test put a function before each question of an issue to the table of session, while the app serves: its error is the question's, and
// nil asks the rows. Called before the app is built; set changes the function, nil for none.
func (m *Identity) HookIssues() (set func(func() error)) {
	var hook atomic.Pointer[func() error]
	next := m.askIn
	m.askIn = func(ctx context.Context, tx pgx.Tx, req z0.Request, who z0.Principal) error {
		if f := hook.Load(); f != nil && *f != nil {
			if err := (*f)(); err != nil {
				return err
			}
		}
		return next(ctx, tx, req, who)
	}
	return func(f func() error) { hook.Store(&f) }
}

// SpyConsent tells f of who asks each question about the grants (the connected applications), then asks the rows as the module does.
func (m *Identity) SpyConsent(f func(z0.Principal)) {
	next := m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, who z0.Principal) error {
		if req.Resource == "oauth_grant" {
			f(who)
		}
		return next(ctx, req, who)
	}
	m.alsoIn()
}

// SpyLists tells f of the resource of each question whether somebody may list it, then asks the rows as the module does.
func (m *Identity) SpyLists(f func(resource string)) {
	next := m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, who z0.Principal) error {
		if req.Op == z0.OpList {
			f(req.Resource)
		}
		return next(ctx, req, who)
	}
}

// alsoIn makes the question put through a transaction (askIn, the account page's: it asks inside its read-only transaction) meet the double that
// replaced m.allowed for the resources of the page (oauth_grant, oauth_client); any other question (an issue's, the session's) goes where it went.
func (m *Identity) alsoIn() {
	next, double := m.askIn, m.allowed
	m.askIn = func(ctx context.Context, tx pgx.Tx, req z0.Request, who z0.Principal) error {
		if req.Resource == "oauth_grant" || req.Resource == "oauth_client" {
			return double(ctx, req, who)
		}
		return next(ctx, tx, req, who)
	}
}

// grantAsker is the double of the question about a person's own grants (MayManage, as the module's consent asker was).
type grantAsker interface {
	MayManage(ctx context.Context, who z0.Principal, op z0.Op, grant map[string]any) (bool, error)
}

// grantsBy answers the questions about oauth_grant with c (an error is the error, a no is z0.ErrForbidden); the rest goes where it went.
func (m *Identity) grantsBy(c grantAsker) {
	next := m.allowed
	m.allowed = func(ctx context.Context, req z0.Request, who z0.Principal) error {
		if req.Resource != "oauth_grant" {
			return next(ctx, req, who)
		}
		ok, err := c.MayManage(ctx, who, req.Op, req.Old)
		if err != nil {
			return err
		}
		if !ok {
			return z0.ErrForbidden
		}
		return nil
	}
	m.alsoIn()
}

// SignIDToken signs claims as the module signs an ID token: the active key of the first algorithm, typ JWT.
func (m *Identity) SignIDToken(ctx context.Context, claims []byte) (string, error) {
	return m.signWith(ctx, m.algs()[0], claims, "JWT")
}

// VerifiedBy says jws verifies with the JWKS body jwks.
func VerifiedBy(jwks []byte, jws string) bool {
	set, err := jose.ParseJWKS(jwks)
	if err != nil {
		return false
	}
	_, _, err = set.Verify(jws, "RS256")
	return err == nil
}

// The fixtures of the tests that need a user or a client with no sign-up and no admin: one Do as the module (its handler), over pool, for the
// admin (adminActor) the rows of these tests name. The Do is an app's, the module's resources only; the rows in force in the database judge every write,
// and a refusal is the error of the call.
const adminActor = "00000000-0000-4000-8000-0000000000ad"

// ErrInvalidPassword is what AddUser returns for a password under 8 characters, over 1,024 bytes or among the most common ones.
var ErrInvalidPassword = errors.New("identity: " + passwordRule)

func asModule(ctx context.Context, pool *pgxpool.Pool, fn func(tx z0.Tx) error) error {
	h, opt := z0.WithPlugin(z0.Plugin{Name: handlerName})
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthClientSecret{}, OAuthGrant{}}, platformtest.Pools(pool), opt)
	if err != nil {
		return err
	}
	defer app.Close()
	return z0.Do(app.Context(ctx), z0.AsHandlerFor(h, z0.Principal{Actor: adminActor, Kind: z0.KindPerson}), fn)
}

// ClientSpec is a static client as a test makes it (AddClient): the fixture of what a seed record {"name", "resource": "oauth_client", "record"} makes at
// the first install, made as the module (the rows of the app admit the module's create). Trusted, NoPKCE and a person Ceiling are what the rows of a
// registrant never admit. A deploy has no such function: its static clients are seed records, and their secrets are made through the API.
type ClientSpec struct {
	// ID is the client_id: the test chooses it, or one is drawn.
	ID string
	// Secret is the client's secret (at least 32 characters when given; one is drawn for a method other than none): the module stores its sha256
	// digest only.
	Secret       string
	Name         string
	RedirectURIs []string
	// PostLogoutRedirectURIs are where a logout the client asked for may return to (RP-Initiated Logout): none is fine.
	PostLogoutRedirectURIs []string
	Scopes                 []string // the scopes a token of the client may carry
	Ceiling                string   // person, agent or service; empty is agent
	Method                 string   // none, client_secret_basic or client_secret_post; empty is none
	Trusted                bool     // skips the consent page, never the consent question
	NoPKCE                 bool     // a conformance client that does not send a challenge: it needs NoPKCEReason (ASVS 5.0 V10.4.6 L2 does not allow it)
	NoPKCEReason           string   // why PKCE is off: required
	Resource               string   // the https address of the resource server the client is (it needs a secret), "" for none
	// Actor is the id of the user a machine acts as: the client then signs in as itself (client_credentials). It needs a secret, an agent or
	// service ceiling, no redirect address and neither openid nor offline_access among its scopes. It never changes.
	Actor string
	// Signup is the sign-up mode of the client: closed, invitation_only or open (see [OAuthClient]). Required by clientRecord (AddClient gives closed).
	Signup string
}

var errNoPKCEReason = errors.New("identity: turning PKCE off for a client needs a reason (a client with pkce_required false does not meet ASVS 5.0 V10.4.6 L2: use it for a conformance client only)")

var errPublicPKCE = errors.New("identity: PKCE is never turned off for a public client (auth method none): it has no secret, so the challenge is all that proves it is the one that asked")

var errActorNotLive = errors.New("identity: the actor is the id of a live user")

// clientRecord judges a spec and makes the record of its client: the id, and for a client that authenticates its secret (the app's, or 32 random
// bytes, returned this once: createClient keeps its digest in the row of oauth_client_secret).
func clientRecord(s ClientSpec) (id, secret string, rec map[string]any, err error) {
	if s.Ceiling == "" {
		s.Ceiling = "agent"
	}
	if s.Method == "" {
		s.Method = authNone
	}
	if s.Name == "" || len(s.Name) > 100 {
		return "", "", nil, errors.New("identity: a client needs a name of at most 100 characters, plain text")
	}
	if !slices.Contains([]string{signupModeClosed, signupModeInvitationOnly, signupModeOpen}, s.Signup) {
		return "", "", nil, errors.New("identity: a client needs a sign-up mode, picked by whoever declares it: Signup is closed, invitation_only or open")
	}
	if s.NoPKCE && strings.TrimSpace(s.NoPKCEReason) == "" {
		return "", "", nil, errNoPKCEReason
	}
	if k := z0.ParseKind(s.Ceiling); k != z0.KindPerson && k != z0.KindAgent && k != z0.KindService {
		return "", "", nil, errors.New("identity: the ceiling is person, agent or service")
	}
	if s.Method != authNone && s.Method != authBasic && s.Method != authPost {
		return "", "", nil, errors.New("identity: the auth method is none, client_secret_basic or client_secret_post")
	}
	if s.NoPKCE && s.Method == authNone {
		return "", "", nil, errPublicPKCE
	}
	redirects := make([]any, len(s.RedirectURIs))
	for i, r := range s.RedirectURIs {
		redirects[i] = r
	}
	if s.Actor == "" { // a machine's redirects, ceiling, method and scopes are judged by the Hook of the client
		if err := checkRedirects(redirects); err != nil {
			return "", "", nil, err
		}
	}
	postLogout := make([]any, len(s.PostLogoutRedirectURIs))
	for i, r := range s.PostLogoutRedirectURIs {
		postLogout[i] = r
	}
	if err := checkPostLogout(postLogout, s.Method == authNone); err != nil {
		return "", "", nil, err
	}
	if id = s.ID; id == "" {
		id = randomID(24)
	}
	rec = map[string]any{
		"client_id": id, "name": s.Name, "redirect_uris": redirects, "allowed_scopes": strings.Join(s.Scopes, " "), "kind_ceiling": s.Ceiling,
		"token_endpoint_auth_method": s.Method, "pkce_required": !s.NoPKCE, "trusted": s.Trusted, "source": sourceStatic, "post_logout_redirect_uris": postLogout, "signup_mode": s.Signup,
	}
	if s.Method != authNone {
		if secret = s.Secret; secret == "" {
			secret = randomID(32)
		}
	}
	if s.Resource != "" {
		rec["resource"] = s.Resource
	}
	if s.Actor != "" {
		rec["actor_id"] = s.Actor
	}
	return id, secret, rec, nil
}

// createClient writes the record clientRecord made, in the Do of the module (the Hook admits the values only the module gives under its own
// write), and for a client that authenticates the row of its secret. The actor of a machine is a live user, read in the transaction that writes
// the client.
func createClient(tx z0.Tx, rec map[string]any, secret string) error {
	if actor, _ := rec["actor_id"].(string); actor != "" {
		var live bool
		if e := platform.SQL(tx).QueryRow(tx.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id::text = $1 AND disabled_at IS NULL AND deleted_at IS NULL)`, actor).Scan(&live); e != nil {
			return e
		}
		if !live {
			return errActorNotLive
		}
	}
	made, e := tx.Create("oauth_client", rec)
	if e != nil || secret == "" {
		return e
	}
	// The secret a test gives is written by SQL, the row and its digest together, in the same transaction: core draws the
	// value of a Digest field and shows it to a signed-in person only, and the start has none, so no write of the engine can hand it one. The
	// test owns this secret; a deploy has none: the rows of the app say who makes or regenerates one through the API.
	_, e = platform.SQL(tx).Exec(tx.Context(), `INSERT INTO oauth_client_secrets (id, version, created_at, updated_at, oauth_client_id, secret) VALUES (gen_random_uuid(), 1, now(), now(), $1, $2)`, made["id"], z0.DigestOf(secret))
	return e
}

// AddClient makes a static client as the module and returns its id and, for a client that authenticates, its secret.
//
// A spec that names no Signup gets closed (a fixture of a test that is not about the sign-up mode: the mode is required of a deploy, which picks
// one; a test of the mode names its own, and TestStaticClientNeedsSignupMode goes through New).
func AddClient(ctx context.Context, pool *pgxpool.Pool, s ClientSpec) (id, secret string, err error) {
	if s.Signup == "" {
		s.Signup = signupModeClosed
	}
	id, secret, rec, err := clientRecord(s)
	if err != nil {
		return "", "", err
	}
	if err = asModule(ctx, pool, func(tx z0.Tx) error { return createClient(tx, rec, secret) }); err != nil {
		return "", "", err
	}
	return id, secret, nil
}

// AddUser makes a user with a verified address and a password, as the module.
func AddUser(ctx context.Context, pool *pgxpool.Pool, email, password string) (Account, error) {
	key, err := EmailKey(email)
	if err != nil {
		return Account{}, err
	}
	if !passwordOK(password) {
		return Account{}, ErrInvalidPassword
	}
	hash, err := newHasher().make(ctx, password) // before the Do: it can run many times
	if err != nil {
		return Account{}, err
	}
	newID := newUUID()
	var id string
	var made bool
	err = asModule(ctx, pool, func(tx z0.Tx) error {
		id, made = "", false
		var e error
		id, made, e = tx.CreateIfAbsentOn("user", "email", map[string]any{"id": newID, "email": key, "email_verified_at": instant(tx)})
		if e != nil || !made {
			return e
		}
		_, e = platform.SQL(tx).Exec(tx.Context(), `INSERT INTO password (user_id, hash, changed_at) VALUES ($1, $2, now())`, id, hash)
		return e
	})
	if err != nil {
		return Account{}, err
	}
	if !made {
		return Account{}, ErrEmailTaken
	}
	return Account{ID: id, Email: key}, nil
}

// AddNonPerson makes a user who is no person (the actor of a machine client), as the module, with no password.
func AddNonPerson(ctx context.Context, pool *pgxpool.Pool, email string) (string, error) {
	key, err := EmailKey(email)
	if err != nil {
		return "", err
	}
	var id string
	err = asModule(ctx, pool, func(tx z0.Tx) (e error) {
		var made bool
		if id, made, e = createUser(tx, newUUID(), key, false, false, ""); e == nil && !made {
			e = ErrEmailTaken
		}
		return e
	})
	return id, err
}

// SetPassword is the one write of a password (setPassword) for the user id, in a SERIALIZABLE transaction of its own: errCannotAct when the
// user cannot log in.
func SetPassword(ctx context.Context, pool *pgxpool.Pool, id string) error {
	hash, err := newHasher().make(ctx, "a password of the test")
	if err != nil {
		return err
	}
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error { return wrote(tx.Exec(ctx, setPassword, id, hash)) })
}

var HoldPasswordRow, WaitForLocks = holdPasswordRow, waitForLocks

func (m *Identity) ExportedAccount(ctx context.Context, key string) (Account, string, bool, error) {
	return m.account(ctx, key)
}

var AdminURL, HostAhead = adminURL, hostAhead

// CountKeyDraws counts the private keys drawn until the test ends (a test that calls it is not parallel).
func CountKeyDraws(t interface{ Cleanup(func()) }) *atomic.Int64 {
	n, was := new(atomic.Int64), drawKey.Load()
	count := func(pool *pgxpool.Pool, alg string) (*jose.Private, error) {
		n.Add(1)
		if was != nil {
			return (*was)(pool, alg)
		}
		return jose.Generate(alg)
	}
	drawKey.Store(&count)
	t.Cleanup(func() { drawKey.Store(was) })
	return n
}

// MarkVerified is the proof of the address of the user id as the code of a verify makes it (win), in a transaction of its own (the cut's deletes
// included): it reports whether the address was proved (a verified or an unknown user: no).
func (m *Identity) MarkVerified(ctx context.Context, id string, signup bool) (changed bool, err error) {
	err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		changed = false
		var key string
		if e := platform.SQL(tx).QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, id).Scan(&key); e != nil {
			return nil
		}
		out, _, e := m.win(ctx, tx, PurposeVerify, key, id, signup, "", kept{})
		changed = out == outcomeProved
		return e
	})
	return changed, err
}

// ActUser makes the action of the user id as the module's own code does: in one Do of the module itself (a confirmed fact needs no row).
func (m *Identity) ActUser(ctx context.Context, id, action string, set map[string]any) error {
	return z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error { return actUser(tx, id, action, set) })
}

// Collect runs the module's collection of the garbage of an action of an administrator on the user id, as the outbox delivers it (a test runs it twice, or late).
func (m *Identity) Collect(ctx context.Context, id, action string) error {
	return m.collect(ctx, nil, z0.Event{RecordID: id, Action: action})
}

// CallerTx runs callerTx as a route does, for the user and the access token given, as the module itself; fn is the route's own work.
func (m *Identity) CallerTx(w http.ResponseWriter, r *http.Request, user, tokenID string, fn func(z0.Tx) error) {
	m.callerTx(w, r, caller{id: user, tokenID: tokenID}, false, "the test's write", z0.AsHandler(m.self), func(tx z0.Tx, _ tokenRow) (*factorNo, error) { return nil, fn(tx) })
}

// SetRegistration turns dynamic registration on or off and sets its throttle and its cap, before an app is built on the module.
func (m *Identity) SetRegistration(on bool, rate, maxClients int) {
	m.reg.dcr.Default, m.reg.dcrRate.Default, m.reg.dcrMax.Default = on, rate, maxClients
}

// SetRegistrationPerAddress sets how many registered clients one address may have.
func (m *Identity) SetRegistrationPerAddress(n int) { m.reg.dcrPerIP.Default = n }

// Judge runs the judge of a second factor in a Do of the module's handler (the secret opens for it alone: ctx is the app's, appCtx) and,
// after the commit, tells a spent recovery code through the bounded mail, as the callers of secondFactor tell it in their own (NIST SP 800-63B-4 4.2).
func (m *Identity) Judge(ctx context.Context, userID, code, recovery string) (ok bool, err error) {
	var used string
	err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) (e error) {
		j, e := m.secondFactor(ctx, dtx, userID, code, recovery)
		ok, used = j.ok, j.used
		return e
	})
	if err == nil && used != "" {
		m.mail(ctx, Message{To: used, Purpose: PurposeRecoveryCodeUsed})
	}
	return ok, err
}

// ResetFactor is the whole factor reset of the user as the module makes it in the override's transaction (after the rows judged the
// administrator), and says whether the user had a factor, which the person is told of.
func (m *Identity) ResetFactor(ctx context.Context, user string) (had bool, err error) {
	err = z0.Do(ctx, z0.AsHandler(m.self), func(dtx z0.Tx) (e error) { had, e = m.resetFactorsOf(dtx, user); return e })
	return had, err
}

// TOTPCode is the code of a step, and TOTPStepSQL the step of the database's clock.
func TOTPCode(secret []byte, step int64) string { return hotp(secret, uint64(step), totpDigits) } // #nosec G115 -- a test's step

const TOTPStepSQL = totpStepSQL

// Prune is the module's job of the hourly loop, run by a test on its own (the loop calls it as the plugin's Prune).
func (m *Identity) Prune(ctx context.Context) (int64, error) { return m.prune(ctx) }

// PruneAttempts is one tick of the pruning goroutine, which has no context of an app.
func (m *Identity) PruneAttempts() error { return m.thr.pruneAttempts(context.Background()) }

// AddNextKey is the module's own create of the next key, which the scheduled rotation makes.
func (m *Identity) AddNextKey(ctx context.Context, alg string) (string, error) {
	return m.addNextKey(ctx, alg)
}

// Rotate is the module's own rotation, which the schedule makes.
func (m *Identity) Rotate(ctx context.Context, alg string) (string, error) {
	return m.rotateKey(ctx, alg)
}

// PastMarks waits until the clock of this process has passed every mark of a user. A mark takes the clock of the database and a login the clock of the
// app, and the two may differ by some milliseconds (a database in a virtual machine); a login that is not above a mark is refused, as it must be. It
// waits a second at most, so a mark that is wrongly ahead still fails the test.
func PastMarks(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		var past bool
		if err := pool.QueryRow(context.Background(), `SELECT coalesce(max(greatest(sessions_valid_after, credentials_changed_at, factors_reset_at)) < $1, true) FROM users`, time.Now()).Scan(&past); err != nil {
			t.Fatal(err)
		}
		if past {
			return
		}
	}
}

// SendInvitation is what the event of an invitation runs, for a test that delivers it again.
func (m *Identity) SendInvitation(ctx context.Context, id string) error {
	return m.sendInvitation(ctx, id)
}

// PastMark waits until this machine's clock, which stamps a consent, is past the mark of the client: a consent at or below it is refused, and the clock of the
// database may lead.
func PastMark(t *testing.T, pool *pgxpool.Pool, client string) {
	t.Helper()
	var mark time.Time
	if err := pool.QueryRow(context.Background(), `SELECT greatest(identity.client_mark($1), 'epoch')`, client).Scan(&mark); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(mark) + time.Millisecond)
}

// PutClient makes a public or confidential client as the module without generating a secret.
func (m *Identity) PutClient(spec ClientSpec) error {
	_, _, record, err := clientRecord(spec)
	if err != nil {
		return err
	}
	return z0.Do(*m.app.Load(), z0.AsHandler(m.self), func(tx z0.Tx) error {
		_, _, err := tx.CreateIfAbsentOn("oauth_client", "client_id", record)
		return err
	})
}

// MakeUserWithKey sends the address as given to the Hook.
func (m *Identity) MakeUserWithKey(key string) error {
	_, err := m.newUser(*m.app.Load(), key, false, true)
	return err
}
