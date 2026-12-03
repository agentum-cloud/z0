// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/examples/flow"
)

// TestMain lets the test binary print the DDL of the app: the database of a PostgreSQL test is made from it, as a team makes theirs.
func TestMain(m *testing.M) {
	if os.Getenv("FLOW_DDL") != "" {
		schemas, err := flow.Schemas()
		if err != nil {
			panic(err)
		}
		z0.Run(schemas, flow.Options(&flow.Effects{})...) // exits
	}
	_ = os.Setenv("Z0_SCHEMA_CHECK", "warn") // the two indexes of the SQL of the policy module are not declarations of z0
	os.Exit(m.Run())
}

// fakeProvider is the payment provider: it answers a key it has seen with the answer it gave, as a real one does for an idempotency key,
// and fails its first `fails` calls of a new key.
type fakeProvider struct {
	mu      sync.Mutex
	fails   int
	during  func() // called once, by the first charge, after the provider took the key and before it answers
	calls   int
	charged int
	seen    map[string]string
}

func (p *fakeProvider) Charge(_ context.Context, key string, cents int64) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if r, ok := p.seen[key]; ok {
		return r, nil
	}
	if p.fails > 0 {
		p.fails--
		return "", errors.New("the provider is down")
	}
	p.charged++
	p.seen[key] = fmt.Sprintf("rcpt-%d-%d", cents, p.charged)
	if d := p.during; d != nil {
		p.during = nil
		defer d() // after the lock is released: d makes requests
	}
	return p.seen[key], nil
}

func (p *fakeProvider) count() (calls, charged int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, p.charged
}

type env struct {
	app  *z0.App
	fx   *flow.Effects
	prov *fakeProvider
	api  atomic.Pointer[http.Handler] // the handler the handlers are given, caught by the first event
}

// scratch makes a database of its own on the PostgreSQL of Z0_TEST_PG, and drops it with the test; the test is skipped when none answers.
func scratch(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// postgres makes a database from the DDL the app prints, and returns the option that gives the app its pool.
func postgres(t *testing.T) z0.Option {
	t.Helper()
	dsn := scratch(t)
	cmd := exec.Command(os.Args[0], "ddl")
	cmd.Env = append(os.Environ(), "FLOW_DDL=1")
	ddl, err := cmd.Output()
	if err != nil {
		t.Fatalf("ddl: %v", err)
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, string(ddl)); err != nil {
		t.Fatalf("apply the ddl: %v", err)
	}
	files, _ := fs.Glob(policy.Migrations(), "*.sql") // the SQL of the policy module: the seed needs its triggers
	for _, f := range files {
		sql, _ := fs.ReadFile(policy.Migrations(), f)
		if _, err := c.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	_ = c.Close(ctx)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the app is closed
	return z0.WithPool(pool)
}

// eachStore runs f on PostgreSQL (the policy is read from its seed, which the memory store does not run) as a parallel subtest (a retried handler waits seconds). configure sets
// the provider and the hooks before the app starts.
func eachStore(t *testing.T, configure func(*env), f func(t *testing.T, e *env)) {
	t.Parallel()
	for _, store := range []string{"postgres"} {
		t.Run(store, func(t *testing.T) {
			t.Parallel()
			e := &env{fx: &flow.Effects{}, prov: &fakeProvider{seen: map[string]string{}}}
			e.fx.Provider = e.prov.Charge
			if configure != nil {
				configure(e)
			}
			opts := flow.Options(e.fx)
			opts = append(opts, z0.WithHandler(z0.Handler{Name: "probe", Resources: []string{"order"}, Func: func(_ context.Context, api http.Handler, _ z0.Event) error {
				e.api.Store(&api)
				return nil
			}}))
			opts = append(opts, postgres(t))
			schemas, err := flow.Schemas()
			if err != nil {
				t.Fatal(err)
			}
			app, err := z0.New(schemas, opts...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			e.app = app
			f(t, e)
		})
	}
}

// do is a request of the actor whose token is given ("" is a visitor).
func (e *env) do(token, method, path, body string, hdr ...string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.app.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// create makes an order as the actor and returns its id (the record is at version 1).
func (e *env) create(t *testing.T, token string, total int) string {
	t.Helper()
	c, b := e.do(token, "POST", "/orders", fmt.Sprintf(`{"number":"PO-1","total":%d}`, total))
	var o struct{ ID string }
	if c != http.StatusCreated || json.Unmarshal([]byte(b), &o) != nil {
		t.Fatalf("create as %s: %d %s", token, c, b)
	}
	return o.ID
}

// move posts the move name of the order at the version.
func (e *env) move(token, id, name string, version int, body string) (int, string) {
	return e.do(token, "POST", "/orders/"+id+"/"+name, body, "If-Match", fmt.Sprintf(`"%d"`, version))
}

func (e *env) order(t *testing.T, id string) (status, receipt string) {
	t.Helper()
	c, b := e.do(flow.Clerk, "GET", "/orders/"+id, "")
	var o struct{ Status, Receipt string }
	if c != http.StatusOK || json.Unmarshal([]byte(b), &o) != nil {
		t.Fatalf("get: %d %s", c, b)
	}
	return o.Status, o.Receipt
}

// controls are the names of the controls the actor is shown on the order; a visitor has "" for a token.
func (e *env) controls(t *testing.T, token, id string) []string {
	t.Helper()
	c, b := e.do(token, "GET", "/orders/"+id, "", "Accept", "application/vnd.z0+json")
	var d struct {
		Controls map[string]any `json:"_controls"`
	}
	if c != http.StatusOK || json.Unmarshal([]byte(b), &d) != nil {
		t.Fatalf("GET /orders/%s as %q: %d %s", id, token, c, b)
	}
	var out []string
	for n := range d.Controls {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// eventually waits, up to a minute, for what the outbox delivers: the retries of a handler back off 1 s, 16 s, 81 s.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("after a minute: %s", what)
}

func (e *env) receipt(t *testing.T, id string) func() bool {
	return func() bool { _, r := e.order(t, id); return r != "" }
}

// (a) A clerk creates, a manager pays, the handlers charge once and write the receipt back, the order is shipped.
func TestHappyPath(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 1250)
		if c, b := e.move(flow.Manager, id, "pay", 1, ""); c != http.StatusOK {
			t.Fatalf("pay: %d %s", c, b)
		}
		eventually(t, "the receipt", e.receipt(t, id))
		eventually(t, "the notice", func() bool { return e.fx.Sent.Load() == 1 })
		if st, r := e.order(t, id); st != "paid" || r != "rcpt-1250-1" {
			t.Errorf("status %q receipt %q", st, r)
		}
		if c, b := e.move(flow.Clerk, id, "ship", 3, ""); c != http.StatusOK { // version 3: the create, the pay, the receipt
			t.Fatalf("ship: %d %s", c, b)
		}
		if st, _ := e.order(t, id); st != "shipped" {
			t.Errorf("status %q", st)
		}
	})
}

// (b) The provider fails twice and then answers: the order ends paid, with one receipt, and the provider charged once.
func TestProviderFailsTwice(t *testing.T) {
	eachStore(t, func(e *env) { e.prov.fails = 2 }, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 500)
		e.move(flow.Manager, id, "pay", 1, "")
		eventually(t, "the receipt", e.receipt(t, id))
		if st, r := e.order(t, id); st != "paid" || r != "rcpt-500-1" {
			t.Errorf("status %q receipt %q", st, r)
		}
		if calls, charged := e.prov.count(); calls != 3 || charged != 1 {
			t.Errorf("the provider was called %d times and charged %d", calls, charged)
		}
	})
}

// (c) The handler stops after the provider answered and before it kept the answer: the event comes again, and the same key makes the
// provider answer what it answered, so it charges once.
func TestCrashAfterTheProviderAnswered(t *testing.T) {
	eachStore(t, func(e *env) {
		var crashed atomic.Bool // one for each store
		e.fx.BeforeStore = func(key string) error {
			if strings.HasSuffix(key, ":charge:1") && crashed.CompareAndSwap(false, true) {
				return errors.New("the handler stopped")
			}
			return nil
		}
	}, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 700)
		e.move(flow.Manager, id, "pay", 1, "")
		eventually(t, "the receipt", e.receipt(t, id))
		if calls, charged := e.prov.count(); calls != 2 || charged != 1 {
			t.Errorf("the provider was called %d times and charged %d", calls, charged)
		}
	})
}

// (d) One of two handlers fails: the event comes again to both, and the one that succeeded does not send its notice again.
func TestOneHandlerFailsTheOtherDoesNotRepeat(t *testing.T) {
	eachStore(t, func(e *env) { e.prov.fails = 1 }, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 900)
		e.move(flow.Manager, id, "pay", 1, "")
		eventually(t, "the first notice", func() bool { return e.fx.Sent.Load() == 1 })
		eventually(t, "the receipt", e.receipt(t, id))
		if n := e.fx.Sent.Load(); n != 1 {
			t.Errorf("%d notices", n)
		}
	})
}

// (e) The controls on the same order differ by actor, and a visitor sees the status page and no write.
func TestControlsOfEachActor(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 100)
		for _, tc := range []struct {
			token      string
			have, lack []string
		}{
			{flow.Clerk, []string{"cancel"}, []string{"pay", "reopen", "ship"}},
			{flow.Manager, []string{"cancel", "pay"}, []string{"reopen", "ship"}},
			{flow.Admin, []string{"reopen"}, []string{"cancel", "pay", "ship"}},
			{"", nil, []string{"cancel", "pay", "reopen", "ship"}},
		} {
			got := e.controls(t, tc.token, id)
			for _, n := range tc.have {
				if !slices.Contains(got, n) {
					t.Errorf("%q lacks the control %s: %v", tc.token, n, got)
				}
			}
			for _, n := range tc.lack {
				if slices.Contains(got, n) {
					t.Errorf("%q is shown the control %s: %v", tc.token, n, got)
				}
			}
		}
		if c, _ := e.do("", "GET", "/orders", ""); c != http.StatusUnauthorized {
			t.Errorf("a visitor lists the orders: %d", c) // Public says get, not list
		}
		if c, _ := e.do("", "GET", "/ledgers", ""); c != http.StatusUnauthorized {
			t.Errorf("a visitor lists the ledgers, which declare no Public: %d", c)
		}
		if c, _ := e.do(flow.Clerk, "GET", "/ledgers", ""); c != http.StatusOK {
			t.Errorf("a clerk lists the ledgers: %d", c)
		}
	})
}

// (f) A move the actor may not make is no control and is refused when posted: the manager who created an order cannot pay it.
func TestAMoveTheActorMayNotMake(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		id := e.create(t, flow.Manager, 100)
		if got := e.controls(t, flow.Manager, id); slices.Contains(got, "pay") {
			t.Errorf("the creator is shown pay: %v", got)
		}
		if c, b := e.move(flow.Manager, id, "pay", 1, ""); c != http.StatusForbidden {
			t.Errorf("the creator pays: %d %s", c, b)
		}
		if c, b := e.move(flow.Clerk, id, "pay", 1, ""); c != http.StatusForbidden {
			t.Errorf("a clerk pays: %d %s", c, b)
		}
		if c, b := e.move("", id, "pay", 1, ""); c != http.StatusUnauthorized {
			t.Errorf("a visitor pays: %d %s", c, b)
		}
		if st, _ := e.order(t, id); st != "new" {
			t.Errorf("status %q after the refusals", st)
		}
		other := e.create(t, flow.Clerk, 100) // the same manager may pay an order another created
		if c, b := e.move(flow.Manager, other, "pay", 1, ""); c != http.StatusOK {
			t.Errorf("the manager pays the order of another: %d %s", c, b)
		}
	})
}

// internal is the handler the handlers are given, once an order has made an event.
func (e *env) internal(t *testing.T) http.Handler {
	t.Helper()
	eventually(t, "an event", func() bool { return e.api.Load() != nil })
	return *e.api.Load()
}

// asBot is a request the handlers make: the actor is set by WithActor, and no token is involved.
func (e *env) asBot(t *testing.T, method, path, body string, hdr ...string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(z0.WithActor(context.Background(), flow.Bot), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.internal(t).ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// version is the version of the order now.
func (e *env) version(t *testing.T, id string) int {
	t.Helper()
	c, b := e.do(flow.Clerk, "GET", "/orders/"+id, "")
	var o struct{ Version int }
	if c != http.StatusOK || json.Unmarshal([]byte(b), &o) != nil {
		t.Fatalf("get: %d %s", c, b)
	}
	return o.Version
}

// (g) The order is shipped while the provider is down and the event waits: the receipt is still written, at the version the order has
// by then. A 412 on the write-back is a retry, not done: the order ends shipped, charged once, with its receipt.
func TestTheReceiptIsWrittenAfterTheOrderMovedOn(t *testing.T) {
	eachStore(t, func(e *env) { e.prov.fails = 1 }, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 300)
		if c, b := e.move(flow.Manager, id, "pay", 1, ""); c != http.StatusOK {
			t.Fatalf("pay: %d %s", c, b)
		}
		if c, b := e.move(flow.Clerk, id, "ship", 2, ""); c != http.StatusOK { // during the 1 s back-off of the first failure
			t.Fatalf("ship: %d %s", c, b)
		}
		eventually(t, "the receipt", e.receipt(t, id))
		if st, r := e.order(t, id); st != "shipped" || r != "rcpt-300-1" {
			t.Errorf("status %q receipt %q", st, r)
		}
		if _, charged := e.prov.count(); charged != 1 {
			t.Errorf("the provider charged %d times", charged)
		}
	})
}

// (g2) The order moves on after the handler read it, during the call of the provider: the write-back is a 412, which is a retry; the
// event comes again, the step is finished (no second charge), and the receipt is written at the new version.
func TestAConflictOnTheReceiptIsARetry(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 600)
		e.prov.mu.Lock()
		e.prov.during = func() {
			if c, b := e.move(flow.Clerk, id, "ship", 2, ""); c != http.StatusOK {
				t.Errorf("ship: %d %s", c, b)
			}
		}
		e.prov.mu.Unlock()
		if c, b := e.move(flow.Manager, id, "pay", 1, ""); c != http.StatusOK {
			t.Fatalf("pay: %d %s", c, b)
		}
		eventually(t, "the receipt", e.receipt(t, id))
		if st, r := e.order(t, id); st != "shipped" || r != "rcpt-600-1" {
			t.Errorf("status %q receipt %q", st, r)
		}
		if calls, charged := e.prov.count(); calls != 1 || charged != 1 {
			t.Errorf("the provider was called %d times and charged %d", calls, charged)
		}
	})
}

// (h) The handler is given an event again after it wrote the receipt: the key of the write-back makes it a replay, so the order is not
// written a second time, and the provider is not asked again.
func TestAnEventDeliveredAgainWritesBackOnce(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 450)
		ev := z0.Event{ID: "ev-1", Resource: "order", RecordID: id, Op: z0.OpPatch, Actor: flow.Manager, Move: "pay"}
		for i := 0; i < 2; i++ {
			if err := e.fx.Charge(context.Background(), e.internal(t), ev); err != nil {
				t.Fatalf("delivery %d: %v", i+1, err)
			}
		}
		if v := e.version(t, id); v != 2 { // the create, one receipt
			t.Errorf("the order is at version %d: the receipt was written twice", v)
		}
		if st, r := e.order(t, id); st != "new" || r != "rcpt-450-1" {
			t.Errorf("status %q receipt %q", st, r)
		}
		if calls, charged := e.prov.count(); calls != 1 || charged != 1 {
			t.Errorf("the provider was called %d times and charged %d", calls, charged)
		}
	})
}

// (i) The bot is no token, and as an actor it may write the receipt and nothing else; a clerk may not write the receipt.
func TestTheBotMayWriteOnlyTheReceipt(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 100)
		if c, b := e.do(flow.Bot, "PATCH", "/orders/"+id, `{"receipt":"x"}`, "If-Match", `"1"`); c != http.StatusUnauthorized {
			t.Errorf("the bot as a bearer token: %d %s", c, b)
		}
		if c, b := e.do(flow.Clerk, "PATCH", "/orders/"+id, `{"receipt":"forged"}`, "If-Match", `"1"`); c != http.StatusForbidden {
			t.Errorf("a clerk writes the receipt: %d %s", c, b)
		}
		if c, b := e.asBot(t, "PATCH", "/orders/"+id, `{"total":1}`, "If-Match", `"1"`); c != http.StatusForbidden {
			t.Errorf("the bot writes the total: %d %s", c, b)
		}
		if c, b := e.asBot(t, "PATCH", "/orders/"+id, `{"receipt":"r","total":1}`, "If-Match", `"1"`); c != http.StatusForbidden {
			t.Errorf("the bot writes the receipt and the total: %d %s", c, b)
		}
		if c, b := e.asBot(t, "PATCH", "/orders/"+id, `{"receipt":"r"}`, "If-Match", `"1"`); c != http.StatusOK {
			t.Errorf("the bot writes the receipt: %d %s", c, b)
		}
		// A field the patch REMOVES is in the stored record only: the bot may not clear a reason it did not write.
		gone := e.create(t, flow.Clerk, 100)
		if c, b := e.move(flow.Clerk, gone, "cancel", 1, `{"cancel_reason":"duplicate"}`); c != http.StatusOK {
			t.Fatalf("cancel: %d %s", c, b)
		}
		if c, b := e.asBot(t, "PATCH", "/orders/"+gone, `{"cancel_reason":null}`, "If-Match", `"2"`); c != http.StatusForbidden {
			t.Errorf("the bot clears the cancel reason: %d %s", c, b)
		}
	})
}

// (j) A PATCH that makes an edge is that move, and the Rule of the move decides (docs/lifecycle.md, section 1): `reopen` is every edge,
// so only the admin may PATCH a new order to shipped. A create starts at the default, and an order is paid once.
func TestAPatchThatMakesAnEdgeIsDecidedByItsMove(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 100)
		if c, b := e.do(flow.Clerk, "PATCH", "/orders/"+id, `{"status":"shipped"}`, "If-Match", `"1"`); c != http.StatusForbidden {
			t.Errorf("a clerk patches new to shipped: %d %s", c, b)
		}
		if c, b := e.do(flow.Admin, "PATCH", "/orders/"+id, `{"status":"shipped"}`, "If-Match", `"1"`); c != http.StatusOK {
			t.Fatalf("an admin patches new to shipped: %d %s", c, b)
		}
		if c, b := e.move(flow.Manager, id, "pay", 2, ""); c != http.StatusForbidden { // no edge shipped to paid: no move, so the plain patch, which no rule allows
			t.Errorf("pay a shipped order: %d %s", c, b)
		}
		if st, _ := e.order(t, id); st != "shipped" {
			t.Errorf("status %q", st)
		}
		if c, b := e.do(flow.Clerk, "POST", "/orders", `{"number":"PO-2","total":1,"status":"paid"}`); c != http.StatusBadRequest || !strings.Contains(b, "move_refused") {
			t.Errorf("a create with status paid: %d %s", c, b)
		}
	})
}

// (k) A move leaves only from the values it names: a new order is not shipped, a paid order may still be cancelled.
func TestAMoveLeavesOnlyFromItsValues(t *testing.T) {
	eachStore(t, nil, func(t *testing.T, e *env) {
		id := e.create(t, flow.Clerk, 100)
		if c, b := e.move(flow.Clerk, id, "ship", 1, ""); c < 400 || c >= 500 {
			t.Errorf("ship a new order: %d %s", c, b)
		}
		if st, _ := e.order(t, id); st != "new" {
			t.Errorf("status %q after the refused ship", st)
		}
		e.move(flow.Manager, id, "pay", 1, "")
		eventually(t, "the receipt", e.receipt(t, id))
		if c, b := e.move(flow.Clerk, id, "cancel", e.version(t, id), `{"cancel_reason":"changed their mind"}`); c != http.StatusOK {
			t.Errorf("cancel a paid order: %d %s", c, b)
		}
		if st, _ := e.order(t, id); st != "cancelled" {
			t.Errorf("status %q", st)
		}
	})
}
