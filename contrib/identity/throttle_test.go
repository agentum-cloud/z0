// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/pgtest"
)

// counting counts the logins that got through: one access token row per verified password (a closed pool wrote none).
type counting struct{ m *Identity }

func (c counting) Load() (n int) {
	_ = c.m.pool.QueryRow(context.Background(), `SELECT count(*) FROM token WHERE kind = 'access'`).Scan(&n)
	return n
}

// throttleSQL says the lowercase statement l reads or writes the throttle's table attempt (not the column attempts of another table).
func throttleSQL(l string) bool {
	return strings.Contains(l, "from attempt ") || strings.Contains(l, "into attempt ")
}

func newCounting(t *testing.T) (*Identity, counting) {
	t.Helper()
	m := newModule(t, newDB(t, nil), nil)
	return m, counting{m}
}

// attempts counts the rows of a key.
func attempts(t *testing.T, m *Identity, key string) (n int) {
	t.Helper()
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM attempt WHERE key = $1`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// seed writes n attempts of a key, each age old.
func seed(t *testing.T, m *Identity, key string, n int, age time.Duration) {
	t.Helper()
	if _, err := m.pool.Exec(context.Background(), `INSERT INTO attempt (id, key, at) SELECT gen_random_uuid(), $1, now() - make_interval(secs => $3) FROM generate_series(1, $2)`, key, n, age.Seconds()); err != nil {
		t.Fatal(err)
	}
}

// Sequentially exactly min(n, limit) attempts are admitted, and the refusal says when to come back.
func TestThrottleSequential(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	key := keyOf("k")
	admitted := 0
	for i := 0; i < 12; i++ {
		ok, retry, err := m.thr.pass(context.Background(), keyed{key, rule{5, time.Minute}})
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			admitted++
		} else if retry <= 0 || retry > time.Minute {
			t.Errorf("retry = %v", retry)
		}
	}
	if admitted != 5 {
		t.Errorf("admitted %d of 12 with limit 5", admitted)
	}
	// fewer attempts than the limit: all admitted
	other := keyOf("other")
	for i := 0; i < 3; i++ {
		if ok, _, err := m.thr.pass(context.Background(), keyed{other, rule{5, time.Minute}}); !ok || err != nil {
			t.Fatalf("attempt %d: %v %v", i, ok, err)
		}
	}
}

// 64 guesses at once on one (email, address): at most 5 reach the password check, and the others are 429, never an error.
func TestThrottleRace(t *testing.T) {
	t.Parallel()
	for _, right := range []bool{false, true} {
		m, tok := newCounting(t)
		signed(t, m, "ann@example.com", goodPassword, true)
		pw := "a wrong password"
		if right {
			pw = goodPassword
		}
		served(m) // the app first, once: 64 first requests would race to make it (publicApp)
		var mu sync.Mutex
		got := map[int]int{}
		var wg sync.WaitGroup
		for i := 0; i < 64; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c, _, _ := post(m, "/auth/login", "192.0.2.1:5000", cr("ann@example.com", pw))
				mu.Lock()
				got[c]++
				mu.Unlock()
			}()
		}
		wg.Wait()
		judged := got[200] + got[401]
		if judged > 5 || got[429] != 64-judged || len(got) > 2 {
			t.Errorf("right=%v: judged %d, statuses %v", right, judged, got)
		}
		if n := int(tok.Load()); n != got[200] || n > 5 {
			t.Errorf("right=%v: the verifier passed %d logins, %d answered 200", right, n, got[200])
		}
	}
}

// A count that cannot run refuses. The view stands in for the table and fails every read-only transaction: the insert goes through,
// the count errors, the answer is 503 and no password was checked.
func TestThrottleFailsClosed(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test puts a view in place of a table
	m, tok := newCounting(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	served(m) // the app is made over the table: its start checks the declarations, and the view below is none
	for _, sql := range []string{
		`ALTER TABLE attempt RENAME TO attempt_real`,
		`CREATE VIEW attempt AS SELECT id, key, at FROM attempt_real
			WHERE 1 / (CASE WHEN current_setting('transaction_read_only') = 'on' THEN 0 ELSE 1 END) = 1`,
	} {
		if _, err := m.pool.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	c, body, hdr := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword))
	if c != 503 || !strings.Contains(body, "unavailable") || hdr.Get("Retry-After") == "" || tok.Load() != 0 {
		t.Errorf("a failing count: %d %s (tokens %d)", c, body, tok.Load())
	}
	if c, _, _ := post(m, "/auth/signup", "192.0.2.2:1", cr("new@example.com", goodPassword)); c != 503 {
		t.Errorf("signup with a failing count: %d", c)
	}
	var n int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&n); err != nil || n != 1 {
		t.Errorf("signup made a user while the throttle could not decide: %d %v", n, err)
	}
}

// An insert that fails while the count would work: the attempt was not recorded, so it is not admitted (or an attacker whose
// inserts fail would guess without limit).
func TestThrottleInsertFailsClosed(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a trigger
	m, tok := newCounting(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	for _, sql := range []string{
		`CREATE FUNCTION identity.refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no'; END $$`,
		`CREATE TRIGGER refuse BEFORE INSERT ON attempt FOR EACH ROW EXECUTE FUNCTION identity.refuse()`,
	} {
		if _, err := m.pool.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	if c, _, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); c != 503 || tok.Load() != 0 {
		t.Errorf("a failing insert: %d, tokens %d", c, tok.Load())
	}
}

// A stopped pool: no decision, no admission.
func TestThrottleStoppedPool(t *testing.T) {
	t.Parallel()
	m, tok := newCounting(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	served(m) // the app is made while the pool answers
	m.pool.Close()
	c, _, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword))
	if c != 503 || tok.Load() != 0 {
		t.Errorf("stopped pool: %d, tokens %d", c, tok.Load())
	}
}

// The window is closed: a row exactly one window old still counts. The transaction has one now(), so the row at now() - window is
// exactly on the edge; the query of the module must see it, and must not see one a microsecond older.
func TestCountWindowIsClosed(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	ctx := context.Background()
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	const window = 900.0
	for _, age := range []string{"900 seconds", "900.000001 seconds", "899.999999 seconds"} {
		if _, err := tx.Exec(ctx, `INSERT INTO attempt (id, key, at) VALUES (gen_random_uuid(), $1, now() - $2::interval)`, age, age); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]int{"900 seconds": 1, "900.000001 seconds": 0, "899.999999 seconds": 1}
	for age, n := range want {
		rows, err := tx.Query(ctx, countAttempts, age, window, 10)
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for rows.Next() {
			got++
		}
		rows.Close()
		if got != n {
			t.Errorf("a row %s old counted %d times, want %d", age, got, n)
		}
	}
}

// Rows older than the window do not count; rows inside it do, and the retry is when the oldest of the last limit+1 leaves.
func TestThrottleWindowAndRetry(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	key := keyOf("w")
	r := rule{5, 15 * time.Minute}
	seed(t, m, key, 20, 16*time.Minute) // out of the window
	if ok, _, err := m.thr.pass(context.Background(), keyed{key, r}); !ok || err != nil {
		t.Fatalf("old rows were counted: %v %v", ok, err)
	}
	seed(t, m, key, 5, 14*time.Minute) // six in the window now with the pass above
	ok, retry, err := m.thr.pass(context.Background(), keyed{key, r})
	if ok || err != nil || retry < 55*time.Second || retry > 65*time.Second {
		t.Errorf("full window: ok=%v retry=%v err=%v (the oldest row leaves in about a minute)", ok, retry, err)
	}
}

// A refused attempt costs no hash: with every hash slot taken the answer is still a prompt 429, not a wait and a 503.
func TestBlockedAttemptCostsNoHash(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	seed(t, m, keyOf("login", "pair", "ann@example.com", "192.0.2.1"), 6, time.Second)
	for i := 0; i < hashSlots; i++ {
		_ = m.hash.acquire(context.Background())
	}
	served(m) // the app is made before the clock starts
	start := time.Now()
	c, body, hdr := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword))
	if c != http.StatusTooManyRequests || !strings.Contains(body, "too_many_attempts") || hdr.Get("Retry-After") == "" {
		t.Errorf("%d %s %v", c, body, hdr)
	}
	if d := time.Since(start); d > 2*time.Second*raceScale { // a wait for a hash ends at 1 s with a 503: the 429 above already tells them apart
		t.Errorf("a blocked attempt took %v: it waited for a hash", d)
	}
	for i := 0; i < hashSlots; i++ {
		m.hash.release()
	}
}

// The address key stops one address from guessing across many emails; it does not follow the user to another address.
func TestAddressAndAccountKeys(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	seed(t, m, keyOf("login", "addr", "198.51.100.7"), 51, time.Second)
	if c, _, _ := post(m, "/auth/login", "198.51.100.7:1", cr("ann@example.com", goodPassword)); c != 429 {
		t.Errorf("a busy address: %d", c)
	}
	if c, _, _ := post(m, "/auth/login", "198.51.100.8:1", cr("ann@example.com", goodPassword)); c != 200 {
		t.Errorf("another address: %d", c)
	}
	// an IPv6 host owns its /64: one key for the whole network
	seed(t, m, keyOf("login", "addr", "2001:db8:1:2::/64"), 51, time.Second)
	if c, _, _ := post(m, "/auth/login", "[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:1", cr("ann@example.com", goodPassword)); c != 429 {
		t.Errorf("a busy /64: %d", c)
	}
	if c, _, _ := post(m, "/auth/login", "[2001:db8:1:3::1]:1", cr("ann@example.com", goodPassword)); c != 200 {
		t.Errorf("the next /64: %d", c)
	}
	// the account key stops passwords from every address
	seed(t, m, keyOf("login", "acct", "ann@example.com"), 101, time.Second)
	if c, _, _ := post(m, "/auth/login", "203.0.113.9:1", cr("ann@example.com", goodPassword)); c != 429 {
		t.Errorf("a busy account: %d", c)
	}
	if c, _, _ := post(m, "/auth/login", "203.0.113.9:1", cr("bob@example.com", goodPassword)); c != 401 {
		t.Errorf("another account from the same address: %d", c)
	}
}

// A stranger who is refused by the pair or the address cannot spend the account budget (which would stop its owner's password).
func TestRefusedStrangerDoesNotSpendTheAccount(t *testing.T) {
	t.Parallel()
	m := newModule(t, newDB(t, nil), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	for i := 0; i < 40; i++ {
		post(m, "/auth/login", "192.0.2.66:1", cr("ann@example.com", "a wrong password"))
	}
	if n := attempts(t, m, keyOf("login", "acct", "ann@example.com")); n != 5 {
		t.Errorf("the account key holds %d rows after 40 guesses from one address, want the 5 that passed the pair key", n)
	}
}

// 64 attackers hammer one (email, address) while the owner logs in from elsewhere with the right password: the owner never gets a 503, always a token.
func TestNoVictimContention(t *testing.T) {
	t.Parallel()
	m, _ := newCounting(t)
	signed(t, m, "victim@example.com", goodPassword, true)
	served(m) // the app first, once: 64 first requests would race to make it (publicApp)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var bad, refused atomic.Int32 // bad: neither 401, 429 nor 503
	var sent atomic.Int32
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c, _, _ := post(m, "/auth/login", "198.51.100.1:1", cr("victim@example.com", "a wrong password"))
				sent.Add(1)
				switch c {
				case 401, 429:
				case 503: // PostgreSQL ran out of SSI bookkeeping (SQLSTATE 53200) without DEFERRABLE reads: 311 of 6000 in one run
					refused.Add(1)
				default:
					bad.Add(1)
				}
			}
		}()
	}
	var slowest time.Duration
	for i := 0; i < 30; i++ {
		start := time.Now()
		c, body, _ := post(m, "/auth/login", fmt.Sprintf("203.0.113.%d:1", i+1), cr("victim@example.com", goodPassword))
		slowest = max(slowest, time.Since(start))
		if c != 200 {
			t.Errorf("victim login %d: %d %s", i, c, body)
		}
	}
	close(stop)
	wg.Wait()
	if refused.Load() != 0 {
		t.Errorf("%d requests answered 503 under load: the throttle ran out of PostgreSQL's conflict pool", refused.Load())
	}
	if bad.Load() != 0 {
		t.Errorf("%d attacker requests got something other than 401, 429 or 503", bad.Load())
	}
	// how fast the victim is depends on the machine: on a loaded one 64 attackers and the victim share a pool of 12 (2m42s seen), with no
	// contention; what the throttle owes the victim is a token every time, checked above
	t.Logf("%d attacker requests (%d refused 503); the victim's slowest login took %v", sent.Load(), refused.Load(), slowest)
}

// What a login does with the throttle table, in order: the blind inserts and their counts first, then the account is read, and a success
// takes its own rows back with one DELETE by their ids (a success is not counted); it reads nothing of the table. The two transactions of
// one attempt are separate: the insert commits before the count begins.
//
//testhygiene:serial as every test that records the statements: under load the outbox runner's claim falls into the recording
func TestSuccessIsNotCounted(t *testing.T) {
	rec := &recorder{}
	m := newModule(t, newDB(t, rec), nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	// an old hash makes the rehash run too: the success path in full
	if _, err := m.pool.Exec(context.Background(), `UPDATE password SET hash = $1`, oldHash(t, m.hash, goodPassword, 8192, 1)); err != nil {
		t.Fatal(err)
	}
	rec.take()
	if c, body, _ := post(m, "/auth/login", "192.0.2.1:1", cr("ann@example.com", goodPassword)); c != 200 {
		t.Fatal(c, body)
	}
	stmts := rec.take()
	lastThrottle, firstOther := -1, -1
	var seq []string
	for i, s := range stmts {
		l := strings.ToLower(strings.TrimSpace(s))
		switch {
		case strings.HasPrefix(l, "delete from attempt where id = any"):
			seq = append(seq, "forgive")
		case throttleSQL(l):
			lastThrottle = i
			kind := "count"
			if strings.HasPrefix(l, "insert") {
				kind = "insert"
			}
			seq = append(seq, kind)
		case strings.HasPrefix(l, "begin") || l == "commit" || l == "rollback" || strings.Contains(l, "set_config"):
		default:
			if firstOther < 0 {
				firstOther = i
			}
			if strings.Contains(strings.ReplaceAll(l, "attempts", ""), "attempt") { // the outbox column attempts of the session record's event is not the throttle
				t.Errorf("a statement of the success path names the throttle: %s", s)
			}
		}
	}
	if lastThrottle < 0 || firstOther < 0 || lastThrottle > firstOther {
		t.Errorf("the throttle statements (last at %d) must all come before the account is read (first at %d):\n%s", lastThrottle, firstOther, strings.Join(stmts, "\n"))
	}
	// the pair and address keys are written in one insert, counted one by one, then the account key the same way
	if got, want := strings.Join(seq, ","), "insert,count,count,insert,count,forgive"; got != want {
		t.Errorf("throttle statements = %s, want %s", got, want)
	}
	var left int
	if err := m.pool.QueryRow(context.Background(), `SELECT count(*) FROM attempt`).Scan(&left); err != nil || left != 0 {
		t.Errorf("a successful login left %d attempt rows (err %v): a success is not counted", left, err)
	}
	// the insert is a transaction of its own at READ COMMITTED, named (a pool's implicit one would take the database's default), committed
	// before the first count begins: begin read committed, insert, commit, begin read only, count
	for i, s := range stmts {
		l := strings.ToLower(strings.TrimSpace(s))
		if throttleSQL(l) && !strings.HasPrefix(l, "insert") {
			if i < 4 || !strings.Contains(strings.ToLower(stmts[i-1]), "read only") || strings.ToLower(strings.TrimSpace(stmts[i-2])) != "commit" || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(stmts[i-3])), "insert into attempt") {
				t.Errorf("the first count is not in a read-only transaction of its own right after the insert's commit:\n%s", strings.Join(stmts[max(0, i-4):i+1], "\n"))
			}
			break
		}
	}
	for i, s := range stmts {
		l := strings.ToLower(strings.TrimSpace(s))
		if strings.HasPrefix(l, "insert into attempt") || strings.HasPrefix(l, "delete from attempt") {
			if i == 0 || strings.ToLower(strings.TrimSpace(stmts[i-1])) != "begin isolation level read committed" {
				t.Errorf("a write of the attempts not right after a BEGIN ISOLATION LEVEL READ COMMITTED (the level is named, not the database's default): %s", s)
			}
			continue
		}
		if !strings.HasPrefix(l, "begin") {
			continue
		}
		if l == "begin isolation level read committed" { // the throttle's own writes: the check above holds that a write follows
			if i+1 >= len(stmts) || !strings.Contains(strings.ToLower(stmts[i+1]), "attempt") {
				t.Errorf("a READ COMMITTED transaction that is not a write of the attempts: %s", stmts[min(i+1, len(stmts)-1)])
			}
			continue
		}
		// a transaction of the success path that is not the throttle's blind writes: a write is SERIALIZABLE; a read is one snapshot
		// (REPEATABLE READ READ ONLY): not serializable, not deferrable
		readOnly := strings.Contains(l, "read only")
		if readOnly && (!strings.Contains(l, "repeatable read") || strings.Contains(l, "deferrable") || strings.Contains(l, "serializable")) || !readOnly && !strings.Contains(l, "serializable") {
			t.Errorf("a transaction at the wrong level: %s", s)
		}
	}
}

// The rows of the throttle are pruned after two hours and the newer ones stay. The prune of the attempts is one statement in a transaction
// named READ COMMITTED (the table is fenced from SERIALIZABLE, like z0_outbox), and a backlog is one statement (18.7: no batches).
//
//testhygiene:serial as every test that records the statements: under load the outbox runner's claim falls into the recording
func TestPruneRunsAtReadCommitted(t *testing.T) {
	rec := &recorder{}
	m := newModule(t, newDB(t, rec), nil)
	key := keyOf("batches")
	const backlog = 2500
	seed(t, m, key, backlog, 3*time.Hour)
	seed(t, m, key, 2, 90*time.Minute)
	rec.take()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); m.thr.prune(ctx, 10*time.Millisecond) }()
	deadline := time.Now().Add(pgtest.Patience)
	for attempts(t, m, key) != 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if n := attempts(t, m, key); n != 2 {
		t.Fatalf("%d rows left, want the 2 younger than two hours", n)
	}
	// the level of the transaction each delete ran in
	level, deletes := "", 0
	for _, s := range rec.take() {
		l := strings.ToLower(strings.TrimSpace(s))
		switch {
		case strings.HasPrefix(l, "begin"):
			level = l
		case strings.HasPrefix(l, "delete from attempt"):
			deletes++
			if level != "begin isolation level read committed" {
				t.Errorf("a delete of the attempts in %q, a transaction named BEGIN ISOLATION LEVEL READ COMMITTED wanted: %s", level, s)
			}
		case strings.HasPrefix(l, "commit"), strings.HasPrefix(l, "rollback"):
			level = ""
		}
	}
	if deletes < 1 {
		t.Errorf("no delete statement for %d old rows", backlog)
	}
}

func TestAddrKey(t *testing.T) {
	t.Parallel()
	proxy := netip.MustParsePrefix("10.0.0.0/8")
	m := &Identity{cfg: Config{TrustedProxies: []netip.Prefix{proxy}}}
	plain := &Identity{}
	for _, tc := range []struct {
		name   string
		m      *Identity
		remote string
		xff    []string
		want   string
	}{
		{"ipv4", plain, "192.0.2.1:5", nil, "192.0.2.1"},
		{"ipv4 in ipv6", plain, "[::ffff:192.0.2.1]:5", nil, "192.0.2.1"},
		{"ipv6 /64", plain, "[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:5", nil, "2001:db8:1:2::/64"},
		{"ipv6 same /64", plain, "[2001:db8:1:2::1]:5", nil, "2001:db8:1:2::/64"},
		{"ipv6 zone", plain, "[fe80::1%eth0]:5", nil, "fe80::/64"},
		{"no port", plain, "192.0.2.1", nil, "192.0.2.1"},
		{"garbage", plain, "nonsense", nil, "unknown"},
		{"header from a stranger is ignored", plain, "192.0.2.1:5", []string{"203.0.113.9"}, "192.0.2.1"},
		{"header from an untrusted peer is ignored", m, "192.0.2.1:5", []string{"203.0.113.9"}, "192.0.2.1"},
		{"proxy: the client", m, "10.0.0.1:5", []string{"203.0.113.9"}, "203.0.113.9"},
		{"proxy: a forged left hop is ignored", m, "10.0.0.1:5", []string{"1.1.1.1, 203.0.113.9"}, "203.0.113.9"},
		{"proxy: two proxies", m, "10.0.0.1:5", []string{"203.0.113.9, 10.0.0.2"}, "203.0.113.9"},
		{"proxy: several header lines", m, "10.0.0.1:5", []string{"1.1.1.1", "203.0.113.9"}, "203.0.113.9"},
		{"proxy: unreadable hop keeps the peer", m, "10.0.0.1:5", []string{"203.0.113.9, garbage"}, "10.0.0.1"},
		{"proxy: no header", m, "10.0.0.1:5", nil, "10.0.0.1"},
		{"proxy: ipv6 client", m, "10.0.0.1:5", []string{"2001:db8:9:9::7"}, "2001:db8:9:9::/64"},
	} {
		r, _ := http.NewRequest("POST", "/", nil)
		r.RemoteAddr = tc.remote
		for _, h := range tc.xff {
			r.Header.Add("X-Forwarded-For", h)
		}
		if got := tc.m.addr(r); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
