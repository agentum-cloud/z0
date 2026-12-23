// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/postgres"
)

// OutboxPeek is an app resource whose Hook reads outbox_message in the transaction of its own write.
type OutboxPeek struct{ Schema }

func (OutboxPeek) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (OutboxPeek) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		_, err := ReaderFrom(ctx).List("outbox_message", 1)
		return err
	}
}

// siLocks counts the predicate locks that open SERIALIZABLE transactions hold on z0_outbox, in the database of f.
func (f *obFix) siLocks() (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation WHERE l.mode = 'SIReadLock' AND c.relname LIKE 'z0_outbox%' AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// G7 H1: no SERIALIZABLE transaction reads z0_outbox (Calvin 2026-12-04). A z0.Do's Get and List, and the Reader of a Hook (a flow's step is a
// Do), are refused for outbox_message with no predicate lock, while another SERIALIZABLE transaction is open; the REST get, in a View, still reads it.
func TestOutboxMessageIsNotReadInAWrite(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll(), table{OutboxPeek{}, allowAll()})
	id := f.row("ghost", "dead")
	app, err := f.db.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Rollback(t.Context()) }()
	if _, err := app.Exec(t.Context(), `SELECT txid_current()`); err != nil { // a snapshot and a read-write transaction, so the locks of the others stay
		t.Fatal(err)
	}
	ctx, as := f.a.Context(t.Context()), As(Principal{Actor: "n-alice", Kind: KindPerson})
	for name, read := range map[string]func(tx Tx) error{
		"Tx.Get":          func(tx Tx) error { _, _, err := tx.Get("outbox_message", id); return err },
		"Tx.List":         func(tx Tx) error { _, err := tx.List("outbox_message", 5); return err },
		"a Hook's Reader": func(tx Tx) error { _, err := tx.Create("outbox_peek", map[string]any{"n": "x"}); return err },
	} {
		if err := Do(ctx, as, read); err == nil || !strings.Contains(err.Error(), "SERIALIZABLE") {
			t.Errorf("%s of outbox_message in a Do: %v, want the refusal that names SERIALIZABLE", name, err)
		}
		if n := f.siLocks(); n != 0 {
			t.Fatalf("%d predicate locks on z0_outbox after %s", n, name)
		}
	}
	if n := f.count("true"); n != 1 {
		t.Errorf("%d rows in z0_outbox, want the one written by hand: a refused read wrote one", n)
	}
	if code, b := f.do(apAlice, "GET", "/outbox_messages/"+id, ""); code != 200 {
		t.Errorf("the REST get (a View): %d %s, want 200", code, b)
	}
	if n := f.siLocks(); n != 0 {
		t.Errorf("%d predicate locks after the REST get", n)
	}
	// W6-OR: the registry z0_outbox_instances (the pattern of siLocks matches it): the instance's heartbeat, and a discard, which reads it
	if err := f.a.store.(*postgres.Store).Beat(t.Context(), entries(t, f.db)[0]); err != nil {
		t.Fatal(err)
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+f.row("ghost", "pending")+"/discard", ""); code != 204 {
		t.Errorf("the discard of an orphan: %d %s, want 204", code, b)
	}
	if n := f.siLocks(); n != 0 {
		t.Errorf("%d predicate locks after a heartbeat and a discard", n)
	}
}

// G7 H1: a permission table whose aggregate names outbox_message is refused when it is made (the seed of an app is made at its start); the same
// aggregate over another resource starts.
func TestAPolicyThatCountsTheOutboxIsRefusedAtTheStart(t *testing.T) {
	t.Parallel()
	start := func(resource string) error {
		tb := tableOf("[" + allowRow + `,{"key":"r","when":{"field":"$input.n","gt":99},"then":{"effect":"deny"}}]`)
		tb["inputs"] = json.RawMessage(`[{"name":"n","value":{"count":{"resource":"` + resource + `"}}}]`)
		seed, _ := json.Marshal([]map[string]any{{"name": "allow-bare", "resource": "bare", "table": tb}})
		opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com"), WithSeed(seed)}
		schemas := []Interface{Bare{}}
		c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
		rs, err := c.resources(schemas) // as New: core's outbox_message is a resource of the app, so a table may name it
		if err != nil {
			t.Fatal(err)
		}
		a, err := newApp(t.Context(), rs, os.Getenv, os.Stderr, c)
		if err == nil {
			a.Close()
		}
		return err
	}
	if err := start("bare"); err != nil {
		t.Fatalf("a count of bare: %v", err)
	}
	if err := start("outbox_message"); err == nil || !strings.Contains(err.Error(), "outbox") {
		t.Errorf("a count of outbox_message: %v, want a refusal that names the outbox", err)
	}
}

// G7 H2: z0.Scopes lists the four scopes of outbox_message, the list a module that mints tokens cuts them to, and a checked token that holds
// outbox_messages:retry from that list runs a retry (no copy of the names).
func TestScopesListsTheOutboxMessageScopes(t *testing.T) {
	t.Parallel()
	scopes, err := Scopes([]Interface{Bare{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"read", "list", "retry", "discard"} {
		if !slices.Contains(scopes, "outbox_messages:"+op) {
			t.Errorf("Scopes has no outbox_messages:%s: %v", op, scopes)
		}
	}
	held := func(_ context.Context, tok string) (Principal, error) { // the token names the operation; the scope it holds is the one the list has
		i := slices.IndexFunc(scopes, func(s string) bool { return strings.HasPrefix(s, "outbox_messages:") && strings.HasSuffix(s, ":"+tok) })
		var have []string
		if i >= 0 {
			have = []string{scopes[i]}
		}
		return Principal{Actor: "n-alice", Kind: KindPerson, Audience: restAud, Scopes: have, CheckScopes: true}, nil
	}
	f := obApp(t, held, allowAll())
	id := f.row("ghost", "dead")
	if code, b := f.do("retry", "POST", "/outbox_messages/"+id+"/retry", ""); code != 204 {
		t.Errorf("a retry with outbox_messages:retry from Scopes: %d %s, want 204", code, b)
	}
	if s, _, _ := f.stateOf(id); s != "pending" {
		t.Errorf("the row is %s after the retry, want pending", s)
	}
}

// G7 L2: the ETag of an outbox row changes with a retry; W6-OV: the version is the row's revision, which never repeats, so the tag is strong.
func TestTheETagOfAnOutboxRowChangesWithARetry(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	id := f.row("ghost", "dead")
	etag := func() string {
		req := httptest.NewRequest("GET", "/outbox_messages/"+id, nil)
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer "+apAlice)
		w := httptest.NewRecorder()
		f.a.ServeHTTP(w, req)
		return w.Header().Get("ETag")
	}
	before := etag()
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+id+"/retry", ""); code != 204 {
		t.Fatalf("retry: %d %s", code, b)
	}
	if after := etag(); before == "" || after == "" || after == before {
		t.Errorf("the ETag is %s before and %s after a retry, want two different ones", before, after)
	}
	if !strings.HasPrefix(before, `"`) {
		t.Errorf("the ETag of an outbox row is %s, want a strong one", before)
	}
}

// snap is the whole row as JSON ("" when it is gone): a refusal leaves it as it was (claimed_by, attempts and claimed_until included).
func (f *obFix) snap(id string) string {
	f.t.Helper()
	var s string
	if err := f.db.QueryRow(f.t.Context(), `SELECT coalesce((SELECT to_jsonb(o)::text FROM z0_outbox o WHERE message_id = $1::uuid), '')`, id).Scan(&s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

// G7 M3 and W6-OR at the API: the claimed row of a handler that no live instance runs, whose lease ran out, is discarded (204) and is then 404,
// though it was written after the app started (the start guard is gone: Instances.start_guard_never_orphan); it is not retried (409 action_refused).
// One whose lease is live is 409, and so is an expired one of a handler another live instance runs; a refusal leaves the whole row as it was.
func TestAnOrphanWhoseLeaseRanOutIsDiscarded(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	f.runs("mail") // another instance, live, runs mail
	// the rows are written after the start of the app, all claimed by a runner that is gone
	claimed := func(handler, lease string) string {
		id := f.row(handler, "claimed")
		if _, err := f.db.Exec(t.Context(), `UPDATE z0_outbox SET claimed_by = 'gone', claimed_until = now() `+lease+` WHERE message_id = $1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	const past, future = "- interval '1 day'", "+ interval '1 hour'"
	// (an expired claim of a handler this app runs is the store's test: the app's own runner takes such a row back at once)
	held, expired, ran := claimed("ghost", future), claimed("ghost", past), claimed("mail", past)
	for _, c := range []struct{ id, action string }{{held, "discard"}, {ran, "discard"}, {expired, "retry"}} {
		was := f.snap(c.id)
		code, b := f.do(apAlice, "POST", "/outbox_messages/"+c.id+"/"+c.action, "")
		mustHave(t, c.action+" of "+was, code, b, 409, `"code":"action_refused"`)
		if f.snap(c.id) != was {
			t.Errorf("the refused %s changed the row %s into %s", c.action, was, f.snap(c.id))
		}
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+expired+"/discard", ""); code != 204 {
		t.Errorf("discard of an orphan whose lease ran out: %d %s, want 204", code, b)
	}
	if code, b := f.do(apAlice, "GET", "/outbox_messages/"+expired, ""); code != 404 {
		t.Errorf("get after the discard: %d %s, want 404", code, b)
	}
	if _, _, ok := f.stateOf(expired); ok {
		t.Errorf("the row is still there")
	}
}

// G7 L3: a retry and a discard leave one log line with the actor, the action and the message_id (no audit row, no outbox row).
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestARetryAndADiscardAreLogged(t *testing.T) {
	f := obApp(t, apVerify, allowAll())
	retried, discarded := f.row("ghost", "dead"), f.row("ghost", "dead")
	logs := &logSink{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+retried+"/retry", ""); code != 204 {
		t.Fatalf("retry: %d %s", code, b)
	}
	if code, b := f.do(apAlice, "POST", "/outbox_messages/"+discarded+"/discard", ""); code != 204 {
		t.Fatalf("discard: %d %s", code, b)
	}
	out := logs.String()
	for _, want := range []string{"action=retry", "message_id=" + retried, "action=discard", "message_id=" + discarded, "actor=n-alice"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log has no %q:\n%s", want, out)
		}
	}
}

// G7 L7 (plan test 6): MCP's run reaches the same override as REST (the general gap of G3: an override is served by its REST handler, which judges the
// scope and the policy as for any request), so a retry and a discard by MCP are made as REST makes them. The plan expected MCP to refuse them: it does not.
func TestMCPRunsTheOutboxMovesThroughTheRESTHandler(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, tok string) (Principal, error) {
		aud := restAud
		if tok == "mcp" {
			aud = []string{authRes + "/mcp"}
		}
		return Principal{Actor: "n-alice", Kind: KindPerson, Audience: aud}, nil
	}
	f := obApp(t, verify, allowAll())
	ts := httptest.NewServer(f.a)
	t.Cleanup(ts.Close)
	cs, err := mcpWithToken(ts, "mcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	list := hrefOf(t, cs, "/outbox_messages")
	for action, after := range map[string]string{"retry": "pending", "discard": ""} {
		id := f.row("ghost", "dead")
		opened, isErr := tool(t, cs, "open", map[string]any{"href": list + "/" + id})
		var rec struct{ ETag string }
		if err := json.Unmarshal([]byte(opened), &rec); isErr || err != nil {
			t.Fatalf("open the row: %v %v %s", isErr, err, opened)
		}
		text, isErr := tool(t, cs, "run", map[string]any{"href": list + "/" + id, "control": action, "version": rec.ETag})
		if isErr || !strings.Contains(text, `"status":204`) {
			t.Errorf("MCP %s: %v %s, want 204 as REST answers", action, isErr, text)
		}
		if s, _, ok := f.stateOf(id); s != after || ok != (after != "") {
			t.Errorf("after MCP's %s the row is %q (there %v), want %q", action, s, ok, after)
		}
	}
}
