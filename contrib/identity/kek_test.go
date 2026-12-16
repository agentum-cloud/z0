// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

// The change of the module's key encryption key (the second factors'): both keys open, only the current one seals, Rewrap re-seals every sealed row.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

const kekIssuer = "https://id.example.com"

// factor stores a confirmed TOTP factor of a new user, sealed by m, and returns the user and the secret.
func factor(t *testing.T, m *Module, email string) (id string, secret []byte) {
	t.Helper()
	operatorReady(m.pool) // the rows of the operator are in force before AddUser (a module with no helper's app: the test did it)
	a, err := AddUser(context.Background(), m.pool, email, "hunter2hunter2")
	if err != nil {
		t.Fatal(err)
	}
	secret = make([]byte, 20)
	_, _ = rand.Read(secret)
	sealed, err := m.seal(a.ID, "totp", secret)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, m.pool, `INSERT INTO identity.mfa (user_id, sealed) VALUES ($1, $2)`, a.ID, sealed)
	exec(t, m.pool, `UPDATE users SET mfa_confirmed_at = now() WHERE id = $1`, a.ID)
	return a.ID, secret
}

func text(t *testing.T, pool *pgxpool.Pool, q string, args ...any) (s string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func sealedOf(t *testing.T, pool *pgxpool.Pool, id string) string {
	t.Helper()
	return text(t, pool, `SELECT sealed FROM identity.mfa WHERE user_id = $1`, id)
}

// totpWorks says the module accepts the code of the secret at the database's step now (the factor's used steps forgotten first).
func totpWorks(t *testing.T, m *Module, id string, secret []byte) bool {
	t.Helper()
	exec(t, m.pool, `UPDATE identity.mfa SET last_step = 0, failures = 0 WHERE user_id = $1`, id)
	var step int64
	if err := m.pool.QueryRow(context.Background(), `SELECT `+totpStepSQL).Scan(&step); err != nil {
		t.Fatal(err)
	}
	ok, err := m.Judge(context.Background(), id, TOTPCode(secret, step), "")
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// everyFactorOpensUnder fails unless every sealed second factor opens under k alone.
func everyFactorOpensUnder(t *testing.T, pool *pgxpool.Pool, k []byte) {
	t.Helper()
	m := &Module{opt: options{kek: k}}
	rows, err := pool.Query(context.Background(), `SELECT user_id::text, sealed FROM identity.mfa`)
	if err != nil {
		t.Fatal(err)
	}
	var id, sealed string
	if _, err := pgx.ForEachRow(rows, []any{&id, &sealed}, func() error {
		if _, err := m.open(id, "totp", sealed); err != nil {
			t.Errorf("the factor of %s does not open under the new key alone", id)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The switch from one key encryption key of the module to another, with a second factor: the start of a module with both keys seals it again,
// the codes are judged before and after, and afterwards the new key alone does. The signing keys are core's (private_enc is a Secret field):
// the module's key never seals one, and core's rewrap is tested with core (TestRewrapAfterARotation).
func TestRewrapMovesEveryRowToTheNewKey(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	older, newer := kek(t), kek(t)
	first := provider(t, pool, kekIssuer, WithKeyEncryptionKey(older), WithJWKSMaxAge(0))
	id, secret := factor(t, first, "a@example.com")
	keys := text(t, pool, `SELECT string_agg(concat_ws(' ', id, version, private_enc), ',' ORDER BY id) FROM signing_keys`)
	both := provider(t, pool, kekIssuer, WithKeyEncryptionKey(newer), WithPreviousKeyEncryptionKeys(kek(t), older))
	appCtx(both) // the start of its app rewraps the factors
	if !totpWorks(t, both, id, secret) {
		t.Fatal("a code is refused after the start")
	}
	if n, unopened, err := both.Rewrap(appCtx(both)); err != nil || n != 0 || len(unopened) != 0 {
		t.Fatalf("the start left rows to rewrap: %d %v %v", n, unopened, err)
	}
	if now := text(t, pool, `SELECT string_agg(concat_ws(' ', id, version, private_enc), ',' ORDER BY id) FROM signing_keys`); now != keys {
		t.Errorf("the module's rewrap wrote a signing key:\n%s\n%s", keys, now)
	}
	everyFactorOpensUnder(t, pool, newer)
	// the same plaintext: the new key alone judges
	alone := provider(t, pool, kekIssuer, WithKeyEncryptionKey(newer))
	if !totpWorks(t, alone, id, secret) {
		t.Error("a code is refused under the new key alone")
	}
	// again: nothing left
	if n, unopened, err := alone.Rewrap(appCtx(alone)); err != nil || n != 0 || len(unopened) != 0 {
		t.Errorf("a second rewrap: %d %v %v", n, unopened, err)
	}
}

// L2 of the 18.8-S review: core's App.Rewrap seals the private signing keys again through the trigger of signing_keys, which lets private_enc
// change (a migration that froze the column would fail every provider's rewrap). Keys sealed under AppKEK, then an app of (newer, AppKEK): the
// rewrap seals the two again and a second one moves none; newer alone starts (the start opens every active key), and AppKEK alone is refused
// there, naming the record whose private_enc does not open.
// Law: Sealed.rewrap_complete
// Law: Sealed.old_kek_opens_nothing
func TestCoreRewrapSealsTheSigningKeysAgain(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, kekIssuer, WithSigningAlgorithms("RS256", "ES256")) // the rig: an active key of each algorithm, sealed as core seals under AppKEK
	newer := kek(t)
	start := func(current []byte, previous ...[]byte) (*z0.App, error) {
		app, err := z0.New(m.Resources(), m.Plugin(), shippedFor(m, nil), z0.WithPool(pool), z0.WithAuth(m.cfg.Resource, noTokens, "https://idp.example"),
			z0.WithKeyEncryptionKey(current, previous...))
		if err == nil {
			t.Cleanup(app.Close)
		}
		return app, err
	}
	both, err := start(newer, AppKEK)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := both.Rewrap(context.Background()); n != 2 || err != nil {
		t.Fatalf("the rewrap sealed %d values (%v), want the two private keys", n, err)
	}
	if n, err := both.Rewrap(context.Background()); n != 0 || err != nil {
		t.Fatalf("a second rewrap sealed %d values (%v), want none", n, err)
	}
	rows, err := pool.Query(context.Background(), `SELECT id::text, private_enc FROM signing_keys`)
	if err != nil {
		t.Fatal(err)
	}
	var id, sealed string
	if _, err := pgx.ForEachRow(rows, []any{&id, &sealed}, func() error {
		if _, err := OpenAsCore("signing_key", "private_enc", id, sealed); err == nil {
			t.Errorf("the key %s still opens under the old key", id)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := start(newer); err != nil {
		t.Errorf("the new key alone does not start: %v", err)
	}
	if _, err := start(AppKEK); err == nil || !strings.Contains(err.Error(), "the Secret private_enc of the signing_key record") {
		t.Errorf("the old key alone: %v, want the start refused naming the key that does not open", err)
	}
}

// A row copied to another user does not open under any key, and a row sealed with a key that is not given is reported; neither is written.
func TestRewrapReportsWhatNoKeyOpensAndLeavesIt(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	older, newer := kek(t), kek(t)
	m := provider(t, pool, kekIssuer, WithKeyEncryptionKey(older))
	good, _ := factor(t, m, "good@example.com")
	moved, _ := factor(t, m, "moved@example.com")
	exec(t, pool, `UPDATE identity.mfa SET sealed = (SELECT sealed FROM identity.mfa WHERE user_id = $1) WHERE user_id = $2`, good, moved)
	lost, _ := factor(t, &Module{pool: pool, opt: options{kek: kek(t)}}, "lost@example.com")
	wasMoved, wasLost := sealedOf(t, pool, moved), sealedOf(t, pool, lost)

	both := &Module{opt: options{kek: newer, previousKEKs: [][]byte{older}}}
	if _, err := both.open(moved, "totp", wasMoved); err == nil {
		t.Error("a moved row opens with two keys")
	}
	rw := provider(t, pool, kekIssuer, WithKeyEncryptionKey(newer), WithPreviousKeyEncryptionKeys(older))
	n, unopened, err := rw.Rewrap(appCtx(rw))
	want := []string{"identity.mfa user " + moved, "identity.mfa user " + lost}
	slices.Sort(want)
	slices.Sort(unopened)
	if err != nil || n != 0 || !slices.Equal(unopened, want) { // the start rewrapped the good factor, the one that opens
		t.Fatalf("rewrap: %d %v %v, want %v", n, unopened, err, want)
	}
	if sealedOf(t, pool, moved) != wasMoved || sealedOf(t, pool, lost) != wasLost {
		t.Error("a row that does not open was written")
	}
}

// The module's seal of a second factor: the version byte 1, a fresh nonce on each seal, the user and "totp" as the additional data; a seal of
// another version, another user, another key, tampered or cut does not open.
func TestTheModulesSealOfAFactorIsBoundAndVersioned(t *testing.T) {
	t.Parallel()
	m := &Module{opt: options{kek: kek(t)}}
	plain := []byte("a TOTP secret")
	s, err := m.seal("u1", "totp", plain)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(s)
	if len(raw) == 0 || raw[0] != 1 || bytes.Contains(raw, plain) {
		t.Fatalf("the seal is not version 1, or holds the secret: %x", raw)
	}
	if again, _ := m.seal("u1", "totp", plain); again == s {
		t.Error("the nonce repeats")
	}
	if got, err := m.open("u1", "totp", s); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("open: %q %v", got, err)
	}
	other := append([]byte{2}, raw[1:]...)
	cut := raw[:len(raw)-1]
	flipped := bytes.Clone(raw)
	flipped[len(flipped)-1] ^= 1
	for name, f := range map[string]func() error{
		"another user":    func() error { _, err := m.open("u2", "totp", s); return err },
		"another version": func() error { _, err := m.open("u1", "totp", base64.StdEncoding.EncodeToString(other)); return err },
		"cut":             func() error { _, err := m.open("u1", "totp", base64.StdEncoding.EncodeToString(cut)); return err },
		"tampered":        func() error { _, err := m.open("u1", "totp", base64.StdEncoding.EncodeToString(flipped)); return err },
		"another key":     func() error { _, err := (&Module{opt: options{kek: kek(t)}}).open("u1", "totp", s); return err },
		"no key":          func() error { _, err := (&Module{}).open("u1", "totp", s); return err },
	} {
		if f() == nil {
			t.Errorf("%s: the seal opened", name)
		}
	}
}

// More rows than a batch.
func TestRewrapGoesThroughEveryBatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := newDB(t, nil)
	older, newer := kek(t), kek(t)
	exec(t, pool, `INSERT INTO users (id, version, created_at, updated_at, email, email_key)
		SELECT gen_random_uuid(), 1, now(), now(), 'u' || g || '@example.com', 'u' || g || '@example.com' FROM generate_series(1, $1::int) g`, 2*rewrapBatch+3)
	m := &Module{pool: pool, opt: options{kek: older}}
	rows, err := pool.Query(ctx, `SELECT id::text FROM users`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		sealed, err := m.seal(id, "totp", []byte(id))
		if err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO identity.mfa (user_id, sealed) VALUES ($1, $2)`, id, sealed) // unconfirmed ones too
	}
	rw := &Module{pool: pool, opt: options{kek: newer, previousKEKs: [][]byte{older}}}
	if n, unopened, err := rw.Rewrap(ctx); err != nil || n != len(ids) || len(unopened) != 0 {
		t.Fatalf("rewrap: %d of %d, %v %v", n, len(ids), unopened, err)
	}
}

func TestAKeyEncryptionKeyIsThirtyTwoBytes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := newDB(t, nil)
	for name, opts := range map[string][]Option{
		"a short previous key":     {WithKeyEncryptionKey(kek(t)), WithPreviousKeyEncryptionKeys(make([]byte, 16))},
		"previous with no current": {WithPreviousKeyEncryptionKeys(kek(t))},
	} {
		if _, err := New(ctx, pool, Config{Prefix: "/auth", Resource: "https://api.example.com"}, opts...); err == nil || !strings.Contains(err.Error(), "WithPreviousKeyEncryptionKeys") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, keys := range map[string][][]byte{"short current": {make([]byte, 16)}, "short previous": {kek(t), make([]byte, 31)}} {
		if _, _, err := (&Module{pool: pool, opt: options{kek: keys[0], previousKEKs: keys[1:]}}).Rewrap(ctx); err == nil {
			t.Errorf("rewrap, %s: accepted", name)
		}
	}
}

// before runs f once, before the first statement that holds sql is sent: between the read of a batch and its writes.
type before struct {
	sql  string
	has  string // and holds this, when it is given
	f    func()
	once sync.Once
	on   atomic.Bool
}

func (b *before) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if b.on.Load() && strings.HasPrefix(d.SQL, b.sql) && strings.Contains(d.SQL, b.has) {
		b.on.Store(false)
		b.once.Do(b.f)
	}
	return ctx
}
func (*before) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// the engine's writes go in a batch (an announcement and the write): the statements queued are tested before the batch is sent
func (b *before) TraceBatchStart(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	for _, q := range d.Batch.QueuedQueries {
		b.TraceQueryStart(ctx, c, pgx.TraceQueryStartData{SQL: q.SQL})
	}
	return ctx
}
func (*before) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (*before) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

// A factor enrolled anew between the read and the write of a rewrap keeps the new secret: the rewrap loses and reads again.
func TestRewrapDoesNotOverwriteARowChangedUnderIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	older, newer := kek(t), kek(t)
	tr := &before{sql: "UPDATE identity.mfa SET sealed"}
	pool := newDB(t, tr)
	operatorOnly(t, pool)
	m := &Module{pool: pool, opt: options{kek: older}}
	id, _ := factor(t, m, "a@example.com")
	other := &Module{opt: options{kek: newer}}
	changed, err := other.seal(id, "totp", []byte("another secret, enrolled"))
	if err != nil {
		t.Fatal(err)
	}
	tr.f = func() {
		exec(t, pool, `UPDATE identity.mfa SET sealed = $2, last_step = 0 WHERE user_id = $1`, id, changed)
	}
	tr.on.Store(true)
	n, unopened, err := (&Module{pool: pool, opt: options{kek: newer, previousKEKs: [][]byte{older}}}).Rewrap(ctx)
	if err != nil || n != 0 || len(unopened) != 0 || tr.on.Load() {
		t.Fatalf("rewrap: %d %v %v (the change ran: %v)", n, unopened, err, !tr.on.Load())
	}
	if sealedOf(t, pool, id) != changed {
		t.Error("the rewrap overwrote the factor enrolled under it")
	}
}
