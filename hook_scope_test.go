// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A Coffer belongs to its owner. Its hook refuses a write whose record carries mode "<op>:<how>", op being the move or the operation:
// how is scope (z0.InsufficientScope), wrapped (the same, with %w, two scopes), bad (a scope that cannot be sent), plain (an error) or
// panic.
type Coffer struct{ Schema }

func (Coffer) Fields() []Field {
	return []Field{
		String("owner").MaxLen(20).Filter(), String("mode").MaxLen(30).Default(""), String("note").MaxLen(20).Default(""),
		Enum("status").Values("open", "closed").Default("open"),
	}
}
func (Coffer) Moves() []Move { return []Move{MoveTo("close", "status", "closed").From("open")} }
func (Coffer) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Actor == "" {
			return Deny(), nil
		}
		return Allow(Eq("owner", req.Actor)), nil
	}
}
func (Coffer) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		op := string(req.Op)
		if req.Move != "" {
			op = req.Move
		}
		mode, _ := rec["mode"].(string)
		switch strings.TrimPrefix(mode, op+":") {
		case "scope":
			return InsufficientScope("coffers:update")
		case "wrapped":
			return fmt.Errorf("the key is redacted: %w", InsufficientScope("coffers:update", "coffers:reveal"))
		case "bad":
			return InsufficientScope("a b")
		case "plain":
			return errors.New("plain no")
		case "panic":
			panic("the hook broke")
		}
		return nil
	}
}

// uuid0 is the id no record has.
const uuid0 = "00000000-0000-4000-8000-000000000000"

// TestAHookThatAsksForScopesRefusesAsARuleDoes: on every write a hook that returns z0.InsufficientScope answers the 403 with its
// challenge on a record the actor can get, the 404 of an absent id on one it cannot (no scope in the answer, none in the log), and the
// 403 of a create; a plain error, a panic and a scope that cannot be sent keep their answers.
func TestAHookThatAsksForScopesRefusesAsARuleDoes(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Coffer{}})
		const alice, bob = "n-alice|", "n-bob|"
		make1 := func(tok, owner, mode string) string {
			t.Helper()
			c, _, b := f.call(tok, "POST", "/coffers", `{"owner":"`+owner+`","mode":"`+mode+`"}`)
			if c != 201 {
				t.Fatalf("create %s: %d %s", mode, c, b)
			}
			return "/coffers/" + idOf(t, b)
		}
		patch := func(tok, one string) (int, http.Header, string) {
			return f.call(tok, "PATCH", one, `{"note":"x"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		}
		call := map[string]func(tok, one string) (int, http.Header, string){
			"patch": patch,
			"close": func(tok, one string) (int, http.Header, string) {
				return f.call(tok, "POST", one+"/close", "", "If-Match", `"1"`)
			},
			"delete": func(tok, one string) (int, http.Header, string) {
				return f.call(tok, "DELETE", one, "", "If-Match", `"1"`)
			},
			"restore": func(tok, one string) (int, http.Header, string) {
				return f.call(tok, "POST", one+"/restore", "", "If-Match", `"2"`)
			},
		}
		// absent is what an id no record has answers, with the id left out: the 404 of a record the actor cannot get must be the same
		absent := func(op string) string {
			_, _, b := call[op](alice, "/coffers/"+uuid0)
			return strings.ReplaceAll(b, uuid0, "X")
		}
		logs := &logSink{}
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })
		var hidden []string // the ids of the records the actor cannot get
		for op, do := range call {
			deleted := func(tok, one string) { // a restore needs a deleted record: the hook lets the delete through
				if op != "restore" {
					return
				}
				if c, _, b := f.call(tok, "DELETE", one, "", "If-Match", `"1"`); c != 204 {
					t.Fatalf("delete before the restore: %d %s", c, b)
				}
			}
			own := make1(alice, "n-alice", op+":scope")
			deleted(alice, own)
			c, h, b := do(alice, own)
			wantScope(t, op+" of a record the actor can get", c, h, b, "coffers:update")
			if h.Get("Cache-Control") != "no-store" {
				t.Errorf("%s: Cache-Control %q", op, h.Get("Cache-Control"))
			}
			theirs := make1(bob, "n-bob", op+":scope")
			hidden = append(hidden, strings.TrimPrefix(theirs, "/coffers/"))
			deleted(bob, theirs)
			c, h, b = do(alice, theirs)
			want := absent(op)
			if got := strings.ReplaceAll(b, strings.TrimPrefix(theirs, "/coffers/"), "X"); c != 404 || got != want || h.Get("WWW-Authenticate") != "" || strings.Contains(b, "scope") {
				t.Errorf("%s of a record the actor cannot get: %d %s %v, want the 404 of an absent id: %s", op, c, b, h, want)
			}
			wrapped := make1(alice, "n-alice", op+":wrapped")
			deleted(alice, wrapped)
			c, h, b = do(alice, wrapped)
			wantScope(t, op+" wrapped with %w", c, h, b, "coffers:update coffers:reveal")
		}
		// the API logs the scopes of a 403 the actor may see; the line of a hidden record names none, and no log line names its id
		out := logs.String()
		if !strings.Contains(out, "a rule or a hook asked for scopes") {
			t.Errorf("no generic line in the log: %s", out)
		}
		named := false
		for _, line := range strings.Split(out, "\n") {
			named = named || strings.Contains(line, "z0: policy error") && strings.Contains(line, "resource=coffer method=")
			if strings.Contains(line, " op=") && strings.Contains(line, "coffers:") {
				t.Errorf("the log line of a hidden record names its scopes: %s", line)
			}
			for _, id := range hidden {
				if strings.Contains(line, id) {
					t.Errorf("a log line names a hidden record: %s", line)
				}
			}
		}
		if !named {
			t.Errorf("no line of the log names the resource whose hook refused: %s", out)
		}
		// a create has no record to hide
		c, h, b := f.call(alice, "POST", "/coffers", `{"owner":"n-alice","mode":"create:scope"}`)
		wantScope(t, "create", c, h, b, "coffers:update")
		// nothing the refused writes did stays: the one record of each delete was deleted before its restore, none was changed by a refusal
		for _, how := range []string{"bad", "plain", "panic"} {
			own := make1(alice, "n-alice", "patch:"+how)
			c, h, b = patch(alice, own)
			code, scope := problemOf(b)
			wantCode, wantStatus := "hook_refused", 422
			if how == "bad" {
				wantCode, wantStatus = "forbidden", 403
			}
			if c != wantStatus || code != wantCode || scope != "" || strings.Contains(h.Get("WWW-Authenticate"), "scope=") || strings.Contains(b, "a b") || strings.Contains(b, "broke") {
				t.Errorf("%s: %d %s %v, want %d %s with no scope", how, c, b, h, wantStatus, wantCode)
			}
		}
		// a visitor is asked to sign in
		res, err := http.Post(f.url+"/coffers", "application/json", strings.NewReader(`{"owner":"x","mode":"create:scope"}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 401 {
			t.Errorf("a visitor: %d, want 401", res.StatusCode)
		}
	})
}

// TestAHookScopeRefusalOfABatchItemRollsTheBatchBack: the batch answers the 403 of the item with its challenge, or the 404 of an item on
// a record the actor cannot get, and commits none of the others.
func TestAHookScopeRefusalOfABatchItemRollsTheBatchBack(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Coffer{}})
		_, _, b := f.call("n-alice|", "POST", "/coffers", `{"owner":"n-alice","mode":"patch:scope"}`)
		mine := idOf(t, b)
		_, _, b = f.call("n-bob|", "POST", "/coffers", `{"owner":"n-bob","mode":"patch:scope"}`)
		theirs := idOf(t, b)
		item := func(id string) string {
			return `{"operations":[{"resource":"coffers","op":"create","body":{"owner":"n-alice"}},{"resource":"coffers","op":"patch","id":"` + id + `","if_match":1,"body":{"note":"x"}}]}`
		}
		c, h, b := f.call("n-alice|", "POST", "/batch", item(mine))
		wantScope(t, "a batch item", c, h, b, "coffers:update")
		if !strings.Contains(b, "errors") {
			t.Errorf("the batch does not name the item: %s", b)
		}
		if c, h, b = f.call("n-alice|", "POST", "/batch", item(theirs)); c != 404 || h.Get("WWW-Authenticate") != "" || strings.Contains(b, "coffers:") {
			t.Errorf("a batch item of a record the actor cannot get: %d %s, want 404", c, b)
		}
		_, _, b = f.call("n-alice|", "GET", "/coffers", "")
		var l struct{ Items []any }
		_ = json.Unmarshal([]byte(b), &l)
		if len(l.Items) != 1 { // the record made first: the creates of the two batches were rolled back
			t.Errorf("after the refused batches: %d records %s", len(l.Items), b)
		}
	})
}

// Strongroom is the schema of the MCP and of the Writer cases: a hook that asks for a scope when the text is "no".
type Strongroom struct{ Schema }

func (Strongroom) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Strongroom) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["text"] == "no" {
			return InsufficientScope("strongrooms:write")
		}
		return nil
	}
}

// TestAHookScopeRefusalReachesTheMCPToolAsAProblem: the problem document of the 403, as for a rule.
func TestAHookScopeRefusalReachesTheMCPToolAsAProblem(t *testing.T) {
	f := newAuth(t, scopeVerifier, []Interface{Strongroom{}})
	ts := httptest.NewServer(f.app)
	t.Cleanup(ts.Close)
	cs, err := mcpWithToken(ts, "reader")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	text, isErr := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/strongrooms"), "control": "create", "input": map[string]any{"text": "no"}})
	var got struct {
		Status   int
		Document map[string]any
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	if !isErr || got.Status != 403 || got.Document["code"] != "insufficient_scope" || got.Document["scope"] != "strongrooms:write" {
		t.Errorf("the tool result: %v %s", isErr, text)
	}
}

// Relay writes a leg through the Writer when its text is "relay"; the leg's hook asks for a scope.
type Relay struct{ Schema }

func (Relay) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Relay) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		if rec["text"] != "relay" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("relay_leg", map[string]any{"text": "no"})
		return err
	}
}

type RelayLeg struct{ Schema }

func (RelayLeg) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (RelayLeg) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["text"] == "no" {
			return InsufficientScope("legs:write")
		}
		return nil
	}
}

// TestAnInnerWriteThatAsksForScopesFailsTheOuterWriteWithThatAnswer: the 403 the inner write would answer alone, and nothing is stored.
func TestAnInnerWriteThatAsksForScopesFailsTheOuterWriteWithThatAnswer(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(fmt.Sprint("postgres=", pg), func(t *testing.T) {
			url := writerServer(t, pg, Relay{}, RelayLeg{})
			c, _, b := saleCall(t, "POST", url+"/relays", "", `{"text":"relay"}`)
			if code, scope := problemOf(b); c != 403 || code != "insufficient_scope" || scope != "legs:write" {
				t.Errorf("the outer write: %d %s, want the 403 of the inner write", c, b)
			}
			for _, p := range []string{"/relays", "/relay_legs"} {
				_, _, b = saleCall(t, "GET", url+p, "", "")
				var l struct{ Items []any }
				_ = json.Unmarshal([]byte(b), &l)
				if len(l.Items) != 0 {
					t.Errorf("%s after the refusal: %s, want none", p, b)
				}
			}
		})
	}
}

// Swallow writes to a resource the app does not have, ignores the error of its Writer, and asks for a scope all the same.
type Swallow struct{ Schema }

func (Swallow) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Swallow) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		_, _ = WriterFrom(ctx).Create("nowhere", map[string]any{"text": "x"})
		return InsufficientScope("swallows:write")
	}
}

// TestAFaultOfTheHookWriterWinsOverItsScopeRefusal: a hook that swallows the refusal of its Writer and asks for a scope fails its
// write as the Writer did (422), not with a 403 that would hide the fault.
func TestAFaultOfTheHookWriterWinsOverItsScopeRefusal(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(fmt.Sprint("postgres=", pg), func(t *testing.T) {
			url := writerServer(t, pg, Swallow{})
			c, _, b := saleCall(t, "POST", url+"/swallows", "", `{"text":"x"}`)
			if code, scope := problemOf(b); c != 422 || code != "hook_refused" || scope != "" {
				t.Errorf("%d %s, want the 422 hook_refused of the Writer's fault", c, b)
			}
		})
	}
}

// Gate reads a log through its hook and then asks for a scope.
type Gate struct{ Schema }

func (Gate) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Gate) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		_, _ = ReaderFrom(ctx).List("gate_log", 1) // the error is the transaction's, whatever the hook does with it
		return InsufficientScope("gates:write")
	}
}

type GateLog struct{ Schema }

func (GateLog) Fields() []Field { return []Field{String("text").MaxLen(20)} }

// TestADatabaseErrorOfTheHookReaderWinsOverItsScopeRefusal (PostgreSQL): with the table of the log gone the hook's Reader fails and the
// hook still asks for a scope: the answer is the database's 500, not a 403 that would end the retries of a 40001.
func TestADatabaseErrorOfTheHookReaderWinsOverItsScopeRefusal(t *testing.T) {
	rs, err := resources([]Interface{Gate{}, GateLog{}})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), ddl); err != nil {
		t.Fatal(err)
	}
	store, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(rs, store, newConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	if c, _, b := saleCall(t, "POST", ts.URL+"/gates", "", `{"text":"x"}`); c != 403 {
		t.Fatalf("with the log: %d %s, want 403", c, b)
	}
	if _, err := pool.Exec(t.Context(), `DROP TABLE gate_logs`); err != nil {
		t.Fatal(err)
	}
	if c, _, b := saleCall(t, "POST", ts.URL+"/gates", "", `{"text":"x"}`); c != 500 {
		t.Errorf("without the log: %d %s, want the database's 500", c, b)
	}
}

// TestTheProbeOffersTheControlAHookWouldRefuseForScopes: the probe runs no hook, so a document offers the control of a write whose
// hook would answer the 403 (the offer is no promise).
func TestTheProbeOffersTheControlAHookWouldRefuseForScopes(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Coffer{}})
		c, _, b := f.call("n-alice|", "POST", "/coffers", `{"owner":"n-alice","mode":"patch:scope"}`)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		c, _, doc := f.call("n-alice|", "GET", "/coffers/"+idOf(t, b), "", "Accept", "application/vnd.z0+json")
		var d struct {
			Controls map[string]json.RawMessage `json:"_controls"`
		}
		if err := json.Unmarshal([]byte(doc), &d); err != nil || c != 200 {
			t.Fatalf("get: %d %s %v", c, doc, err)
		}
		if _, ok := d.Controls["patch"]; !ok {
			t.Errorf("the patch control is left out, though the probe runs no hook: %s", doc)
		}
	})
}
