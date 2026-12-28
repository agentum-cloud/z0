// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

// kek is the key encryption key of every app of the tests: an app that serves the settings resource needs one.
var kek = z0.WithKeyEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

// pg is the database of one test.
type pg struct{ url string }

// newPG makes a database of its own with the table of the overrides and what the statements more make. With no PostgreSQL it fails.
func newPG(t *testing.T, more ...string) pg {
	t.Helper()
	schema, err := os.ReadFile("testdata/schema.sql") // what "z0 ddl" prints for Setting
	if err != nil {
		t.Fatal(err)
	}
	return pg{pgtest.FromDDL(t, append([]string{string(schema)}, more...)...)}
}

// pool opens a pool of the database as z0 opens its own from DATABASE_URL, closed with the test: one per App, as each instance of a
// deployment has its own.
func (db pg) pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(db.url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.BuildContextWatcherHandler = func(c *pgconn.PgConn) ctxwatch.Handler { // as internal/postgres.Config, which a contrib module does not import, by z0's own rule
		return &pgconn.CancelRequestContextWatcherHandler{Conn: c, DeadlineDelay: time.Second}
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // after the App's Close, registered later: WithPool leaves the pool open
	return pool
}

// opt makes an App use a pool of its own of the database.
func (db pg) opt(t *testing.T) z0.Option { return z0.WithPool(db.pool(t)) }

// A request whose context ends cancels its statement and keeps its connection, as on z0's own pool.
func TestThePoolOfATestKeepsACancelledConnection(t *testing.T) {
	t.Parallel()
	c, err := newPG(t).pool(t).Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Release()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Exec(ctx, "SELECT pg_sleep(10)"); err == nil {
		t.Fatal("the statement outlived its context")
	}
	if c.Conn().IsClosed() {
		t.Fatal("a cancelled statement closed its connection")
	}
	if _, err := c.Exec(t.Context(), "SELECT 1"); err != nil {
		t.Fatal(err)
	}
}

// release is one App of a deployment: the bounds of its release for the live setting page, the restart setting fixed and rate.
func release(t *testing.T, db pg, maxPage int) hi {
	t.Helper()
	page := &z0.Setting[int]{Key: "shop.api.page", Default: 20, Min: 1, Max: maxPage, Live: true}
	fx := &z0.Setting[int]{Key: "shop.api.fixed", Default: 5, Min: 1, Max: 100}
	rt := &z0.Setting[int]{Key: "shop.api.rate", Default: 10, Min: 1, Max: maxPage, Live: true}
	pr := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "%d %d %d", page.Get(r.Context()), fx.Get(r.Context()), rt.Get(r.Context()))
	})
	app, err := z0.New([]z0.Interface{}, append(testOptions(), db.opt(t), kek,
		withSettings(page, fx, rt), z0.WithAuth(aud, verifyHI, "https://idp.test"), withPublic(pr, "/probe"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return hi{t, ts.URL}
}

func TestTwoInstancesOnePostgreSQL(t *testing.T) {
	t.Parallel()
	db := newPG(t)
	a := release(t, db, 100)
	b := release(t, db, 100)
	// a live change by one instance is seen by the other within the poll; a restart-only one is not, until a restart. The live write is
	// the second: the loader reads every setting from one snapshot, so when b answers the page, it has read the restart-only row too.
	a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.fixed","value":"9"}`)
	pid := str(a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.page","value":"40"}`), "id")
	b.waitProbe("40 5 10")
	c := release(t, db, 100) // started after the change
	if got := c.probe(); got != "40 9 10" {
		t.Fatalf("a restart setting at the next start: %s", got)
	}
	// a release whose bounds refuse the stored override answers the default, and the admin sees the row, marked out_of_bounds at its
	// start; an instance whose bounds take it keeps it in force
	n := release(t, db, 30)
	if got := n.probe(); got != "20 9 10" {
		t.Fatalf("an override outside the bounds of this release: %s", got)
	}
	if _, m := n.call("ann", "GET", "/settings/"+pid, ""); str(m, "value") != "40" || str(m, "status") != "out_of_bounds" {
		t.Fatalf("the stale override is not listed with its row: %v", m)
	}
	// a write is held to the bounds of the release that serves it: 50 is in bounds for a (100), not for n (30)
	rid := str(a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"20"}`), "id")
	if c, m := n.call("ann", "PATCH", "/settings/"+rid, `{"value":"50"}`); c != 422 {
		t.Fatalf("a write outside the bounds of the release: %d %v", c, m)
	}
	a.must(200, "bob", "PATCH", "/settings/"+rid, `{"value":"50"}`)
	b.waitProbe("40 5 50")
	// a reset by DELETE of a low-impact key: the default again on every instance, no write of it
	a.must(204, "ann", "DELETE", "/settings/"+pid, ``)
	b.waitProbe("20 5 50")
	if !strings.Contains(a.probe(), "20") {
		t.Fatal("instance a")
	}
}

// revealRows is a table of the policy of settings: the row that hides (a get or a list of a redacted row is refused to every actor but the two the
// owner names, "reveal" and "admin"), then every request allowed.
var revealRows = []byte(`[{"name":"settings","resource":"setting","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
	`"default":{"effect":"deny"},"rows":[` +
	`{"key":"redacted-needs-reveal","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"redacted","eq":true},{"field":"$actor.id","not_in":["reveal","admin"]}]},"then":{"effect":"deny"}},` +
	`{"key":"everyone","when":{"all":[{"field":"$request.action","in":["get","list","create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}}]}}]`)

// releaseHosts is an App of a release that declares the setting shop.net.hosts as mode says: "open", "redacted", or "" (not declared), under
// revealRows.
func releaseHosts(t *testing.T, db pg, mode string) string {
	t.Helper()
	opts := append([]z0.Option{settings.Plugin()}, db.opt(t), kek, platformtest.Fixture(revealRows), z0.WithAuth(aud, verifyAll, "https://idp.test"))
	if mode != "" {
		opts = append(opts, withSettings(&z0.Setting[string]{Key: "shop.net.hosts", Default: "a", OneOf: []string{"a", secret}, Live: true, Redacted: mode == "redacted"}))
	}
	app, err := z0.New([]z0.Interface{}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return ts.URL
}

// The visibility of a value follows the declaration of the release that serves the read: a row written when the key was open is stamped
// redacted at the start of a release that marks it Redacted, or no longer declares the key, and that row hides it.
func TestAStoredRowFollowsTheDeclarationNow(t *testing.T) {
	t.Parallel()
	db := newPG(t)
	old := releaseHosts(t, db, "open")
	code, body := do(t, old, "admin", "POST", "/settings", `{"key":"shop.net.hosts@eu","value":"\"`+secret+`\""}`)
	if code != 201 {
		t.Fatalf("store: %d %s", code, body)
	}
	if code, body = do(t, old, "reader", "GET", "/settings", ""); code != 200 || !strings.Contains(body, secret) {
		t.Fatalf("an open key is listed by settings:list: %d %s", code, body)
	}
	for mode, now := range map[string]string{"redacted": releaseHosts(t, db, "redacted"), "undeclared": releaseHosts(t, db, "")} {
		for _, p := range []string{"/settings", "/settings?base=shop.net.hosts", "/settings?key=shop.net.hosts@eu&expand=value"} {
			if code, body := do(t, now, "reader", "GET", p, ""); code == 200 && (strings.Contains(body, secret) || strings.Contains(body, "shop.net.hosts")) {
				t.Errorf("%s: a reader reads %s: %d %s", mode, p, code, body)
			}
		}
		if code, body := do(t, now, "reveal", "GET", "/settings", ""); code != 200 || !strings.Contains(body, secret) {
			t.Errorf("%s: the revealer does not see the row: %d %s", mode, code, body)
		}
	}
	gone := releaseHosts(t, db, "")
	_, list := do(t, gone, "reveal", "GET", "/settings", "")
	var rows struct{ Items []struct{ ID string } }
	_ = json.Unmarshal([]byte(list), &rows)
	if len(rows.Items) != 1 {
		t.Fatalf("list: %s", list)
	}
	if code, body := do(t, gone, "reader", "DELETE", "/settings/"+rows.Items[0].ID, ""); code == 204 || code == 200 {
		t.Errorf("a reader deletes an undeclared key's row: %d %s", code, body)
	}
	// a stale override is not edited: it is deleted
	if code, body := do(t, gone, "admin", "PATCH", "/settings/"+rows.Items[0].ID, `{"value":"\"a\""}`, "If-Match", `"1.z0"`); code != 422 {
		t.Errorf("an admin edits a stale override: %d %s", code, body)
	}
	// a stale override of a key that is no longer declared can be deleted by one who may reveal it
	if code, m := (hi{t, gone}).call("admin", "DELETE", "/settings/"+rows.Items[0].ID, ""); code != 204 && code != 200 {
		t.Errorf("an admin deletes the stale override: %d %v", code, m)
	}
}
