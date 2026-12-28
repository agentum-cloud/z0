// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mail_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
	"github.com/agentum-cloud/z0/pgtest"
)

const secret = "7391-SECRET-code" // the code of every test: it must be found nowhere once the row ends

// kek is the key encryption key of every app of the tests: the code is a Secret, sealed at rest.
var kek = z0.WithKeyEncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

// The rows of mail: the handler named mail patches, the handler named writer creates, alice does everything (reads included), bob has no row.
const (
	rowMail   = `{"key":"mail","when":{"all":[{"field":"$request.handler","eq":"mail"},{"field":"$request.action","in":["patch","update"]}]},"then":{"effect":"allow"}}`
	rowWriter = `{"key":"writer","when":{"all":[{"field":"$request.handler","eq":"writer"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	rowAlice  = `{"key":"alice","when":{"field":"$request.scopes","has":"mails:update"},"then":{"effect":"allow"}}`
)

func seed(rows ...string) []byte {
	return []byte(`[{"name":"mail","resource":"mail","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
		strings.Join(rows, ",") + `]}}]`)
}

// sink is the Transport of a test: it keeps what it was given, and fails while err is set.
type sink struct {
	mu   sync.Mutex
	got  []mail.Message
	ctxs []context.Context
	err  error
	next mail.Transport // where a message goes on to, nil: nowhere
}

func (s *sink) send(ctx context.Context, m mail.Message) error {
	s.mu.Lock()
	s.got, s.ctxs = append(s.got, m), append(s.ctxs, ctx)
	next, err := s.next, s.err
	s.mu.Unlock()
	if next != nil { // (several at once)
		return next(ctx, m)
	}
	return err
}

func (s *sink) through(next mail.Transport) { s.mu.Lock(); defer s.mu.Unlock(); s.next = next }

func (s *sink) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.got) }

type rig struct {
	t      *testing.T
	pool   *pgxpool.Pool
	app    *z0.App
	ts     *httptest.Server
	h      z0.Handler // the handle of the handler mail
	writer z0.Handler
	sink   *sink
}

func newRig(t *testing.T, rows ...string) *rig {
	t.Helper()
	r, err := build(t, seed(rows...))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func build(t *testing.T, policy []byte) (*rig, error) {
	t.Helper()
	ctx := context.Background()
	ddl, err := os.ReadFile("testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, pgtest.FromDDL(t, string(ddl)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	g := &rig{t: t, pool: pool, sink: &sink{}}
	var plug, wplug z0.Option
	g.h, plug = mail.New(g.sink.send)
	g.writer, wplug = z0.WithPlugin(z0.Plugin{Name: "writer"})
	verify := func(_ context.Context, tok string) (z0.Principal, error) {
		var scopes []string
		if tok == "alice" {
			scopes = []string{"mails:create", "mails:read", "mails:list", "mails:update", "mails:patch", "mails:delete"}
		}
		return z0.Principal{Actor: tok, Scopes: scopes, Audience: []string{"https://api.test", "https://api.test/mcp"}}, nil
	}
	g.app, err = z0.New(nil, plug, wplug, z0.WithPool(pool), kek, platformtest.Fixture(policy), z0.WithAuth("https://api.test", verify, "https://idp.test"))
	if err != nil {
		return nil, err
	}
	t.Cleanup(g.app.Close)
	g.ts = httptest.NewServer(g.app)
	t.Cleanup(g.ts.Close)
	return g, nil
}

// write makes a mail as the handler writer (a module's own write) and returns its id.
func (g *rig) write(rec map[string]any) string {
	g.t.Helper()
	var id string
	err := z0.Do(g.app.Context(context.Background()), z0.AsHandler(g.writer), func(tx z0.Tx) error {
		out, err := tx.Create("mail", rec)
		if err == nil {
			id, _ = out["id"].(string)
		}
		return err
	})
	if err != nil {
		g.t.Fatal(err)
	}
	return id
}

func msg(to string) map[string]any {
	return map[string]any{"to": to, "purpose": "verify", "record_id": "r1", "code": secret, "expires_in": json.Number("600")}
}

// row is the raw row: status, code (NULL: "").
func (g *rig) row(id string) (status, code string) {
	g.t.Helper()
	var c *string
	if err := g.pool.QueryRow(context.Background(), `SELECT status, code FROM mails WHERE id = $1`, id).Scan(&status, &c); err != nil {
		g.t.Fatal(err)
	}
	if c != nil {
		code = *c
	}
	return
}

// ends waits for the row to leave queued: the status it ends in.
func (g *rig) ends(id string) string {
	g.t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if s, _ := g.row(id); s != "queued" {
			return s
		}
	}
	g.t.Fatal("the row did not end")
	return ""
}

func (g *rig) as(who, method, path, body string) (int, string) {
	g.t.Helper()
	send := func(m, p, b string, hdr ...string) (int, string, http.Header) {
		r, _ := http.NewRequest(m, g.ts.URL+p, strings.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+who)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/vnd.z0+json")
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			g.t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out), resp.Header
	}
	if method == "GET" || method == "POST" {
		c, b, _ := send(method, path, body)
		return c, b
	}
	_, _, h := send("GET", path, "")
	c, b, _ := send(method, path, body, "If-Match", h.Get("ETag"))
	return c, b
}

// TestTheSettingsReachTheSendSites: the ctx of the handler, of a public route and of a goroutine started after the
// request (identity's post-commit send) carries the settings snapshot, so z0.LookupSetting("mail.send.enabled") answers true at each.
func TestTheSettingsReachTheSendSites(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	id := g.write(msg("a@example.com"))
	g.ends(id)
	if _, ok := z0.LookupSetting(g.sink.ctxs[0], "mail.send.enabled"); !ok {
		t.Fatal("the handler's ctx has no settings")
	}
	if _, ok := z0.LookupSetting(g.app.Context(context.Background()), "mail.send.enabled"); !ok {
		t.Fatal("the app's ctx has no settings")
	}
	seen := make(chan [2]bool, 1)
	probe := z0.Plugin{Name: "probe", Routes: []z0.Route{{Method: "GET", Path: "/probe", ID: "probe", Public: true, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, inReq := z0.LookupSetting(r.Context(), "mail.send.enabled")
		go func(ctx context.Context) {
			_, after := z0.LookupSetting(context.WithoutCancel(ctx), "mail.send.enabled")
			seen <- [2]bool{inReq, after}
		}(r.Context())
	})}}}
	_, popt := z0.WithPlugin(probe)
	h, mopt := mail.New(g.sink.send)
	_ = h
	app, err := z0.New(nil, mopt, popt, z0.WithPool(g.pool), kek, platformtest.Fixture(seed(rowMail)))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ts := httptest.NewServer(app)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/probe")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := <-seen; got != [2]bool{true, true} {
		t.Fatalf("a public route and the goroutine after it: %v", got)
	}
}

// A create is delivered once, with its fields; the row ends sent with the code NULL; a redelivery of the ended row sends nothing.
func TestACreateIsDeliveredOnce(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	id := g.write(msg("a@example.com"))
	if s := g.ends(id); s != "sent" {
		t.Fatalf("status %s", s)
	}
	if _, code := g.row(id); code != "" {
		t.Fatalf("code %q", code)
	}
	want := mail.Message{ID: id, To: "a@example.com", Purpose: "verify", RecordID: "r1", Code: secret}
	if g.sink.count() != 1 {
		t.Fatalf("the Transport got %+v", g.sink.got)
	}
	// ExpiresIn is the time left at the send, which the runner makes a moment after the create: so (9m50s, 10m], not 10m
	got := g.sink.got[0]
	if left := got.ExpiresIn; left <= 9*time.Minute+50*time.Second || left > 10*time.Minute {
		t.Fatalf("the time left at the delivery: %v", left)
	}
	got.ExpiresIn = 0
	if got != want {
		t.Fatalf("the Transport got %+v", g.sink.got)
	}
	ctx := g.app.Context(context.Background())
	if err := mail.Deliver(ctx, g.h, g.sink.send, z0.Event{ID: "e", RecordID: id, Attempt: 2}); err != nil || g.sink.count() != 1 {
		t.Fatalf("a redelivery after the end: %v, %d sends", err, g.sink.count())
	}
	var rows int
	_ = g.pool.QueryRow(context.Background(), `SELECT count(*) FROM z0_outbox WHERE handler = 'mail'`).Scan(&rows)
	if rows != 1 { // Match: the handler's own patch left no row, so no loop
		t.Fatalf("%d outbox rows of the handler", rows)
	}
}

// No API answer, event, outbox row or table holds the code after the delivery, and a row of the policy cannot name it.
func TestTheSecretIsNowhere(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter, rowAlice)
	c, body := g.as("alice", "POST", "/mails", `{"to":"b@example.com","purpose":"verify","code":"`+secret+`"}`)
	if c != 201 || strings.Contains(body, secret) || hasCode(body) {
		t.Fatalf("the create answered %d %s", c, body)
	}
	var made struct{ ID string }
	_ = json.Unmarshal([]byte(body), &made)
	g.ends(made.ID)
	for _, p := range []string{"/mails/" + made.ID, "/mails"} {
		if c, b := g.as("alice", "GET", p, ""); c != 200 || strings.Contains(b, secret) || hasCode(b) {
			t.Fatalf("GET %s: %d %s", p, c, b)
		}
	}
	if c, b := g.as("alice", "POST", "/batch", `{"requests":[{"method":"GET","path":"/mails/`+made.ID+`"}]}`); strings.Contains(b, secret) {
		t.Fatalf("batch %d %s", c, b)
	}
	tables, _ := g.pool.Query(context.Background(), `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public'`)
	var names []string
	for tables.Next() {
		var n string
		_ = tables.Scan(&n)
		names = append(names, n)
	}
	tables.Close()
	for _, n := range names {
		var hits int
		if err := g.pool.QueryRow(context.Background(), fmt.Sprintf(`SELECT count(*) FROM %q t WHERE t::text LIKE '%%' || $1 || '%%'`, n), secret).Scan(&hits); err != nil || hits != 0 {
			t.Fatalf("table %s holds the code: %d %v", n, hits, err)
		}
	}
	// a row that names the Secret is refused at the start
	if _, err := build(t, seed(rowMail, `{"key":"s","when":{"field":"code","eq":"x"},"then":{"effect":"allow"}}`)); err == nil {
		t.Fatal("a row on the Secret was taken")
	}
}

// hasCode says whether the answer has a member code (the _fields description of the member is no value).
func hasCode(body string) bool {
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	_, ok := m["code"]
	return ok
}

// Only the handler changes a row; a create starts at queued whatever it says; with no row a create is 403.
func TestOnlyTheHandlerChangesARow(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter, rowAlice)
	id := g.write(msg("c@example.com"))
	g.ends(id)
	if c, b := g.as("alice", "PATCH", "/mails/"+id, `{"status":"queued"}`); c != 403 {
		t.Fatalf("PATCH: %d %s", c, b)
	}
	if c, _ := g.as("alice", "DELETE", "/mails/"+id, ""); c != 403 {
		t.Fatalf("DELETE: %d", c)
	}
	c, b := g.as("alice", "POST", "/mails", `{"to":"d@example.com","purpose":"x","status":"sent"}`)
	if c != 201 || !strings.Contains(b, `"status":"queued"`) && !strings.Contains(b, `"status": "queued"`) {
		t.Fatalf("a forged create: %d %s", c, b)
	}
	if c, _ := g.as("bob", "POST", "/mails", `{"to":"d@example.com","purpose":"x"}`); c != 403 {
		t.Fatalf("a create with no row: %d", c)
	}
}

// A Transport error is the handler's error (retried); the last attempt ends the row failed with the code wiped; the next send works.
func TestAFailureRetriesThenWipes(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	g.sink.err = errors.New("smtp down")
	ctx := g.app.Context(context.Background())
	id := g.write(msg("e@example.com"))
	time.Sleep(200 * time.Millisecond) // the runner's own first try may run: it fails, and the row stays queued with its code
	e := z0.Event{ID: "e", RecordID: id, Attempt: 3, At: time.Now()}
	if err := mail.Deliver(ctx, g.h, g.sink.send, e); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("the error of a failed send: %v", err)
	}
	if s, code := g.row(id); s != "queued" || code == "" || strings.Contains(code, secret) { // the row keeps its code, sealed (Secret)
		t.Fatalf("after a failed try the row is %s %q", s, code)
	}
	e.Attempt = 20
	if err := mail.Deliver(ctx, g.h, g.sink.send, e); err == nil {
		t.Fatal("the last attempt did not fail")
	}
	if s, code := g.row(id); s != "failed" || code != "" {
		t.Fatalf("after the last attempt: %s %q", s, code)
	}
}

// lastAttempt delivers the row once more as the last attempt through send, on a ctx whose deadline is 300 ms (the lease), and returns what
// Deliver returned; the app's own transport fails first, so the runner's tries leave the row queued with its code.
func lastAttempt(t *testing.T, send mail.Transport) (g *rig, id string, err error) {
	t.Helper()
	g = newRig(t, rowMail, rowWriter)
	g.sink.err = errors.New("smtp down")
	id = g.write(msg("g@example.com"))
	time.Sleep(200 * time.Millisecond)
	ctx, cancel := context.WithTimeout(g.app.Context(context.Background()), 300*time.Millisecond)
	defer cancel()
	defer func() { _ = recover() }() // the panic of the Transport goes on through Deliver
	err = mail.Deliver(ctx, g.h, send, z0.Event{ID: "e", RecordID: id, Attempt: 20, At: time.Now()})
	return g, id, err
}

// A Transport that waits out the lease on the last attempt still leaves the row failed, the code wiped.
func TestTheLastAttemptOverrunningTheLeaseWipes(t *testing.T) {
	t.Parallel()
	g, id, err := lastAttempt(t, func(ctx context.Context, _ mail.Message) error { <-ctx.Done(); return ctx.Err() })
	if err == nil {
		t.Fatal("the last attempt did not fail")
	}
	if s, code := g.row(id); s != "failed" || code != "" {
		t.Fatalf("after the overrun: %s %q", s, code)
	}
}

// A Transport that panics on the last attempt does the same.
func TestTheLastAttemptPanickingWipes(t *testing.T) {
	t.Parallel()
	g, id, _ := lastAttempt(t, func(context.Context, mail.Message) error { panic("boom") })
	if s, code := g.row(id); s != "failed" || code != "" {
		t.Fatalf("after the panic: %s %q", s, code)
	}
}

// A last attempt whose lease is over before it reads the row (a loaded machine, a cancelled ctx) still leaves the row failed, the code wiped,
// and a row ended already is left as it is.
func TestTheLastAttemptThatCannotReadTheRowWipes(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	g.sink.err = errors.New("smtp down")
	id := g.write(msg("h@example.com"))
	dead, cancel := context.WithCancel(g.app.Context(context.Background()))
	cancel()
	if err := mail.Deliver(dead, g.h, g.sink.send, z0.Event{ID: "e", RecordID: id, Attempt: 20, At: time.Now()}); err == nil {
		t.Fatal("a dead ctx read the row")
	}
	if s, code := g.row(id); s != "failed" || code != "" {
		t.Fatalf("after the dead lease: %s %q", s, code)
	}
	if err := mail.Deliver(g.app.Context(context.Background()), g.h, g.sink.send, z0.Event{ID: "e", RecordID: id, Attempt: 20, At: time.Now()}); err != nil {
		t.Fatalf("a redelivery of an ended row: %v", err)
	}
	if s, _ := g.row(id); s != "failed" {
		t.Fatalf("a redelivery changed the ended row to %s", s)
	}
}

// mail.send.enabled false (the deploy pins it): the row is dropped, nothing is sent, the code is NULL.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestOffDropsAndWipes(t *testing.T) {
	t.Setenv("Z0_SETTINGS", `{"mail.send.enabled":false}`) //testhygiene:ok the deploy pins it through the process environment, as in production
	g := newRig(t, rowMail, rowWriter)
	id := g.write(msg("f@example.com"))
	if s := g.ends(id); s != "dropped" {
		t.Fatalf("status %s", s)
	}
	if _, code := g.row(id); code != "" || g.sink.count() != 0 {
		t.Fatalf("code %q, %d sends", code, g.sink.count())
	}
}

// The exchange with a server and the end of the row after it fit into the lease with some room, so no other instance takes the message meanwhile.
func TestAnExchangeFitsIntoTheLease(t *testing.T) {
	t.Parallel()
	if left := mail.Lease - mail.Exchange - mail.Ending; left < 10*time.Second {
		t.Errorf("%v are left of the lease after the longest exchange and the end of the row", left)
	}
}

// An app with the plugin and no row for the handler's patch does not start.
func TestNoRowNoStart(t *testing.T) {
	t.Parallel()
	_, err := build(t, seed(rowWriter))
	if err == nil || !strings.Contains(err.Error(), "mail") {
		t.Fatalf("start: %v", err)
	}
}

// `to` is one address: a name, a list, a line break (a header injected into the mail the Transport builds) or a second @ is a 400 on `to` and
// makes no row; a plain address is 201.
func TestToIsOneAddress(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter, rowAlice)
	for _, to := range []string{"a@b.test\r\nBcc: x@y.test", "A <a@b.test>", "a@b.test, c@d.test", "a@b.test;c@d.test", "-oQ/tmp/-X/var/www/x.php@b.test", "-a@b.test", "a@b@c.test", "a b@c.test", "@b.test", "a@"} {
		body, _ := json.Marshal(map[string]any{"to": to, "purpose": "x"})
		if c, b := g.as("alice", "POST", "/mails", string(body)); c != 400 || !strings.Contains(b, `"field":"/to"`) {
			t.Errorf("%q: %d %s", to, c, b)
		}
	}
	var n int
	_ = g.pool.QueryRow(context.Background(), `SELECT count(*) FROM mails`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d rows after the refusals", n)
	}
	if c, b := g.as("alice", "POST", "/mails", `{"to":"a@b.test","purpose":"x"}`); c != 201 {
		t.Fatalf("a plain address: %d %s", c, b)
	}
}

// A message whose code has expired by the delivery (a retry after the outbox's delay) is dropped, never sent; one still good is sent with
// what is left of its life.
func TestAnExpiredCodeIsDroppedNotSent(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	g.sink.err = errors.New("smtp down") // the runner's own tries leave the rows queued
	ctx := g.app.Context(context.Background())
	var got []mail.Message
	var mu sync.Mutex
	send := func(_ context.Context, m mail.Message) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, m)
		return nil
	}
	late, soon := g.write(msg("i@example.com")), g.write(msg("j@example.com"))
	time.Sleep(200 * time.Millisecond)
	if err := mail.Deliver(ctx, g.h, send, z0.Event{ID: "e", RecordID: late, Attempt: 5, At: time.Now().Add(-11 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if s, code := g.row(late); s != "dropped" || code != "" {
		t.Fatalf("the expired message: %s %q", s, code)
	}
	mu.Lock()
	n := len(got)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("the Transport got an expired code: %+v", got)
	}
	if err := mail.Deliver(ctx, g.h, send, z0.Event{ID: "e", RecordID: soon, Attempt: 5, At: time.Now().Add(-4 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].ExpiresIn <= 5*time.Minute+59*time.Second || got[0].ExpiresIn > 6*time.Minute {
		t.Fatalf("what is left of the life: %+v", got)
	}
	if s, code := g.row(soon); s != "sent" || code != "" {
		t.Fatalf("the message with time left: %s %q", s, code)
	}
}

// On the last attempt the code is gone from the row before the Transport runs (a crash in it, or an end that fails, leaves none behind),
// while the Transport still has it in the Message.
func TestTheLastAttemptWipesBeforeTheSend(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	g.sink.err = errors.New("smtp down")
	id := g.write(msg("k@example.com"))
	time.Sleep(200 * time.Millisecond)
	var inRow *string
	var held string
	send := func(ctx context.Context, m mail.Message) error {
		held = m.Code
		return g.pool.QueryRow(ctx, `SELECT code FROM mails WHERE id = $1`, id).Scan(&inRow)
	}
	if err := mail.Deliver(g.app.Context(context.Background()), g.h, send, z0.Event{ID: "e", RecordID: id, Attempt: 20, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if held != secret || inRow != nil {
		t.Fatalf("the Message held %q, the row %v", held, inRow)
	}
}

// A life of 0 or less (a writer that computes the time left, an invitation sent at its end) is run out, dropped and never
// sent as "no end"; a life over a year is refused at the create.
func TestALifeOfZeroOrLessIsDroppedNotSentAsNoEnd(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter, rowAlice)
	for _, s := range []string{"0", "-5"} {
		rec := msg("l@example.com")
		rec["expires_in"] = json.Number(s)
		if st := g.ends(g.write(rec)); st != "dropped" {
			t.Fatalf("expires_in %s ended %s", s, st)
		}
	}
	if n := g.sink.count(); n != 0 {
		t.Fatalf("the Transport got %+v", g.sink.got)
	}
	if c, b := g.as("alice", "POST", "/mails", `{"to":"a@b.test","purpose":"x","expires_in":31536001}`); c != 400 || !strings.Contains(b, `"field":"/expires_in"`) {
		t.Fatalf("a life over a year: %d %s", c, b)
	}
}

// The time left never exceeds the writer's expires_in, whatever the clock of the creator said (an event 5 minutes ahead).
func TestTheTimeLeftNeverExceedsWhatTheWriterGave(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	g.sink.err = errors.New("smtp down")
	id := g.write(msg("m@example.com"))
	time.Sleep(200 * time.Millisecond)
	var got mail.Message
	send := func(_ context.Context, m mail.Message) error { got = m; return nil }
	if err := mail.Deliver(g.app.Context(context.Background()), g.h, send, z0.Event{ID: "e", RecordID: id, Attempt: 5, At: time.Now().Add(5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got.ExpiresIn <= 9*time.Minute+59*time.Second || got.ExpiresIn > 10*time.Minute {
		t.Fatalf("a creator 5 minutes ahead gave %v", got.ExpiresIn)
	}
}

// Parcel is the resource of an application that ran before it had the mail plugin.
type Parcel struct{ z0.Schema }

func (Parcel) Fields() []z0.Field { return []z0.Field{z0.String("n").MaxLen(20)} }

const parcels = `CREATE TABLE "parcels" ("id" uuid PRIMARY KEY, "version" bigint NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "created_by" text,
	"created_kind" text, "created_via" text, "updated_by" text, "deleted_at" timestamptz, "deleted_by" text, "n" text NOT NULL)`

// An application that runs, and had no mail, adds the plugin with one line: its table is in force in the start that adds it, so the start passes the plugin's
// Need while the program before it still runs, and the first message of a module is delivered. A table of the application's that lacks the plugin's row is
// refused and leaves nothing.
func TestAnAppThatRunsAddsThePlugin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ddl, err := os.ReadFile("testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, pgtest.FromDDL(t, string(ddl), parcels))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	own := []byte(`[{"name":"parcels","resource":"parcel","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[]}}]`)
	g := &rig{t: t, pool: pool, sink: &sink{}}
	start := func(opts ...z0.Option) (*z0.App, error) {
		var wplug z0.Option
		g.writer, wplug = z0.WithPlugin(z0.Plugin{Name: "writer"})
		verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{Actor: "alice"}, nil }
		a, err := z0.New([]z0.Interface{Parcel{}}, append(opts, wplug, z0.WithPool(pool), kek, platformtest.Fixture(own), z0.WithAuth("https://api.test", verify, "https://idp.test"))...)
		if err == nil {
			t.Cleanup(a.Close)
		}
		return a, err
	}
	names := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM z0_known`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := start(); err != nil {
		t.Fatal(err)
	}
	before := names()
	_, plug := mail.New(g.sink.send)
	if _, err := start(plug, platformtest.Fixture(seed(rowWriter))); err == nil || !strings.Contains(err.Error(), `the handler "mail" has no row`) || !strings.Contains(err.Error(), "nothing of it is written") {
		t.Fatalf("the plugin on a table without its row: %v, want it refused", err)
	}
	if n := names(); n != before {
		t.Errorf("the refused start left %d names, want %d", n, before)
	}
	_, plug = mail.New(g.sink.send)
	if g.app, err = start(plug); err != nil {
		t.Fatalf("the plugin with its own table: %v", err)
	}
	if s := g.ends(g.write(msg("a@example.com"))); s != "sent" || g.sink.count() != 1 {
		t.Errorf("the first message: %s, %d sends", s, g.sink.count())
	}
}

// The plugin's own table: a module of the program writes a mail, as itself and for a person, and the plugin ends it. Nobody else writes one, whoever they are and
// whatever their token holds, nor a flow; and nobody reads one.
func TestTheTableOfThePlugin(t *testing.T) {
	t.Parallel()
	g, err := build(t, []byte(`[]`))
	if err != nil {
		t.Fatal(err)
	}
	if s := g.ends(g.write(msg("a@example.com"))); s != "sent" {
		t.Errorf("a module's mail: %s", s)
	}
	person := z0.Principal{Actor: "alice", Kind: z0.KindPerson}
	ctx := g.app.Context(context.Background())
	create := func(as z0.Authority) error {
		return z0.Do(ctx, as, func(tx z0.Tx) error { _, err := tx.Create("mail", msg("b@example.com")); return err })
	}
	if err := create(z0.AsHandlerFor(g.writer, person)); err != nil {
		t.Errorf("a module that acts for a person: %v", err)
	}
	for name, who := range map[string]z0.Principal{
		"a person": person, "an agent": {Actor: "alice", Kind: z0.KindAgent, Via: "assistant"}, "a service, as a flow is": {Actor: "f", Kind: z0.KindService},
		"the owner": {Actor: "owner", Kind: z0.KindPerson, Scopes: []string{"mails:create", "mails:list", "mails:read"}},
	} {
		if err := create(z0.As(who)); !errors.Is(err, z0.ErrForbidden) {
			t.Errorf("%s writes a mail: %v, want it refused", name, err)
		}
		for _, q := range []z0.Request{{Resource: "mail", Op: z0.OpCreate, New: msg("b@example.com")}, {Resource: "mail", Op: z0.OpList}} {
			if err := z0.Allowed(ctx, q, who); !errors.Is(err, z0.ErrForbidden) {
				t.Errorf("%s asks to %s: %v, want it refused", name, q.Op, err)
			}
		}
	}
	if err := z0.Allowed(ctx, z0.Request{Resource: "mail", Op: z0.OpCreate, New: msg("b@example.com")}, z0.Principal{}); !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("a visitor writes a mail: %v", err)
	}
	if c, body := g.as("alice", "POST", "/mails", `{"to":"b@example.com","purpose":"reset","code":"1"}`); c != 403 {
		t.Errorf("a token with every scope of mail: %d %s", c, body)
	}
}
