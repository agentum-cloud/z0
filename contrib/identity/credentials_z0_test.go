// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

// A change of credentials (a password reset, the proof of an address that was not verified) stamps users.credentials_changed_at in the commit that
// makes it, and the verifier of a key refuses a key made before the stamp: whatever the number of keys, and whatever happens to the deletes after.

// credRig is an app with one user, ann, three keys she minted, and copies of the first key made by SQL (the copies are keys of the same user, with
// a digest of their own that nobody holds: only their number matters).
type credRig struct {
	r     *tokRig
	mails inbox
	id    string
	tk    map[string]any
	keys  []string
}

const credEmail = "ann@example.com"

func newCreds(t *testing.T, copies int, appOpts []z0.Option) *credRig {
	t.Helper()
	return newTracedCreds(t, copies, nil, appOpts)
}

// newTracedCreds is newCreds on a pool whose statements tr sees (nil: none).
func newTracedCreds(t *testing.T, copies int, tr pgx.QueryTracer, appOpts []z0.Option) *credRig {
	t.Helper()
	mails := make(inbox, 20)
	r := newTracedRig(t, tr, nil, mails.send, appOpts)
	id, tk := r.user(t, credEmail)
	<-mails
	c := &credRig{r: r, mails: mails, id: id, tk: tk}
	for i := 0; i < 3; i++ {
		c.keys = append(c.keys, s(r.mint(t, s(tk, "access_token"), `{"name":"k","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201), "key"))
	}
	if copies > 0 {
		c.copyKey(t, copies, "")
	}
	if copies+3 >= 100 { // past the shipped key-limit of one user: the limit is not these tests' subject
		narrow(t, r.srv.URL, identity.ShippedEntry("api_key", identity.Drop("key-limit")))
	}
	return c
}

// copyKey inserts n copies of the first key of the user; a digest is the lowercase hex of a token's SHA-256 (n copies need "" and get digests nobody
// holds), and a copy made with a digest is made after the stamp of the user: created_at is now() of the database, or one second after the stamp when
// that is later (the stamp is the instant of the Do of the app's clock, which the database's clock, a few milliseconds behind it in a container,
// has not yet reached: a key of now() would be one made before the stamp, and the verifier is right to refuse it).
func (c *credRig) copyKey(t *testing.T, n int, digest string) {
	t.Helper()
	extra := `jsonb_build_object('id', gen_random_uuid(), 'digest', encode(sha256(g::text::bytea), 'hex'))`
	args := []any{n}
	if digest != "" {
		extra = `jsonb_build_object('id', gen_random_uuid(), 'digest', $2::text, 'created_at', to_jsonb(greatest(now(), (SELECT credentials_changed_at FROM users WHERE id = k.actor_id) + interval '1 second')))`
		args = append(args, digest)
	}
	// the first key, live or deleted (a cut deletes every key of the user), copied live
	if _, err := c.r.pool.Exec(context.Background(), `INSERT INTO api_keys SELECT (jsonb_populate_record(NULL::api_keys, to_jsonb(k) || `+extra+` || jsonb_build_object('deleted_at', NULL, 'deleted_by', NULL))).*
		FROM api_keys k, generate_series(1, $1::int) g WHERE k.id = (SELECT id FROM api_keys ORDER BY created_at, id LIMIT 1)`, args...); err != nil {
		t.Fatal(err)
	}
}

// reset runs the whole reset of ann's password and answers its status and body. A 503 is a bounded refusal that changed nothing (no hash slot
// free in a second, or a Do of many keys the database could not serialize within its budget on a loaded machine): the proof is sent again.
func (c *credRig) reset(t *testing.T, pw string) (int, map[string]any) {
	t.Helper()
	ch, code := c.r.ask(t, c.mails, credEmail, "reset")
	status, body := c.r.prove(t, ch, credEmail, "reset", code, pw)
	for end := time.Now().Add(pgtest.Patience); status == http.StatusServiceUnavailable && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		status, body = c.r.prove(t, ch, credEmail, "reset", code, pw)
	}
	return status, body
}

// works says the key authenticates.
func (c *credRig) works(t *testing.T, key string) bool {
	t.Helper()
	code, _, _ := c.r.do(t, "GET", "/notes", key, "")
	return code == 200
}

func (c *credRig) live(t *testing.T) int {
	t.Helper()
	return c.r.count(t, `SELECT count(*) FROM api_keys WHERE deleted_at IS NULL`)
}

// RT99 (a) and SetWrite (no cap of writes): a reset of a user with 1,001 keys, past the old cap of a thousand writes and three pages of the set's
// list, deletes every one of them in its own transaction (Offboard cut_is_set_delete), one outbox row each, all of the one request: at its answer
// none is live (GET /api_keys shows none) and none authenticates. A key made after the reset authenticates, and Prune keeps it. (5,000 members in
// one write is the engine's TestASetOf5000IsOneWrite: over REST a set is bounded by the request's deadline.)
//
//testhygiene:serial a reset of 1,001 keys is one long SERIALIZABLE transaction, which the writes of the parallel tests would abort
func TestAResetDeletesEveryKeyInItsOwnTransaction(t *testing.T) {
	c := newCreds(t, 998, []z0.Option{identity.Heard("keys", "api_key")})
	ctx := context.Background()
	if n := c.live(t); n != 1001 {
		t.Fatalf("%d live keys before the reset, want 1001", n)
	}
	code, body := c.reset(t, "a brand new password")
	if code != 200 {
		t.Fatalf("the reset: %d %v", code, body)
	}
	if n := c.live(t); n != 0 {
		t.Errorf("%d live keys at the answer of the reset, want 0", n)
	}
	for i, k := range c.keys {
		if c.works(t, k) {
			t.Errorf("key %d authenticates after the reset", i)
		}
	}
	var rows, requests int
	if err := c.r.pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT request_id) FROM z0_outbox WHERE resource = 'api_key' AND op = 'delete' AND handler = 'keys'`).Scan(&rows, &requests); err != nil {
		t.Fatal(err)
	}
	if rows != 1001 || requests != 1 {
		t.Errorf("%d outbox rows of a delete in %d requests, want 1001 in one", rows, requests)
	}
	fresh := s(c.r.mint(t, s(body, "access_token"), `{"name":"after","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201), "key")
	if !c.works(t, fresh) {
		t.Error("a key made after the reset does not authenticate")
	}
	if _, err := c.r.m.Prune(c.r.app.Context(ctx)); err != nil {
		t.Fatal(err)
	}
	if n := c.live(t); n != 1 || !c.works(t, fresh) {
		t.Errorf("%d live keys after Prune, want only the key made after the reset, live", n)
	}
}

// onOtpLock runs fn once, at the first statement that locks the user of a challenge (the first of the Do of a proof), before it is sent: what fn
// commits is in the snapshot of that Do.
type onOtpLock struct {
	fn   atomic.Value // func()
	once sync.Once
}

func (o *onOtpLock) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "FOR NO KEY UPDATE") && strings.Contains(d.SQL, "FROM otp") {
		if f, _ := o.fn.Load().(func()); f != nil {
			o.once.Do(f)
		}
	}
	return ctx
}

func (*onOtpLock) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// the engine's writes go in a batch: the statements queued are tested before the batch is sent
func (o *onOtpLock) TraceBatchStart(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	for _, q := range d.Batch.QueuedQueries {
		o.TraceQueryStart(ctx, c, pgx.TraceQueryStartData{SQL: q.SQL})
	}
	return ctx
}
func (*onOtpLock) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (*onOtpLock) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

// insertKeyCopy inserts, on q, a copy of the first live key of the user with the digest of crafted and the creation instant createdAt (an SQL
// expression): a key made by a replica whose clock is ahead, or by a mint that started after the reset started.
func insertKeyCopy(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, crafted, createdAt string) error {
	sum := sha256.Sum256([]byte(crafted))
	_, err := q.Exec(ctx, `INSERT INTO api_keys SELECT (jsonb_populate_record(NULL::api_keys, to_jsonb(k) || jsonb_build_object('id', gen_random_uuid(), 'digest', $1::text, 'created_at', to_jsonb(`+createdAt+`)))).*
		FROM api_keys k WHERE k.id = (SELECT id FROM api_keys WHERE deleted_at IS NULL ORDER BY created_at, id LIMIT 1)`, hex.EncodeToString(sum[:]))
	return err
}

// A key committed before the reset whose creation instant is after the reset's instant (a replica whose clock is ahead) stops at the commit of the
// reset like the others and is deleted by it (Offboard.cut_ends_all: by the floor, the user's keys and the keys at or below the cut are one set).
func TestAKeyMadeAfterTheResetsInstantStopsAtTheResetAndIsPruned(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 0, nil)
	crafted := "z0k_B" + strings.Repeat("A", 42)
	if err := insertKeyCopy(context.Background(), c.r.pool, crafted, `now() + interval '2 seconds'`); err != nil {
		t.Fatal(err)
	}
	if !c.works(t, crafted) {
		t.Fatal("the key made by the replica ahead does not authenticate before the reset")
	}
	if code, body := c.reset(t, "a brand new password"); code != 200 {
		t.Fatalf("the reset: %d %v", code, body)
	}
	if c.works(t, crafted) {
		t.Error("a key made after the instant of the reset authenticates after it")
	}
	if n := c.live(t); n != 0 {
		t.Errorf("%d live keys at the answer of the reset, want none (the key of the clock ahead included)", n)
	}
}

// A key minted, with the session of before, after the reset's Do started and committed before the reset's transaction takes its snapshot, is
// read by the reset: it stops at the commit although its creation instant is after the reset's, and the reset deletes it.
func TestAKeyMintedWhileTheResetStartsStopsAtTheReset(t *testing.T) {
	t.Parallel()
	tr := &onOtpLock{}
	c := newTracedCreds(t, 0, tr, nil)
	ch, code := c.r.ask(t, c.mails, credEmail, "reset")
	minted := make(chan string, 1)
	tr.fn.Store(func() {
		_, out, _ := c.r.do(t, "POST", "/api_keys", s(c.tk, "access_token"), `{"name":"racing","kind":"agent","scopes":"notes:read notes:list","audience":"`+resource+`"}`)
		minted <- s(out, "digest")
	})
	if status, body := c.r.prove(t, ch, credEmail, "reset", code, "a brand new password"); status != 200 {
		t.Fatalf("the reset: %d %v", status, body)
	}
	var key string
	select {
	case key = <-minted:
	default:
	}
	if !strings.HasPrefix(key, "z0k_") {
		t.Fatal("the key was not minted while the reset ran")
	}
	if c.works(t, key) {
		t.Error("a key minted while the reset ran authenticates after it")
	}
	if n := c.live(t); n != 0 {
		t.Errorf("%d live keys at the answer of the reset, want none", n)
	}
}

// A mint that read the user before the reset and inserts its key after the reset's read of the keys of the user cannot commit: the reset reads
// the keys through its transaction, so of the two one aborts (SERIALIZABLE), and no key of before the commit is left to authenticate after it.
func TestAMintRacingTheResetAbortsOneOfTheTwo(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 0, nil)
	ctx := context.Background()
	mint, err := c.r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mint.Rollback(ctx) }()
	var stamp *time.Time
	if err := mint.QueryRow(ctx, `SELECT credentials_changed_at FROM users WHERE id = $1`, c.id).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	if code, body := c.reset(t, "a brand new password"); code != 200 {
		t.Fatalf("the reset: %d %v", code, body)
	}
	err = insertKeyCopy(ctx, mint, "z0k_C"+strings.Repeat("A", 42), `now()`)
	if err == nil {
		err = mint.Commit(ctx)
	}
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "40001" {
		t.Errorf("the mint that read the user before the reset and wrote its key after: %v, want a serialization failure", err)
	}
}

// Offboard mint_at_cut_breaks: a mint stamped at or below its user's cut (a replica whose clock lags the cut, here a cut an hour ahead) is refused by
// the trigger that reads the user row in the mint's transaction, and writes no key.
func TestAMintAtOrBelowTheCutIsRefused(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 0, nil)
	c.r.sql(t, `UPDATE users SET credentials_changed_at = now() + interval '1 hour' WHERE id = $1`, c.id)
	if code, out, _ := c.r.do(t, "POST", "/api_keys", s(c.tk, "access_token"), `{"name":"late","kind":"agent","scopes":"notes:read notes:list","audience":"`+resource+`"}`); code < 400 {
		t.Errorf("a mint at or below the cut: %d %v, want a refusal", code, out)
	}
	if n := c.live(t); n != 3 {
		t.Errorf("%d live keys, want the 3 of before", n)
	}
}

// Offboard (a pending key's activate is not modelled: this Go test): the activate of a pending key stamped at or below its user's cut (a cut an
// hour ahead, as a replica whose clock lags it) is refused by the same trigger, in the activate's transaction: no value is shown and the key stays
// pending, with no digest.
func TestAnActivateAtOrBelowTheCutIsRefused(t *testing.T) {
	t.Parallel()
	r := pendingRig(t)
	annID, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	pending := s(r.mint(t, acc, keyBody("agent"), 201), "id")
	setTable(t, r.srv.URL, "api_key", rowsTable("", allowAllRow))
	r.sql(t, `UPDATE users SET credentials_changed_at = now() + interval '1 hour' WHERE id = $1`, annID)
	_, _, h := r.do(t, "GET", "/api_keys/"+pending, acc, "")
	if c, out, _ := r.do(t, "POST", "/api_keys/"+pending+"/activate", acc, "{}", "If-Match", h.Get("ETag")); c < 400 || s(out, "digest") != "" {
		t.Errorf("an activate at or below the cut: %d %v, want a refusal and no value", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+pending+`' AND status = 'pending' AND digest IS NULL AND deleted_at IS NULL`); n != 1 {
		t.Error("the key is not pending with no digest after a refused activate")
	}
}

// A key made at the very instant of the stamp is refused by the verifier, and Prune ends it.
func TestAKeyMadeAtTheStampIsRefusedAndPruned(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 0, nil)
	ctx := context.Background()
	if _, err := c.r.pool.Exec(ctx, `UPDATE users SET credentials_changed_at = (SELECT max(created_at) FROM api_keys WHERE actor_id = users.id) WHERE id = $1`, c.id); err != nil {
		t.Fatal(err)
	}
	if _, err := c.r.pool.Exec(ctx, `UPDATE api_keys SET created_at = (SELECT credentials_changed_at FROM users WHERE id = actor_id) WHERE actor_id = $1::uuid`, c.id); err != nil {
		t.Fatal(err)
	}
	for i, k := range c.keys {
		if c.works(t, k) {
			t.Errorf("key %d, made at the instant of the stamp, authenticates", i)
		}
	}
	if _, err := c.r.m.Prune(c.r.app.Context(ctx)); err != nil {
		t.Fatal(err)
	}
	if n := c.live(t); n != 0 {
		t.Errorf("%d live keys after Prune, want the 3 made at the stamp ended", n)
	}
}

// The logout of everything (the proof of an address that was not verified) deletes the 1,500 keys of before in its own transaction: none is live
// or authenticates at its commit, a key made after does, and Prune keeps that one.
func TestTheLogoutOfEverythingLeavesNoOldKeyAuthenticating(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 1497, nil)
	ctx := context.Background()
	if _, err := c.r.pool.Exec(ctx, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, c.id); err != nil {
		t.Fatal(err)
	}
	changed, err := c.r.m.MarkVerified(c.r.app.Context(ctx), c.id, false)
	if err != nil || !changed {
		t.Fatalf("MarkVerified: %v %v", changed, err)
	}
	if n := c.live(t); n != 0 {
		t.Errorf("%d live keys after the Do, want 0", n)
	}
	for i, k := range c.keys {
		if c.works(t, k) {
			t.Errorf("key %d authenticates after the logout of everything", i)
		}
	}
	crafted := "z0k_" + strings.Repeat("A", 43)
	sum := sha256.Sum256([]byte(crafted))
	c.copyKey(t, 1, hex.EncodeToString(sum[:])) // a key made after the stamp
	if !c.works(t, crafted) {
		t.Error("a key made after the logout of everything does not authenticate")
	}
	if _, err := c.r.m.Prune(c.r.app.Context(ctx)); err != nil {
		t.Fatal(err)
	}
	if n := c.live(t); n != 1 || !c.works(t, crafted) {
		t.Errorf("after Prune %d live keys, the key made after works: %v; want 1 and true", n, c.works(t, crafted))
	}
}

// The outbox rows of a revoke of a key, a reset and Prune are the module's deletes (op delete, no actor), one for each key, and the stamp is one
// patch of the user, the module's own confirmed fact (no actor; the record is the user).
func TestTheKeysTheModuleEndsLeaveOutboxRows(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 0, []z0.Option{identity.Heard("keys", "api_key", "user")})
	deletes := func() int {
		return c.r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'api_key' AND op = 'delete' AND (actor IS NULL OR actor = '') AND handler = 'keys'`)
	}
	if code, _, _ := c.r.do(t, "POST", "/auth/revoke", "", "token="+c.keys[0]); code != 200 || c.works(t, c.keys[0]) {
		t.Fatalf("the revoke of a key: %d", code)
	}
	if n := deletes(); n != 1 {
		t.Errorf("%d outbox rows after the revoke of a key, want 1", n)
	}
	code, body := c.reset(t, "a brand new password")
	if code != 200 {
		t.Fatalf("the reset: %d %v", code, body)
	}
	if n := deletes(); n != 3 { // the revoked one and the two the reset ended
		t.Errorf("%d outbox rows after the reset, want 3", n)
	}
	if n := c.r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'user' AND op = 'patch' AND (actor IS NULL OR actor = '') AND internal_by = 'identity' AND record_id = '`+c.id+`' AND handler = 'keys'`); n != 1 {
		t.Errorf("%d outbox rows of the patch of the user the reset made (no actor, internal_by identity), want 1", n)
	}
	fresh := s(c.r.mint(t, s(body, "access_token"), `{"name":"after","kind":"agent","scopes":["notes:read","notes:list"],"audience":["`+resource+`"]}`, 201), "key")
	if _, err := c.r.pool.Exec(context.Background(), `UPDATE api_keys SET expires_at = now() - interval '1 day' WHERE digest = $1`, hex.EncodeToString(digestOfToken(fresh))); err != nil {
		t.Fatal(err)
	}
	if _, err := c.r.m.Prune(c.r.app.Context(context.Background())); err != nil {
		t.Fatal(err)
	}
	if n := deletes(); n != 4 {
		t.Errorf("%d outbox rows after Prune, want 4", n)
	}
	if n := c.r.count(t, `SELECT count(*) FROM api_keys k WHERE k.deleted_at IS NOT NULL AND NOT EXISTS
		(SELECT 1 FROM z0_outbox o WHERE o.resource = 'api_key' AND o.op = 'delete' AND o.record_id = k.id)`); n != 0 {
		t.Errorf("%d deleted keys have no outbox row", n)
	}
}

func digestOfToken(token string) []byte { d := sha256.Sum256([]byte(token)); return d[:] }

// The module's proof of the user is its own confirmed fact (Handler.Confirms): a row that denies the confirmed actions (userConfirms) of every user
// refuses nothing of it. The reset commits (200), the new password logs in, the old one does not, the keys stop and the user has its stamp, with
// no row of the application for the proof at all.
func TestADenyRowCannotRefuseTheModulesProofOfTheUser(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 0, nil)
	deny := `{"key":"no-facts","when":{"all":[{"field":"$request.action","in":["verify_email","confirm_email_change","confirm_authenticator","remove_authenticator"]}]},"then":{"effect":"deny"}}`
	setTable(t, c.r.srv.URL, "user", rowsTable("", deny, ownUserRow, moduleWritesUser, moduleReadsUsers))
	if code, body := c.reset(t, "a brand new password"); code != 200 {
		t.Fatalf("the reset under a deny row for the proof: %d %v, want 200", code, body)
	}
	if code, _ := c.r.login(t, credEmail, "a brand new password"); code != 200 {
		t.Errorf("the new password of the reset: %d", code)
	}
	if code, _ := c.r.login(t, credEmail, "correct horse battery"); code != 401 {
		t.Errorf("the old password after the reset: %d", code)
	}
	for i, k := range c.keys {
		if c.works(t, k) {
			t.Errorf("key %d authenticates after the reset", i)
		}
	}
	if n := c.r.count(t, `SELECT count(*) FROM users WHERE credentials_changed_at IS NOT NULL`); n != 1 {
		t.Errorf("%d users stamped by the reset, want 1", n)
	}
}

// Offboard.cut_all_or_nothing (the ruling on H-1, fail closed): the deletes of the keys are the reset's own transaction, so a row that refuses the
// module's delete of one key fails the reset WHOLE: no 200, no stamp, the old password still logs in and the new one does not, every key of before
// is live and authenticates, and the refusal is logged at error level (a setup fault: the module's Needs give it the delete). Prune answers the
// refusal too.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARowThatRefusesTheModulesDeleteOfAKeyFailsTheResetWhole(t *testing.T) {
	out := logInto(t)
	c := newCreds(t, 0, nil)
	// the deny names a field of the record: a version that denies the module's delete of every key is refused at its activation (its Need)
	deny := `{"key":"no-module","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"actor_id","eq":"` + c.id + `"}]},"then":{"effect":"deny"}}`
	setTable(t, c.r.srv.URL, "api_key", rowsTable("", deny, ownKeyReads, ownKeyWrites, personMints, personActivates, loginRequiredKeyRow, moduleEndsKeys))
	if code, body := c.reset(t, "a brand new password"); code < 400 {
		t.Fatalf("the reset under a deny row for the module's key delete: %d %v, want a failure", code, body)
	}
	if code, _ := c.r.login(t, credEmail, "a brand new password"); code == 200 {
		t.Error("the new password of a failed reset logs in")
	}
	if code, _ := c.r.login(t, credEmail, "correct horse battery"); code != 200 {
		t.Errorf("the old password after a failed reset: %d, want 200", code)
	}
	for i, k := range c.keys {
		if !c.works(t, k) {
			t.Errorf("key %d does not authenticate after a failed reset", i)
		}
	}
	if n := c.live(t); n != 3 {
		t.Errorf("%d live keys, want the 3 of before", n)
	}
	if n := c.r.count(t, `SELECT count(*) FROM users WHERE id = '`+c.id+`' AND credentials_changed_at IS NOT NULL`); n != 0 {
		t.Error("a failed reset stamped the user")
	}
	if got := out.String(); !strings.Contains(got, "api_key") || !strings.Contains(got, "level=ERROR") {
		t.Errorf("the refused delete is not logged at error level with the resource:\n%s", got)
	}
	if _, err := c.r.m.Prune(c.r.app.Context(context.Background())); err != nil {
		t.Errorf("Prune with no key to end: %v", err)
	}
}

// The use of a key (which writes last_used_at) does not wait for a revoke in flight and never brings back a key the revoke deleted; a use
// racing revokes answers 200 or 401 and nothing else, and the key is dead after.
func TestTheUseOfAKeyRacingItsRevoke(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 0, nil)
	ctx := context.Background()
	var kid string
	if err := c.r.pool.QueryRow(ctx, `SELECT id::text FROM api_keys ORDER BY created_at, id LIMIT 1`).Scan(&kid); err != nil {
		t.Fatal(err)
	}
	// a revoke in flight holds the row: the use is answered without waiting and writes nothing
	tx, err := c.r.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM api_keys WHERE id = $1 FOR UPDATE`, kid); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() { done <- c.works(t, c.keys[0]) }()
	select {
	case ok := <-done:
		if !ok {
			t.Error("the use of a key whose revoke is in flight was refused")
		}
	case <-time.After(pgtest.Patience):
		t.Error("the use of a key waited for the revoke in flight")
	}
	if _, err := tx.Exec(ctx, `UPDATE api_keys SET deleted_at = now(), version = version + 1 WHERE id = $1`, kid); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if c.works(t, c.keys[0]) {
		t.Error("a deleted key authenticates")
	}
	if n := c.r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+kid+`' AND deleted_at IS NOT NULL AND last_used_at IS NULL`); n != 1 {
		t.Error("the use of the key while its revoke was in flight wrote to the row, or the revoke is lost")
	}
	// uses and revokes of the other two keys at the same time
	var wg sync.WaitGroup
	codes := make(chan int, 40)
	for _, k := range c.keys[1:] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, _, _ := c.r.do(t, "POST", "/auth/revoke", "", "token="+k); code != 200 {
				codes <- code
			}
		}()
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				code, _, _ := c.r.do(t, "GET", "/notes", k, "")
				if code != 200 && code != 401 {
					codes <- code
				}
			}()
		}
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		t.Errorf("a use or a revoke racing the other answered %d, want 200 (a use also 401)", code)
	}
	for i, k := range c.keys {
		if c.works(t, k) {
			t.Errorf("key %d authenticates after its revoke", i)
		}
	}
}

// No write through the API sets the stamp, whatever the rows of the users say: a person who may write every member of a user is refused when the
// body names it, on a patch and on a create, and the column stays empty.
func TestNoWriteThroughTheApiSetsTheStamp(t *testing.T) {
	t.Parallel()
	c := newCreds(t, 0, nil)
	narrow(t, c.r.srv.URL, tableOf("user", "", allowAllRow))
	acc := s(c.tk, "access_token")
	_, _, h := c.r.do(t, "GET", "/users/"+c.id, acc, "")
	code, body, _ := c.r.do(t, "PATCH", "/users/"+c.id, acc, `{"credentials_changed_at":"2020-01-01T00:00:00Z"}`, "If-Match", h.Get("ETag"))
	if code < 400 || code >= 500 || !strings.Contains(strings.ToLower(jsonOfAny(body)), "credentials_changed_at") {
		t.Errorf("a patch that names the stamp: %d %v", code, body)
	}
	code, body, _ = c.r.do(t, "POST", "/users", acc, `{"email":"bob@example.com","email_key":"bob@example.com","credentials_changed_at":"2020-01-01T00:00:00Z"}`)
	if code < 400 || code >= 500 {
		t.Errorf("a create that names the stamp: %d %v", code, body)
	}
	if n := c.r.count(t, `SELECT count(*) FROM users WHERE credentials_changed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d users have a stamp set through the API", n)
	}
}

func jsonOfAny(v any) string { b, _ := json.Marshal(v); return string(b) }

// A database without the column of the stamp is refused at the start of the app, naming the column: core's check of the declarations.
func TestTheStartNeedsTheStampColumn(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test drops a column
	pool := identity.NewDB(t, nil)
	if _, err := pool.Exec(context.Background(), `ALTER TABLE users DROP COLUMN credentials_changed_at CASCADE`); err != nil { // with the trigger of the factor set that reads it
		t.Fatal(err)
	}
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	app, err := identity.NewApp(m.Resources(), m.Plugin(), z0.WithPool(pool), z0.WithAuth(resource, m.Verify, m.Issuer()), z0.WithSeed([]byte(identity.ShippedSeed(m, nil, nil))))
	if err == nil {
		app.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "credentials_changed_at") {
		t.Errorf("the start on a database without the column: %v", err)
	}
}
