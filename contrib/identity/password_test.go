// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
	"golang.org/x/crypto/argon2"
)

func phcOf(m, t, p int, salt, key int) string {
	b := func(n int) string { return base64.RawStdEncoding.EncodeToString(make([]byte, n)) }
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", m, t, p, b(salt), b(key))
}

func TestParsePHCCeilings(t *testing.T) {
	t.Parallel()
	for name, s := range map[string]string{
		"memory over 1 GiB":    phcOf(1<<20+1, 2, 1, 16, 32),
		"memory 4 TiB":         phcOf(1<<32-1, 2, 1, 16, 32),
		"time over 10":         phcOf(19456, 11, 1, 16, 32),
		"threads over 16":      phcOf(19456, 2, 17, 16, 32),
		"threads 0":            phcOf(19456, 2, 0, 16, 32),
		"time 0":               phcOf(19456, 0, 1, 16, 32),
		"memory under 8p":      phcOf(8, 2, 2, 16, 32),
		"salt too short":       phcOf(19456, 2, 1, 7, 32),
		"salt too long":        phcOf(19456, 2, 1, 65, 32),
		"key too short":        phcOf(19456, 2, 1, 16, 15),
		"key too long":         phcOf(19456, 2, 1, 16, 65),
		"another algorithm":    strings.Replace(phcOf(19456, 2, 1, 16, 32), "argon2id", "argon2i", 1),
		"another version":      strings.Replace(phcOf(19456, 2, 1, 16, 32), "v=19", "v=16", 1),
		"leading zero":         strings.Replace(phcOf(19456, 2, 1, 16, 32), "m=", "m=0", 1),
		"not base64":           "$argon2id$v=19$m=19456,t=2,p=1$!!!!$!!!!",
		"empty":                "",
		"bcrypt":               "$2a$10$abcdefghijklmnopqrstuuabcdefghijklmnopqrstuvwxyz01234",
		"extra field":          phcOf(19456, 2, 1, 16, 32) + "$x",
		"number past 32 bits":  phcOf(1<<32, 2, 1, 16, 32),
		"negative":             strings.Replace(phcOf(19456, 2, 1, 16, 32), "t=2", "t=-2", 1),
		"parameters reordered": strings.Replace(phcOf(19456, 2, 1, 16, 32), "m=19456,t=2", "t=2,m=19456", 1),
	} {
		if _, err := parsePHC(s); !errors.Is(err, errBadHash) {
			t.Errorf("%s: parsePHC = %v, want errBadHash", name, err)
		}
	}
	// the ceilings themselves are allowed
	for name, s := range map[string]string{"top": phcOf(1<<20, 10, 16, 64, 64), "floor": phcOf(8, 1, 1, 8, 16), "current": phcOf(19456, 2, 1, 16, 32)} {
		if _, err := parsePHC(s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A hostile hash is refused, not computed: a 4 TiB request would take the process down, and 11 passes at 1 GiB would take minutes.
func TestHostileHashIsNotComputed(t *testing.T) {
	t.Parallel()
	h := newHasher()
	for _, s := range []string{phcOf(1<<32-1, 2, 1, 16, 32), phcOf(1<<20+1, 10, 16, 16, 32), phcOf(19456, 1<<31, 1, 16, 32)} {
		start := time.Now()
		if _, _, err := h.check(context.Background(), "whatever password", s); !errors.Is(err, errBadHash) {
			t.Errorf("check(%.40s) = %v", s, err)
		}
		if d := time.Since(start); d > time.Second*raceScale { // computed, it takes minutes or the memory of the process
			t.Errorf("a refused hash took %v: it was computed", d)
		}
	}
	if h.peak.Load() != 0 {
		t.Errorf("a refused hash took a slot")
	}
}

func TestHashAndCheck(t *testing.T) {
	t.Parallel()
	h := newHasher()
	a, err := h.make(context.Background(), "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := h.make(context.Background(), "correct horse battery")
	if a == b {
		t.Error("two hashes of one password share a salt")
	}
	p, err := parsePHC(a)
	if err != nil || !p.current() || p.m != 19456 || p.t != 2 || p.p != 1 {
		t.Fatalf("make: %+v %v", p, err)
	}
	if ok, rehash, err := h.check(context.Background(), "correct horse battery", a); !ok || rehash || err != nil {
		t.Errorf("right password: %v %v %v", ok, rehash, err)
	}
	if ok, _, err := h.check(context.Background(), "correct horse batterx", a); ok || err != nil {
		t.Errorf("wrong password: %v %v", ok, err)
	}
}

// oldHash makes a hash with parameters that are not the constants, the way an older release or another system would have.
func oldHash(t *testing.T, h *hasher, password string, mem, tm uint32) string {
	t.Helper()
	salt := bytes.Repeat([]byte{7}, saltLen)
	return encode(phc{mem, tm, argonThreads, salt, argon2.IDKey([]byte(password), salt, tm, mem, argonThreads, keyLen)})
}

func TestRehashOnLogin(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	id := signed(t, m, "ann@example.com", goodPassword, true)
	old := oldHash(t, m.hash, goodPassword, 8192, 1)
	set := func(h string) {
		if _, err := m.pool.Exec(context.Background(), `UPDATE password SET hash = $1 WHERE user_id = $2`, h, id); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() string {
		var s string
		if err := m.pool.QueryRow(context.Background(), `SELECT hash FROM password WHERE user_id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	set(old)
	if c, _, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", "a wrong password")); c != 401 || stored() != old {
		t.Fatalf("a wrong password changed the hash or was admitted: %d", c)
	}
	if c, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); c != 200 {
		t.Fatalf("login with an old hash: %d %s", c, body)
	}
	p, err := parsePHC(stored())
	if err != nil || !p.current() {
		t.Fatalf("the hash was not replaced by the constants: %+v %v", p, err)
	}
	if ok, _, _ := m.hash.check(context.Background(), goodPassword, stored()); !ok {
		t.Error("the new hash does not verify the password")
	}
	cur := stored()
	if c, _, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); c != 200 || stored() != cur {
		t.Errorf("a current hash was rewritten")
	}
	// compare-and-swap: a password changed after the login read the hash is not overwritten by the older login
	set(old)
	other := oldHash(t, m.hash, "another password", 8192, 1)
	m.rehash(context.Background(), id, other, goodPassword)
	if stored() != old {
		t.Errorf("rehash overwrote a hash it did not read")
	}
}

// The hash is made before any transaction opens (a retried transaction would hash once for every run). With every slot taken the
// request blocks in the hash: at that moment no connection of the database may sit idle in a transaction.
func TestHashRunsOutsideTransactions(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	for name, path := range map[string]string{"signup": "/auth/signup", "login": "/auth/login"} {
		for i := 0; i < hashSlots; i++ {
			if err := m.hash.acquire(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan int)
		go func() {
			c, _, _ := post(m, path, "192.0.2.9:1", cr("ann@example.com", goodPassword))
			done <- c
		}()
		// the request is at the wait for a slot: observed, not slept for (under load it may still be in an earlier statement)
		for end := time.Now().Add(pgtest.Patience); m.hash.waiting.Load() != 1; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: the request never reached the hash wait", name)
			}
		}
		// A request that holds a transaction across the wait holds the same one (same backend, same start) at every sample of it. A
		// transaction of a worker of the app in this database (the outbox runner runs each claim and end as BEGIN, statement, COMMIT,
		// three round trips) is idle between two of them for a moment, and under load one sample can land there: it is never the same
		// one at every sample. So sample for 400 ms and fail only for one that was open at all of them.
		seen, samples := map[string]int{}, 0
		for end := time.Now().Add(400 * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			rows, err := m.pool.Query(context.Background(), `SELECT pid::text || '@' || xact_start::text || ' ' || query FROM pg_stat_activity WHERE datname = current_database() AND state LIKE 'idle in transaction%'`)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var k string
				if err := rows.Scan(&k); err != nil {
					t.Fatal(err)
				}
				seen[k]++
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			samples++
		}
		for k, n := range seen {
			if n == samples {
				t.Errorf("%s: a transaction stayed open while the hash waits (%d samples in 400 ms): %s", name, samples, k)
			}
		}
		if c := <-done; c != 503 {
			t.Errorf("%s: %d", name, c)
		}
		for i := 0; i < hashSlots; i++ {
			m.hash.release()
		}
	}
}

func TestPasswordBounds(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	for i, tc := range []struct {
		password string
		want     int
	}{
		{"", 400}, {"qz7#kp1", 400}, {"qz7#kp1w", 202}, {"12345678", 400}, // the last one is common
		{strings.Repeat("é", 4), 400}, {strings.Repeat("é", 8), 202}, // characters, not bytes
		{strings.Repeat("x", 1024), 202}, {strings.Repeat("x", 1025), 400}, {strings.Repeat("é", 512), 202}, {strings.Repeat("é", 513), 400},
	} {
		c, body, _ := post(m, "/auth/signup", "192.0.2.1:1", cr(fmt.Sprintf("u%d@example.com", i), tc.password))
		if c != tc.want {
			t.Errorf("password of %d bytes: %d %s, want %d", len(tc.password), c, body, tc.want)
		}
	}
	// a 16 KiB body with a 1024 byte password written as \u escapes still passes the body limit
	esc := strings.Repeat(`\u0078`, 1024)
	if c, body, _ := post(m, "/auth/signup", "192.0.2.2:1", rawJSON(`{"email":"esc@example.com","password":"`+esc+`"}`)); c != 202 {
		t.Errorf("escaped password: %d %s", c, body)
	}
}

// The words of a password's context (ASVS V6.1.2, V6.2.11) are the local part of the address and the host of the module's address: the issuer's
// when there is one (no port, no path), else Config.Resource's. The routes are TestANewPasswordIsNoWordOfItsContext_Spec_ASVS_6_1_2_and_6_2_11.
func TestTheContextWordsOfAPassword_Spec_ASVS_6_1_2(t *testing.T) {
	t.Parallel()
	provider := &Identity{cfg: Config{Resource: "https://api.example.com", Issuer: "https://ID.example.com:8443/tenant"}}
	plain := &Identity{cfg: Config{Resource: "https://api.example.com"}}
	for _, tc := range []struct {
		m     *Identity
		email string
		want  []string
	}{
		{provider, "Ann.Lee+x@Example.com", []string{"Ann.Lee+x", "ID.example.com"}},
		{provider, "a@b@example.com", []string{"a@b", "ID.example.com"}},
		{provider, "", []string{"ID.example.com"}},
		{plain, "ann@example.com", []string{"ann", "api.example.com"}},
		{plain, "@example.com", []string{"api.example.com"}},
	} {
		if got := tc.m.contextWords(tc.email); !slices.Equal(got, tc.want) {
			t.Errorf("%q, issuer %q: %q, want %q", tc.email, tc.m.cfg.Issuer, got, tc.want)
		}
	}
}

// The three answers an attacker can compare: a wrong password, an unknown email, a user with no password row, a disabled user. Same
// status, same body; the time stays in one class because the hash runs for all of them.
func TestLoginAnswersAreAlike(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	dis := signed(t, m, "dis@example.com", goodPassword, true)
	if _, err := m.pool.Exec(context.Background(), `UPDATE users SET disabled_at = now() WHERE id = $1`, dis); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateUser(appCtx(m), "nopw@example.com", true); err != nil {
		t.Fatal(err)
	}
	cases := map[string]creds{
		"wrong":     cr("ann@example.com", "a wrong password"),
		"unknown":   cr("nobody@example.com", goodPassword),
		"disabled":  cr("dis@example.com", goodPassword),
		"no row":    cr("nopw@example.com", goodPassword),
		"bad email": cr("not an email", goodPassword),
	}
	var ref string
	names := []string{"wrong", "unknown", "disabled", "no row", "bad email"}
	const rounds = 9
	samples := map[string][]time.Duration{}
	for i := 0; i < rounds; i++ { // interleaved, so a slow moment of the machine is paid by every case alike
		for _, name := range names {
			start := time.Now()
			c, body, _ := post(m, "/auth/login", fmt.Sprintf("192.0.2.%d:1", 10+i), cases[name])
			samples[name] = append(samples[name], time.Since(start))
			if c != 401 {
				t.Fatalf("%s: %d %s", name, c, body)
			}
			if ref == "" {
				ref = body
			}
			if body != ref {
				t.Errorf("%s: body %q differs from %q", name, body, ref)
			}
		}
	}
	// timing class: every case pays one argon2id (about 20 ms); a case that skips it takes under 2 ms. The median of the samples, not their mean or
	// one of them: a machine under load makes a few of the samples several times slower, and the median of nine ignores up to four of them. Within a
	// factor of 3 of the wrong password is a generous bound that still fails when the dummy hash is missing.
	median := func(name string) time.Duration {
		s := slices.Clone(samples[name])
		slices.Sort(s)
		return s[len(s)/2]
	}
	for _, name := range names {
		if d, w := median(name), median("wrong"); d*3 < w || d > w*3 {
			t.Errorf("%s took %v (median of %d) against %v for a wrong password", name, d, rounds, w)
		}
	}
}

// The hash string, its salt and the password are in no response and no log line. Not parallel: it swaps the default logger.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestNoHashInOutput(t *testing.T) {
	var logs bytes.Buffer
	var mu sync.Mutex
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lockedWriter{&mu, &logs}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	m := newModule(t, newDB(t, nil), nil)
	const secret = "a very unusual pass phrase 9f3c"
	var out strings.Builder
	grab := func(c int, body string, h map[string][]string) {
		fmt.Fprint(&out, c, body, h)
	}
	c, b, h := post(m, "/auth/signup", "192.0.2.1:1", cr("ann@example.com", secret))
	grab(c, b, h)
	if _, err := m.pool.Exec(context.Background(), `UPDATE users SET email_verified_at = now()`); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := m.pool.QueryRow(context.Background(), `SELECT hash FROM password`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	old := oldHash(t, m.hash, secret, 8192, 1)
	if _, err := m.pool.Exec(context.Background(), `UPDATE password SET hash = $1`, old); err != nil {
		t.Fatal(err)
	}
	for _, pw := range []string{secret, "wrong password!", secret} { // the first rehashes
		c, b, h := post(m, "/auth/login", "192.0.2.2:1", cr("ann@example.com", pw))
		grab(c, b, h)
	}
	hostile := phcOf(1<<32-1, 2, 1, 16, 32)
	if _, err := m.pool.Exec(context.Background(), `UPDATE password SET hash = $1`, hostile); err != nil {
		t.Fatal(err)
	}
	c, b, h = post(m, "/auth/login", "192.0.2.3:1", cr("ann@example.com", secret))
	grab(c, b, h)
	if _, err := m.pool.Exec(context.Background(), `UPDATE password SET hash = $1`, old); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	all := out.String() + logs.String()
	parts, _ := parsePHC(stored)
	for _, s := range []string{stored, old, hostile, base64.RawStdEncoding.EncodeToString(parts.key), base64.RawStdEncoding.EncodeToString(parts.salt), "$argon2id", secret} {
		if strings.Contains(all, s) {
			t.Errorf("the output holds %.30q", s)
		}
	}
	if logs.Len() == 0 {
		t.Log("no log line was written (nothing to leak)")
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

// 100 hashes at once never hold more than 8 slots (8 x 19 MiB, not 100 x 19 MiB).
func TestHashSemaphore(t *testing.T) {
	t.Parallel()
	h := newHasher()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var ok, busy int
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := h.make(context.Background(), "correct horse battery")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, errBusy):
				busy++
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if p := h.peak.Load(); p > 8 || p < 1 {
		t.Errorf("peak concurrent hashes = %d, want 1..8", p)
	}
	if ok+busy != 100 || ok < 8 {
		t.Errorf("ok %d busy %d", ok, busy)
	}
	if h.active.Load() != 0 || len(h.slots) != 0 {
		t.Errorf("slots leaked: %d %d", h.active.Load(), len(h.slots))
	}
}

// With all 8 slots taken a login waits a second and answers 503, not 401 (a wrong password) and not a hash.
func TestLoginWhenHashesAreBusy(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	for i := 0; i < hashSlots; i++ {
		if err := m.hash.acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	served(m) // the app first: making it is not part of the wait that is timed
	start := time.Now()
	c, body, hdr := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword))
	if c != 503 || !strings.Contains(body, "unavailable") || hdr.Get("Retry-After") == "" {
		t.Errorf("%d %s", c, body)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > time.Second+2*time.Second*raceScale { // a wait with no end ends at the request's 30 s
		t.Errorf("waited %v, want about 1 s", d)
	}
	for i := 0; i < hashSlots; i++ {
		m.hash.release()
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.2:1", cr("ann@example.com", goodPassword)); c != 200 {
		t.Errorf("after the slots are free: %d", c)
	}
}
