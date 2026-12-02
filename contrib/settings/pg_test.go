// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// newPG makes a database of its own with the table of the overrides and points DATABASE_URL at it.
func newPG(t *testing.T) {
	t.Helper()
	admin := "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		admin = u
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	name := fmt.Sprintf("settings_%d", time.Now().UnixNano())
	if _, err := c.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); _ = c.Close(ctx) })
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	d, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(ctx) }()
	schema, err := os.ReadFile("testdata/schema.sql") // what "z0 ddl" prints for Setting
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_STORE", "")
	t.Setenv("DATABASE_URL", u.String())
}

// release is one App of a deployment: the bounds of its release for the live setting page, the restart setting fixed and rate.
func release(t *testing.T, maxPage int) (h hi, probe func() string) {
	t.Helper()
	page := &z0.Setting[int]{Key: "shop.api.page", Default: 20, Min: 1, Max: maxPage, Live: true}
	fx := &z0.Setting[int]{Key: "shop.api.fixed", Default: 5, Min: 1, Max: 100}
	rt := &z0.Setting[int]{Key: "shop.api.rate", Default: 10, Min: 1, Max: maxPage, Live: true, HighImpact: true}
	pr := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "%d %d %d", page.Get(r.Context()), fx.Get(r.Context()), rt.Get(r.Context()))
	})
	app, err := z0.New([]z0.Interface{settings.Setting{}}, append(settings.Options(),
		z0.WithSettings(page, fx, rt), z0.WithAuth(aud, verifyHI, "https://idp.test"), z0.WithPublic(pr, "/probe"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	h = hi{t, ts.URL}
	return h, h.probe
}

func waitPG(t *testing.T, probe func() string, want string) {
	t.Helper()
	got := ""
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got = probe(); got == want {
			return
		}
	}
	t.Fatalf("the settings say %q, want %q within 3 s", got, want)
}

func TestTwoInstancesOnePostgreSQL(t *testing.T) {
	newPG(t)
	a, _ := release(t, 100)
	_, probeB := release(t, 100)
	// a live change by one instance is seen by the other within the poll; a restart-only one is not, until a restart
	pid := str(a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.page","value":"40"}`), "id")
	a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.fixed","value":"9"}`)
	waitPG(t, probeB, "40 5 10")
	time.Sleep(1300 * time.Millisecond)
	if got := probeB(); got != "40 5 10" {
		t.Fatalf("a restart setting changed under a running instance: %s", got)
	}
	_, probeC := release(t, 100) // started after the change
	if got := probeC(); got != "40 9 10" {
		t.Fatalf("a restart setting at the next start: %s", got)
	}
	// a release whose bounds refuse the stored override answers the default, and the admin sees the row
	n, probeN := release(t, 30)
	if got := probeN(); got != "20 9 10" {
		t.Fatalf("an override outside the bounds of this release: %s", got)
	}
	if _, m := n.call("ann", "GET", "/settings/"+pid, ""); str(m, "value") != "40" || str(m, "status") != "active" {
		t.Fatalf("the stale override is not listed with its row: %v", m)
	}
	// the confirm rechecks the bounds of the release that confirms: 50 was in bounds for a (100), not for n (30)
	rid := str(a.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50"}`), "id")
	if c, m := n.call("ann", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"50"}`); c != 422 {
		t.Fatalf("a confirm outside the bounds of the release: %d %v", c, m)
	}
	a.must(200, "bob", "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"50"}`)
	waitPG(t, probeB, "40 5 50")
	// a reset by DELETE of a low-impact key: the default again on every instance, no write of it
	a.must(204, "ann", "DELETE", "/settings/"+pid, ``)
	waitPG(t, probeB, "20 5 50")
	if !strings.Contains(a.probe(), "20") {
		t.Fatal("instance a")
	}
}

// releaseHosts is an App of a release that declares the setting shop.net.hosts as mode says: "open", "redacted", or "" (not declared).
func releaseHosts(t *testing.T, mode string) string {
	t.Helper()
	opts := append(settings.Options(), z0.WithAuth(aud, verifyAll, "https://idp.test"))
	if mode != "" {
		opts = append(opts, z0.WithSettings(&z0.Setting[string]{Key: "shop.net.hosts", Default: "a", OneOf: []string{"a", secret}, Live: true, Redacted: mode == "redacted"}))
	}
	app, err := z0.New([]z0.Interface{settings.Setting{}}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	return ts.URL
}

// The visibility of a value follows the declaration of the release that serves the read, never a copy stored in the row: a row written
// when the key was open is hidden once a release marks it Redacted, and hidden when a release no longer declares the key.
func TestAStoredRowFollowsTheDeclarationNow(t *testing.T) {
	newPG(t)
	old := releaseHosts(t, "open")
	code, body := do(t, old, "admin", "POST", "/settings", `{"key":"shop.net.hosts@eu","value":"\"`+secret+`\""}`)
	if code != 201 {
		t.Fatalf("store: %d %s", code, body)
	}
	if code, body = do(t, old, "reader", "GET", "/settings", ""); code != 200 || !strings.Contains(body, secret) {
		t.Fatalf("an open key is read by settings:read: %d %s", code, body)
	}
	for mode, now := range map[string]string{"redacted": releaseHosts(t, "redacted"), "undeclared": releaseHosts(t, "")} {
		for _, p := range []string{"/settings", "/settings?base=shop.net.hosts", "/settings?key=shop.net.hosts@eu&expand=value"} {
			if code, body := do(t, now, "reader", "GET", p, ""); code == 200 && (strings.Contains(body, secret) || strings.Contains(body, "shop.net.hosts")) {
				t.Errorf("%s: a settings:read holder reads %s: %d %s", mode, p, code, body)
			}
		}
		if code, body := do(t, now, "reveal", "GET", "/settings", ""); code != 200 || !strings.Contains(body, secret) {
			t.Errorf("%s: a holder of settings:reveal does not see the row: %d %s", mode, code, body)
		}
	}
	gone := releaseHosts(t, "")
	_, list := do(t, gone, "reveal", "GET", "/settings", "")
	var rows struct{ Items []struct{ ID string } }
	_ = json.Unmarshal([]byte(list), &rows)
	if len(rows.Items) != 1 {
		t.Fatalf("list: %s", list)
	}
	if code, body := do(t, gone, "reader", "DELETE", "/settings/"+rows.Items[0].ID, ""); code == 204 || code == 200 {
		t.Errorf("a reader deletes an undeclared key's row: %d %s", code, body)
	}
	// a stale override is not edited, not even to reset it by a proposal: it is deleted
	if code, body := do(t, gone, "admin", "PATCH", "/settings/"+rows.Items[0].ID, `{"proposal":"reset"}`, "If-Match", `"1.z0"`); code != 422 {
		t.Errorf("an admin resets a stale override by a proposal: %d %s", code, body)
	}
	// a stale override of a key that is no longer declared can be deleted by one who may reveal it
	if code, m := (hi{t, gone}).call("admin", "DELETE", "/settings/"+rows.Items[0].ID, ""); code != 204 && code != 200 {
		t.Errorf("an admin deletes the stale override: %d %v", code, m)
	}
}

// A pending proposal whose list of proposers cannot be read (missing, empty, damaged) is confirmed by nobody while the separation is on:
// failing open would let the proposer confirm. A readable list is added to the proposer columns, which stay authoritative.
func TestAnUnreadableListOfProposersFailsClosed(t *testing.T) {
	newPG(t)
	h, _ := release(t, 100)
	sid := str(h.must(201, "ann", "POST", "/settings", `{"key":"settings.confirm.separate_person","value":"true"}`), "id")
	h.must(200, "ann", "PATCH", "/settings/"+sid, `{"proposal":"none","proposed_value":"true"}`) // the switch is still off: ann confirms her own
	time.Sleep(1300 * time.Millisecond)
	rid := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"50"}`), "id")
	c, err := pgx.Connect(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	set := func(v any) {
		if _, err := c.Exec(context.Background(), `UPDATE settings SET proposers = $1 WHERE id = $2`, v, rid); err != nil {
			t.Fatal(err)
		}
	}
	confirm := func(tok string) int {
		code, _ := h.call(tok, "PATCH", "/settings/"+rid, `{"proposal":"none","proposed_value":"50"}`)
		return code
	}
	for name, v := range map[string]any{"missing": nil, "empty text": "", "empty list": "[]", "damaged": "{not json", "wrong type": `["bob", 5]`, "empty element": `[""]`, "null element": `[null]`, "one empty of two": `["bob", ""]`} {
		set(v)
		for _, tok := range []string{"ann", "carol"} { // the proposer, and another person
			if code := confirm(tok); code != 422 {
				t.Errorf("%s: %s confirms a proposal whose proposers cannot be read: %d", name, tok, code)
			}
		}
	}
	set(`["bob"]`) // a list that does not name ann: the column proposed_by still does
	if code := confirm("ann"); code != 422 {
		t.Errorf("ann confirms although proposed_by names her: %d", code)
	}
	if code := confirm("carol"); code != 200 {
		t.Errorf("carol confirms a proposal whose proposers are readable: %d", code)
	}
}
