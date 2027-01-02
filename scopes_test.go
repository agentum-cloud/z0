// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- auth_scope ----

// Ledger is the example of docs/auth.md ("Scopes: a hook asks, the client steps up"): its hook asks for ledgers:write on a write of a
// principal, and its rows (actorRows) let an actor in and nobody without one (stdio has no principal: deny, never allow because no
// scope was found to check).
type Ledger struct{ Schema }

func (Ledger) Fields() []Field { return []Field{String("text").MaxLen(50)} }
func (Ledger) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		if p, ok := PrincipalFrom(ctx); ok && !slices.Contains(p.Scopes, "ledgers:write") {
			return InsufficientScope("ledgers:write")
		}
		return nil
	}
}

func scopeVerifier(_ context.Context, tok string) (Principal, error) {
	switch tok {
	case "reader":
		return Principal{Actor: "rob", Scopes: []string{"ledgers:list", "ledgers:read"}, Audience: bothAud}, nil
	case "writer":
		return Principal{Actor: "wes", Scopes: []string{"ledgers:list", "ledgers:read", "ledgers:create", "ledgers:write"}, Audience: bothAud}, nil // ledgers:list and :read are names of the catalogue: the token is checked, so it holds the create too
	}
	return Principal{}, ErrInvalidToken
}

func TestInsufficientScopeIsAChallengeOnTheAPI(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeVerifier, []Interface{Ledger{}})
	req := httptest.NewRequest("POST", "/ledgers", strings.NewReader(`{"text":"x"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer reader")
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	want := `Bearer error="insufficient_scope", scope="ledgers:write", resource_metadata="` + authMeta + `"`
	var p map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	if w.Code != 403 || w.Header().Get("WWW-Authenticate") != want || w.Header().Get("Cache-Control") != "no-store" || p["code"] != "insufficient_scope" || p["scope"] != "ledgers:write" {
		t.Fatalf("a reader creates: %d %v %v: %s", w.Code, w.Header(), p, w.Body)
	}
	if w := f.do("GET", "/ledgers", bearerOf("reader")...); w.Code != 200 {
		t.Errorf("a reader lists: %d %s", w.Code, w.Body)
	}
	// without WithAuth there is no principal: the rows deny, 403 forbidden, no challenge
	a, err := newApp(context.Background(), resourcesOf(t, Ledger{}), envOf(), io.Discard, newConfig(append(append([]Option(nil), allowAllSeed([]Interface{Ledger{}})...), pgStore(t, []Interface{Ledger{}}, allowAllSeed([]Interface{Ledger{}})...))))
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	req = httptest.NewRequest("POST", "/ledgers", strings.NewReader(`{"text":"x"}`))
	req.Host, req.Header["Content-Type"] = "localhost", []string{"application/json"}
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, req)
	if rec.Code != 403 || strings.Contains(rec.Body.String(), "insufficient_scope") || rec.Header().Get("WWW-Authenticate") != "" {
		t.Errorf("no principal: %d %s", rec.Code, rec.Body)
	}
}

// stepUpHandler is the OAuth handler of an SDK client: it keeps the refusal it was given and steps up to the writer's token.
type stepUpHandler struct {
	token              string
	asked, status      int
	challenge, caching string
}

func (h *stepUpHandler) TokenSource(context.Context) (oauth2.TokenSource, error) {
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: h.token}), nil
}

func (h *stepUpHandler) Authorize(_ context.Context, _ *http.Request, res *http.Response) error {
	h.asked, h.status, h.challenge, h.caching, h.token = h.asked+1, res.StatusCode, res.Header.Get("WWW-Authenticate"), res.Header.Get("Cache-Control"), "writer"
	return res.Body.Close()
}

// MCP authorization, index-36: a tool call refused for scopes answers HTTP 403 with the challenge of /mcp, the client steps up and
// sends the call again, and that writes once: a refusal writes nothing and is not kept as the answer of the Idempotency-Key.
func TestAScopeRefusalOnMCPIsA403TheClientStepsUpFrom(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeVerifier, []Interface{Ledger{}})
	ts := httptest.NewServer(f.app)
	after(t, ts.Close)
	h := &stepUpHandler{token: "reader"}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", OAuthHandler: h}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	create := map[string]any{"href": hrefOf(t, cs, "/ledgers"), "control": "create", "input": map[string]any{"text": "once"}, "key": "k-1"}
	text, isErr := tool(t, cs, "run", create)
	want := `Bearer error="insufficient_scope", scope="ledgers:write", resource_metadata="` + authMeta + `/mcp"`
	if h.asked != 1 || h.status != 403 || h.challenge != want || h.caching != "no-store" {
		t.Errorf("the refusal on /mcp: asked %d, %d %q %q", h.asked, h.status, h.challenge, h.caching)
	}
	if isErr || !strings.Contains(text, `"status":201`) {
		t.Fatalf("the call sent again with the same key: %v %s", isErr, text)
	}
	if again, _ := tool(t, cs, "run", create); !strings.Contains(again, `"status":201`) {
		t.Errorf("the key again: %s", again)
	}
	if list, _ := tool(t, cs, "open", map[string]any{"href": create["href"]}); strings.Count(list, `"text":"once"`) != 1 {
		t.Errorf("one record is written: %s", list)
	}
}

type toolRefusal struct {
	Status   int
	Document map[string]any
}

// refusedRun calls run for a session with no OAuth handler, wants the JSON-RPC error of a scope refusal and gives its data.
func refusedRun(t *testing.T, cs *mcp.ClientSession, args map[string]any) (got toolRefusal) {
	t.Helper()
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "run", Arguments: args})
	e, ok := errors.AsType[*jsonrpc.Error](err)
	if !ok || e.Code != -32010 {
		t.Fatalf("want the JSON-RPC error -32010, got %v", err)
	}
	if err := json.Unmarshal(e.Data, &got); err != nil {
		t.Fatalf("%v: %s", err, e.Data)
	}
	return got
}

// Without an OAuth handler the refused call is a JSON-RPC error that holds the problem, and the connection lives.
func TestAScopeRefusalOnMCPIsAJSONRPCErrorAndTheSessionLives(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeVerifier, []Interface{Ledger{}})
	ts := httptest.NewServer(f.app)
	after(t, ts.Close)
	cs, err := mcpWithToken(ts, "reader")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	href := hrefOf(t, cs, "/ledgers")
	got := refusedRun(t, cs, map[string]any{"href": href, "control": "create", "input": map[string]any{"text": "no"}})
	if got.Status != 403 || got.Document["code"] != "insufficient_scope" || got.Document["scope"] != "ledgers:write" {
		t.Errorf("the data: %v", got)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": href}); isErr {
		t.Errorf("the next call on the session: %s", text)
	}
}

// A plain 403 stays a tool result, and so does a scope refusal where there is no challenge to send (no WithAuth: nothing to step up);
// an answer that holds a JSON-RPC batch keeps its 200, since sending it again would repeat the calls that wrote.
func TestOnlyASingleScopeRefusalWithAChallengeIsLifted(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeToken, []Interface{AskedTwice{}})
	ts := httptest.NewServer(f.app)
	after(t, ts.Close)
	call := func(token, body string) (int, string, string) {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+base64.RawURLEncoding.EncodeToString([]byte(token)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Mcp-Protocol-Version", "2025-03-26")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("WWW-Authenticate"), string(b)
	}
	run := func(id int, note string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"run","arguments":{"href":"/asked_twices","control":"create","input":{"note":%q}}}}`, id, note)
	}
	if c, ch, b := call("u|asked_twices:list asked_twices:read", run(1, "n")); c != 403 || !strings.Contains(ch, `scope="asked_twices:create"`) || !strings.Contains(b, "-32010") {
		t.Errorf("one refused call: %d %q %s", c, ch, b)
	}
	// 33 scopes: no challenge, so a plain 403 in a tool result
	if c, ch, b := call("u|asked_twices:list asked_twices:read", run(1, "many")); c != 200 || ch != "" || !strings.Contains(b, "forbidden") || strings.Contains(b, "-32010") {
		t.Errorf("a plain 403: %d %q %s", c, ch, b)
	}
	c, ch, b := call("u|asked_twices:create", "["+run(1, "n")+","+run(2, "ask-x")+"]")
	if c != 200 || ch != "" || !strings.Contains(b, "-32010") || !strings.Contains(b, `201`) {
		t.Errorf("a batch with one refused call: %d %q %s", c, ch, b)
	}
}

// ---- inner_scope ----

// Replay.first_run_scope_is_outer: the token is checked once, for the scope of the action the client asked, and that scope covers every
// write the action makes inside (a Hook's Writer, a step of the engine); the rows judge each inner write.

// Lodger is submitted by a move whose hook writes a line when its note is "line"; a create with the note "mint" writes one too. The hook
// ignores what its Writer says: the line is judged when the queue runs, after the hook.
type Lodger struct{ Schema }

func (Lodger) Fields() []Field {
	return []Field{String("note").MaxLen(10).Default(""), Enum("status").Values("draft", "submitted").Default("draft")}
}
func (Lodger) Actions() []Action {
	return []Action{Act("submit").Sets("status", "submitted").From("draft")}
}
func (Lodger) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action == "submit" && rec["note"] == "line" || req.Op == OpCreate && rec["note"] == "mint" {
			_, _ = WriterFrom(ctx).Create("lodger_note", map[string]any{"memo": "x"})
		}
		return nil
	}
}

type LodgerNote struct{ Schema }

func (LodgerNote) Fields() []Field { return []Field{String("memo").MaxLen(10).Default("")} }

// tokenOrAnn makes a request that holds X-Scopes ann's, with a token that holds exactly those scopes and is checked; any other request is
// ann's, unchecked. The actor a request already has (the owner of the tables, when a test activates rows) stays.
var tokenOrAnn = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if model.ActorFrom(r.Context()).ID == "" {
			a := model.Actor{ID: "ann", Kind: KindPerson}
			if s := r.Header.Get("X-Scopes"); s != "" {
				a.Token = &model.Token{Scopes: strings.Fields(s), Check: true}
			}
			r = r.WithContext(model.WithActor(r.Context(), a))
		}
		next.ServeHTTP(w, r)
	})
})

// lodgerSeeds are the tables of the two resources: the lodger lets everything through, its line the rows given.
func lodgerSeeds(lineRows string) []Option {
	return seedTables(table{Lodger{}, "[" + allowRow + "]"}, table{LodgerNote{}, lineRows})
}

// scoped is one request of ann holding exactly scopes (none: unchecked).
func (w *flowWorld) scoped(scopes, method, path, body string, h ...string) (int, string) {
	w.t.Helper()
	if scopes != "" {
		h = append(h, "X-Scopes", scopes)
	}
	code, _, b := hdo(w.t, method, w.base+path, body, h...)
	return code, b
}

// count is the number of rows of a table.
func (w *flowWorld) count(table string) (n int) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// lodger makes a lodger of the note, as ann unchecked, and answers its path and the ETag it has.
func (w *flowWorld) lodger(note string) (path, etag string) {
	w.t.Helper()
	code, b := w.scoped("", "POST", "/lodgers", `{"note":"`+note+`"}`)
	if code != 201 {
		w.t.Fatalf("a lodger: %d %s", code, b)
	}
	var r struct{ ID string }
	_ = json.Unmarshal([]byte(b), &r)
	path = "/lodgers/" + r.ID
	return path, w.etag(path)
}

// TestAnActionsScopeCoversTheWritesItMakesInside: the token holds the scope of the submit and none of the line; the line is written, and a
// client that writes the line itself is still asked for its scope. (It was: the submit was refused naming lodger_notes:create.)
func TestAnActionsScopeCoversTheWritesItMakesInside(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn}, lodgerSeeds("["+allowRow+"]")...)...)
		path, etag := w.lodger("line")
		if code, b := w.scoped("lodgers:submit", "POST", path+"/submit", "", "If-Match", etag); code != 200 || w.count("lodger_notes") != 1 {
			t.Errorf("the submit with its own scope: %d %s, %d lines", code, b, w.count("lodger_notes"))
		}
		code, b := w.scoped("lodgers:submit", "POST", "/lodger_notes", `{"memo":"y"}`)
		if got, scope := problemOf(b); code != 403 || got != "insufficient_scope" || scope != "lodger_notes:create" {
			t.Errorf("the client's own write of a line: %d %s", code, b)
		}
	})
}

// TestAnInnerWriteIsJudgedByItsRows: the scope names of the token stay in $request.scopes for the rows of the line, which may ask for one; a
// token without it is refused the submit, and nothing is written.
func TestAnInnerWriteIsJudgedByItsRows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		rows := `[{"key":"scoped","when":{"field":"$request.scopes","has":"lodger_notes:create"},"then":{"effect":"allow"}}]`
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn}, lodgerSeeds(rows)...)...)
		path, etag := w.lodger("line")
		if code, b := w.scoped("lodgers:submit", "POST", path+"/submit", "", "If-Match", etag); code/100 == 2 || w.count("lodger_notes") != 0 {
			t.Errorf("a token without the line's name: %d %s, %d lines", code, b, w.count("lodger_notes"))
		}
		if code, b := w.scoped("lodgers:submit lodger_notes:create", "POST", path+"/submit", "", "If-Match", etag); code != 200 || w.count("lodger_notes") != 1 {
			t.Errorf("a token with it: %d %s, %d lines", code, b, w.count("lodger_notes"))
		}
	})
}

// TestARefusedInnerWriteFailsTheWholeRequest: the hook ignores its Writer and the rows refuse the line: the request fails, and the record, the
// outbox and the key stay as they were.
func TestARefusedInnerWriteFailsTheWholeRequest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		deny := `[{"key":"no","when":{"field":"$request.action","ne":null},"then":{"effect":"deny"}}]`
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn}, lodgerSeeds(deny)...)...)
		path, etag := w.lodger("line")
		w.quiet()
		outbox, keys := w.count("z0_outbox"), w.count("z0_idempotency")
		if code, b := w.scoped("", "POST", path+"/submit", "", "If-Match", etag, "Idempotency-Key", "k-1"); code/100 == 2 {
			t.Fatalf("the submit: %d %s", code, b)
		}
		w.quiet()
		if st := w.record(path)["status"]; st != "draft" || w.count("lodger_notes") != 0 || w.count("z0_outbox") != outbox || w.count("z0_idempotency") != keys {
			t.Errorf("after the refusal: status %v, %d lines, outbox %d (was %d), keys %d (was %d)", st, w.count("lodger_notes"), w.count("z0_outbox"), outbox, w.count("z0_idempotency"), keys)
		}
	})
}

// TestAnOutboxHandlerIsCheckedUnderItsOwnName: the commit of a submit by a token that holds only its scope wakes a handler, whose write of a line
// is let in by the row that names it; the same write by a client is refused by that row.
func TestAnOutboxHandlerIsCheckedUnderItsOwnName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickOutbox(t)
		var armed atomic.Bool
		wrote := make(chan int, 1)
		h := Handler{Name: "lodger_clerk", Resources: []string{"lodger"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
			if armed.Swap(false) {
				wrote <- apiDo(ctx, api, "POST", "/lodger_notes", `{"memo":"h"}`)
			}
			return nil
		}}
		rows := `[{"key":"clerk","when":{"field":"$request.handler","eq":"lodger_clerk"},"then":{"effect":"allow"}}]`
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn, withHandler(h)}, lodgerSeeds(rows)...)...)
		path, etag := w.lodger("")
		w.quiet()
		armed.Store(true)
		if code, b := w.scoped("lodgers:submit", "POST", path+"/submit", "", "If-Match", etag); code != 200 {
			t.Fatalf("the submit: %d %s", code, b)
		}
		select {
		case code := <-wrote:
			if code != 201 || w.count("lodger_notes") != 1 {
				t.Errorf("the handler's write: %d, %d lines", code, w.count("lodger_notes"))
			}
		case <-time.After(pgtest.Patience):
			t.Fatal("the handler did not run")
		}
		if code, b := w.scoped("lodger_notes:create", "POST", "/lodger_notes", `{"memo":"c"}`); code != 403 {
			t.Errorf("a client writes the line the handler may write: %d %s", code, b)
		}
	})
}

// TestABatchChecksEachItemsScope: the batch asks the scope of every item; an item without it is a 403 naming it, and nothing is committed.
func TestABatchChecksEachItemsScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Lodger{}, LodgerNote{}}, append([]Option{owned, tokenOrAnn}, lodgerSeeds("["+allowRow+"]")...)...)
		path, _ := w.lodger("")
		id := strings.TrimPrefix(path, "/lodgers/")
		body := `{"operations":[{"resource":"lodgers","op":"create","body":{"note":"mint"}},{"resource":"lodgers","op":"delete","id":"` + id + `","if_match":1}]}`
		code, b := w.scoped("lodgers:create lodgers:read", "POST", "/batch", body)
		if got, scope := problemOf(b); code != 403 || got != "insufficient_scope" || scope != "lodgers:delete" {
			t.Errorf("the batch: %d %s", code, b)
		}
		if w.count("lodgers") != 1 || w.count("lodger_notes") != 0 {
			t.Errorf("after the refused batch: %d lodgers, %d lines", w.count("lodgers"), w.count("lodger_notes"))
		}
		if code, b = w.scoped("lodgers:create lodgers:read lodgers:delete", "POST", "/batch", body); code != 200 || w.count("lodger_notes") != 1 {
			t.Errorf("the batch with both scopes: %d %s, %d lines", code, b, w.count("lodger_notes"))
		}
	})
}

// TestAToolCallCarriesTheScopeOfItsActionOverItsInnerWrite: on MCP a create with the scope of the lodger alone writes the line its hook asks for.
func TestAToolCallCarriesTheScopeOfItsActionOverItsInnerWrite(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeToken, []Interface{Lodger{}, LodgerNote{}}, lodgerSeeds("["+allowRow+"]")...)
	ts := httptest.NewServer(f.app)
	after(t, ts.Close)
	tok := func(scopes string) string { return base64.RawURLEncoding.EncodeToString([]byte("u|" + scopes)) }
	cs, err := mcpWithToken(ts, tok("lodgers:create lodgers:list"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	text, isErr := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/lodgers"), "control": "create", "input": map[string]any{"note": "mint"}})
	if isErr || !strings.Contains(text, `"status":201`) {
		t.Fatalf("the create: %v %s", isErr, text)
	}
	if w := f.do("GET", "/lodger_notes", bearerOf(tok("lodger_notes:list"))...); w.Code != 200 || strings.Count(w.Body.String(), `"memo":"x"`) != 1 {
		t.Errorf("the lines: %d %s", w.Code, w.Body)
	}
}

// TestAMoveOfARunNeedsItsOwnScopeAlone: compensate and terminate cancel the open waits of the run, a write of flow_waits that the engine makes
// inside the action; a token that holds the scope of the action alone does both, by the route, as a form of the hypermedia document, and again
// as the replay of the key (which holds the token to that scope alone). A token without it is refused naming it, never a flow_waits scope.
func TestAMoveOfARunNeedsItsOwnScopeAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		move string
		form bool
	}{{"terminate", false}, {"compensate", false}, {"compensate", true}} {
		name := c.move
		if c.form {
			name += " by its form"
		}
		t.Run(name, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				quickPoll(t)
				if c.move == "compensate" {
					tapDeletes(t, false) // the undo of the reservation
				}
				w := worldOf(t, mk, []Interface{Refund{}}, owned, withOpenFlowRules(), tokenOrAnn)
				var run string
				if c.move == "compensate" { // a run with a step to undo, before its wait
					_, run = flowAcrossWait(w)
					eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
				} else {
					_, run = waiting(t, w, "1h")
				}
				// the action's scope covers the reads its own route makes (the run, and the flow and version its record names): a token
				// that holds it alone acts, and the same token reads none of those records
				reads := "flow_runs:read"
				scope, path := "flow_runs:"+c.move, "/flow_runs/"+run
				etag := w.etag(path)
				code, b := w.scoped(reads, "POST", path+"/"+c.move, "", "If-Match", etag)
				if got, need := problemOf(b); code != 403 || got != "insufficient_scope" || need != scope {
					t.Fatalf("without the scope: %d %s", code, b)
				}
				if w.waitStatus(run) != fl.WaitWaiting {
					t.Fatalf("a refused move cancelled the wait: %v", w.waitStatus(run))
				}
				method, href, hdr := "POST", path+"/"+c.move, []string{"If-Match", etag}
				if c.form {
					if code, b := w.scoped(scope, "GET", path, ""); code != 403 || !strings.Contains(b, "flow_runs:read") {
						t.Fatalf("a get of the run with the scope of the move alone: %d %s", code, b)
					}
					_, doc := w.scoped(reads+" "+scope, "GET", path, "", "Accept", "application/vnd.z0+json")
					var d struct {
						Controls map[string]struct {
							Method, Href string
							Headers      map[string]string
						} `json:"_controls"`
					}
					if err := json.Unmarshal([]byte(doc), &d); err != nil || d.Controls[c.move].Href == "" {
						t.Fatalf("the form %s of the run: %v %s", c.move, err, doc)
					}
					ctl := d.Controls[c.move]
					method, href, hdr = ctl.Method, ctl.Href, nil
					for k, v := range ctl.Headers {
						hdr = append(hdr, k, v)
					}
				}
				hdr = append(hdr, "Idempotency-Key", "k-"+c.move)
				if code, b = w.scoped(scope, method, href, "", hdr...); code != 200 || w.waitStatus(run) != fl.WaitCancelled {
					t.Fatalf("the move with its scope alone: %d %s, the wait %v", code, b, w.waitStatus(run))
				}
				if code, b = w.scoped(scope, method, href, "", hdr...); code != 200 {
					t.Errorf("the replay with its scope alone: %d %s", code, b)
				}
				if code, b = w.scoped(scope, "GET", path, ""); code != 403 || !strings.Contains(b, "flow_runs:read") {
					t.Errorf("a get of the run with the scope of the move alone: %d %s", code, b)
				}
				if code, b = w.scoped(reads, method, href, "", hdr...); code != 403 || strings.Contains(b, "flow_waits") || !strings.Contains(b, scope) {
					t.Errorf("the replay without it: %d %s", code, b)
				}
			})
		})
	}
}

// ---- refscope ----

// The tests of Lean RefScope (z0-laws Z0laws/RefScope.lean): check A asks the token's read scope of a target only for a Ref the
// client's body names and the write changes; a Ref the Hook fills, or the record keeps, asks the rows alone (one action, one scope).

// A Placard points at a Customer. Its Hook fills the edge from the name of a create or a patch ("fill:<id>"): the module's own choice of
// target, which the client's body never names.
type Placard struct{ Schema }

func (Placard) Fields() []Field { return []Field{String("name").MaxLen(60)} }
func (Placard) Edges() []Edge   { return []Edge{To("customer", Customer{}).Optional()} }
func (Placard) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if name, _ := rec["name"].(string); req.Op != OpDelete {
			if id, ok := strings.CutPrefix(name, "fill:"); ok {
				rec["customer_id"] = id
			}
		}
		return nil
	}
}

const (
	placardCreate = "u|placards:create placards:list placards:read" // list and read: /mcp reads the collection before it runs a control
	withRead      = "u|placards:create placards:list placards:read placards:patch customers:read"
	patchOnly     = "u|placards:patch"
)

// refScope is an app of customers and placards, a customer of it and a placard that names it.
func refScope(t *testing.T, mk appMaker) (f *scoped, customer, other, placard string) {
	t.Helper()
	f = newScoped(t, mk, []Interface{Customer{}, Placard{}}, seedTables(table{Customer{}, "[" + allowRow + "]"}, table{Placard{}, "[" + allowRow + "]"})...)
	_, _, b := f.call("admin|customers:create", "POST", "/customers", `{"name":"c"}`)
	customer = idOf(t, b)
	_, _, b = f.call("admin|customers:create", "POST", "/customers", `{"name":"o"}`)
	other = idOf(t, b)
	c, _, b := f.call("admin|placards:create customers:read", "POST", "/placards", `{"name":"f","customer_id":"`+customer+`"}`)
	if c != 201 {
		t.Fatalf("the placard: %d %s", c, b)
	}
	return f, customer, other, idOf(t, b)
}

// RefScope.mint_cases (1), (3), (4): a Ref the Hook fills commits on the create's own scope; the same Ref named in the body is refused as an
// absent one until the token holds the target's :read.
func TestAHookFilledReferenceAsksNoReadScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f, customer, _, _ := refScope(t, mk)
		if c, _, b := f.call(placardCreate, "POST", "/placards", `{"name":"fill:`+customer+`"}`); c != 201 || !strings.Contains(b, `"customer_id":"`+customer+`"`) {
			t.Errorf("a Ref the Hook fills, the token holds placards:create alone: %d %s, want 201", c, b)
		}
		if c, _, b := f.call(placardCreate, "POST", "/placards", `{"name":"x","customer_id":"`+customer+`"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a Ref the body names, no customers:read: %d %s, want 400 unknown_reference", c, b)
		}
		if c, _, b := f.call(withRead, "POST", "/placards", `{"name":"x","customer_id":"`+customer+`"}`); c != 201 {
			t.Errorf("a Ref the body names, with customers:read: %d %s, want 201", c, b)
		}
		// the Hook overwrites the value the body named: the edge stays asked (RefScope.mint_cases (9))
		other := `{"name":"fill:` + customer + `","customer_id":"00000000-0000-4000-8000-000000000000"}`
		if c, _, b := f.call(placardCreate, "POST", "/placards", other); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a body-named Ref the Hook overwrites, no customers:read: %d %s, want 400 unknown_reference", c, b)
		}
		// the rows still judge a Hook-filled edge: an absent target is the 400 of a body's
		if c, _, b := f.call(placardCreate, "POST", "/placards", `{"name":"fill:00000000-0000-4000-8000-000000000000"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a Hook-filled Ref to an absent record: %d %s, want 400 unknown_reference", c, b)
		}
	})
}

// RefScope.mint_cases (8): a PATCH that sends the Ref again unchanged, or leaves it out, asks no :read; one that changes it does.
func TestAnUnchangedReferenceOfAWriteAsksNoReadScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f, customer, other, placard := refScope(t, mk)
		version := 1 // the record's: a write that is refused leaves it
		write := func(tok, method, body string) (int, string) {
			c, _, b := f.call(tok, method, "/placards/"+placard, body, "If-Match", `"`+strconv.Itoa(version)+`"`, "Content-Type", map[bool]string{true: "application/merge-patch+json", false: "application/json"}[method == "PATCH"])
			if c == 200 {
				version++
			}
			return c, b
		}
		patch := func(tok, body string) (int, string) { return write(tok, "PATCH", body) }
		if c, b := patch(patchOnly, `{"name":"n1","customer_id":"`+customer+`"}`); c != 200 {
			t.Errorf("a PATCH that sends the Ref again: %d %s, want 200", c, b)
		}
		if c, b := patch(patchOnly, `{"name":"n2"}`); c != 200 {
			t.Errorf("a PATCH that leaves the Ref: %d %s, want 200", c, b)
		}
		if c, b := patch(patchOnly, `{"customer_id":"`+other+`"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a PATCH that changes the Ref, no customers:read: %d %s, want 400 unknown_reference", c, b)
		}
		if c, b := patch(withRead, `{"customer_id":"`+other+`"}`); c != 200 {
			t.Errorf("a PATCH that changes the Ref, with customers:read: %d %s, want 200", c, b)
		}
		if c, b := write("u|placards:update", "PUT", `{"name":"n3","customer_id":"`+other+`"}`); c != 200 {
			t.Errorf("a PUT that sends the Ref again: %d %s, want 200", c, b)
		}
		// a PATCH whose Hook fills the edge asks the rows alone
		if c, b := patch(patchOnly, `{"name":"fill:`+customer+`"}`); c != 200 || !strings.Contains(b, `"customer_id":"`+customer+`"`) {
			t.Errorf("a PATCH whose Hook changes the Ref: %d %s, want 200", c, b)
		}
	})
}

// A /batch item and an MCP tools/call that name a Ref are asked as a direct POST, and one the Hook fills is not.
func TestABatchItemAndAnMCPCallAreAskedAsADirectWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f, customer, _, _ := refScope(t, mk)
		batch := func(tok, body string) (int, string) {
			c, _, b := f.call(tok, "POST", "/batch", `{"operations":[{"resource":"placards","op":"create","body":`+body+`}]}`)
			return c, b
		}
		if c, b := batch(placardCreate, `{"name":"fill:`+customer+`"}`); c != 200 || !strings.Contains(b, `"customer_id":"`+customer+`"`) {
			t.Errorf("a batch item whose Hook fills the Ref: %d %s, want 200", c, b)
		}
		if c, b := batch(placardCreate, `{"name":"x","customer_id":"`+customer+`"}`); c == 200 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("a batch item naming the Ref, no customers:read: %d %s, want unknown_reference", c, b)
		}
		if c, b := batch(withRead, `{"name":"x","customer_id":"`+customer+`"}`); c != 200 {
			t.Errorf("a batch item naming the Ref, with customers:read: %d %s, want 200", c, b)
		}

		ts := httptest.NewServer(f.app)
		after(t, ts.Close)
		run := func(tok, input string) string {
			cs, err := mcpWithToken(ts, base64.RawURLEncoding.EncodeToString([]byte(tok)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })
			text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/placards"), "control": "create", "input": jsonMap(t, input)})
			return text
		}
		if got := run(placardCreate, `{"name":"fill:`+customer+`"}`); !strings.Contains(got, `"status":201`) {
			t.Errorf("an MCP call whose Hook fills the Ref: %s, want 201", got)
		}
		if got := run(placardCreate, `{"name":"x","customer_id":"`+customer+`"}`); !strings.Contains(got, `unknown_reference`) {
			t.Errorf("an MCP call naming the Ref, no customers:read: %s, want unknown_reference", got)
		}
		if got := run(withRead, `{"name":"x","customer_id":"`+customer+`"}`); !strings.Contains(got, `"status":201`) {
			t.Errorf("an MCP call naming the Ref, with customers:read: %s, want 201", got)
		}
	})
}

// RefScope.named_cases over REST: a PATCH that keeps an edge to a target the actor cannot get commits, since a kept edge is not judged again;
// a body that sends that target again, a body that names an absent one, and a restore whose target is hidden or deleted (hidden or shown) are
// all the one 400 unknown_reference at /customer_id (a restore judges every edge), so no answer tells a hidden target from a gone one.
func TestAKeptReferenceIsNotJudgedAndANamedOneIsUnknownWhateverItsState(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		customers := `[{"key":"admin","when":{"field":"$actor.id","eq":"admin"},"then":{"effect":"allow"}},{"key":"shown","when":{"field":"name","ne":"hidden"},"then":{"effect":"allow"}}]`
		f := newScoped(t, mk, []Interface{Customer{}, Placard{}}, seedTables(table{Customer{}, customers}, table{Placard{}, "[" + allowRow + "]"})...)
		const admin = "admin|customers:create customers:read customers:delete placards:create placards:delete"
		create := func(path, body string) string {
			c, _, b := f.call(admin, "POST", path, body)
			if c != 201 {
				t.Fatalf("POST %s %s: %d %s", path, body, c, b)
			}
			return idOf(t, b)
		}
		hiddenLive, hiddenGone, shownGone := create("/customers", `{"name":"hidden"}`), create("/customers", `{"name":"hidden"}`), create("/customers", `{"name":"shown"}`)
		named := func(customer string) string { return create("/placards", `{"name":"p","customer_id":"`+customer+`"}`) }
		live, ofHidden, ofShown := named(hiddenLive), named(hiddenGone), named(shownGone)
		// two placards deleted, then their customers: a restore of either names a deleted target
		for _, path := range []string{"/placards/" + ofHidden, "/placards/" + ofShown, "/customers/" + hiddenGone, "/customers/" + shownGone} {
			if c, _, b := f.call(admin, "DELETE", path, "", "If-Match", `"1"`); c/100 != 2 {
				t.Fatalf("DELETE %s: %d %s", path, c, b)
			}
		}
		const u = "u|placards:patch placards:restore customers:read"
		version := 1
		patch := func(body string) (int, string) {
			c, _, b := f.call(u, "PATCH", "/placards/"+live, body, "If-Match", `"`+strconv.Itoa(version)+`"`, "Content-Type", "application/merge-patch+json")
			if c == 200 {
				version++
			}
			return c, b
		}
		if c, b := patch(`{"name":"n"}`); c != 200 || !strings.Contains(b, `"customer_id":"`+hiddenLive+`"`) {
			t.Errorf("a PATCH of a record whose kept target is live and hidden: %d %s, want 200, the edge kept", c, b)
		}
		// one answer for every miss: the hidden target sent again, an absent one, a restore whose target is hidden or gone
		miss := func(what string, c int, b string) string {
			t.Helper()
			if c != 400 || !strings.Contains(b, `"unknown_reference"`) || !strings.Contains(b, `"/customer_id"`) {
				t.Errorf("%s: %d %s, want 400 unknown_reference at /customer_id", what, c, b)
			}
			return b
		}
		c, b := patch(`{"customer_id":"` + hiddenLive + `"}`)
		again := miss("a PATCH whose body sends the kept hidden target again", c, b)
		c, b = patch(`{"customer_id":"00000000-0000-4000-8000-000000000000"}`)
		absent := miss("a PATCH whose body names an absent target", c, b)
		c, _, b = f.call(u, "POST", "/placards/"+ofHidden+"/restore", "", "If-Match", `"2"`)
		gone := miss("a restore whose target is deleted and hidden", c, b)
		c, _, b = f.call(u, "POST", "/placards/"+ofShown+"/restore", "", "If-Match", `"2"`)
		shown := miss("a restore whose target the actor could see is deleted", c, b)
		if again != absent || gone != shown {
			t.Errorf("the misses differ: sent again %s, absent %s; restore of a hidden gone target %s, of a shown one %s", again, absent, gone, shown)
		}
	})
}

// A Sticker is a Placard whose edge no body writes (EdgeBuilder.HookSet): its Hook alone fills it, from the name "fill:<id>".
type Sticker struct{ Schema }

func (Sticker) Fields() []Field { return []Field{String("name").MaxLen(60)} }
func (Sticker) Edges() []Edge   { return []Edge{To("customer", Customer{}).Optional().HookSet()} }
func (Sticker) Hook() Hook      { return Placard{}.Hook() }

// EdgeBuilder.HookSet: a body that names a HookSet edge is 400 generated on every route (create, PATCH, PUT, /batch, MCP), the token's
// customers:read and an allow-all table notwithstanding, unless a patch repeats the stored value; the Hook's value asks the token no
// customers:read (RefScope.checkA_iff: no body names it), and the rows of the target still judge it (a hidden customer is 400
// unknown_reference).
func TestAHookSetEdgeIsTheHooksAndTheTargetsRowsJudgeIt(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		customers := `[{"key":"admin","when":{"field":"$actor.id","eq":"admin"},"then":{"effect":"allow"}},{"key":"shown","when":{"field":"name","ne":"hidden"},"then":{"effect":"allow"}}]`
		f := newScoped(t, mk, []Interface{Customer{}, Sticker{}}, seedTables(table{Customer{}, customers}, table{Sticker{}, "[" + allowRow + "]"})...)
		customer := func(name string) string {
			c, _, b := f.call("admin|customers:create", "POST", "/customers", `{"name":"`+name+`"}`)
			if c != 201 {
				t.Fatalf("the customer %s: %d %s", name, c, b)
			}
			return idOf(t, b)
		}
		shown, other, hidden := customer("shown"), customer("other"), customer("hidden")
		const (
			own  = "u|stickers:create stickers:list stickers:read stickers:patch stickers:update" // list and read: /mcp reads the collection first
			read = own + " customers:read"
		)
		c, _, b := f.call(own, "POST", "/stickers", `{"name":"fill:`+shown+`"}`)
		if c != 201 || !strings.Contains(b, `"customer_id":"`+shown+`"`) {
			t.Fatalf("the Hook fills the edge, no customers:read: %d %s, want 201", c, b)
		}
		badge := idOf(t, b)
		if c, _, b := f.call(own, "POST", "/stickers", `{"name":"fill:`+hidden+`"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
			t.Errorf("the Hook fills the edge with a customer the rows hide: %d %s, want 400 unknown_reference", c, b)
		}
		generated := func(what string, c int, b string) {
			t.Helper()
			if c == 200 || c == 201 || !strings.Contains(b, `"generated"`) {
				t.Errorf("%s: %d %s, want 400 generated", what, c, b)
			}
		}
		c, _, b = f.call(read, "POST", "/stickers", `{"name":"x","customer_id":"`+shown+`"}`)
		generated("a create naming the edge", c, b)
		patch := `application/merge-patch+json`
		c, _, b = f.call(read, "PATCH", "/stickers/"+badge, `{"customer_id":"`+other+`"}`, "If-Match", `"1"`, "Content-Type", patch)
		generated("a PATCH moving the edge", c, b)
		c, _, b = f.call(read, "PATCH", "/stickers/"+badge, `{"customer_id":null}`, "If-Match", `"1"`, "Content-Type", patch)
		generated("a PATCH clearing the edge", c, b)
		c, _, b = f.call(read, "PUT", "/stickers/"+badge, `{"name":"x","customer_id":"`+other+`"}`, "If-Match", `"1"`)
		generated("a PUT moving the edge", c, b)
		c, _, b = f.call(read, "POST", "/batch", `{"operations":[{"resource":"stickers","op":"create","body":{"name":"x","customer_id":"`+shown+`"}}]}`)
		generated("a /batch create naming the edge", c, b)
		if c, _, b := f.call(read, "PATCH", "/stickers/"+badge, `{"customer_id":"`+shown+`"}`, "If-Match", `"1"`, "Content-Type", patch); c != 200 {
			t.Errorf("a PATCH repeating the stored edge: %d %s, want 200", c, b)
		}
		ts := httptest.NewServer(f.app)
		after(t, ts.Close)
		cs, err := mcpWithToken(ts, base64.RawURLEncoding.EncodeToString([]byte(read)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/stickers"), "control": "create", "input": map[string]any{"name": "x", "customer_id": shown}})
		if !strings.Contains(text, `generated`) {
			t.Errorf("an MCP create naming the edge: %s, want generated", text)
		}
	})
}

// jsonMap is the object s.
func jsonMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// ---- scope_clash ----

// Binder has a File field, an action and a declared scope that a test sets, to make two operations name one scope.
type Binder struct{ Schema }

func (Binder) Fields() []Field {
	return []Field{File("receipt").Optional().MaxSize(10).Accept("image/png")}
}

var (
	binderActions []Action
	binderScopes  []string
)

func (Binder) Actions() []Action { return binderActions }
func (Binder) Scopes() []string  { return binderScopes }

// TestTwoOperationsNeverShareAScope: the start refuses a resource in which two operations (or an operation and a name Scopes() declares) need
// one scope name, whatever made the name: `open_receipt` is the scope of the open of the File field "receipt", so an action of that name would
// let the holder of one run the other (Scopes.one_op_one_scope).
//
//testhygiene:serial writes binderActions, package state other tests share; writes binderScopes, package state other tests share
func TestTwoOperationsNeverShareAScope(t *testing.T) {
	for name, c := range map[string]struct {
		acts   []Action
		scopes []string
	}{
		"an action named like the open of a file":     {acts: []Action{Act("open_receipt")}},
		"an action named like the upload of a file":   {acts: []Action{Act("upload_receipt")}},
		"an action named like the download of a file": {acts: []Action{Act("download_receipt")}},
		"a declared name that an operation needs":     {scopes: []string{"binders:list"}},
		"a declared name twice":                       {scopes: []string{"binders:audit", "binders:audit"}},
	} {
		binderActions, binderScopes = c.acts, c.scopes
		for what, run := range map[string]func() error{
			"Scopes":     func() error { _, err := Scopes([]Interface{Binder{}}); return err },
			"Operations": func() error { _, err := Operations([]Interface{Binder{}}); return err },
		} {
			if err := run(); err == nil || !strings.Contains(err.Error(), "one operation, one scope") {
				t.Errorf("%s, %s: %v", name, what, err)
			}
		}
	}
	binderActions, binderScopes = []Action{Act("scan_receipt")}, []string{"binders:audit"}
	if _, err := Scopes([]Interface{Binder{}}); err != nil {
		t.Errorf("distinct names: %v", err)
	}
	if _, err := Operations([]Interface{Binder{}}); err != nil {
		t.Errorf("distinct names: %v", err)
	}
}

// ---- scope_names ----

// Scopes.one_op_one_scope: every operation of the catalogue has one scope of its own, named by Resource.ScopeName; a PATCH asks
// ":patch" and a PUT ":update", a list ":list" and a get ":read", and a File's upload, download and open each ask their own.

// kindedToken makes ann act with the Kind of X-Kind (a person when none) and, when X-Scopes is given, a checked token that holds exactly those.
var kindedToken = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if model.ActorFrom(r.Context()).ID == "" {
			a := model.Actor{ID: "ann", Kind: KindPerson}
			if k := r.Header.Get("X-Kind"); k != "" {
				a.Kind = model.Kind(k)
			}
			if s := r.Header.Get("X-Scopes"); s != "" {
				a.Token = &model.Token{Scopes: strings.Fields(s), Check: true}
			}
			r = r.WithContext(model.WithActor(r.Context(), a))
		}
		next.ServeHTTP(w, r)
	})
})

// scopeWorld serves a purchase (a move), a rot (a Digest with a previous digest: activate and regenerate) and a claim (a File), each with an
// allow-all table, and answers as ann.
func scopeWorld(t *testing.T, mk appMaker, claimRows string) *flowWorld {
	t.Helper()
	seeds := seedTables(table{Purchase{}, "[" + allowRow + "]"}, table{Rot{}, "[" + allowRow + "]"}, table{Claim{}, claimRows})
	return worldOf(t, mk, []Interface{Purchase{}, Rot{}, Claim{}}, append([]Option{owned, kindedToken}, seeds...)...)
}

// made creates a record of path as ann with no token to check and answers its path.
func (w *flowWorld) made(path, body string, h ...string) string {
	w.t.Helper()
	code, b := w.scoped("", "POST", path, body, h...)
	if code != 201 {
		w.t.Fatalf("POST %s: %d %s", path, code, b)
	}
	return path + "/" + idOf(w.t, b)
}

// refusedFor fails unless the answer is the 403 that names scope.
func refusedFor(t *testing.T, what string, code int, body, scope string) {
	t.Helper()
	if got, sc := problemOf(body); code != 403 || got != "insufficient_scope" || sc != scope {
		t.Errorf("%s: want 403 insufficient_scope for %q, got %d %s", what, scope, code, body)
	}
}

// TestEveryOperationHasItsOwnScopeName (test 1): in a fixture with a move, a Digest that rotates and a File, each row of the catalogue has
// the scope its name says (a get's is read), and the names are listed once.
func TestEveryOperationHasItsOwnScopeName(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Rot{}, Claim{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range ops {
		verb := o.Name
		if verb == "get" {
			verb = "read"
		}
		if _, suffix, _ := strings.Cut(o.Scope, ":"); o.Name != "batch" && suffix != verb {
			t.Errorf("%s: the scope is %q, want <plural>:%s", o.ID, o.Scope, verb)
		}
	}
	names, err := Scopes(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"purchases:list", "purchases:read", "purchases:patch", "purchases:update", "purchases:pay", "rots:activate", "rots:regenerate",
		"claims:upload_receipt", "claims:download_receipt", "claims:open_receipt", "decisions:evaluate", "billing:audit"} {
		if !slices.Contains(names, want) {
			t.Errorf("Scopes lacks %q", want)
		}
	}
	for i, n := range names {
		if slices.Contains(names[:i], n) {
			t.Errorf("Scopes names %q twice", n)
		}
	}
}

// TestAPatchAndAPutAskTheirOwnScopes (test 2): an update-only token is refused a PATCH and commits the PUT; a read-only token gets the record
// and is refused the list; each refusal names the scope that is missing.
func TestAPatchAndAPutAskTheirOwnScopes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := scopeWorld(t, mk, "["+allowRow+"]")
		one := w.made("/purchases", `{}`)
		merge := []string{"Content-Type", "application/merge-patch+json"}
		code, b := w.scoped("purchases:read purchases:update", "PATCH", one, `{"note":"n"}`, append(merge, "If-Match", w.etag(one))...)
		refusedFor(t, "a PATCH with only update", code, b, "purchases:patch")
		if code, b = w.scoped("purchases:update", "PUT", one, `{"status":"new","note":"n"}`, "If-Match", w.etag(one)); code != 200 {
			t.Errorf("a PUT with only update: %d %s", code, b)
		}
		if code, b = w.scoped("purchases:patch", "PATCH", one, `{"note":"m"}`, append(merge, "If-Match", w.etag(one))...); code != 200 {
			t.Errorf("a PATCH with only patch: %d %s", code, b)
		}
		code, b = w.scoped("purchases:read purchases:patch", "PUT", one, `{"status":"new","note":"n"}`, "If-Match", w.etag(one))
		refusedFor(t, "a PUT with only patch", code, b, "purchases:update")
		if code, b = w.scoped("purchases:read", "GET", one, ""); code != 200 {
			t.Errorf("a get with only read: %d %s", code, b)
		}
		code, b = w.scoped("purchases:read", "GET", "/purchases", "")
		refusedFor(t, "a list with only read", code, b, "purchases:list")
		if code, b = w.scoped("purchases:list", "GET", "/purchases", ""); code != 200 {
			t.Errorf("a list with only list: %d %s", code, b)
		}
		code, b = w.scoped("purchases:list", "GET", one, "")
		refusedFor(t, "a get with only list", code, b, "purchases:read")
	})
}

// TestAnActionPatchedWithAnotherEditAsksThePatchScope (test 3): a PATCH that makes the edge of pay and edits a field outside its Input asks
// ":patch" as well; inside the Input the action's scope alone commits.
func TestAnActionPatchedWithAnotherEditAsksThePatchScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := scopeWorld(t, mk, "["+allowRow+"]")
		merge := []string{"Content-Type", "application/merge-patch+json"}
		one := w.made("/purchases", `{}`)
		code, b := w.scoped("purchases:read purchases:pay", "PATCH", one, `{"status":"paid","note":"n"}`, append(merge, "If-Match", w.etag(one))...)
		refusedFor(t, "pay and a note with only pay", code, b, "purchases:patch")
		if code, b = w.scoped("purchases:pay purchases:patch", "PATCH", one, `{"status":"paid","note":"n"}`, append(merge, "If-Match", w.etag(one))...); code != 200 {
			t.Errorf("pay and a note with both: %d %s", code, b)
		}
		two := w.made("/purchases", `{}`)
		if code, b = w.scoped("purchases:cancel", "PATCH", two, `{"status":"cancelled","cancel_reason":"x"}`, append(merge, "If-Match", w.etag(two))...); code != 200 {
			t.Errorf("a cancel with its reason, with only cancel: %d %s", code, b)
		}
	})
}

// TestADigestActivatesAndRegeneratesUnderItsOwnScope (test 4): the activate and the regenerate of a Digest resource ask their own names, and
// ":update" no longer opens them.
func TestADigestActivatesAndRegeneratesUnderItsOwnScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := scopeWorld(t, mk, "["+allowRow+"]")
		one := w.made("/rots", `{"name":"a"}`, "X-Kind", "agent") // an agent's create is pending: a person activates it
		code, b := w.scoped("rots:read rots:update", "POST", one+"/activate", "", "If-Match", w.etag(one))
		refusedFor(t, "an activate with only update", code, b, "rots:activate")
		if code, b = w.scoped("rots:activate", "POST", one+"/activate", "", "If-Match", w.etag(one)); code != 200 {
			t.Errorf("an activate with only activate: %d %s", code, b)
		}
		code, b = w.scoped("rots:read rots:update", "POST", one+"/regenerate", "", "If-Match", w.etag(one))
		refusedFor(t, "a regenerate with only update", code, b, "rots:regenerate")
		if code, b = w.scoped("rots:regenerate", "POST", one+"/regenerate", "", "If-Match", w.etag(one)); code != 200 {
			t.Errorf("a regenerate with only regenerate: %d %s", code, b)
		}
	})
}

// TestAFileIsUploadedAndReadUnderItsOwnScope (test 5): the upload, the download and the open each pass with their own scope alone (no create,
// update or read), and are refused with the others'; a get row that denies still gives 404.
func TestAFileIsUploadedAndReadUnderItsOwnScope(t *testing.T) {
	t.Parallel()
	png := "\x89PNG\r\n\x1a\n"
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := scopeWorld(t, mk, "["+allowRow+"]")
		code, b := w.scoped("claims:create claims:update claims:read", "POST", "/claims/receipt/upload", png, "Content-Type", "image/png")
		refusedFor(t, "an upload with create, update and read", code, b, "claims:upload_receipt")
		code, b = w.scoped("claims:upload_receipt", "POST", "/claims/receipt/upload", png, "Content-Type", "image/png")
		if code != 201 {
			t.Fatalf("an upload with only upload_receipt: %d %s", code, b)
		}
		var up struct{ ID string }
		_ = json.Unmarshal([]byte(b), &up)
		one := w.made("/claims", `{"title":"t","receipt":"`+up.ID+`"}`)
		for _, kind := range []string{"download", "open"} {
			code, b = w.scoped("claims:read claims:"+map[string]string{"download": "open", "open": "download"}[kind]+"_receipt", "GET", one+"/receipt/"+kind, "")
			refusedFor(t, "a "+kind+" with read and the other's scope", code, b, "claims:"+kind+"_receipt")
			if code, b = w.scoped("claims:"+kind+"_receipt", "GET", one+"/receipt/"+kind, ""); code != 200 || b != png {
				t.Errorf("a %s with only its own scope: %d %q", kind, code, b)
			}
		}
	})
	onPostgres(t, func(t *testing.T, mk appMaker) {
		deny := `[{"key":"no","when":{"field":"$request.action","eq":"get"},"then":{"effect":"deny"}},` + allowRow + `]`
		w := scopeWorld(t, mk, deny)
		_, b := w.scoped("", "POST", "/claims/receipt/upload", png, "Content-Type", "image/png")
		var up struct{ ID string }
		_ = json.Unmarshal([]byte(b), &up)
		one := w.made("/claims", `{"title":"t","receipt":"`+up.ID+`"}`)
		code, b := w.scoped("claims:download_receipt", "GET", one+"/receipt/download", "")
		if got, _ := problemOf(b); code != 403 || got != "forbidden" || strings.HasPrefix(b, png) {
			t.Errorf("a download of a record the get row denies: %d %s, want the 403 forbidden of its get", code, b)
		}
	})
}

// ---- scope_token ----

// The scope-token of RFC 6749 section 3.3 is written once (rg3c-12): ValidScope, the pattern of a list of scopes, a schema's Scopes() and the
// scopes of an InsufficientScope refusal all agree on every one of these.
func TestValidScopeIsTheOneScopeToken(t *testing.T) {
	t.Parallel()
	list := regexp.MustCompile("^" + ScopeListPattern + "$")
	for s, want := range map[string]bool{
		"notes:read": true, "a": true, "routes:userinfo": true, "!": true, "~": true, "a#b": true, strings.Repeat("a", 255): true,
		"": false, " ": false, "a b": false, `a"b`: false, `a\b`: false, "a\tb": false, "a\x7f": false, "é": false, "a\x00": false, strings.Repeat("a", 256): false,
	} {
		if got := ValidScope(s); got != want {
			t.Errorf("ValidScope(%q) = %v, want %v", s, got, want)
		}
		if len(s) <= 255 && s != "" && strings.TrimSpace(s) == s && !strings.ContainsAny(s, " ") { // one member of a list is a token exactly when the list pattern takes it
			if got := list.MatchString(s); got != want {
				t.Errorf("ScopeListPattern on %q = %v, want %v", s, got, want)
			}
		}
		if got := model.ScopesOf(InsufficientScope(s)) != nil; got != want {
			t.Errorf("a refusal that names %q is a challenge: %v, want %v", s, got, want)
		}
	}
	for s, want := range map[string]bool{"a b": true, "a  b": false, " a": false, "a ": false, "": false, "a b\tc": false} {
		if got := list.MatchString(s); got != want {
			t.Errorf("ScopeListPattern on the list %q = %v, want %v", s, got, want)
		}
	}
}

// ---- scopes ----

// scopeToken is the verifier of these tests: the token is the base64 of "<actor>|<scopes separated by spaces>"; an actor that starts
// with "n-" asks not to be checked; every other token is (Principal.CheckScopes).
func scopeToken(_ context.Context, tok string) (Principal, error) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	actor, scopes, ok := strings.Cut(string(raw), "|")
	if err != nil || !ok {
		return Principal{}, ErrInvalidToken
	}
	return Principal{Actor: actor, Scopes: strings.Fields(scopes), Audience: bothAud, CheckScopes: !strings.HasPrefix(actor, "n-")}, nil
}

// scoped is an App with the verifier of these tests, served over HTTP.
type scoped struct {
	url string
	app *App
}

func newScoped(t *testing.T, mk appMaker, schemas []Interface, opts ...Option) *scoped {
	t.Helper()
	a, ts := mk(t, schemas, append([]Option{WithAuth(authRes, scopeToken, "https://idp.example.com")}, opts...)...)
	return &scoped{ts.URL, a}
}

// call is one request of a token with a JSON body; it returns the status, the answer headers and the body.
func (f *scoped) call(tok, method, path, body string, h ...string) (int, http.Header, string) {
	req, err := http.NewRequest(method, f.url+path, strings.NewReader(body))
	if err != nil {
		panic(err)
	}
	req.Header.Set("Authorization", "Bearer "+base64.RawURLEncoding.EncodeToString([]byte(tok)))
	req.Header.Set("Accept", "application/json")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, r.Header, string(b)
}

// code is the "code" and the "scope" of a problem document.
func problemOf(body string) (code, scope string) {
	var p struct{ Code, Scope string }
	_ = json.Unmarshal([]byte(body), &p)
	return p.Code, p.Scope
}

// wantScope fails unless the answer is the 403 that asks for scope, with its challenge.
func wantScope(t *testing.T, what string, code int, h http.Header, body, scope string) {
	t.Helper()
	got, sc := problemOf(body)
	if code != 403 || got != "insufficient_scope" || sc != scope || !strings.Contains(h.Get("WWW-Authenticate"), `scope="`+scope+`"`) {
		t.Errorf("%s: want 403 insufficient_scope for %q, got %d %s %v", what, scope, code, body, h.Get("WWW-Authenticate"))
	}
}

// TestTheScopeNamesComeFromTheSchema: one scope per action endpoint and the ones a schema declares, listable from Go, and "read" cannot be a move.
//
//testhygiene:serial writes wrongMoves, package state other tests share
func TestTheScopeNamesComeFromTheSchema(t *testing.T) {
	wrongMoves = nil // the moves of Wrong are a package global: start clean and leave it clean, so a second run (-count) sees no move
	t.Cleanup(func() { wrongMoves = nil })
	got, err := Scopes([]Interface{Purchase{}, Ledger{}})
	want := []string{
		"purchases:list", "purchases:create", "purchases:read", "purchases:update", "purchases:patch", "purchases:delete", "purchases:restore", "purchases:erase", "purchases:pay", "purchases:ship", "purchases:cancel", "purchases:reopen",
		"billing:audit", // the one Purchase declares by Scopes(): it follows the names of its resource
		"ledgers:list", "ledgers:create", "ledgers:read", "ledgers:update", "ledgers:patch", "ledgers:delete", "ledgers:restore", "ledgers:erase",
		// core's outbox_message, in every app: read only, so list, read, and its two actions
		"outbox_messages:list", "outbox_messages:read", "outbox_messages:retry", "outbox_messages:discard",
		// core's two decision resources, in every app
		"decisions:list", "decisions:create", "decisions:read", "decisions:update", "decisions:patch", "decisions:delete", "decisions:restore", "decisions:erase", "decisions:activate", "decisions:evaluate",
		// a version is Immutable: no :update and no :restore, as its catalogue has no such row
		"decision_versions:list", "decision_versions:create", "decision_versions:read", "decision_versions:delete", "decision_versions:erase",
		// core's seven flow resources; a task is Immutable
		"flows:list", "flows:create", "flows:read", "flows:update", "flows:patch", "flows:delete", "flows:restore", "flows:erase", "flows:activate",
		"flow_versions:list", "flow_versions:create", "flow_versions:read", "flow_versions:delete", "flow_versions:erase", "flow_versions:requirements", "flow_versions:preview", "flow_versions:skips",
		"flow_runs:list", "flow_runs:create", "flow_runs:read", "flow_runs:update", "flow_runs:patch", "flow_runs:delete", "flow_runs:restore", "flow_runs:erase",
		"flow_runs:retry", "flow_runs:pause", "flow_runs:resume", "flow_runs:compensate", "flow_runs:terminate", "flow_runs:settle",
		"flow_steps:list", "flow_steps:create", "flow_steps:read", "flow_steps:update", "flow_steps:patch", "flow_steps:delete", "flow_steps:restore", "flow_steps:erase",
		"flow_waits:list", "flow_waits:create", "flow_waits:read", "flow_waits:update", "flow_waits:patch", "flow_waits:delete", "flow_waits:restore", "flow_waits:erase",
		"flow_scans:list", "flow_scans:create", "flow_scans:read", "flow_scans:update", "flow_scans:patch", "flow_scans:delete", "flow_scans:restore", "flow_scans:erase",
		"flow_tasks:list", "flow_tasks:create", "flow_tasks:read", "flow_tasks:delete", "flow_tasks:erase",
		// core's two approval resources; an approval is Immutable: no :update and no :restore
		"approval_requests:list", "approval_requests:create", "approval_requests:read", "approval_requests:update", "approval_requests:patch", "approval_requests:delete", "approval_requests:restore", "approval_requests:erase", "approval_requests:cancel",
		"approvals:list", "approvals:create", "approvals:read", "approvals:delete", "approvals:erase",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("the scopes: %v, %v; want %v", got, err, want)
	}
	if _, err := Scopes([]Interface{Wrong{}}); err != nil {
		t.Errorf("a schema with no move: %v", err)
	}
	wrongMoves = []Action{Act("read").Sets("s", "b").From("a")}
	if _, err := Scopes([]Interface{Wrong{}}); err == nil || !strings.Contains(err.Error(), "the name is one of the operations") {
		t.Errorf("a move called read: %v", err)
	}
}

// Chronicle is Immutable: created, read and deleted, never written.
type Chronicle struct{ Schema }

func (Chronicle) Fields() []Field { return []Field{String("text").MaxLen(50)} }
func (Chronicle) Immutable() bool { return true }

// TestAnImmutableResourceListsTheScopesOfItsOperations: the names of Scopes are the scopes of the rows Operations assembles, for every
// resource (an Immutable one has no :update and no :restore, and no row asks for them).
func TestAnImmutableResourceListsTheScopesOfItsOperations(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Chronicle{}, Purchase{}}
	names, err := Scopes(schemas)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range []struct{ name, plural string }{{"chronicle", "chronicles"}, {"decision_version", "decision_versions"}, {"flow_version", "flow_versions"}, {"purchase", "purchases"}} {
		var listed, used []string
		for _, n := range names {
			if strings.HasPrefix(n, res.plural+":") {
				listed = append(listed, n)
			}
		}
		for _, o := range ops {
			if o.Resource == res.name && !slices.Contains(used, o.Scope) {
				used = append(used, o.Scope)
			}
		}
		slices.Sort(listed)
		slices.Sort(used)
		if !slices.Equal(listed, used) {
			t.Errorf("%s: Scopes lists %v, its operations ask for %v", res.name, listed, used)
		}
	}
}

// TestTheScopeCheckIsPerToken: a token whose Principal.CheckScopes is false and that holds no name of the catalogue is not checked, one whose
// CheckScopes is true is (below, "scopes_auto": one that holds a name of the catalogue is too). A request with no principal is never checked.
func TestTheScopeCheckIsPerToken(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		if c, _, b := f.call("n-u|openid profile", "POST", "/purchases", `{}`); c != 201 {
			t.Errorf("a token with no name of the catalogue creates when its Principal does not ask to be checked: %d %s", c, b)
		}
		c, h, b := f.call("u|purchases:read", "POST", "/purchases", `{}`)
		wantScope(t, "a token that asks to be checked", c, h, b, "purchases:create")
		if c, _, b := f.call("u|purchases:create", "POST", "/purchases", `{}`); c != 201 {
			t.Errorf("a create with its scope: %d %s", c, b)
		}
		// no principal, no check: an App with no WithAuth
		_, ts := postgresApp(t, []Interface{Purchase{}})
		if c, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`); c != 201 {
			t.Errorf("no principal: %d %s", c, b)
		}
	})
}

// TestScopeExactName: a scope admits an operation only by its exact name `<plural>:<op>`. Only purchases:read
// reads; a `pay` token reads nothing and cannot create; a `create` token answers 201 with its record and then reads nothing, its own
// records included; a token with no scope of it (or only an IdP's own names) is asked for purchases:read.
func TestScopeExactName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		_, _, b := f.call("admin|purchases:create purchases:update", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		// the list asks purchases:list and the get purchases:read: neither opens the other
		reads := []struct{ path, scope string }{{"/purchases", "purchases:list"}, {one, "purchases:read"}}
		for _, rd := range reads {
			if c, _, b := f.call("u|"+rd.scope, "GET", rd.path, ""); c != 200 {
				t.Errorf("%s reads %s: %d %s", rd.scope, rd.path, c, b)
			}
		}
		c, h, b := f.call("u|purchases:pay", "POST", "/purchases", `{}`)
		wantScope(t, "pay creates", c, h, b, "purchases:create")
		for _, held := range []string{"", "openid profile", "ledgers:read", "ledgers:list", "ledgers:pay", "purchases:bogus",
			"purchases:pay", "purchases:update", "purchases:patch", "purchases:delete", "purchases:restore", "purchases:create", "purchases:list", "purchases:read"} {
			for _, rd := range reads {
				if held == rd.scope {
					continue
				}
				c, h, b = f.call("u|"+held, "GET", rd.path, "")
				wantScope(t, "held "+held+" reads "+rd.path, c, h, b, rd.scope)
			}
		}
		// a create answers 201 with its record under the exact check; reading it again needs purchases:read
		c, _, b = f.call("clerk|purchases:create", "POST", "/purchases", `{}`)
		mine := "/purchases/" + idOf(t, b)
		if c != 201 || !strings.Contains(b, `"status"`) {
			t.Fatalf("the clerk creates: %d %s", c, b)
		}
		for _, rd := range []struct{ path, scope string }{{"/purchases", "purchases:list"}, {mine, "purchases:read"}} {
			c, h, b = f.call("clerk|purchases:create", "GET", rd.path, "")
			wantScope(t, "the clerk reads "+rd.path, c, h, b, rd.scope)
		}
		if c, _, b := f.call("clerk|purchases:create purchases:read", "GET", mine, ""); c != 200 {
			t.Errorf("the clerk with the read: %d %s", c, b)
		}
		// no scope gives a field that is hidden: a Secret is in no answer whatever the token holds. pin is no part of an id or of a
		// time, as "1234" can be.
		v := newScoped(t, mk, []Interface{Strongbox{}})
		_, _, b = v.call("u|strongboxes:create strongboxes:update", "POST", "/strongboxes", `{"name":"a","pin":"`+pin+`"}`)
		if strings.Contains(b, pin) || !strings.Contains(b, `"name"`) {
			t.Errorf("the answer of a create holds the secret: %s", b)
		}
		if c, _, b := v.call("u|strongboxes:read", "GET", "/strongboxes/"+idOf(t, b), ""); c != 200 || strings.Contains(b, pin) {
			t.Errorf("the read of a read scope: %d %s", c, b)
		}
	})
}

// Strongbox has a Secret field.
type Strongbox struct{ Schema }

func (Strongbox) Fields() []Field {
	return []Field{String("name").MaxLen(20), String("pin").MaxLen(20).Secret()}
}

// TestAWriteNeedsTheScopeOfItsMove: the route, a raw PATCH of the edge and a plain edit each ask for their own scope; a move and an edit
// need both.
func TestAWriteNeedsTheScopeOfItsMove(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		patch := func(tok, one, body string) (int, http.Header, string) {
			return f.call(tok, "PATCH", one, body, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
		}
		one := fresh()
		c, h, b := f.call("u|purchases:read purchases:patch", "POST", one+"/pay", "", "If-Match", `"1"`)
		wantScope(t, "the route without pay", c, h, b, "purchases:pay")
		c, h, b = patch("u|purchases:read purchases:patch", one, `{"status":"paid"}`)
		wantScope(t, "the raw patch of the edge without pay", c, h, b, "purchases:pay")
		c, h, b = patch("u|purchases:read purchases:pay", one, `{"note":"n"}`)
		wantScope(t, "a plain edit with only pay", c, h, b, "purchases:patch")
		c, h, b = patch("u|purchases:read purchases:pay", one, `{"status":"paid","note":"n"}`)
		wantScope(t, "a move and an edit with only pay", c, h, b, "purchases:patch")
		c, h, b = patch("u|purchases:read purchases:patch", one, `{"status":"paid","note":"n"}`)
		wantScope(t, "a move and an edit with only patch", c, h, b, "purchases:pay")
		// the PUT is the edit of the whole record and has its own name: purchases:update does not open a PATCH
		c, h, b = patch("u|purchases:read purchases:pay purchases:update", one, `{"note":"n"}`)
		wantScope(t, "a plain edit with update, not patch", c, h, b, "purchases:patch")
		if c, _, b := patch("u|purchases:read purchases:pay purchases:patch", one, `{"status":"paid","note":"n"}`); c != 200 {
			t.Errorf("a move and an edit with both: %d %s", c, b)
		}
		two := fresh()
		if c, _, b := f.call("u|purchases:read purchases:pay", "POST", two+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Errorf("the route with pay: %d %s", c, b)
		}
		if c, _, b := f.call("u|purchases:read purchases:delete", "DELETE", two, "", "If-Match", `"2"`); c != 204 {
			t.Errorf("a delete with delete: %d %s", c, b)
		}
		c, h, b = f.call("u|purchases:read purchases:delete", "POST", two+"/restore", "", "If-Match", `"3"`)
		wantScope(t, "a restore with only delete", c, h, b, "purchases:restore")
		// an item of a batch that lacks its scope rolls the batch back
		c, h, b = f.call("u|purchases:create purchases:read purchases:update", "POST", "/batch", `{"operations":[{"resource":"purchases","op":"create","body":{}},{"resource":"purchases","op":"delete","id":"`+strings.TrimPrefix(one, "/purchases/")+`","if_match":2}]}`)
		if c != 403 || !strings.Contains(h.Get("WWW-Authenticate"), `scope="purchases:delete"`) {
			t.Errorf("a batch with an item without its scope: %d %s %s", c, h.Get("WWW-Authenticate"), b)
		}
		_, _, b = f.call("admin|purchases:list", "GET", "/purchases", "")
		var l struct{ Items []any }
		_ = json.Unmarshal([]byte(b), &l)
		if len(l.Items) != 1 { // one (two is deleted): the create of the batch was rolled back
			t.Errorf("after the refused batch: %d records %s", len(l.Items), b)
		}
	})
}

// TestAWriteReadsItsTargetUnderItsOwnScope: the read a write makes to find its record is covered by the scope of the write (one action, one
// scope): a token holding only purchases:delete, :patch or :update does that write and still cannot GET the record (purchases:read). A
// token that holds purchases:read but not the scope of the write is told which one it lacks when the rows let it get the record (one that
// holds neither is told nothing: the next test), and the record is not found when the rows hide it.
func TestAWriteReadsItsTargetUnderItsOwnScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		writes := []struct{ scope, method, body string }{
			{"purchases:delete", "DELETE", ""},
			{"purchases:patch", "PATCH", `{"note":"n"}`},
			{"purchases:update", "PUT", `{"note":"n"}`},
		}
		do := func(tok, method, one, body string) (int, http.Header, string) {
			return f.call(tok, method, one, body, "If-Match", `"1"`, "Content-Type", map[bool]string{true: "application/merge-patch+json", false: "application/json"}[method == "PATCH"])
		}
		for _, w := range writes {
			one := fresh()
			if c, _, b := do("u|"+w.scope, w.method, one, w.body); c != 200 && c != 204 {
				t.Errorf("%s alone: %d %s", w.scope, c, b)
			}
			wantScopeOf := func(what string, tok string) {
				c, h, b := f.call(tok, "GET", one, "")
				wantScope(t, what, c, h, b, "purchases:read")
			}
			wantScopeOf(w.scope+" alone reads nothing", "u|"+w.scope)
			// a token that holds :read but not the scope of the write is told which one it lacks; one that holds neither is told nothing
			c, h, b := do("u|purchases:read", w.method, fresh(), w.body)
			wantScope(t, w.method+" with only :read", c, h, b, w.scope)
			if c, _, b := do("u|purchases:list", w.method, fresh(), w.body); c != 404 {
				t.Errorf("%s without %s or :read: %d %s", w.method, w.scope, c, b)
			}
		}
		// a token that holds EVERY scope the write asks is told what the rows say, without :read: the rows deny the write and let the get through,
		// so the answer is their 403 naming the refusing row, never the 404 of a read that is checked
		activate(t, f.app, ownerBearer, Purchase{}, `[`+denyRow("patch")+`,`+denyRow("delete")+`,`+allowRow+`]`)
		for _, w := range writes[:2] { // delete, patch
			if c, _, b := do("u|"+w.scope, w.method, fresh(), w.body); c != 403 || !strings.Contains(b, "deny-"+strings.TrimPrefix(w.scope, "purchases:")) {
				t.Errorf("%s alone, the rows deny it and allow the get: %d %s, want the 403 naming its row", w.scope, c, b)
			}
		}
		// the first ask only is not enough: a move with another edit asks purchases:pay and purchases:patch; a token that holds the first and
		// not the second, and no :read, is told nothing (404), though the rows would let it get the record
		activate(t, f.app, ownerBearer, Purchase{}, `[`+allowRow+`]`)
		for tok, want := range map[string]int{"u|purchases:pay": 404, "u|purchases:patch": 404, "u|purchases:pay purchases:patch": 200} {
			if c, _, b := do(tok, "PATCH", fresh(), `{"status":"paid","note":"n"}`); c != want {
				t.Errorf("a move and an edit with %q: %d %s, want %d", tok, c, b, want)
			}
		}
		// the rows hide the record from a get and refuse the write: not found, whatever the token holds
		activate(t, f.app, ownerBearer, Purchase{}, `[`+denyRow("get")+`,`+denyRow("delete")+`,`+denyRow("patch")+`,`+denyRow("update")+`,`+allowRow+`]`)
		for _, w := range writes {
			if c, _, b := do("u|"+w.scope, w.method, fresh(), w.body); c != 404 {
				t.Errorf("%s alone on a record the rows hide: %d %s", w.scope, c, b)
			}
		}
	})
}

// TestATokenWithNoScopeOfTheResourceLearnsNothingFromAWrite: the read a write makes under its own scope is made only for a token that passes
// the scope check of every ask of the write. A checked token that holds no scope of purchases gets the one 404 on a write whether the id is
// live (a new one, a paid one: the scope named by a refusal would tell the state) or absent, and whether the rows allow the write or deny it.
func TestATokenWithNoScopeOfTheResourceLearnsNothingFromAWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return idOf(t, b)
		}
		paid := fresh()
		if c, _, b := f.call("admin|purchases:pay", "POST", "/purchases/"+paid+"/pay", "", "If-Match", `"1"`); c != 200 {
			t.Fatalf("pay: %d %s", c, b)
		}
		ids := map[string]string{"a new record": fresh(), "a paid record": paid, "an absent id": "00000000-0000-4000-8000-000000000000"}
		writes := []struct{ method, suffix, body string }{
			{"PATCH", "", `{"note":"n"}`}, {"PUT", "", `{"note":"n"}`}, {"DELETE", "", ""}, {"POST", "/pay", ""}, {"POST", "/ship", ""}, {"POST", "/reopen", `{"status":"new"}`},
		}
		round := func(when string) {
			for _, w := range writes {
				for what, id := range ids {
					c, _, b := f.call("u|claims:read", w.method, "/purchases/"+id+w.suffix, w.body, "If-Match", `"1"`, "Content-Type", map[bool]string{true: "application/merge-patch+json", false: "application/json"}[w.method == "PATCH"])
					if code, _ := problemOf(b); c != 404 || code != "not_found" {
						t.Errorf("%s: %s %s on %s: %d %s", when, w.method, w.suffix, what, c, b)
					}
				}
			}
		}
		round("the rows allow")
		activate(t, f.app, ownerBearer, Purchase{}, `[`+denyRow("patch")+`,`+denyRow("update")+`,`+denyRow("delete")+`,`+denyRow("pay")+`,`+denyRow("ship")+`,`+denyRow("reopen")+`,`+allowRow+`]`)
		round("the rows deny")
		// a token that holds :read is told what the rows say
		if c, _, b := f.call("u|purchases:read", "PATCH", "/purchases/"+ids["a new record"], `{"note":"n"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); c != 403 {
			t.Errorf("a token with :read, the rows deny: %d %s", c, b)
		}
	})
}

// TestANewReferenceAsksTheScopeOfItsTargetsRead: a write that names a record anew (a Ref it sets) asks the token for the :read of the target's
// resource as well as the rows (check A), so a token that may not read customers cannot probe which ids exist by creating an invoice: its
// answer is the one an absent target gets.
func TestANewReferenceAsksTheScopeOfItsTargetsRead(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Customer{}, Invoice{}})
		_, _, b := f.call("admin|customers:create", "POST", "/customers", `{"name":"c"}`)
		body := func(id string) string { return `{"total":1,"customer_id":"` + id + `"}` }
		cAbsent, _, bAbsent := f.call("u|invoices:create customers:read", "POST", "/invoices", body("00000000-0000-4000-8000-000000000000"))
		codeAbsent, _ := problemOf(bAbsent)
		if cAbsent != 400 || codeAbsent != "unknown_reference" {
			t.Fatalf("an absent target: %d %s", cAbsent, bAbsent)
		}
		c, _, b2 := f.call("u|invoices:create", "POST", "/invoices", body(idOf(t, b)))
		if code, _ := problemOf(b2); c != cAbsent || code != codeAbsent {
			t.Errorf("a target the token may not read: %d %s, want what an absent target gets: %d %s", c, b2, cAbsent, bAbsent)
		}
		if c, _, b3 := f.call("u|invoices:create customers:read", "POST", "/invoices", body(idOf(t, b))); c != 201 {
			t.Errorf("a target the token may read: %d %s", c, b3)
		}
	})
}

// TestTheRuleIsAskedBeforeTheScope: a denial stays a denial, so a token without the scope is not told to ask for it when the rule would
// refuse it anyway; and the control of a move the token lacks the scope for is kept, unless the rule denies it.
func TestTheRuleIsAskedBeforeTheScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		controls := func(tok string) string {
			t.Helper()
			c, _, b := f.call(tok, "GET", one, "", "Accept", "application/vnd.z0+json")
			var d struct {
				Controls map[string]any `json:"_controls"`
			}
			if c != 200 || json.Unmarshal([]byte(b), &d) != nil {
				t.Fatalf("GET %s: %d %s", one, c, b)
			}
			var out []string
			for n := range d.Controls {
				out = append(out, n)
			}
			slices.Sort(out)
			return strings.Join(out, " ")
		}
		if got := controls("u|purchases:read purchases:update"); !strings.Contains(got, "pay") {
			t.Errorf("a token without pay: the control is kept: %s", got)
		}
		activate(t, f.app, ownerBearer, Purchase{}, denyAction("pay"))
		c, _, b := f.call("u|purchases:read purchases:update", "POST", one+"/pay", "", "If-Match", `"1"`)
		if code, _ := problemOf(b); c != 403 || code != "forbidden" {
			t.Errorf("a denied move of a token without the scope: %d %s", c, b)
		}
		if got := controls("u|purchases:read purchases:update"); strings.Contains(got, "pay") {
			t.Errorf("a denied move is hidden whatever the scope: %s", got)
		}
	})
}

// TestTheScopeCheckHoldsOnMCP: the hop of /mcp to the API keeps the token's scopes, so a tool is refused as the route is.
func TestTheScopeCheckHoldsOnMCP(t *testing.T) {
	t.Parallel()
	f := newAuth(t, scopeToken, []Interface{Purchase{}})
	ts := httptest.NewServer(f.app)
	after(t, ts.Close)
	cs, err := mcpWithToken(ts, base64.RawURLEncoding.EncodeToString([]byte("u|purchases:list purchases:read")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	href := hrefOf(t, cs, "/purchases")
	if got := refusedRun(t, cs, map[string]any{"href": href, "control": "create", "input": map[string]any{}}); got.Status != 403 || got.Document["code"] != "insufficient_scope" || got.Document["scope"] != "purchases:create" {
		t.Errorf("the refusal: %v", got)
	}
}

// TestAScopeRefusalOfAQuestionIsAnsweredAsTheAPIDoes: only a refusal for scopes is written.
func TestAScopeRefusalOfAQuestionIsAnsweredAsTheAPIDoes(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest("POST", "/x", nil)
	for _, err := range []error{nil, ErrForbidden, &model.Refusal{Resource: "x"}} {
		w := httptest.NewRecorder()
		if WriteInsufficientScope(w, r, err) || w.Body.Len() > 0 {
			t.Errorf("%v: written", err)
		}
	}
	w := httptest.NewRecorder()
	r = r.WithContext(rest.WithMetadata(r.Context(), "https://a.test/meta"))
	if !WriteInsufficientScope(w, r, &model.Refusal{Resource: "x", Scopes: []string{"xs:go"}}) || w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), `"scope":"xs:go"`) ||
		w.Header().Get("WWW-Authenticate") != `Bearer error="insufficient_scope", scope="xs:go", resource_metadata="https://a.test/meta"` {
		t.Errorf("%d %v %s", w.Code, w.Header(), w.Body)
	}
}

// ---- scopes_auto ----

// The automatic scope check (ScopeCheck.lean `go_cases`): z0 checks a token's scopes whenever the token holds a name of
// the catalogue (the names the schemas derive and the ones they declare with Scopes()), or its Principal sets CheckScopes. In scopeToken an actor that
// starts with "n-" does not set CheckScopes, so only the catalogue can trigger the check for it.

// TestAScopeOfTheCatalogueChecksTheToken: `purchases:read` cannot create under a table that allows the person (403 insufficient_scope naming
// purchases:create) and reads; under a table that denies, the refusal is a plain 403 forbidden, never a request for a scope; a scope
// never grants what the table denies.
func TestAScopeOfTheCatalogueChecksTheToken(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		c, h, b := f.call("n-u|purchases:read", "POST", "/purchases", `{}`)
		wantScope(t, "a token of the catalogue, not asked to be checked", c, h, b, "purchases:create")
		if c, _, b := f.call("n-u|purchases:read", "GET", one, ""); c != 200 {
			t.Errorf("the read it holds: %d %s", c, b)
		}
		activate(t, f.app, ownerBearer, Purchase{}, denyAction("pay"))
		c, _, b = f.call("n-u|purchases:read purchases:pay", "POST", one+"/pay", "", "If-Match", `"1"`)
		if code, _ := problemOf(b); c != 403 || code != "forbidden" {
			t.Errorf("a scope grants what the table denies: %d %s", c, b)
		}
	})
}

// TestATokenWithNoNameOfTheCatalogueIsJudgedByTheTableAlone: `openid profile` alone, and a Principal with no scope at all, are not checked
// (the table allows and denies as for any token); a name beside them that the catalogue holds checks the token.
func TestATokenWithNoNameOfTheCatalogueIsJudgedByTheTableAlone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}}, owned)
		_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
		one := "/purchases/" + idOf(t, b)
		for _, held := range []string{"openid profile", "openid profile email offline_access", ""} {
			if c, _, b := f.call("n-u|"+held, "POST", "/purchases", `{}`); c != 201 {
				t.Errorf("held %q, a table that allows: %d %s", held, c, b)
			}
		}
		activate(t, f.app, ownerBearer, Purchase{}, denyAction("pay"))
		for _, held := range []string{"openid profile", ""} {
			c, _, b := f.call("n-u|"+held, "POST", one+"/pay", "", "If-Match", `"1"`)
			if code, _ := problemOf(b); c != 403 || code != "forbidden" {
				t.Errorf("held %q, a table that denies: %d %s", held, c, b)
			}
		}
		// the same names beside one of the catalogue: checked, the foreign name counts for nothing
		c, h, b := f.call("n-u|openid purchases:read", "POST", "/purchases", `{}`)
		wantScope(t, "openid purchases:read creates", c, h, b, "purchases:create")
		if c, _, b := f.call("n-u|openid purchases:read", "GET", one, ""); c != 200 {
			t.Errorf("openid purchases:read reads: %d %s", c, b)
		}
		// CheckScopes with only names outside the catalogue refuses and names the scope
		c, h, b = f.call("u|openid", "GET", one, "")
		wantScope(t, "CheckScopes with openid only", c, h, b, "purchases:read")
	})
}

// TestAScopeTheAppNamesInDecisionTablesIsOfTheCatalogue: a token whose only name is one a schema declares (Purchase's billing:audit) is checked.
func TestAScopeTheAppNamesInDecisionTablesIsOfTheCatalogue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		c, h, b := f.call("n-u|billing:audit", "GET", "/purchases", "")
		wantScope(t, "billing:audit only", c, h, b, "purchases:list")
		if c, _, b := f.call("n-u|billing:other", "GET", "/purchases", ""); c != 200 {
			t.Errorf("a name no one declared is foreign: %d %s", c, b)
		}
	})
}

// ---- scopes_replay ----

// TestReplayAsksTheRowsOp (Lean Replay.lean, law 2): a replay is held to the scope names the write asked of the rule, for {create,
// patch, move, patch with a move and an edit, delete} in plain JSON and z0 Hypermedia, and for a batch. One missing name is the 403 that
// names it; the read is asked only when the answer shows a record (a plain delete's 204 shows none).
func TestReplayAsksTheRowsOp(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		const all = "purchases:read purchases:create purchases:patch purchases:delete purchases:pay"
		fresh := func() string {
			_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
			return "/purchases/" + idOf(t, b)
		}
		patch := []string{"Content-Type", "application/merge-patch+json"}
		rows := []struct {
			name, method, path, body string
			needs                    []string
			headers                  []string
			shows                    bool // plain JSON shows a record
		}{
			{"create", "POST", "/purchases", `{}`, []string{"purchases:create"}, nil, true},
			{"patch", "PATCH", "{one}", `{"note":"n"}`, []string{"purchases:patch"}, patch, true},
			{"move", "POST", "{one}/pay", ``, []string{"purchases:pay"}, nil, true},
			{"move and edit", "PATCH", "{one}", `{"status":"paid","note":"n"}`, []string{"purchases:pay", "purchases:patch"}, patch, true},
			{"delete", "DELETE", "{one}", ``, []string{"purchases:delete"}, nil, false},
			{"batch", "POST", "/batch", `{"operations":[{"resource":"purchases","op":"create","body":{}}]}`, []string{"purchases:create"}, nil, true},
		}
		for _, hyper := range []bool{false, true} {
			for i, row := range rows {
				one := fresh()
				path := strings.ReplaceAll(row.path, "{one}", one)
				key := fmt.Sprintf("k-%d-%v", i, hyper)
				h := append([]string{"Idempotency-Key", key}, row.headers...)
				if row.method != "POST" || strings.Contains(path, "/pay") {
					h = append(h, "If-Match", `"1"`)
				}
				if hyper {
					h = append(h, "Accept", "application/vnd.z0+json")
				}
				what := fmt.Sprintf("%s (hyper %v)", row.name, hyper)
				c, _, b := f.call("u|"+all, row.method, path, row.body, h...)
				if c/100 != 2 {
					t.Fatalf("%s: first send %d %s", what, c, b)
				}
				for _, lacking := range row.needs { // each name alone missing is the 403 that names it, and the read is never in it
					held := append(slices.DeleteFunc(slices.Clone(row.needs), func(n string) bool { return n == lacking }), "purchases:read")
					c, rh, rb := f.call("u|"+strings.Join(held, " "), row.method, path, row.body, h...)
					wantScope(t, what+" without "+lacking, c, rh, rb, lacking)
				}
				if c2, rh, rb := f.call("u|"+strings.Join(row.needs, " ")+" purchases:read", row.method, path, row.body, h...); c2 != c || rh.Get("Idempotent-Replayed") != "true" {
					t.Errorf("%s: replay with its names and read: %d %s, want %d replayed (first %s)", what, c2, rb, c, b)
				}
				// the names alone, no read: the status and the header, and the body is empty (the client learns that its write happened)
				want := c
				if row.method == "DELETE" {
					want = 204 // the kept status, whatever the representation
				}
				if c3, rh, rb := f.call("u|"+strings.Join(row.needs, " "), row.method, path, row.body, h...); c3 != want || rh.Get("Idempotent-Replayed") != "true" || (row.shows || hyper) && row.name != "batch" && rb != "" || strings.Contains(rb, `"record"`) || rh.Get("Location") != "" {
					t.Errorf("%s: replay without read: %d %q %v, want %d replayed with an empty body", what, c3, rb, rh, want)
				}
			}
		}
		// a plain delete's 204 shows nothing: a token with the delete scope and no read replays it; one with read only does not
		one := fresh()
		h := []string{"Idempotency-Key", "d", "If-Match", `"1"`}
		if c, _, b := f.call("u|purchases:delete", "DELETE", one, "", h...); c != 204 {
			t.Fatalf("delete: %d %s", c, b)
		}
		if c, rh, _ := f.call("u|purchases:delete", "DELETE", one, "", h...); c != 204 || rh.Get("Idempotent-Replayed") != "true" {
			t.Errorf("a delete-only token replays its 204: %d", c)
		}
		c, rh, rb := f.call("u|purchases:read", "DELETE", one, "", h...)
		wantScope(t, "a read token replays a delete", c, rh, rb, "purchases:delete")
	})
}

// TestAReplayedBatchDeleteAsksTheDeleteName: a batch whose item is a delete keeps the delete name with its answer, and its replay is
// held to it: a token with read and no delete is the 403 that names it, one with the delete alone replays the kept answer (the item shows
// no record, so the read is never asked).
func TestAReplayedBatchDeleteAsksTheDeleteName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		_, _, b := f.call("admin|purchases:create", "POST", "/purchases", `{}`)
		ops := `{"operations":[{"resource":"purchases","op":"delete","id":"` + idOf(t, b) + `","if_match":1}]}`
		h := []string{"Idempotency-Key", "bd"}
		c, _, first := f.call("u|purchases:delete purchases:read", "POST", "/batch", ops, h...)
		if c != 200 {
			t.Fatalf("batch delete: %d %s", c, first)
		}
		c, rh, rb := f.call("u|purchases:read", "POST", "/batch", ops, h...)
		wantScope(t, "a read token replays a batch delete", c, rh, rb, "purchases:delete")
		for _, tok := range []string{"u|purchases:delete", "u|purchases:delete purchases:read"} {
			if c, rh, rb := f.call(tok, "POST", "/batch", ops, h...); c != 200 || rh.Get("Idempotent-Replayed") != "true" || rb != first {
				t.Errorf("%s: the replay of a batch delete: %d %s, want 200 replayed with the kept answer %s", tok, c, rb, first)
			}
		}
	})
}

// TestReplayIsNoWiderThanGet (Lean Replay.lean, law 3): a create with only its own scope commits, and its
// replay shows a record only to a token that may get it: with no read it keeps the status and the header and has an empty body, never a
// 403 that names read.
func TestReplayIsNoWiderThanGet(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Purchase{}})
		h := []string{"Idempotency-Key", "c1"}
		if c, _, b := f.call("u|purchases:create", "POST", "/purchases", `{}`, h...); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		c, rh, rb := f.call("u|purchases:create", "POST", "/purchases", `{}`, h...)
		if c != 201 || rh.Get("Idempotent-Replayed") != "true" || rb != "" || rh.Get("Location") != "" {
			t.Errorf("the replay of a create without read: %d %q %v, want 201 replayed with an empty body", c, rb, rh)
		}
		if c, rh, rb := f.call("u|purchases:create purchases:read", "POST", "/purchases", `{}`, h...); c != 201 || rh.Get("Idempotent-Replayed") != "true" || rb == "" {
			t.Errorf("the replay with read: %d %s", c, rb)
		}
	})
}

// personToken is scopeToken for a person: a Digest key is made active by its creator only when the creator is one.
func personToken(ctx context.Context, tok string) (Principal, error) {
	p, err := scopeToken(ctx, tok)
	p.Kind = KindPerson
	return p, err
}

// TestAToleratedActivateIsNoNeededName: a person's create of a key asks the activate too, and a token without it commits the key pending
// (the refusal is tolerated). The activate was never needed, so it is not kept as a name, and the replay is not a 403 that sends the
// client to write a second key.
func TestAToleratedActivateIsNoNeededName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		a, ts := mk(t, []Interface{StatusKey{}}, WithAuth(authRes, personToken, "https://idp.example.com"))
		f := &scoped{ts.URL, a}
		const tok = "u|status_keys:create status_keys:read"
		h := []string{"Idempotency-Key", "c1"}
		c, _, b := f.call(tok, "POST", "/status_keys", `{"name":"p"}`, h...)
		if c != 201 || !strings.Contains(b, `"pending"`) {
			t.Fatalf("create: %d %s, want 201 pending", c, b)
		}
		if c2, rh, rb := f.call(tok, "POST", "/status_keys", `{"name":"p"}`, h...); c2 != 201 || rh.Get("Idempotent-Replayed") != "true" || rb != b {
			t.Errorf("the replay of a pending create: %d %s %v, want 201 replayed", c2, rb, rh)
		}
	})
}

type ScopePerson struct {
	Schema
	text         *string
	extra        string
	descriptions map[string]string
}

func (ScopePerson) Fields() []Field {
	return []Field{String("name").MaxLen(80), File("photo").Accept("image/png").MaxSize(2048)}
}
func (ScopePerson) Plural() string { return "people" }
func (r ScopePerson) Scopes() []string {
	if r.extra == "" {
		return nil
	}
	return []string{r.extra}
}
func (r ScopePerson) ScopeDescriptions() map[string]string { return r.descriptions }
func (r ScopePerson) Actions() []Action {
	a := Act("approve").Input("name").Comment("The API documentation.")
	if r.text != nil {
		a = a.ScopeDescription(*r.text)
	}
	return []Action{a}
}

type ScopePartner struct {
	Schema
	extra string
}

func (ScopePartner) Fields() []Field    { return []Field{String("title").MaxLen(40)} }
func (s ScopePartner) Scopes() []string { return []string{s.extra} }

type WrongScopeMethod struct{ Schema }

func (WrongScopeMethod) Fields() []Field           { return []Field{String("name").MaxLen(40)} }
func (WrongScopeMethod) ScopeDescriptions() string { return "invoices" }

func TestScopeDescriptionsDoNotChangeTheCatalogue(t *testing.T) {
	t.Parallel()
	const extra = "billing:audit"
	text := strings.Repeat("á", 500)
	before := ScopePerson{extra: extra}
	after := ScopePerson{text: &text, extra: extra, descriptions: map[string]string{extra: "Audit <invoices>"}}
	catalogue := func(r ScopePerson) string {
		t.Helper()
		ops, err := Operations([]Interface{r})
		if err != nil {
			t.Fatal(err)
		}
		scopes, err := Scopes([]Interface{r})
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal([]any{ops, scopes})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if catalogue(before) != catalogue(after) {
		t.Fatal("display text changed operations or scopes")
	}
	rs, err := resources([]Interface{after})
	if err != nil {
		t.Fatal(err)
	}
	after.descriptions[extra] = "changed"
	defs, err := new(config).scopeDefinitions(rs)
	if err != nil || defs[extra].Description != "Audit <invoices>" || defs["people:approve"].Description != text || defs["people:read"].Operation != "get" || defs["people:open_photo"].Resource != "scope_person" || defs["people:list"].Plural != "people" {
		t.Fatalf("wrong scope definitions: %v, %v", defs[extra], err)
	}
}

func TestDescriptionsNeedOneOwnerAndLiteralText(t *testing.T) {
	t.Parallel()
	check := func(s []Interface, opts ...Option) string {
		t.Helper()
		_, e := Operations(s, opts...)
		_, other := Scopes(s, opts...)
		if e == nil || other == nil || e.Error() != other.Error() {
			t.Fatalf("inconsistent refusal: %v, %v", e, other)
		}
		return e.Error()
	}
	check([]Interface{WrongScopeMethod{}})
	for _, text := range []string{"", "  ", "\xff", "a\nb", "\x7f", strings.Repeat("á", 501)} {
		check([]Interface{ScopePerson{text: &text}})
		check([]Interface{ScopePerson{extra: "extra", descriptions: map[string]string{"extra": text}}})
	}
	for _, bad := range []string{"people:approve", "people:read", "EXTRA", "openid", "routes:send"} {
		check([]Interface{ScopePerson{extra: "extra", descriptions: map[string]string{bad: "words"}}})
	}
	text := "Approve a person"
	a, b := ScopePerson{text: &text}, ScopePartner{extra: "people:approve"}
	first := check([]Interface{a, b})
	if _, err := New([]Interface{a, b}); err == nil || err.Error() != first {
		t.Fatalf("startup: %v, want %s", err, first)
	}
	if !strings.Contains(first, "scope_partner.Scopes") || !strings.Contains(first, "scope_person.approve") || check([]Interface{b, a}) != first {
		t.Fatal(first)
	}
	_, plug := WithPlugin(Plugin{Name: "partners", Schemas: []Interface{b}})
	if _, err := Scopes([]Interface{a}, plug); err == nil || err.Error() != first {
		t.Fatalf("merged plugin: %v", err)
	}
	if _, err := Operations([]Interface{a}, plug); err != nil {
		t.Fatalf("implicit schema in Operations: %v", err)
	}
	if _, err := Operations([]Interface{a, b}, plug); err == nil {
		t.Error("explicitly combined schemas accepted")
	}
	shared := []Interface{ScopePerson{extra: "shared"}, ScopePartner{extra: "shared"}}
	rs, err := resources(shared)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := new(config).scopeDefinitions(rs)
	if _, ok := defs["shared"]; ok || err != nil {
		t.Errorf("shared code got a label: %v", err)
	}
	check([]Interface{ScopePerson{extra: "routes:send", descriptions: map[string]string{"routes:send": "Send a report"}}}, plugRoutes("mail", []Route{{Method: "POST", Path: "/send", ID: "send", Summary: "Send", Handler: http.NotFoundHandler()}}))
}
