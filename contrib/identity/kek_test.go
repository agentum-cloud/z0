// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

// The change of the key encryption key: both keys open, only the current one seals, Rewrap re-seals every sealed row.

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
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

func signs(t *testing.T, m *Module) {
	t.Helper()
	m.opened.Clear() // as a replica that has not signed yet
	if _, err := m.Sign(context.Background(), []byte(`{}`), "at+jwt"); err != nil {
		t.Fatalf("sign: %v", err)
	}
}

// everyRowOpensUnder fails unless every sealed row, of both tables, opens under k alone.
func everyRowOpensUnder(t *testing.T, pool *pgxpool.Pool, k []byte) {
	t.Helper()
	m := &Module{opt: options{kek: k}}
	rows, err := pool.Query(context.Background(), `SELECT kid, alg, private_enc FROM signing_keys WHERE deleted_at IS NULL
		UNION ALL SELECT user_id::text, 'totp', sealed FROM identity.mfa`)
	if err != nil {
		t.Fatal(err)
	}
	var a, b, sealed string
	if _, err := pgx.ForEachRow(rows, []any{&a, &b, &sealed}, func() error {
		if _, err := m.open(a, b, sealed); err != nil {
			t.Errorf("%s %s does not open under the new key alone", a, b)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The switch from one key encryption key to another, on a database with a retired, a deleted, an active and a next signing key and a second
// factor: a module with both keys signs and judges codes before the rewrap and after it, and afterwards the new key alone does.
func TestRewrapMovesEveryRowToTheNewKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := newDB(t, nil)
	older, newer := kek(t), kek(t)
	first := provider(t, pool, kekIssuer, WithKeyEncryptionKey(older), WithJWKSMaxAge(0))
	for range 2 { // retired, then active
		if _, err := first.AddNextKey(appCtx(first), "RS256"); err != nil {
			t.Fatal(err)
		}
		if _, err := first.Rotate(appCtx(first), "RS256"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := first.AddNextKey(appCtx(first), "RS256"); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET deleted_at = now() WHERE kid = (SELECT kid FROM signing_keys WHERE status = 'retired' LIMIT 1); ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	id, secret := factor(t, first, "a@example.com")

	touched := func() (v string) { // everything of a signing key row but the sealed value and its version
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT string_agg(concat_ws(' ', id, kid, alg, status, public_jwk::text, not_before, retire_at, deleted_at), ',' ORDER BY id) FROM signing_keys`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	versions := func() (v int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT sum(version) FROM signing_keys WHERE deleted_at IS NULL`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before, was := touched(), versions()
	// the start of the module rewraps first: the keys go through the engine (a version for each, the deleted one is left alone), the factor is
	// the module's private table
	both := provider(t, pool, kekIssuer, WithKeyEncryptionKey(newer), WithPreviousKeyEncryptionKeys(kek(t), older))
	signs(t, both)
	if !totpWorks(t, both, id, secret) {
		t.Fatal("a code is refused after the start")
	}
	if n, unopened, err := both.Rewrap(appCtx(both)); err != nil || n != 0 || len(unopened) != 0 {
		t.Fatalf("the start left rows to rewrap: %d %v %v", n, unopened, err)
	}
	if after := touched(); after != before {
		t.Errorf("the rewrap changed more than the sealed value:\n%s\n%s", before, after)
	}
	if now := versions(); now != was+3 { // a version for each of the three keys that are not deleted
		t.Errorf("the versions of the keys: %d, want %d", now, was+3)
	}
	everyRowOpensUnder(t, pool, newer)
	signs(t, both)
	if !totpWorks(t, both, id, secret) {
		t.Error("a code is refused after the rewrap")
	}
	// the same plaintext: the new key alone signs and judges
	alone := provider(t, pool, kekIssuer, WithKeyEncryptionKey(newer))
	signs(t, alone)
	if !totpWorks(t, alone, id, secret) {
		t.Error("a code is refused under the new key alone")
	}
	if _, err := New(ctx, pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: kekIssuer}, WithKeyEncryptionKey(older)); err == nil {
		t.Error("the old key alone still starts the module")
	}
	// again: nothing left
	if n, unopened, err := alone.Rewrap(appCtx(alone)); err != nil || n != 0 || len(unopened) != 0 {
		t.Errorf("a second rewrap: %d %v %v", n, unopened, err)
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
	if err != nil || n != 0 || !slices.Equal(unopened, want) { // the start rewrapped the signing key and the good factor, the two that open
		t.Fatalf("rewrap: %d %v %v, want %v", n, unopened, err, want)
	}
	if sealedOf(t, pool, moved) != wasMoved || sealedOf(t, pool, lost) != wasLost {
		t.Error("a row that does not open was written")
	}
}

// More rows than a batch, in an application without the provider (no table signing_keys).
func TestRewrapGoesThroughEveryBatch(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test drops a table
	ctx := context.Background()
	pool := newDB(t, nil)
	older, newer := kek(t), kek(t)
	exec(t, pool, `DROP TABLE signing_keys CASCADE`)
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

// A rotation between the read and the write of a rewrap: both land, the status of the rotation and the seal of the rewrap.
func TestRewrapRacingARotationLosesNeither(t *testing.T) {
	t.Parallel()
	older, newer := kek(t), kek(t)
	tr := &before{sql: "UPDATE", has: "signing_keys"}
	pool := newDB(t, tr)
	old := provider(t, pool, kekIssuer, WithKeyEncryptionKey(older), WithJWKSMaxAge(0))
	both := provider(t, pool, kekIssuer, WithKeyEncryptionKey(newer), WithPreviousKeyEncryptionKeys(older), WithJWKSMaxAge(0)) // its start rewrapped the active key
	next, err := old.AddNextKey(appCtx(old), "RS256")                                                                          // sealed with the old key, after that start: the one row left to rewrap
	if err != nil {
		t.Fatal(err)
	}
	var rotated error
	tr.f = func() { _, rotated = both.Rotate(appCtx(both), "RS256") }
	tr.on.Store(true)
	n, unopened, err := both.Rewrap(appCtx(both))
	if err != nil || rotated != nil || n > 1 || len(unopened) != 0 || tr.on.Load() { // the rewrap writes the one row, or finds it sealed again by the rotate
		t.Fatalf("rewrap: %d %v %v; rotate: %v (ran: %v)", n, unopened, err, rotated, !tr.on.Load())
	}
	got := text(t, pool, `SELECT string_agg(status || ':' || (kid = $1)::text, ' ' ORDER BY status) FROM signing_keys`, next)
	if want := fmt.Sprintf("%s %s", "active:true", "retired:false"); got != want {
		t.Errorf("keys %q, want %q", got, want)
	}
	everyRowOpensUnder(t, pool, newer)
	signs(t, both)
}
