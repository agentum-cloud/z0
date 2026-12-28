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
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- override_do ----

// Replay.override_do_is_inner: the Do an override makes as the request's own actor and Via is the row's own operation, so its writes
// ask no scope of the token; they are judged by their rows. A Do as any other actor or Via, Allowed, and a route that is no override stay checked.

// Carrier has the action dispatch, which the plugin "post" owns and serves by an override; Packet is the resource its Do creates. The
// dispatch takes the label as its Input, so a cited Do's body is prepared and checked against the request (Tx.cited).
type Carrier struct{ Schema }

func (Carrier) Fields() []Field   { return []Field{String("label").MaxLen(10).Default("")} }
func (Carrier) Actions() []Action { return []Action{Act("dispatch").Input("label")} }

type Packet struct{ Schema }

func (Packet) Fields() []Field { return []Field{String("label").MaxLen(10).Default("")} }

var dispatchOnly = []Need{{"carrier", "dispatch"}}

// odServe is the handler of the override and of a plain route: the mode (X-Mode) says which authority its Do acts as.
func odServe(h *Handler, ran *atomic.Int32, late chan<- error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran.Add(1)
		p, _ := PrincipalFrom(r.Context())
		mode := r.Header.Get("X-Mode")
		q := p
		var auth Authority
		switch mode {
		case "as":
			auth = As(p)
		case "other-actor":
			q.Actor = "bob"
			auth = As(q)
		case "other-via":
			q.Via = "agent"
			auth = As(q)
		case "allowed":
			odAnswer(w, r, Allowed(r.Context(), Request{Resource: "packet", Op: OpCreate, New: map[string]any{"label": "q"}}, p))
			return
		default: // "" and "detached": AsHandlerFor of the request's principal
			auth = AsHandlerFor(*h, p)
		}
		run := func(ctx context.Context) error {
			return Do(ctx, auth, func(tx Tx) error {
				_, err := tx.Create("packet", map[string]any{"label": "x"})
				return err
			})
		}
		if mode == "detached" { // a goroutine that runs its Do after the request is over: the handler answers 202 and returns, its context is cancelled
			ctx := context.WithoutCancel(r.Context())
			go func() {
				<-r.Context().Done()
				late <- run(ctx)
			}()
			w.WriteHeader(http.StatusAccepted)
			return
		}
		odAnswer(w, r, run(r.Context()))
	})
}

// odAnswer is 201 for nil, the 403 insufficient_scope the API gives for a scope lacking, 403 forbidden for the rows' refusal, else 500.
func odAnswer(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{}`)
	case WriteInsufficientScope(w, r, err):
	case errors.Is(err, ErrForbidden):
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"forbidden"}`)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// odWorld is an app whose override of the dispatch (and the plain route POST /ping) Do a create of a packet; packetRows are the rows of Packet.
func odWorld(t *testing.T, mk appMaker, packetRows string) (w *flowWorld, ran *atomic.Int32, late <-chan error) {
	t.Helper()
	ran = new(atomic.Int32)
	lateCh := make(chan error, 1) // the result of the Do of a "detached" call, which runs after the answer
	var h Handler
	serve := odServe(&h, ran, lateCh)
	h, opt := WithPlugin(Plugin{Name: "post", Handler: Handler{Only: dispatchOnly, Needs: dispatchOnly}, Routes: []Route{
		{Method: "POST", Path: "/carriers/{id}/dispatch", ID: "dispatch_carrier", Handler: serve},
		{Method: "POST", Path: "/ping", ID: "ping_packet", Handler: serve}, // a route that overrides no action
	}})
	// the tokens are checked as a login narrowed to its scopes is: the app has WithAuth, so its catalogue is the one a Principal is checked against
	verify := func(_ context.Context, tok string) (Principal, error) {
		scopes, ok := odTokens[tok]
		if !ok {
			return Principal{}, ErrInvalidToken
		}
		return Principal{Actor: "ann", Kind: KindPerson, Audience: []string{"http://127.0.0.1"}, Scopes: scopes}, nil
	}
	opts := append([]Option{WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), opt},
		seedTables(table{Carrier{}, "[" + allowRow + "]"}, table{Packet{}, packetRows})...)
	w = worldOf(t, mk, []Interface{Carrier{}, Packet{}}, opts...)
	return w, ran, lateCh
}

// odTokens are the bearer tokens of the tests and the scopes each holds.
var odTokens = map[string][]string{"dispatch": {"carriers:dispatch"}, "create": {"packets:create"}, "ping": {"routes:ping_packet"}}

// odCall is a POST of the bearer token tok, in the mode given.
func odCall(w *flowWorld, tok, path, mode string) (int, string) {
	w.t.Helper()
	code, _, b := hdo(w.t, "POST", w.base+path, "", "Authorization", "Bearer "+tok, "X-Mode", mode)
	return code, b
}

const odDispatch = "/carriers/00000000-0000-4000-8000-000000000001/dispatch"

// TestAnOverridesDoIsTheRowsOwnOperation: a login narrowed to the row's scope (and no other) creates the record of another resource through the
// override's Do, as AsHandlerFor and as As of the request's principal, and in a goroutine whose Do runs after the request is answered and cancelled (2xx and the row).
// The same Do as another actor, as the same actor with another Via, and a question (Allowed) stay held to the create's own scope; a token that
// lacks the row's scope is refused before the handler; a route that is no override is checked.
func TestAnOverridesDoIsTheRowsOwnOperation(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w, ran, late := odWorld(t, mk, "["+allowRow+"]")
		for _, c := range []struct {
			name, scopes, path, mode string // scopes is the bearer token, by odTokens
			code                     int
			scope                    string // the scope the 403 names ("" for none)
			rows, runs               int    // packets the request leaves, and the handler runs it makes
		}{
			{"AsHandlerFor of the principal", "dispatch", odDispatch, "", 201, "", 1, 1},
			{"As of the principal", "dispatch", odDispatch, "as", 201, "", 1, 1},
			{"a goroutine that runs its Do after the request is over", "dispatch", odDispatch, "detached", 202, "", 1, 1},
			{"another actor", "dispatch", odDispatch, "other-actor", 403, "packets:create", 0, 1},
			{"the same actor with another Via", "dispatch", odDispatch, "other-via", 403, "packets:create", 0, 1},
			{"Allowed of the principal", "dispatch", odDispatch, "allowed", 403, "packets:create", 0, 1},
			{"a token without the row's scope", "create", odDispatch, "", 403, "carriers:dispatch", 0, 0},
			{"a route that is no override", "ping", "/ping", "", 403, "packets:create", 0, 1},
		} {
			before, ranBefore := w.count("packets"), ran.Load()
			code, b := odCall(w, c.scopes, c.path, c.mode)
			if c.mode == "detached" { // the answer came first; the Do is judged after the request's context is cancelled
				select {
				case err := <-late:
					if err != nil {
						t.Errorf("%s: the Do failed: %v", c.name, err)
					}
				case <-time.After(pgtest.Patience):
					t.Fatalf("%s: the Do did not run", c.name)
				}
			}
			if got, scope := problemOf(b); code != c.code || scope != c.scope || (c.scope != "" && got != "insufficient_scope") {
				t.Errorf("%s: %d %s, want %d naming %q", c.name, code, b, c.code, c.scope)
			}
			if n := w.count("packets") - before; n != c.rows {
				t.Errorf("%s: %d packets made, want %d", c.name, n, c.rows)
			}
			if n := int(ran.Load() - ranBefore); n != c.runs {
				t.Errorf("%s: the handler ran %d times, want %d", c.name, n, c.runs)
			}
		}
	})
}

// TestAnOverridesDoIsStillJudgedByItsRows: the rows of the written resource refuse the create (a deny row): 403 forbidden and no row, as
// AsHandlerFor and as As.
func TestAnOverridesDoIsStillJudgedByItsRows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w, _, _ := odWorld(t, mk, denyAction("create"))
		for _, mode := range []string{"", "as"} {
			code, b := odCall(w, "dispatch", odDispatch, mode)
			if got, _ := problemOf(b); code != 403 || !strings.Contains(b, "forbidden") || got == "insufficient_scope" || w.count("packets") != 0 {
				t.Errorf("mode %q: %d %s with %d packets, want a 403 forbidden of the rows and none", mode, code, b, w.count("packets"))
			}
		}
	})
}

// ---- override_paths ----

// z0-laws OverridePaths: an override runs through one dispatch on REST, MCP's run and /batch, is offered on its row's scope alone,
// binds the Approval-Request it cites to its first write, and a bulk requeue is a /batch of retries. The tests below are the cases 1 to 9 of the law's header.

// ovModes is the mode of the handler of the dispatch of each carrier, by its id: what its Dos write (ovServe).
var ovModes sync.Map

// ovServe is the handler of the override dispatch_carrier. By the carrier's mode: "" a Do that dispatches the carrier then creates a packet
// labelled p; "abort" the same with a packet labelled no (which the packet rows refuse); "other" a first Do as another principal; "packet-first"
// a Do whose first write is the packet; "twice" a second Do that dispatches again; "patch" a second Do that patches the carrier. Its answer is
// 201, 409 approval_refused, the 403 of a scope or of the rows, else 500.
func ovServe(h *Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := PrincipalFrom(r.Context())
		id := r.PathValue("id")
		m, _ := ovModes.Load(model.CanonicalID(id))
		mode, _ := m.(string)
		auth := AsHandlerFor(*h, p)
		dispatch := func(tx Tx) error { _, err := tx.Action("carrier", id, "dispatch", map[string]any{}); return err }
		packet := func(label string) func(tx Tx) error {
			return func(tx Tx) error { _, err := tx.Create("packet", map[string]any{"label": label}); return err }
		}
		var steps [][]func(tx Tx) error // the Dos, each a list of writes
		switch mode {
		case "abort":
			steps = [][]func(tx Tx) error{{dispatch, packet("no")}}
		case "other":
			auth = AsHandlerFor(*h, Principal{Actor: "n-bob", Kind: KindPerson})
			steps = [][]func(tx Tx) error{{packet("p")}}
		case "packet-first":
			steps = [][]func(tx Tx) error{{packet("p"), dispatch}}
		case "twice":
			steps = [][]func(tx Tx) error{{dispatch}, {dispatch}}
		case "patch":
			steps = [][]func(tx Tx) error{{dispatch}, {func(tx Tx) error { _, err := tx.Patch("carrier", id, map[string]any{"label": "x"}); return err }}}
		default:
			steps = [][]func(tx Tx) error{{dispatch, packet("p")}}
		}
		for _, writes := range steps {
			err := Do(r.Context(), auth, func(tx Tx) error {
				for _, write := range writes {
					if err := write(tx); err != nil {
						return err
					}
				}
				return nil
			})
			switch {
			case err == nil:
				continue
			case errors.Is(err, model.ErrApprovalRefused) && errors.Is(err, ErrForbidden): // a refused citation matches both, as Tx.Action promises
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"status":409,"code":"approval_refused"}`)
			case WriteInsufficientScope(w, r, err):
			case errors.Is(err, ErrForbidden):
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"status":403,"code":"forbidden"}`)
			default:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{}`)
	})
}

// ovVerify is apVerify for the REST and the MCP audience, and ovTok's: n-ann, a person whose scopes are checked.
func ovVerify(ctx context.Context, tok string) (Principal, error) {
	if b, ok := strings.CutPrefix(tok, "s."); ok {
		scopes, err := base64.RawURLEncoding.DecodeString(b)
		if err != nil {
			return Principal{}, ErrInvalidToken
		}
		return Principal{Actor: "n-ann", Kind: KindPerson, Audience: bothAud, Scopes: strings.Fields(string(scopes)), CheckScopes: true}, nil
	}
	of, old := strings.CutPrefix(tok, "old.") // a sign-in of an hour ago, with a password
	p, err := apVerify(ctx, of)
	p.Audience = bothAud
	if old {
		p.Claims = map[string]any{"token_kind": "access", "amr": []string{"pwd"}, "auth_time": time.Now().Add(-time.Hour).Unix()}
	}
	return p, err
}

// ovTok is the token of n-ann holding the scopes (separated by spaces), checked.
func ovTok(scopes string) string { return "s." + base64.RawURLEncoding.EncodeToString([]byte(scopes)) }

// The tables of the override paths: four eyes on a dispatch (a request cited, with a vote of approve) and on an outbox retry; a patch of a
// carrier that cites no request; a packet labelled no.
const (
	patchCited    = `{"key":"patch-cited","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.approval_request","eq":null}]},"then":{"effect":"deny"}}`
	noPacketNo    = `{"key":"no-no","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"label","eq":"no"}]},"then":{"effect":"deny"}}`
	approveVotes  = `[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"}]}}}}]`
	ovCarrierPath = "/carriers/"
)

// fourEyes is the row that refuses the action unless the write cites a request with a vote of approve.
func fourEyes(action string) string {
	return `{"key":"four-eyes","when":{"all":[{"field":"$request.action","eq":"` + action + `"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`
}

// ovApp is an app of carriers, whose dispatch the plugin post serves (ovServe), packets, core's approval tables open and outbox_message, over a
// database the test writes. rows are extra rows of a resource's table (by name), beside the allow-all one; a table with extra rows counts the
// votes of the request cited (approveVotes).
func ovApp(t *testing.T, rows map[string]string) *obFix {
	t.Helper()
	return ovAppWith(t, nil, rows)
}

// ovAppWith is ovApp over a pool whose configuration tune changes.
func ovAppWith(t *testing.T, tune func(*pgxpool.Config), rows map[string]string) *obFix {
	t.Helper()
	return ovAppOf(t, tune, rows, false, ovServe)
}

// ovAppOf is ovAppWith whose dispatch is served by serve and marked AsksRows, or not.
func ovAppOf(t *testing.T, tune func(*pgxpool.Config), rows map[string]string, asks bool, serve func(*Handler) http.Handler) *obFix {
	t.Helper()
	var h Handler
	h, plug := WithPlugin(Plugin{Name: "post", Handler: Handler{Only: dispatchOnly}, Routes: []Route{
		{Method: "POST", Path: "/carriers/{id}/dispatch", ID: "dispatch_carrier", AsksRows: asks, Handler: serve(&h)},
	}})
	var tables []map[string]any
	for _, x := range append(openTables(), table{outboxMessage{}, ""}, table{Carrier{}, ""}, table{Packet{}, ""}) {
		r, _, _ := resourceOf(x.of)
		tb := tableOf("[" + allowRow + "]")
		if e := rows[r.Name]; e != "" {
			tb = tableOf("[" + allowRow + "," + e + "]")
			tb["inputs"] = json.RawMessage(approveVotes)
		}
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tb})
	}
	seed, _ := json.Marshal(tables)
	opts := []Option{WithAuth(authRes, ovVerify, "https://idp.example.com"), plug, FixtureTables(seed)}
	schemas := []Interface{Carrier{}, Packet{}}
	pool := pgStoreWith(t, tune, schemas, opts...)
	c := newConfig(append([]Option{pool}, opts...))
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	a, err := newApp(t.Context(), rs, os.Getenv, os.Stderr, c)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return &obFix{&apFix{t, a}, c.pool}
}

// carrier makes a carrier in mode (ovServe) and answers its id.
func (f *obFix) carrier(mode string) string {
	f.t.Helper()
	id := f.make(apAlice, "/carriers", `{}`)
	ovModes.Store(id, mode)
	return id
}

// version is the version of the carrier id, read raw.
func (f *obFix) version(id string) (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), `SELECT version FROM carriers WHERE id = $1::uuid`, id).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *obFix) packets() int { return f.rowsIn("packets") }

// rowsIn is the number of rows of the table of a resource.
func (f *obFix) rowsIn(table string) (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// dispatch is the route of the dispatch of the carrier id by tok, citing r ("" for none).
func (f *obFix) dispatch(tok, id, r string) (int, string) {
	if r == "" {
		return f.do(tok, "POST", ovCarrierPath+id+"/dispatch", "")
	}
	return f.do(tok, "POST", ovCarrierPath+id+"/dispatch", "", "Approval-Request", r)
}

// request is a request of tok to run op on the record id once, with no input, and answers its id.
func (f *obFix) request(tok, op, id string) string {
	f.t.Helper()
	return f.make(tok, "/approval_requests", `{"operation":"`+op+`","record_id":"`+id+`","input":{},"expires_at":"`+inAnHour()+`"}`)
}

// voted is request whose vote of approve Alice made.
func (f *obFix) voted(tok, op, id string) string {
	f.t.Helper()
	r := f.request(tok, op, id)
	if code, b := f.vote(apAlice, r); code != 201 {
		f.t.Fatalf("Alice's vote: %d %s", code, b)
	}
	return r
}

// mcp_as_rest: a login narrowed to the row's scope gets the dispatch on REST and through MCP (the control is offered on its
// scope alone: the module's Only refuses a client's own question of the row), alike; one without the row's scope is refused on REST, naming
// it, and MCP offers it no control. A batch item of the module's override is refused 400 for both (a module's override runs on its route
// and on MCP, not in /batch), alone or beside a plain item, and nothing of it runs.
func TestAnOverrideIsAlikeOnEveryPath(t *testing.T) {
	t.Parallel()
	f := ovApp(t, nil)
	ts := httptest.NewServer(f.a)
	after(t, ts.Close)
	with, without := ovTok("carriers:read carriers:dispatch"), ovTok("carriers:read packets:create")
	for _, c := range []struct {
		tok   string
		code  int
		scope string
	}{{with, 201, ""}, {without, 403, "carriers:dispatch"}} {
		id, before := f.carrier(""), f.packets()
		code, b := f.dispatch(c.tok, id, "")
		if got, scope := problemOf(b); code != c.code || scope != c.scope || c.scope != "" && got != "insufficient_scope" {
			t.Errorf("REST with %s: %d %s, want %d naming %q", c.tok, code, b, c.code, c.scope)
		}
		cs := mcpAs(t, ts.URL, c.tok)
		href := hrefOf(t, cs, "/carriers") + "/" + id
		opened, isErr := tool(t, cs, "open", map[string]any{"href": href})
		var rec struct {
			ETag     string
			Document struct {
				Controls map[string]any `json:"_controls"`
			}
		}
		if err := json.Unmarshal([]byte(opened), &rec); isErr || err != nil {
			t.Fatalf("open the carrier: %v %v %s", isErr, err, opened)
		}
		if _, offered := rec.Document.Controls["dispatch"]; offered != (c.code == 201) {
			t.Errorf("MCP with %s: the control dispatch offered %v", c.tok, offered)
		}
		text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "dispatch", "version": rec.ETag})
		if c.code == 201 && (isErr || !strings.Contains(text, `"status":201`)) || c.code != 201 && (!isErr || !strings.Contains(text, "not offered now")) {
			t.Errorf("MCP run with %s: %v %s", c.tok, isErr, text)
		}
		batch := `{"operations":[{"resource":"carriers","op":"dispatch","id":"` + id + `"}]}`
		code, b = f.do(c.tok, "POST", "/batch", batch)
		mustHave(t, "a batch with "+c.tok, code, b, 400, "invalid_batch", "served by a module")
		if n, runs := f.packets()-before, map[bool]int{true: 2, false: 0}[c.code == 201]; n != runs {
			t.Errorf("with %s: %d packets made on the three paths, want %d", c.tok, n, runs)
		}
	}
	id, before := f.carrier(""), f.packets()
	v := f.version(id)
	code, b := f.do(with, "POST", "/batch", `{"operations":[{"resource":"packets","op":"create","body":{"label":"q"}},{"resource":"carriers","op":"dispatch","id":"`+id+`"}]}`)
	mustHave(t, "the override after a plain item", code, b, 400, "invalid_batch", `"index":1`)
	if f.packets() != before || f.version(id) != v {
		t.Errorf("the refused batch left %d packets (want %d) and the carrier at version %d (want %d)", f.packets(), before, f.version(id), v)
	}
}

// askingServe is a handler that keeps the promise of AsksRows: it asks the rows the dispatch as the caller, in its Do, then makes it. It counts its
// calls, and answers its own refusal 418, so that a test tells it from core's.
func askingServe(calls *atomic.Int32) func(h *Handler) http.Handler {
	return func(h *Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			p, _ := PrincipalFrom(r.Context())
			var refused error
			err := Do(r.Context(), AsHandlerFor(*h, p), func(tx Tx) error {
				rec, _, err := tx.Get("carrier", r.PathValue("id"))
				if err != nil {
					return err
				}
				if refused = Allowed(tx.Context(), Request{Resource: "carrier", Op: OpPatch, Action: "dispatch", Old: rec, New: map[string]any{}}, p); refused != nil {
					return refused
				}
				_, err = tx.Action("carrier", r.PathValue("id"), "dispatch", map[string]any{})
				return err
			})
			switch {
			case refused != nil:
				w.WriteHeader(http.StatusTeapot)
			case err != nil:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			default:
				w.WriteHeader(http.StatusCreated)
			}
		})
	}
}

// OverridePaths, marked_as_rest and hidden_is_refused: the control of a marked route (AsksRows) is offered where the rows let the caller do the action,
// or would after a stronger login, and nowhere else; where it is absent the route answers core's refusal, with the row, before the handler is called,
// on REST and on MCP. The same rows and the same handler with no mark: offered by the scope, and it is the handler that refuses.
func TestAMarkedRouteIsOfferedAsTheRowsSay(t *testing.T) {
	t.Parallel()
	dispatch := func(when string) string {
		return `{"key":"why","when":{"all":[{"field":"$request.action","eq":"dispatch"},` + when + `]},"then":{"effect":"deny"}}`
	}
	notBob := dispatch(`{"field":"$actor.id","eq":"n-bob"},{"field":"$request.handler","ne":"post"}`) // what the handler writes for him would pass
	const old = `{"field":"$request.auth_age","gt":600}`
	const bobReadsNone = `,{"key":"unread","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$actor.id","eq":"n-bob"}]},"then":{"effect":"deny"}}`
	var calls [2]atomic.Int32
	apps := map[string][2]*obFix{}
	app := func(rows string, marked int) *obFix {
		pair := apps[rows]
		if pair[marked] == nil {
			pair[marked] = ovAppOf(t, nil, map[string]string{"carrier": rows}, marked == 1, askingServe(&calls[marked]))
			apps[rows] = pair
		}
		return pair[marked]
	}
	for _, c := range []struct {
		name, rows, tok   string
		offered, unmarked bool   // by the marked route, by the same one with no mark
		code              int    // of the marked route
		says              string // in its answer
		plain             int    // of the route with no mark
	}{
		{"a yes", notBob, "n-ann.person", true, true, 201, "", 201},
		{"a no", notBob, "n-bob.person", false, true, 403, `"row":"why"`, 418},
		{"her agent", notBob, "n-ann.agent.n-bot", true, true, 201, "", 201},
		{"a no that a new login lifts", dispatch(old), "old.n-ann.person", true, true, 401, "insufficient_user_authentication", 418},
		{"rows that cannot decide", dispatch(`{"field":"$request.amr","has":"mfa"}`), "n-ann.person", false, true, 403, "undetermined", 418},
		{"a token with no scope of it", notBob, ovTok("carriers:read"), false, false, 403, "insufficient_scope", 403},
		{"a token with the scope", notBob, ovTok("carriers:read carriers:dispatch"), true, true, 201, "", 201},
	} {
		for marked, want := range []struct {
			offered bool
			code    int
			says    string
		}{{c.unmarked, c.plain, ""}, {c.offered, c.code, c.says}} {
			what := fmt.Sprintf("%s, marked %v", c.name, marked == 1)
			f := app(c.rows, marked)
			id, before := f.carrier(""), calls[marked].Load()
			version := f.version(id)
			_, doc := f.do(c.tok, "GET", ovCarrierPath+id, "", "Accept", "application/vnd.z0+json")
			var got struct {
				Controls map[string]any `json:"_controls"`
			}
			if err := json.Unmarshal([]byte(doc), &got); err != nil {
				t.Fatal(err)
			}
			if _, offered := got.Controls["dispatch"]; offered != want.offered || calls[marked].Load() != before || f.version(id) != version {
				t.Errorf("%s: offered %v, want %v (the handler ran %d times, the carrier is at %d)", what, offered, want.offered, calls[marked].Load()-before, f.version(id))
			}
			code, b := f.dispatch(c.tok, id, "")
			mustHave(t, what, code, b, want.code, want.says)
			if ran := calls[marked].Load() - before; (ran == 1) != (code == 201 || code == 418) {
				t.Errorf("%s: the handler ran %d times for a %d", what, ran, code)
			}
			if written := f.version(id) != version; written != (code == 201) {
				t.Errorf("%s: written %v for a %d", what, written, code)
			}
		}
	}

	// MCP runs what the document offers and nothing else
	f := app(notBob, 1)
	ts := httptest.NewServer(f.a)
	after(t, ts.Close)
	for tok, want := range map[string]string{"n-ann.person": `"status":201`, "n-bob.person": "not offered now"} {
		id := f.carrier("")
		cs := mcpAs(t, ts.URL, tok)
		if text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/carriers") + "/" + id, "control": "dispatch", "version": fmt.Sprintf(`"%d.z0"`, f.version(id))}); !strings.Contains(text, want) {
			t.Errorf("MCP run as %s: %s, want %s", tok, text, want)
		}
	}

	// an id that is not there, one that is no id and a record he may neither dispatch nor read are answered alike; what he may do and not read is done
	g := app(notBob+bobReadsNone, 1)
	id, before := g.carrier(""), calls[1].Load()
	code, unread := g.dispatch("n-bob.person", id, "")
	mustHave(t, "a carrier he may not read", code, unread, 404, "not_found")
	for _, other := range []string{"00000000-0000-4000-8000-000000000404", "x"} {
		if code, b := g.dispatch("n-bob.person", other, ""); code != 404 || b != unread {
			t.Errorf("the id %s: %d %s, want the answer of the one he may not read: %s", other, code, b, unread)
		}
	}
	// so is one of which the rows cannot say whether he may read it (his token says no way of signing in)
	unsaid := app(notBob+`,{"key":"mfa-reads","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$request.amr","lacks":"mfa"}]},"then":{"effect":"deny"}}`, 1)
	if code, b := unsaid.dispatch("n-bob.person", unsaid.carrier(""), ""); code != 404 || b != unread {
		t.Errorf("a carrier the rows cannot say he may read: %d %s, want %s", code, b, unread)
	}
	if n := calls[1].Load(); n != before {
		t.Errorf("the handler ran %d times for a 404", n-before)
	}
	only := app(strings.TrimPrefix(bobReadsNone, ","), 1)
	code, b := only.dispatch("n-bob.person", only.carrier(""), "")
	mustHave(t, "a carrier he may dispatch and not read", code, b, 201)
}

// OverridePaths, override_used_once on a marked route: four eyes on the dispatch. With no request nothing is offered, and core refuses before the
// handler; the request with its vote is read as a get reads one, by the document, by core's question and by the handler's, and used by the write
// alone, once.
func TestAMarkedRouteReadsTheRequestItIsCited(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	f := ovAppOf(t, nil, map[string]string{"carrier": fourEyes("dispatch")}, true, askingServe(&calls))
	id := f.carrier("")
	offered := func(r string) bool {
		t.Helper()
		_, doc := f.do(apBob, "GET", ovCarrierPath+id, "", "Accept", "application/vnd.z0+json", "Approval-Request", r)
		return strings.Contains(doc, "/dispatch")
	}
	code, b := f.dispatch(apBob, id, "")
	mustHave(t, "with no request", code, b, 403, `"row":"four-eyes"`)
	r := f.request(apBob, "dispatch_carrier", id)
	if offered(r) {
		t.Error("offered before the vote")
	}
	code, b = f.dispatch(apBob, id, r)
	mustHave(t, "before the vote", code, b, 403, `"row":"four-eyes"`)
	if code, b := f.vote(apAlice, r); code != 201 {
		t.Fatalf("the vote: %d %s", code, b)
	}
	if !offered(r) || calls.Load() != 0 || f.status(r) != "open" {
		t.Errorf("after the vote: offered %v, the handler ran %d times, the request is %v", offered(r), calls.Load(), f.status(r))
	}
	other := f.carrier("")
	code, b = f.dispatch(apBob, other, r)
	mustHave(t, "the request on another carrier", code, b, 403, `"row":"four-eyes"`)
	code, b = f.dispatch(apBob, id, r)
	mustHave(t, "the run", code, b, 201)
	if f.status(r) != "used" || calls.Load() != 1 {
		t.Errorf("after the run the request is %v and the handler ran %d times", f.status(r), calls.Load())
	}
	code, b = f.dispatch(apBob, id, r)
	mustHave(t, "a second run", code, b, 403, `"row":"four-eyes"`)
	if calls.Load() != 1 {
		t.Errorf("the handler ran %d times", calls.Load())
	}
}

// batch_one_isolation: a module's override is refused in a batch, a dry run too, and runs nothing; a retry of an outbox row
// with any SERIALIZABLE item is refused 400 before anything runs; with an Idempotency-Key a batch of outbox actions is refused, as their route
// refuses one.
func TestABatchRefusesAModuleOverride(t *testing.T) {
	t.Parallel()
	f := ovApp(t, nil)
	id, before := f.carrier(""), f.packets()
	v := f.version(id)
	for _, body := range []string{
		`{"operations":[{"resource":"carriers","op":"dispatch","id":"` + id + `"},{"resource":"packets","op":"create","body":{"label":"q"}}]}`,
		`{"operations":[{"resource":"carriers","op":"dispatch","id":"` + id + `"}],"dry_run":true}`,
	} {
		code, b := f.do(apAlice, "POST", "/batch", body)
		mustHave(t, "a module's override in a batch", code, b, 400, "invalid_batch", "served by a module", `"index":0`)
	}
	if f.packets() != before || f.version(id) != v {
		t.Errorf("the refused batches left %d packets (want %d) and the carrier at version %d (want %d)", f.packets(), before, f.version(id), v)
	}
	dead := f.row("ghost", "dead")
	code, b := f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`"}]}`, "Idempotency-Key", "k1")
	mustHave(t, "outbox actions in a batch with an Idempotency-Key", code, b, 400, "invalid_header")
	carriers := f.rowsIn("carriers")
	code, b = f.do(apAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`"},{"resource":"carriers","op":"create","body":{}}]}`)
	mustHave(t, "a retry with a plain create", code, b, 400, "invalid_batch", "isolations")
	if s, _, _ := f.stateOf(dead); s != "dead" || f.rowsIn("carriers") != carriers {
		t.Errorf("the refused batch left the row %s", s)
	}
}

// The batch body of the OpenAPI document offers what a batch runs: no variant of a module's override (refused 400), and the outbox
// actions with if_match offered, never required (their route takes If-Match when it is sent).
func TestTheBatchBodyOffersNoModuleOverride(t *testing.T) {
	t.Parallel()
	f := ovApp(t, nil)
	code, b := f.do(apAlice, "GET", "/openapi.json", "")
	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	var batch map[string]struct {
		RequestBody struct {
			Content map[string]struct {
				Schema struct {
					Properties struct {
						Operations struct {
							Items struct {
								OneOf []struct {
									Properties map[string]struct {
										Const string `json:"const"`
									} `json:"properties"`
									Required []string `json:"required"`
								} `json:"oneOf"`
							} `json:"items"`
						} `json:"operations"`
					} `json:"properties"`
				} `json:"schema"`
			} `json:"content"`
		} `json:"requestBody"`
	}
	if err := json.Unmarshal([]byte(b), &doc); code != 200 || err != nil {
		t.Fatalf("the document: %d %v", code, err)
	}
	if err := json.Unmarshal(doc.Paths["/batch"], &batch); err != nil {
		t.Fatalf("the path /batch: %v", err)
	}
	seen := map[string]bool{}
	for _, v := range batch["post"].RequestBody.Content["application/json"].Schema.Properties.Operations.Items.OneOf {
		op := v.Properties["resource"].Const + "." + v.Properties["op"].Const
		seen[op] = true
		if op == "outbox_messages.retry" || op == "outbox_messages.discard" {
			if _, offered := v.Properties["if_match"]; !offered || slices.Contains(v.Required, "if_match") {
				t.Errorf("%s: if_match offered %v, required %v; want offered and not required", op, offered, v.Required)
			}
		}
	}
	if seen["carriers.dispatch"] || !seen["outbox_messages.retry"] || !seen["carriers.create"] {
		t.Errorf("the batch variants: %v; want no carriers.dispatch, and outbox_messages.retry and carriers.create", seen)
	}
}

// The batch node of /catalogue.json is made from the same overrides as the batch body of /openapi.json: the same variants, each
// with the same required members, so no module override is offered and the outbox actions do not require if_match.
func TestTheCatalogueBatchNodeIsTheDocumentsBatchBody(t *testing.T) {
	t.Parallel()
	f := ovApp(t, nil)
	type variants struct {
		OneOf []struct {
			Properties map[string]struct {
				Const string `json:"const"`
			} `json:"properties"`
			Required []string `json:"required"`
		} `json:"oneOf"`
	}
	type body struct {
		Properties struct {
			Operations struct {
				Items variants `json:"items"`
			} `json:"operations"`
		} `json:"properties"`
	}
	shape := func(b body) map[string][]string { // "resource.op" to its required members, sorted
		out := map[string][]string{}
		for _, v := range b.Properties.Operations.Items.OneOf {
			out[v.Properties["resource"].Const+"."+v.Properties["op"].Const] = slices.Sorted(slices.Values(v.Required))
		}
		return out
	}
	code, b := f.do(apAlice, "GET", "/openapi.json", "")
	var doc struct {
		Paths map[string]struct {
			Post struct {
				RequestBody struct {
					Content map[string]struct {
						Schema body `json:"schema"`
					} `json:"content"`
				} `json:"requestBody"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(b), &doc); code != 200 || err != nil {
		t.Fatalf("the document: %d %v", code, err)
	}
	want := shape(doc.Paths["/batch"].Post.RequestBody.Content["application/json"].Schema)
	code, b = f.do(apAlice, "GET", "/catalogue.json", "")
	var cat struct {
		Operations []struct {
			ID          string `json:"id"`
			InputSchema body   `json:"input_schema"`
		} `json:"operations"`
	}
	if err := json.Unmarshal([]byte(b), &cat); code != 200 || err != nil {
		t.Fatalf("the catalogue: %d %v", code, err)
	}
	var got map[string][]string
	for _, o := range cat.Operations {
		if o.ID == "batch" {
			got = shape(o.InputSchema)
		}
	}
	if len(want) == 0 || !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("the catalogue's batch node holds %v, the document's batch body %v", got, want)
	}
	if _, offered := got["carriers.dispatch"]; offered || slices.Contains(got["outbox_messages.retry"], "if_match") {
		t.Errorf("the catalogue's batch node offers a module override, or requires if_match of a retry: %v", got)
	}
}

// req_batch_*: a bulk requeue is a batch of retries, judged in one snapshot and run in one READ COMMITTED transaction, all or none.
func TestABulkRequeueIsABatchOfRetries(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, "["+allowRow+","+denyMail+"]")
	batch := func(ids ...string) string {
		var ops []string
		for _, id := range ids {
			ops = append(ops, `{"resource":"outbox_messages","op":"retry","id":"`+id+`"}`)
		}
		return `{"operations":[` + strings.Join(ops, ",") + `]}`
	}
	a, b, c := f.row("ghost", "dead"), f.row("ghost", "dead"), f.row("ghost", "dead")
	code, body := f.do(apAlice, "POST", "/batch", batch(a, b, c))
	mustHave(t, "three dead rows", code, body, 200, `"status":204`)
	for _, id := range []string{a, b, c} {
		if s, n, _ := f.stateOf(id); s != "pending" || n != 0 {
			t.Errorf("after the bulk requeue the row is %s with %d attempts, want pending with 0", s, n)
		}
	}
	for name, c := range map[string]struct {
		ids   func() []string
		code  int
		index string
		has   string
	}{
		"two dead and one pending": {func() []string {
			return []string{f.row("ghost", "dead"), f.row("ghost", "dead"), f.row("ghost", "pending")}
		}, 409, `"index":2`, "action_refused"},
		"the same row twice":  {func() []string { d := f.row("ghost", "dead"); return []string{d, d} }, 409, `"index":1`, "stale"},
		"a row the get hides": {func() []string { return []string{f.row("ghost", "dead"), f.row("mail", "dead")} }, 404, `"index":1`, "not_found"},
		"a dry run":           {func() []string { return []string{f.row("ghost", "dead")} }, 200, `"dry_run":true`, `"status":204`},
	} {
		ids := c.ids()
		was := make([]string, len(ids))
		for i, id := range ids {
			was[i] = f.snap(id)
		}
		body := batch(ids...)
		if name == "a dry run" {
			body = strings.TrimSuffix(body, "}") + `,"dry_run":true}`
		}
		code, b := f.do(apAlice, "POST", "/batch", body)
		mustHave(t, name, code, b, c.code, c.index, c.has)
		for i, id := range ids {
			if f.snap(id) != was[i] {
				t.Errorf("%s: the row %d changed: %s into %s", name, i, was[i], f.snap(id))
			}
		}
	}
	// item 3: each item asks for its own scope: a retry and a discard by a token that holds the retry's alone is 403 naming the discard's
	scoped := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: "n-alice", Kind: KindPerson, Audience: restAud, Scopes: []string{"outbox_messages:" + tok}, CheckScopes: true}, nil
	}
	g := obApp(t, scoped, allowAll())
	x, y := g.row("ghost", "dead"), g.row("ghost", "dead")
	code, body = g.do("retry", "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+x+`"},{"resource":"outbox_messages","op":"discard","id":"`+y+`"}]}`)
	mustHave(t, "a retry and a discard with the retry's scope", code, body, 403, "insufficient_scope", "outbox_messages:discard", `"index":1`)
	if s, _, _ := g.stateOf(x); s != "dead" {
		t.Errorf("the refused batch left the retried row %s", s)
	}
}

// Cases 6, 7 and 9 for an outbox move: the request on a dead row is stamped from a View with the row's revision and the requester's get;
// a cited retry binds it in a SERIALIZABLE transaction that reads no outbox row, then requeues; a request whose row was requeued and died
// again, and a batch whose second request is cancelled, are refused and leave every request and row as it was.
func TestACitedOutboxRetryBindsItsRevision(t *testing.T) {
	t.Parallel()
	f := ovApp(t, map[string]string{"outbox_message": fourEyes("retry") + "," + denyMail})
	open, err := f.db.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.Serializable}) // keeps the predicate locks of the others visible
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = open.Rollback(t.Context()) }()
	if _, err := open.Exec(t.Context(), `SELECT txid_current()`); err != nil {
		t.Fatal(err)
	}
	dead := f.row("ghost", "dead")
	r := f.voted(apAgentAlice, "retry_outbox_message", dead)
	var rev int64
	if err := f.db.QueryRow(t.Context(), `SELECT revision FROM z0_outbox WHERE message_id = $1::uuid`, dead).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	if got := f.get(apAlice, "/approval_requests/"+r)["record_version"]; got != float64(rev) {
		t.Errorf("the request is stamped at %v, want the row's revision %d", got, rev)
	}
	code, b := f.do(apAgentAlice, "POST", "/outbox_messages/"+dead+"/retry", "")
	mustHave(t, "an uncited retry under four eyes", code, b, 403)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+dead+"/retry", "", "Approval-Request", r)
	mustHave(t, "the cited retry", code, b, 204)
	if s, _, _ := f.stateOf(dead); s != "pending" || f.status(r) != "used" {
		t.Errorf("after the cited retry the row is %s and the request %v, want pending and used", s, f.status(r))
	}
	if n := f.siLocks(); n != 0 {
		t.Errorf("%d predicate locks on z0_outbox after the cited path", n)
	}
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+dead+"/retry", "", "Approval-Request", r)
	mustHave(t, "the same request again", code, b, 409, "approval_refused")

	// a request on a row the requester's get hides is answered as one on a row that is not there
	answers := map[string]string{}
	for name, id := range map[string]string{"a hidden row": f.row("mail", "dead"), "a missing row": model.NewID()} {
		code, b := f.do(apAgentAlice, "POST", "/approval_requests", `{"operation":"retry_outbox_message","record_id":"`+id+`","input":{},"expires_at":"`+inAnHour()+`"}`)
		mustHave(t, name, code, b, 422, `"code":"unknown_reference"`)
		answers[name] = b
	}
	if answers["a hidden row"] != answers["a missing row"] {
		t.Errorf("a hidden row is answered %s, a missing one %s: want one answer", answers["a hidden row"], answers["a missing row"])
	}

	// the row is requeued by someone else and dies again before the run: the approval is of a revision that is gone
	again := f.row("ghost", "dead")
	r2 := f.voted(apAgentAlice, "retry_outbox_message", again)
	for _, set := range []string{`status = 'pending', attempts = 0`, `status = 'dead', attempts = 3`} {
		if _, err := f.db.Exec(t.Context(), `UPDATE z0_outbox SET `+set+` WHERE message_id = $1::uuid`, again); err != nil {
			t.Fatal(err)
		}
	}
	was := f.snap(again)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+again+"/retry", "", "Approval-Request", r2)
	mustHave(t, "a request of a revision that is gone", code, b, 409, "approval_refused")
	if f.snap(again) != was || f.status(r2) != "open" {
		t.Errorf("the refused run changed the row or left the request %v", f.status(r2))
	}

	// the binding asks the action's question with the votes of the request: a request no one approved is refused, the row dead, the request
	// open
	bare := f.row("ghost", "dead")
	rb := f.request(apAgentAlice, "retry_outbox_message", bare)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+bare+"/retry", "", "Approval-Request", rb)
	mustHave(t, "a retry citing a request with no vote", code, b, 403)
	if s, _, _ := f.stateOf(bare); s != "dead" || f.status(rb) != "open" {
		t.Errorf("the refused run left the row %s and the request %v, want dead and open", s, f.status(rb))
	}

	// a request on an outbox row is made by a route, which reads the row first: a Do that makes one is refused, with no answer about the row
	err = Do(f.a.Context(t.Context()), As(Principal{Actor: "n-alice", Kind: KindPerson}), func(tx Tx) error {
		_, err := tx.Create("approval_request", map[string]any{"operation": "retry_outbox_message", "record_id": bare, "input": map[string]any{}, "expires_at": inAnHour()})
		return err
	})
	if err == nil || Code(err) == "unknown_reference" || !strings.Contains(err.Error(), "never in a Do") {
		t.Errorf("a Do that makes a request on an outbox row: %v", err)
	}

	// A dry run checks the citation and uses nothing: the request stays open, the row dead, and the real run then binds it
	dry := f.row("ghost", "dead")
	rd := f.voted(apAgentAlice, "retry_outbox_message", dry)
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dry+`","approval_request":"`+rd+`"}],"dry_run":true}`)
	mustHave(t, "a dry run of a cited retry", code, b, 200, `"dry_run":true`)
	if s, _, _ := f.stateOf(dry); s != "dead" || f.status(rd) != "open" {
		t.Errorf("the dry run left the row %s and the request %v, want dead and open", s, f.status(rd))
	}
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+dry+"/retry", "", "Approval-Request", rd)
	mustHave(t, "the run after the dry run", code, b, 204)

	// A cited item's If-Match is checked after the action's question, inside the binding's transaction: a request no one approved is
	// 403 whatever the If-Match; a voted one with another revision is 412 on the route and as a batch item, and the binding rolls back (the
	// request stays open, the row dead); the row's own revision runs
	unvoted := f.row("ghost", "dead")
	ru := f.request(apAgentAlice, "retry_outbox_message", unvoted)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+unvoted+"/retry", "", "Approval-Request", ru, "If-Match", `"99"`)
	mustHave(t, "a cited retry the votes do not allow, with a wrong If-Match", code, b, 403)
	stale := f.row("ghost", "dead")
	rs := f.voted(apAgentAlice, "retry_outbox_message", stale)
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+stale+"/retry", "", "Approval-Request", rs, "If-Match", `"99"`)
	mustHave(t, "a cited retry with a wrong If-Match", code, b, 412, "precondition_failed")
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+stale+`","approval_request":"`+rs+`","if_match":99}]}`)
	mustHave(t, "a cited batch retry with a wrong if_match", code, b, 412, "precondition_failed", `"index":0`)
	if s, _, _ := f.stateOf(stale); s != "dead" || f.status(rs) != "open" {
		t.Errorf("the refused 412 left the row %s and the request %v, want dead and open", s, f.status(rs))
	}
	var srev int64
	if err := f.db.QueryRow(t.Context(), `SELECT revision FROM z0_outbox WHERE message_id = $1::uuid`, stale).Scan(&srev); err != nil {
		t.Fatal(err)
	}
	code, b = f.do(apAgentAlice, "POST", "/outbox_messages/"+stale+"/retry", "", "Approval-Request", rs, "If-Match", fmt.Sprintf(`"%d.z0"`, srev))
	mustHave(t, "a cited retry with the row's revision", code, b, 204)

	// Case 9: a batch binds its citations in one transaction: the second cancelled refuses both, and changes no request and no row
	x, y := f.row("ghost", "dead"), f.row("ghost", "dead")
	rx, ry := f.voted(apAgentAlice, "retry_outbox_message", x), f.voted(apAgentAlice, "retry_outbox_message", y)
	if code, b := f.do(apAgentAlice, "POST", "/approval_requests/"+ry+"/cancel", "", "If-Match", `"1.z0"`); code != 200 {
		t.Fatalf("cancel: %d %s", code, b)
	}
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+x+`","approval_request":"`+rx+`"},{"resource":"outbox_messages","op":"retry","id":"`+y+`","approval_request":"`+ry+`"}]}`)
	mustHave(t, "a batch whose second request is cancelled", code, b, 409, "approval_refused", `"index":1`)
	if sx, _, _ := f.stateOf(x); sx != "dead" || f.status(rx) != "open" || f.status(ry) != "cancelled" {
		t.Errorf("the refused batch left the row %s and the requests %v and %v", sx, f.status(rx), f.status(ry))
	}
	ry2 := f.voted(apAgentAlice, "retry_outbox_message", y)
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+x+`","approval_request":"`+rx+`"},{"resource":"outbox_messages","op":"retry","id":"`+y+`","approval_request":"`+ry2+`"}]}`)
	mustHave(t, "a batch of two voted requests", code, b, 200)
	if sx, _, _ := f.stateOf(x); sx != "pending" || f.status(rx) != "used" || f.status(ry2) != "used" {
		t.Errorf("the batch left the row %s and the requests %v and %v", sx, f.status(rx), f.status(ry2))
	}
}

// The binding of a cited item that PostgreSQL could not serialize is run again; when that try cannot begin (the pool hands out no connection), the
// /batch answers the error as its own, never as the item's: no index. Nothing is bound and the row stays dead. The pool's error is one the API has
// an answer for: an unknown one is a bare 500, which names no item either way.
func TestABindingWhoseRetryCannotBeginNamesNoItem(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // it adds a trigger
	var armed atomic.Bool
	f := ovAppWith(t, func(c *pgxpool.Config) {
		c.PrepareConn = func(ctx context.Context, conn *pgx.Conn) (bool, error) {
			if !armed.Load() {
				return true, nil
			}
			var fired bool // the first try's trigger ran: a sequence is not rolled back
			if err := conn.QueryRow(ctx, `SELECT is_called FROM fired`).Scan(&fired); err != nil || fired {
				return true, errors.Join(err, fmt.Errorf("the pool hands out no connection: %w", model.ErrContention))
			}
			return true, nil
		}
	}, map[string]string{"outbox_message": fourEyes("retry")})
	dead := f.row("ghost", "dead")
	r := f.voted(apAgentAlice, "retry_outbox_message", dead)
	if _, err := f.db.Exec(t.Context(), `CREATE SEQUENCE fired;
		CREATE FUNCTION clash() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM nextval('fired'); RAISE EXCEPTION 'a clash' USING ERRCODE = '40001'; END$$;
		CREATE TRIGGER clash BEFORE UPDATE ON approval_requests FOR EACH ROW EXECUTE FUNCTION clash()`); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	code, b := f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"outbox_messages","op":"retry","id":"`+dead+`","approval_request":"`+r+`"}]}`)
	armed.Store(false)
	mustHave(t, "a binding whose retry cannot begin", code, b, 409, "contention")
	if strings.Contains(b, `"index"`) {
		t.Errorf("the batch answers the failed BEGIN as an item's: %s", b)
	}
	var fired bool
	if err := f.db.QueryRow(t.Context(), `SELECT is_called FROM fired`).Scan(&fired); err != nil || !fired {
		t.Fatalf("the binding never ran: %v %v", fired, err)
	}
	if s, _, _ := f.stateOf(dead); s != "dead" || f.status(r) != "open" {
		t.Errorf("the row is %s and the request %v, want dead and open", s, f.status(r))
	}
}

// Case 7 for a Do-based override (override_used_once, override_four_eyes): Alice's agent asks to dispatch, Alice approves, the agent's
// dispatch citing the request runs once on each path and uses it; an uncited one, a second one, an aborted Do, a first Do as another principal
// and a first write that is not the row's own are refused with the request left as it was.
func TestAnOverrideBindsItsCitation(t *testing.T) {
	t.Parallel()
	f := ovApp(t, map[string]string{"carrier": fourEyes("dispatch"), "packet": noPacketNo})
	ts := httptest.NewServer(f.a)
	after(t, ts.Close)
	id, before := f.carrier(""), f.packets()
	r := f.voted(apAgentAlice, "dispatch_carrier", id)
	code, b := f.dispatch(apAgentAlice, id, "")
	mustHave(t, "an uncited dispatch under four eyes", code, b, 403)
	code, b = f.dispatch(apAgentAlice, id, r)
	mustHave(t, "the cited dispatch", code, b, 201)
	if f.status(r) != "used" || f.packets() != before+1 {
		t.Errorf("the cited dispatch left the request %v and made %d packets", f.status(r), f.packets()-before)
	}
	code, b = f.dispatch(apAgentAlice, id, r)
	mustHave(t, "the same request again", code, b, 409, "approval_refused")
	if f.packets() != before+1 {
		t.Errorf("a second run made a packet")
	}

	for _, mode := range []string{"abort", "other", "packet-first"} {
		c, n := f.carrier(mode), f.packets()
		v := f.version(c)
		rc := f.voted(apAgentAlice, "dispatch_carrier", c)
		code, b := f.dispatch(apAgentAlice, c, rc)
		want := map[string]int{"abort": 403, "other": 409, "packet-first": 409}[mode]
		mustHave(t, "the mode "+mode, code, b, want)
		if f.status(rc) != "open" || f.packets() != n || f.version(c) != v {
			t.Errorf("%s: the request %v, %d packets made, the carrier at %d (was %d): want it open and nothing written", mode, f.status(rc), f.packets()-n, f.version(c), v)
		}
	}

	// two concurrent runs of one request: one effect
	c := f.carrier("")
	rc, n := f.voted(apAgentAlice, "dispatch_carrier", c), f.packets()
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = f.dispatch(apAgentAlice, c, rc)
		}()
	}
	wg.Wait()
	if codes[0]+codes[1] != 201+409 || f.packets() != n+1 {
		t.Errorf("two concurrent runs: %v and %d packets, want one 201, one 409 and one packet", codes, f.packets()-n)
	}

	// the same through MCP; a batch item is refused and leaves the request open
	cs := mcpAs(t, ts.URL, apAgentAlice)
	cm := f.carrier("")
	rm := f.voted(apAgentAlice, "dispatch_carrier", cm)
	href := hrefOf(t, cs, "/carriers") + "/" + cm
	opened, isErr := tool(t, cs, "open", map[string]any{"href": href})
	var rec struct{ ETag string }
	if err := json.Unmarshal([]byte(opened), &rec); isErr || err != nil {
		t.Fatalf("open: %v %v %s", isErr, err, opened)
	}
	text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "dispatch", "version": rec.ETag, "approval_request": rm})
	if isErr || !strings.Contains(text, `"status":201`) || f.status(rm) != "used" {
		t.Errorf("MCP's cited run: %v %s, the request %v", isErr, text, f.status(rm))
	}
	cb := f.carrier("")
	rb := f.voted(apAgentAlice, "dispatch_carrier", cb)
	code, b = f.do(apAgentAlice, "POST", "/batch", `{"operations":[{"resource":"carriers","op":"dispatch","id":"`+cb+`","approval_request":"`+rb+`"}]}`)
	mustHave(t, "the cited batch item", code, b, 400, "invalid_batch")
	if f.status(rb) != "open" {
		t.Errorf("the refused batch item left the request %v", f.status(rb))
	}
}

// The create of an approval_request on an outbox row reads the row before its transaction opens, so four times as many creates at once
// as the pool has connections are all answered: none holds a connection while it waits for a second (the deadline is only the bound of a
// failure, never reached when the code is right).
func TestRequestsOnAnOutboxRowNeverWaitOnASecondConnection(t *testing.T) {
	t.Parallel()
	f := obApp(t, apVerify, allowAll())
	dead := f.row("ghost", "dead")
	body := `{"operation":"retry_outbox_message","record_id":"` + dead + `","input":{},"expires_at":"` + inAnHour() + `"}`
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	codes := make([]int, 4*testdb.MaxConns)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			req := httptest.NewRequestWithContext(ctx, "POST", "/approval_requests", strings.NewReader(body))
			req.Host = "localhost"
			req.Header.Set("Authorization", "Bearer "+apAgentAlice)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			f.a.ServeHTTP(w, req)
			codes[i] = w.Code
		})
	}
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusCreated {
			t.Errorf("create %d of %d at once: %d, want 201 (all: %v)", i, len(codes), c, codes)
			break
		}
	}
}

// Case 8 (binds_row_write_only): the citation binds the row's own write, once: a later Do that dispatches again, and one that patches the
// carrier under a row that asks for a request, are refused; the first write stays, and the request is used once.
func TestACitationBindsOneWrite(t *testing.T) {
	t.Parallel()
	f := ovApp(t, map[string]string{"carrier": fourEyes("dispatch") + "," + patchCited})
	for _, mode := range []string{"twice", "patch"} {
		c := f.carrier(mode)
		v := f.version(c)
		r := f.voted(apAgentAlice, "dispatch_carrier", c)
		code, b := f.dispatch(apAgentAlice, c, r)
		mustHave(t, "the mode "+mode, code, b, 403)
		if f.status(r) != "used" || f.version(c) != v+1 {
			t.Errorf("%s: the request %v and the carrier at version %d, want used and %d (the first write only)", mode, f.status(r), f.version(c), v+1)
		}
	}
}

// ---- route ----

// A Mailbag has the action seal, which a plugin that owns it through Only may serve by a Route (an override).
type Mailbag struct{ Schema }

func (Mailbag) Fields() []Field   { return []Field{String("label").MaxLen(20).Default("")} }
func (Mailbag) Actions() []Action { return []Action{Act("seal")} }

func init() { rowsOf[reflect.TypeOf(Mailbag{})] = "[" + allowRow + "]" }

// A Pinged declares the scope routes:ping, which is the scope of a route behind the token whose ID is ping (rg3a2-3).
type Pinged struct{ Schema }

func (Pinged) Fields() []Field  { return []Field{String("label").MaxLen(20).Default("")} }
func (Pinged) Scopes() []string { return []string{"routes:ping"} }

var sealOnly = []Need{{"mailbag", "seal"}}

// routedPlugin is the plugin "post", which owns the action seal of a mailbag, with the routes rs.
func routedPlugin(rs ...Route) Option {
	_, o := WithPlugin(Plugin{Name: "post", Handler: Handler{Only: sealOnly, Needs: sealOnly}, Routes: rs})
	return o
}

func text(s string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, s+" "+r.Method+" "+r.URL.Path) })
}

// checkOf is the start check of the options over the mailbags, with no store: the error New would refuse with.
func checkOf(opts ...Option) error {
	rs, err := resources([]Interface{Mailbag{}, Key{}, Pinged{}})
	if err != nil {
		return err
	}
	return newConfig(opts).check(rs)
}

func TestMountedRoutesAreTheDeclarations(t *testing.T) {
	t.Parallel()
	var sealed atomic.Int32
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "good": // the scopes of the route echo and of the override seal: a route behind the token needs its own
			p.Scopes = []string{"routes:echo", "mailbags:seal"}
			return p, nil
		case "noscope":
			p.CheckScopes, p.Scopes = true, []string{"mailbags:list"}
			return p, nil
		}
		return Principal{}, ErrInvalidToken
	}
	routes := []Route{
		{Method: "GET", Path: "/hello", ID: "hello", Summary: "say hello", Public: true, Handler: text("hello")},
		{Method: "GET", Path: "/assets/{file...}", ID: "get_asset", Summary: "an asset", Public: true, Handler: text("asset")},
		{Method: "POST", Path: "/echo", ID: "echo", Summary: "echo", Body: Body{String("word").MaxLen(5)}, Answer: Body{String("word")}, Handler: text("echo")},
		{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Summary: "seal it by the post", Status: 200, Answer: Body{Int("sealed")},
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { sealed.Add(1); _, _ = io.WriteString(w, `{"sealed":1}`) })},
	}
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), routedPlugin(routes...))
	good := []string{"Authorization", "Bearer good"}
	for _, c := range []struct {
		method, path string
		code         int
		h            []string
		want         string
	}{
		{"GET", "/hello", 200, nil, "hello GET /hello"},
		{"HEAD", "/hello", 200, nil, ""},
		{"POST", "/hello", 405, nil, ""},
		{"GET", "/assets/app.js", 200, nil, "asset GET /assets/app.js"},
		{"GET", "/assets/a/b.js", 200, nil, "asset GET /assets/a/b.js"},
		{"GET", "/assets/", 401, nil, ""},
		{"GET", "/assets/a//b", 401, nil, ""},
		{"GET", "/assets", 401, nil, ""},
		{"POST", "/echo", 401, nil, ""},
		{"POST", "/echo", 200, good, "echo POST /echo"},
		{"GET", "/echo", 405, good, ""},
		{"POST", "/mailbags/p1/seal", 401, nil, ""},
		{"POST", "/mailbags/p1/seal", 403, []string{"Authorization", "Bearer noscope"}, ""},
		{"POST", "/mailbags/p1/seal", 400, append([]string{"Idempotency-Key", "k1"}, good...), ""},
		{"POST", "/mailbags/p1/seal", 200, good, `{"sealed":1}`},
	} {
		code, body := send(t, c.method, ts.URL+c.path, "", "", c.h...)
		if code != c.code || (c.want != "" && body != c.want) {
			t.Errorf("%s %s: %d %q, want %d %q", c.method, c.path, code, body, c.code, c.want)
		}
	}
	if sealed.Load() != 1 {
		t.Errorf("the override handler ran %d times, want once (the 403 and the 400 never reach it)", sealed.Load())
	}
	// the OpenAPI document states every route, under its ID, and the override in place of the action's operation
	code, doc := send(t, "GET", ts.URL+"/openapi.json", "", "", good...)
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(doc), &spec); code != 200 || err != nil {
		t.Fatalf("openapi: %d %v", code, err)
	}
	for _, r := range routes {
		p := strings.Replace(r.Path, "...}", "}", 1)
		var op struct {
			OperationID string `json:"operationId"`
			Summary     string `json:"summary"`
			Security    []any  `json:"security"`
		}
		raw, ok := spec.Paths[p][strings.ToLower(r.Method)]
		if err := json.Unmarshal(raw, &op); !ok || err != nil || op.OperationID != r.ID || op.Summary != r.Summary {
			t.Errorf("%s %s: the document has %+v, want ID %q and summary %q", r.Method, p, op, r.ID, r.Summary)
		}
		if r.Public && len(op.Security) != 0 || r.ID == "echo" && len(op.Security) != 1 {
			t.Errorf("%s: security %v", r.ID, op.Security)
		}
	}
}

// The OpenAPI operation of a route has the body it takes, JSON or a form, the answer it gives and the status, 200 when none is declared; the 405 of
// another method says which there are.
func TestTheDocumentSaysWhatARouteTakesAndAnswers(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Mailbag{}}, asTestActor, routedPlugin(
		Route{Method: "POST", Path: "/stamp", ID: "stamp", Body: Body{String("word").MaxLen(5)}, Answer: Body{Int("count")}, Status: 201, Handler: text("stamp")},
		Route{Method: "POST", Path: "/drop", ID: "drop", Public: true, Form: true, Body: Body{String("slot").MaxLen(5)}, Handler: text("drop")},
		Route{Method: "GET", Path: "/drop", ID: "read_drop", Public: true, Handler: text("drop")},
	))
	code, _, body := hdo(t, "GET", ts.URL+"/openapi.json", "")
	type media map[string]struct {
		Schema struct{ Properties map[string]struct{ Type any } }
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil || code != 200 {
		t.Fatalf("openapi: %d %v", code, err)
	}
	var stamp, drop struct {
		OperationID string
		RequestBody struct{ Content media }
		Responses   map[string]struct{ Content media }
	}
	if err := errors.Join(json.Unmarshal(doc.Paths["/stamp"]["post"], &stamp), json.Unmarshal(doc.Paths["/drop"]["post"], &drop)); err != nil {
		t.Fatal(err)
	}
	if stamp.OperationID != "stamp" || stamp.RequestBody.Content["application/json"].Schema.Properties["word"].Type != "string" || stamp.Responses["201"].Content["application/json"].Schema.Properties["count"].Type != "integer" {
		t.Errorf("the operation of a route with a body and an answer: %+v", stamp)
	}
	if _, ok := drop.Responses["200"]; !ok || drop.RequestBody.Content["application/x-www-form-urlencoded"].Schema.Properties["slot"].Type != "string" || len(drop.RequestBody.Content) != 1 {
		t.Errorf("the operation of a form: %+v", drop)
	}
	if code, h, _ := hdo(t, "DELETE", ts.URL+"/drop", ""); code != 405 || h.Get("Allow") != "GET, POST, HEAD" {
		t.Errorf("another method: %d, Allow %q", code, h.Get("Allow"))
	}
}

// What a client may do with the route of an action is said once, by its Route: the control and the catalogue have its body and say that it takes no
// Idempotency-Key, as the route and its OpenAPI operation do; an action of core's own keeps its key.
func TestTheControlOfARouteIsWhatTheRouteSays(t *testing.T) {
	t.Parallel()
	seal := Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Status: 204, Body: Body{String("colour").MaxLen(5), Int("tries").Min(1).Max(9).Default(1)},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })}
	open := func(r Route) (control map[string]any, row Operation) {
		t.Helper()
		_, ts := postgresApp(t, []Interface{Mailbag{}}, asTestActor, routedPlugin(r))
		code, made := send(t, "POST", ts.URL+"/mailbags", `{"label":"a"}`, "")
		var rec struct {
			ID string
		}
		if err := json.Unmarshal([]byte(made), &rec); code != 201 || err != nil {
			t.Fatalf("a mailbag: %d %s", code, made)
		}
		var doc struct {
			Controls map[string]map[string]any `json:"_controls"`
		}
		code, got := send(t, "GET", ts.URL+"/mailbags/"+rec.ID, "", "", "Accept", "application/vnd.z0+json")
		if err := json.Unmarshal([]byte(got), &doc); code != 200 || err != nil {
			t.Fatalf("the document: %d %s", code, got)
		}
		if patch := doc.Controls["patch"]; patch == nil || patch["idempotent"] != nil {
			t.Errorf("the control of a patch, which takes a key: %v", patch)
		}
		var list struct{ Operations []Operation }
		code, got = send(t, "GET", ts.URL+"/catalogue.json?resource=mailbag", "", "")
		if err := json.Unmarshal([]byte(got), &list); code != 200 || err != nil {
			t.Fatalf("the catalogue: %d %s", code, got)
		}
		if patch := mustOp(t, list.Operations, "patch_mailbag"); !patch.Idempotent {
			t.Error("the catalogue says that a patch takes no key")
		}
		return doc.Controls["seal"], mustOp(t, list.Operations, "seal_mailbag")
	}
	control, row := open(seal)
	b, _ := json.Marshal(control["fields"])
	const fields = `[{"maxLength":5,"name":"colour","required":true,"type":"string"},{"default":1,"maximum":9,"minimum":1,"name":"tries","type":"int"}]`
	if control["idempotent"] != false || control["type"] != "application/json" || string(b) != fields {
		t.Errorf("the control of the route is %v with the fields %s, want idempotent false, its body and %s", control, b, fields)
	}
	if row.Idempotent || slices.Contains(row.Errors, "key_reused") || len(row.Fields) != 2 || row.Fields[0].Name != "colour" || !slices.Equal(row.Input, []string{"colour", "tries"}) ||
		!strings.Contains(string(row.InputSchema), `"tries"`) {
		t.Errorf("the row of the route in the catalogue is %+v", row)
	}
	seal.Body = nil
	if control, row = open(seal); control["idempotent"] != false || control["type"] != nil || control["fields"] != nil || row.InputSchema != nil {
		t.Errorf("a route that reads nothing: the control %v and the row %+v", control, row)
	}
	// a step of a page is a row of the catalogue and no control
	seal.NoControl = true
	if control, row = open(seal); control != nil || row.Idempotent || row.Scope != "mailbags:seal" {
		t.Errorf("a route that is no control: the control %v and the row %+v", control, row)
	}
}

// No flow calls the route of an action: a step that lost its answer is sent again under its key, and the route takes none. The save says so.
func TestAFlowCallsNoRouteOfAnAction(t *testing.T) {
	t.Parallel()
	seal := Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Status: 204, Handler: text("sealed")}
	_, ts := postgresApp(t, []Interface{Mailbag{}}, asTestActor, routedPlugin(seal), withOpenFlowRules("flow", "flow_version"))
	code, made := send(t, "POST", ts.URL+"/flows", `{"name":"seals"}`, "")
	var flow struct{ ID string }
	if err := json.Unmarshal([]byte(made), &flow); code != 201 || err != nil {
		t.Fatalf("a flow: %d %s", code, made)
	}
	def := func(op string) string {
		return `{"flow_id":"` + flow.ID + `","definition":{"trigger":{"type":"mailbag.create"},"steps":[{"stepId":"a","operationId":"` + op + `","parameters":{"id":"$input.id"}}]}}`
	}
	if code, b := send(t, "POST", ts.URL+"/flow_versions", def("seal_mailbag"), ""); code != 400 && code != 422 || !strings.Contains(b, "takes an Idempotency-Key") {
		t.Errorf("a step on the route: %d %s, want it refused", code, b)
	}
	if code, b := send(t, "POST", ts.URL+"/flow_versions", def("get_mailbag"), ""); code != 201 {
		t.Errorf("the control, a step on an operation of core's: %d %s", code, b)
	}
}

// A Body of no fields takes no body at all, whatever its framing, and an empty object, as an action of core's with no Input does; it holds a body that
// has a member, or is no object, to its fields.
func TestABodyOfNoFieldsTakesNoBody(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body   string
		length int64
		kind   string
		code   int // 0: read
	}{
		"none":                 {"", 0, "", 0},
		"an empty chunked one": {"", -1, "", 0},
		"an empty object":      {"{}", 2, "application/json", 0},
		"a member":             {`{"x":1}`, -1, "application/json", 400},
		"a list":               {`[]`, 2, "application/json", 400},
		"a text":               {"x", -1, "text/plain", 415},
	} {
		r := httptest.NewRequest("POST", "/", io.NopCloser(strings.NewReader(c.body)))
		r.ContentLength = c.length
		r.Header.Set("Content-Type", c.kind)
		w := httptest.NewRecorder()
		if rec, ok := (Body{}).Read(w, r); ok != (c.code == 0) || !ok && w.Code != c.code || ok && len(rec) != 0 {
			t.Errorf("%s: read %v %v, answered %d, want %d", name, ok, rec, w.Code, c.code)
		}
	}
}

// CrossOrigin is the operation's, method and path: a GET marked CrossOrigin opens the GET of its path, never the POST of the same path
// (a cross-origin POST is a 403, and the preflight of a POST is a 405), and the preflight of the GET is core's (204), never the handler's.
func TestCrossOriginIsKeyedByMethodAndPath(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(
		Route{Method: "GET", Path: "/open", ID: "open_get", Public: true, CrossOrigin: true, Handler: text("get")},
		Route{Method: "POST", Path: "/open", ID: "open_post", Public: true, Handler: text("post")},
	))
	site := []string{"Origin", "https://evil.example.com", "Sec-Fetch-Site", "cross-site"}
	preflight := func(method string) []string {
		return append([]string{"Access-Control-Request-Method", method}, site...)
	}
	for _, c := range []struct {
		method string
		h      []string
		code   int
		want   string
	}{
		{"GET", site, 200, "get GET /open"},
		{"POST", site, 403, ""},
		{"POST", nil, 200, "post POST /open"},
		{"OPTIONS", preflight("GET"), 204, ""},
		{"OPTIONS", preflight("POST"), 405, ""},
	} {
		code, body := send(t, c.method, ts.URL+"/open", "", "", c.h...)
		if code != c.code || (c.want != "" && body != c.want) {
			t.Errorf("%s /open %v: %d %q, want %d %q", c.method, c.h, code, body, c.code, c.want)
		}
	}
}

func TestStartRefusesABadRoute(t *testing.T) {
	t.Parallel()
	ok := text("x")
	pub := func(id, p string) Route { return Route{Method: "GET", Path: p, ID: id, Public: true, Handler: ok} }
	cases := map[string]struct {
		routes []Route
		want   string
	}{
		"empty ID":               {[]Route{pub("", "/a")}, "the ID must be a lower case word"},
		"ill-formed ID":          {[]Route{pub("Bad-ID", "/a")}, "the ID must be a lower case word"},
		"ID twice":               {[]Route{pub("a", "/a"), pub("a", "/b")}, `route ID "a" is given twice`},
		"path twice":             {[]Route{pub("a", "/a"), pub("b", "/a")}, "route GET /a is given twice"},
		"core path":              {[]Route{pub("a", "/healthz")}, "not one a module may take"},
		"resource path":          {[]Route{pub("a", "/mailbags/x")}, "not one a module may take"},
		"brace":                  {[]Route{pub("a", "/a/{id}")}, "only an override of an action and a public GET tail"},
		"tail not GET":           {[]Route{{Method: "POST", Path: "/a/{f...}", ID: "a", Public: true, Handler: ok}}, "a public GET route"},
		"tail not public":        {[]Route{{Method: "GET", Path: "/a/{f...}", ID: "a", Handler: ok}}, "a public GET route"},
		"nil handler":            {[]Route{{Method: "GET", Path: "/a", ID: "a", Public: true}}, "the Handler is nil"},
		"bad method":             {[]Route{{Method: "TRACE", Path: "/a", ID: "a", Public: true, Handler: ok}}, "the Method must be"},
		"unknown Calls":          {[]Route{{Method: "POST", Path: "/a", ID: "a", Public: true, Handler: ok, Calls: []string{"nope"}}}, `Calls names "nope"`},
		"bearer Calls":           {[]Route{{Method: "GET", Path: "/a", ID: "a", Handler: ok, Calls: []string{"seal_mailbag"}}}, "overrides no action"},
		"authorization":          {[]Route{{Method: "POST", Path: "/a", ID: "a", Authorization: true, Handler: ok}}, "Authorization needs Public"},
		"cross site and origin":  {[]Route{{Method: "POST", Path: "/a", ID: "a", Public: true, CrossSite: true, CrossOrigin: true, Handler: ok}}, "CrossSite and CrossOrigin are two ways"},
		"override cross site":    {[]Route{{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", CrossSite: true, Handler: ok}}, "an override is behind the token"},
		"bad body":               {[]Route{{Method: "POST", Path: "/a", ID: "a", Handler: ok, Body: Body{JSON("x")}}}, "a value of a bounded type"},
		"bad answer":             {[]Route{{Method: "POST", Path: "/a", ID: "a", Handler: ok, Answer: Body{String("x"), String("x")}}}, "Answer:"},
		"ID of batch":            {[]Route{pub("batch", "/a")}, "is another operation's"},
		"a mark on no action":    {[]Route{{Method: "POST", Path: "/a", ID: "a", Public: true, AsksRows: true, Handler: ok}}, "AsksRows is for the route of an action"},
		"a mark with no control": {[]Route{{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", AsksRows: true, NoControl: true, Handler: ok}}, "AsksRows is for a route with a control and no Body"},
		"a mark with a body":     {[]Route{{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", AsksRows: true, Body: Body{String("x")}, Handler: ok}}, "AsksRows is for a route with a control and no Body"},
		"override ID wrong path": {[]Route{{Method: "POST", Path: "/mailbags/{id}/shut", ID: "seal_mailbag", Handler: ok}}, "an override has the method and the path of its row"},
		"override wrong method":  {[]Route{{Method: "PUT", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: ok}}, "an override has the method and the path of its row"},
		"override public":        {[]Route{{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Public: true, Handler: ok}}, "an override is behind the token"},
		"override form":          {[]Route{{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Form: true, Body: Body{String("x")}, Handler: ok}}, "it is no Form"},
		"no control of a page":   {[]Route{{Method: "POST", Path: "/a", ID: "a", Public: true, NoControl: true, Handler: ok}}, "NoControl is for the route of an action"},
		"digest move":            {[]Route{{Method: "POST", Path: "/keys/activate", ID: "activate_key", Handler: ok}}, "an override has the method and the path of its row"},
		"tail prefix brace":      {[]Route{pub("a", "/a/{b}/{c...}")}, "only an override of an action and a public GET tail"},
		"public and bearer":      {[]Route{{Method: "POST", Path: "/mix", ID: "mix_post", Public: true, Handler: ok}, {Method: "GET", Path: "/mix", ID: "mix_get", Handler: ok}}, "public or behind the token, never both"},
		"bearer under a tail":    {[]Route{pub("t", "/t/{f...}"), {Method: "GET", Path: "/t/in", ID: "t_in", Handler: ok}}, "public or behind the token, never both"},
		"scope of a resource":    {[]Route{{Method: "GET", Path: "/p", ID: "ping", Handler: ok}}, `the scope "routes:ping" is also the scope of an operation of a resource`},
		"nested tails":           {[]Route{pub("a", "/a/{f...}"), pub("b", "/a/b/{g...}")}, "a path has one owner"},
		"tails of one prefix":    {[]Route{pub("a", "/a/{f...}"), pub("b", "/a/{g...}")}, "a path has one owner"},
	}
	for name, c := range cases {
		err := checkOf(routedPlugin(c.routes...))
		if err == nil || !strings.Contains(err.Error(), c.want) || exitCode(err) != 2 {
			t.Errorf("%s: %v (exit %d), want a setup error with %q", name, err, exitCode(err), c.want)
		}
	}
	// an override of an action the plugin does not own through Only
	_, other := WithPlugin(Plugin{Name: "other", Routes: []Route{{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: ok}}})
	if err := checkOf(other); err == nil || !strings.Contains(err.Error(), "not in the Only of the plugin's Handler") {
		t.Errorf("an override without Only: %v", err)
	}
	// a route that serves the action's row rightly is no fault
	if err := checkOf(routedPlugin(Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: ok})); err != nil {
		t.Errorf("a right override: %v", err)
	}
}

// MCP offers a visitor (no token) no control for the action an override serves (rg3a-10): its run is refused, and the handler does not run.
// A token that holds the action's scope runs it through MCP: TestAnOverrideIsAlikeOnEveryPath.
func TestMCPOffersAVisitorNoOverriddenAction(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran.Add(1); _, _ = io.WriteString(w, `{}`) })
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: h}))
	code, body := send(t, "POST", ts.URL+"/mailbags", `{"label":"x"}`, "")
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
		t.Fatalf("create: %d %s", code, body)
	}
	text, isErr := tool(t, mcpSession(t, ts.URL+"/mcp"), "run", map[string]any{"href": "/mailbags/" + rec.ID, "control": "seal"})
	if !isErr || ran.Load() != 0 {
		t.Errorf("the seal by MCP: error %v, handler ran %d times, %s", isErr, ran.Load(), text)
	}
}

// echoAuth answers the label and the Authorization header the handler was given.
func echoAuth(label string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, label+" auth="+r.Header.Get("Authorization"))
	})
}

func tokenVerifier(_ context.Context, tok string) (Principal, error) {
	if tok == "good" {
		return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}, Scopes: []string{"routes:me"}}, nil // a route behind the token needs its scope
	}
	return Principal{}, ErrInvalidToken
}

// Authorization is the operation's, method and path: a POST that sees the header gives it to no other method of its path (rg3a-1).
func TestAuthorizationIsKeyedByMethodAndPath(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", tokenVerifier, "https://idp.example.com"), routedPlugin(
		Route{Method: "POST", Path: "/tok", ID: "tok_post", Public: true, Authorization: true, Handler: echoAuth("post")},
		Route{Method: "GET", Path: "/tok", ID: "tok_get", Public: true, Handler: echoAuth("get")},
	))
	secret := []string{"Authorization", "Bearer secret-of-client"}
	for _, c := range []struct{ method, want string }{
		{"POST", "post auth=Bearer secret-of-client"},
		{"GET", "get auth="},
		{"HEAD", ""},
	} {
		if code, body := send(t, c.method, ts.URL+"/tok", "", "", secret...); code != 200 || body != c.want {
			t.Errorf("%s /tok: %d %q, want %q", c.method, code, body, c.want)
		}
	}
}

// A route behind the token is never served to a visitor of WithAnonymous: a 401 whatever the method, and the handler does not run (rg3a-2).
func TestAVisitorIsAskedForATokenAtABearerRoute(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran.Add(1); _, _ = io.WriteString(w, "me") })
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", tokenVerifier, "https://idp.example.com"), WithAnonymous(),
		routedPlugin(Route{Method: "GET", Path: "/me", ID: "me", Handler: h}))
	for _, c := range []struct {
		method string
		h      []string
		code   int
	}{
		{"GET", nil, 401}, {"POST", nil, 401}, {"GET", []string{"Authorization", "Bearer good"}, 200}, {"POST", []string{"Authorization", "Bearer good"}, 405},
	} {
		if code, _ := send(t, c.method, ts.URL+"/me", "", "", c.h...); code != c.code {
			t.Errorf("%s /me %v: %d, want %d", c.method, c.h, code, c.code)
		}
	}
	if ran.Load() != 1 {
		t.Errorf("the handler ran %d times, want once (the visitor never reaches it)", ran.Load())
	}
}

// The text of a refusal does not depend on the order of the options or of the routes.
func TestARouteRefusalIsTheSameInAnyOrder(t *testing.T) {
	t.Parallel()
	ok := text("x")
	_, a := WithPlugin(Plugin{Name: "a", Routes: []Route{{Method: "GET", Path: "/x", ID: "dup", Public: true, Handler: ok}, {Method: "GET", Path: "/healthz", ID: "h", Public: true, Handler: ok}}})
	_, b := WithPlugin(Plugin{Name: "b", Routes: []Route{{Method: "GET", Path: "/x", ID: "dup", Public: true, Handler: ok}}})
	e1, e2 := checkOf(a, b), checkOf(b, a)
	if e1 == nil || e2 == nil || e1.Error() != e2.Error() {
		t.Errorf("the order of the options changes the text:\n%v\n%v", e1, e2)
	}
}

// A route whose ID is the operationId of a Digest move (the activate of a key) is no new operation: the start says so.
func TestADigestMoveIDCollidesWithARoute(t *testing.T) {
	t.Parallel()
	err := checkOf(routedPlugin(Route{Method: "POST", Path: "/activate", ID: "activate_key", Public: true, Handler: text("x")}))
	if err == nil || !strings.Contains(err.Error(), `"activate_key"`) && !strings.Contains(err.Error(), "ID activate_key") {
		t.Errorf("a route with the ID of a Digest move: %v", err)
	}
}

// ---- route_preflight ----

// The Allow-Headers of core's preflight answer is the one list of request headers z0 reads, never what the preflight asks for: a page that
// sends MCP-Protocol-Version, Idempotency-Key or If-Match is allowed to, a header z0 does not read is not.
func TestThePreflightAllowsTheHeadersCoreReadsAndReflectsNone(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(Route{Method: "POST", Path: "/act", ID: "act", Public: true, CrossOrigin: true, Handler: h}))
	r := preflightOf(t, ts.URL+"/act", "POST", "Access-Control-Request-Headers", "MCP-Protocol-Version, X-Not-Read")
	if r.StatusCode != 204 {
		t.Fatalf("the preflight: %d, want 204", r.StatusCode)
	}
	allowed := r.Header.Get("Access-Control-Allow-Headers")
	for _, name := range []string{"Authorization", "Content-Type", "If-Match", "Idempotency-Key", "MCP-Protocol-Version", "Mcp-Session-Id", "Approval-Request"} {
		if !strings.Contains(allowed, name) {
			t.Errorf("Allow-Headers %q lacks %s", allowed, name)
		}
	}
	if strings.Contains(allowed, "X-Not-Read") || allowed != rest.RequestHeaders {
		t.Errorf("Allow-Headers %q reflects the request or differs from the one list", allowed)
	}
}

// preflightOf sends an OPTIONS with Access-Control-Request-Method asked, from another origin, with the headers h (key, value pairs).
func preflightOf(t *testing.T, url, asked string, h ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodOptions, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://spa.example.com")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Access-Control-Request-Method", asked)
	for i := 0; i < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, r.Body)
	_ = r.Body.Close()
	return r
}

// Core answers every preflight of an opened operation itself (rg3a2-1): no handler runs for an OPTIONS that carries
// Access-Control-Request-Method, with no token or with one, checked or not, held scope or not; a preflight of a method that is not opened is
// a 405 (a 401 with no token on a route behind it), never a handler's. A request of the method itself still runs its handler.
func TestCoreAnswersEveryPreflightAndNoHandlerSeesOne(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ran.Add(1); _, _ = io.WriteString(w, "ran "+r.Method) })
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "plain":
		case "noscope":
			p.CheckScopes, p.Scopes = true, []string{"mailbags:list"}
		case "with":
			p.Scopes = []string{"routes:act"}
		default:
			return Principal{}, ErrInvalidToken
		}
		return p, nil
	}
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), routedPlugin(
		Route{Method: "POST", Path: "/act", ID: "act", CrossOrigin: true, Handler: h},
		Route{Method: "GET", Path: "/act", ID: "act_get", Handler: h},
		Route{Method: "POST", Path: "/open", ID: "open", Public: true, CrossOrigin: true, Handler: h},
		Route{Method: "POST", Path: "/shut", ID: "shut", Public: true, Handler: h},
	))
	bearer := func(tok string) []string { return []string{"Authorization", "Bearer " + tok} }
	for _, c := range []struct {
		path, asked string
		h           []string
		code        int
	}{
		{"/act", "POST", nil, 204},
		{"/act", "POST", bearer("plain"), 204},
		{"/act", "POST", bearer("noscope"), 204},
		{"/act", "POST", bearer("with"), 204},
		{"/open", "POST", nil, 204},
		{"/open", "POST", bearer("plain"), 204},
		{"/act", "GET", nil, 401}, // GET /act is not opened to another origin
		{"/act", "GET", bearer("with"), 405},
		{"/act", "DELETE", bearer("with"), 405},
		{"/shut", "POST", nil, 405},
		{"/open", "GET", nil, 405},
	} {
		r := preflightOf(t, ts.URL+c.path, c.asked, c.h...)
		if r.StatusCode != c.code {
			t.Errorf("OPTIONS %s asking %s %v: %d, want %d", c.path, c.asked, c.h, r.StatusCode, c.code)
		}
		if c.code != 204 {
			continue
		}
		if got := r.Header.Get("Access-Control-Allow-Methods"); got != c.asked {
			t.Errorf("OPTIONS %s: Allow-Methods %q, want %q", c.path, got, c.asked)
		}
		if r.Header.Get("Access-Control-Allow-Origin") != "*" || r.Header.Get("Access-Control-Allow-Headers") != rest.RequestHeaders ||
			r.Header.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("OPTIONS %s: the CORS headers are %v, want any origin, the request headers z0 reads, no credentials", c.path, r.Header)
		}
	}
	// an OPTIONS that is no preflight is no request any route serves
	if code, _ := send(t, "OPTIONS", ts.URL+"/act", "", "", bearer("with")...); code != 405 {
		t.Errorf("an OPTIONS with no Access-Control-Request-Method: %d, want 405", code)
	}
	if ran.Load() != 0 {
		t.Fatalf("a handler ran %d times for a preflight, want 0", ran.Load())
	}
	if code, body := send(t, "POST", ts.URL+"/act", "", "", bearer("with")...); code != 200 || !strings.Contains(body, "ran POST") {
		t.Errorf("the request itself: %d %q, want its handler's answer", code, body)
	}
}

// Core's own refusal (401, 403) at a CrossOrigin route carries Access-Control-Allow-Origin: *, so that a browser client can read why it was
// refused; the answer of the handler carries the CORS headers it sets (here none) and a route that is not CrossOrigin carries none.
func TestEveryAnswerOfACrossOriginRouteCarriesTheCORSOrigin(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "noscope":
			p.CheckScopes, p.Scopes = true, []string{"mailbags:list"}
		case "with":
			p.Scopes = []string{"routes:act"}
		default:
			return Principal{}, ErrInvalidToken
		}
		return p, nil
	}
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), routedPlugin(
		Route{Method: "POST", Path: "/act", ID: "act", CrossOrigin: true, Handler: text("act")},
		Route{Method: "GET", Path: "/act", ID: "act_get", Handler: text("act_get")},
		Route{Method: "POST", Path: "/open", ID: "open", Public: true, CrossOrigin: true, Handler: text("open")},
		Route{Method: "POST", Path: "/shut", ID: "shut", Public: true, Handler: text("shut")},
	))
	cross := []string{"Origin", "https://spa.example.com", "Sec-Fetch-Site", "cross-site"}
	for _, c := range []struct {
		name, method, path string
		h                  []string
		code               int
		origin             string
	}{
		{"core 401 at a CrossOrigin route", "POST", "/act", cross, 401, "*"},
		{"core 403 at a CrossOrigin route", "POST", "/act", append([]string{"Authorization", "Bearer noscope"}, cross...), 403, "*"},
		{"the handler's answer is its own", "POST", "/act", append([]string{"Authorization", "Bearer with"}, cross...), 200, ""},
		{"a public CrossOrigin route, the handler's answer", "POST", "/open", cross, 200, ""},
		{"core 401 at a route that is not CrossOrigin", "GET", "/act", nil, 401, ""},
		{"core 403 at a route that is not CrossOrigin", "GET", "/act", []string{"Authorization", "Bearer noscope"}, 403, ""},
		{"a public route that is not CrossOrigin", "POST", "/shut", nil, 200, ""},
	} {
		req, err := http.NewRequest(c.method, ts.URL+c.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(c.h); i += 2 {
			req.Header.Set(c.h[i], c.h[i+1])
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		expose := ""
		if c.origin == "*" { // the challenge is readable by the script only when exposed (rg3s-3)
			expose = "WWW-Authenticate, Retry-After"
		}
		if got := r.Header.Get("Access-Control-Allow-Origin"); r.StatusCode != c.code || got != c.origin || r.Header.Get("Access-Control-Expose-Headers") != expose {
			t.Errorf("%s: %d with Access-Control-Allow-Origin %q and Expose-Headers %q, want %d with %q and %q", c.name, r.StatusCode, got, r.Header.Get("Access-Control-Expose-Headers"), c.code, c.origin, expose)
		}
	}
}

// crossPost sends a POST as a page of another origin does (body empty), with the headers h (key, value pairs), and gives the response.
func crossPost(t *testing.T, url string, h ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://spa.example.com")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	for i := 0; i < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, r.Body)
	_ = r.Body.Close()
	return r
}

// CrossSite leaves the Guard's Origin check and nothing else (rg3s-1, RFC 9700 2.6): a form another site posts is served, and no preflight,
// no GET of the path and no answer carries a CORS header; a route that is neither CrossSite nor CrossOrigin refuses the same post (403).
func TestACrossSiteRouteLeavesTheOriginCheckAndAnswersNoCORS(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(
		Route{Method: "POST", Path: "/form", ID: "form", Public: true, CrossSite: true, Handler: text("form")},
		Route{Method: "GET", Path: "/form", ID: "form_get", Public: true, Handler: text("form_get")},
		Route{Method: "POST", Path: "/shut", ID: "shut", Public: true, Handler: text("shut")},
	))
	cors := func(r *http.Response) (n []string) {
		for k := range r.Header {
			if strings.HasPrefix(k, "Access-Control-") {
				n = append(n, k)
			}
		}
		return n
	}
	if r := crossPost(t, ts.URL+"/form"); r.StatusCode != 200 || len(cors(r)) != 0 {
		t.Errorf("a cross-site post of a CrossSite route: %d %v, want 200 and no CORS header", r.StatusCode, r.Header)
	}
	if r := crossPost(t, ts.URL+"/shut"); r.StatusCode != 403 {
		t.Errorf("a cross-site post of another route: %d, want 403", r.StatusCode)
	}
	if r := preflightOf(t, ts.URL+"/form", "POST"); r.StatusCode != 405 || len(cors(r)) != 0 {
		t.Errorf("the preflight of a CrossSite route: %d %v, want 405 and no CORS header", r.StatusCode, r.Header)
	}
	if r := preflightOf(t, ts.URL+"/form", "GET"); r.StatusCode != 405 || len(cors(r)) != 0 {
		t.Errorf("a preflight of the GET of that path: %d %v, want 405 and no CORS header", r.StatusCode, r.Header)
	}
}

// A refusal of the body that core writes inside the handler (Body.Read: 415) at a CrossOrigin route carries the any-origin headers too
// (rg3c-11), unless the handler has set an origin header itself; at a route that is not CrossOrigin it carries none.
func TestABodyRefusalAtACrossOriginRouteCarriesTheCORSOrigin(t *testing.T) {
	t.Parallel()
	body := Body{String("a")}
	read := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := body.Read(w, r); ok {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	own := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "https://spa.example.com")
		read.ServeHTTP(w, r)
	})
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(
		Route{Method: "POST", Path: "/open", ID: "open", Public: true, CrossOrigin: true, Body: body, Handler: read},
		Route{Method: "POST", Path: "/own", ID: "own", Public: true, CrossOrigin: true, Body: body, Handler: own},
	))
	for path, want := range map[string]string{"/open": "*", "/own": "https://spa.example.com"} {
		r := crossPost(t, ts.URL+path, "Content-Type", "text/plain")
		if got := r.Header.Get("Access-Control-Allow-Origin"); r.StatusCode != 415 || got != want {
			t.Errorf("%s: %d with Access-Control-Allow-Origin %q, want 415 with %q", path, r.StatusCode, got, want)
		}
	}
}

// A token that holds only the scope of one route is a checked token (rg3a2-2): it gets 403 insufficient_scope at another route, and at every
// resource operation (where an unchecked token is judged by the table alone).
func TestATokenOfOneRouteScopeIsCheckedEverywhereElse(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "a":
			p.Scopes = []string{"routes:a"}
		case "plain": // no scope at all: judged by the table
		default:
			return Principal{}, ErrInvalidToken
		}
		return p, nil
	}
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), routedPlugin(
		Route{Method: "GET", Path: "/a", ID: "a", Handler: text("a")},
		Route{Method: "GET", Path: "/b", ID: "b", Handler: text("b")},
	))
	for _, c := range []struct {
		tok, path string
		code      int
		want      string
	}{
		{"a", "/a", 200, "a GET /a"},
		{"a", "/b", 403, "routes:b"},
		{"a", "/mailbags", 403, "mailbags:list"},
		{"plain", "/mailbags", 200, ""},
	} {
		code, body := send(t, "GET", ts.URL+c.path, "", "", "Authorization", "Bearer "+c.tok)
		if code != c.code || !strings.Contains(body, c.want) || c.code == 403 && !strings.Contains(body, "insufficient_scope") {
			t.Errorf("token %s at %s: %d %q, want %d with %q", c.tok, c.path, code, body, c.code, c.want)
		}
	}
}

// ---- route_scope_form ----

// A route behind the token that overrides no action needs the scope derived from its ID, "routes:<ID>" (rg3a-12, rg3a2-5): a token without it,
// checked or not ("openid profile" too), is refused as a row's missing scope is (403 insufficient_scope) and the handler does not run; z0.Scopes and the OpenAPI document list it.
func TestABearerRouteNeedsItsDerivedScope(t *testing.T) {
	t.Parallel()
	var ran atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran.Add(1); _, _ = io.WriteString(w, "pong") })
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}
		switch tok {
		case "none":
			p.CheckScopes, p.Scopes = true, []string{"mailbags:list"}
		case "with":
			p.CheckScopes, p.Scopes = true, []string{"routes:ping"}
		case "plain": // no name of the catalogue and no CheckScopes: judged by the rows alone, as any token of an IdP with its own names
		case "openid": // protocol scopes only (rg3a2-5)
			p.Scopes = []string{"openid", "profile"}
		default:
			return Principal{}, ErrInvalidToken
		}
		return p, nil
	}
	plugin := routedPlugin(
		Route{Method: "GET", Path: "/ping", ID: "ping", Summary: "ping", Handler: h},
		Route{Method: "GET", Path: "/hello", ID: "hello", Public: true, Handler: text("hello")},
		Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: h},
	)
	_, ts := postgresApp(t, []Interface{Mailbag{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), plugin)
	for _, c := range []struct {
		tok  string
		code int
		want string
	}{{"none", 403, "insufficient_scope"}, {"with", 200, "pong"}, {"plain", 403, "insufficient_scope"}, {"openid", 403, "insufficient_scope"}} {
		code, body := send(t, "GET", ts.URL+"/ping", "", "", "Authorization", "Bearer "+c.tok)
		if code != c.code || !strings.Contains(body, c.want) || c.code == 403 && !strings.Contains(body, "routes:ping") {
			t.Errorf("token %s: %d %q, want %d with %q", c.tok, code, body, c.code, c.want)
		}
	}
	if ran.Load() != 1 {
		t.Errorf("the handler ran %d times, want 1 (a token without the scope, checked or not, never reaches it: a route has no table behind it)", ran.Load())
	}
	got, err := Scopes([]Interface{Mailbag{}}, plugin)
	if err != nil || !slices.Contains(got, "routes:ping") || slices.Contains(got, "routes:hello") || slices.Contains(got, "routes:seal_mailbag") {
		t.Errorf("Scopes lists %v (%v): want routes:ping, no scope of a public route or of an override", got, err)
	}
	code, doc := send(t, "GET", ts.URL+"/openapi.json", "", "", "Authorization", "Bearer with")
	var spec struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			SecuritySchemes map[string]struct {
				Description string `json:"description"`
			} `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(doc), &spec); code != 200 || err != nil {
		t.Fatalf("openapi: %d %v", code, err)
	}
	var op struct {
		Security []map[string][]string `json:"security"`
	}
	if err := json.Unmarshal(spec.Paths["/ping"]["get"], &op); err != nil {
		t.Fatal(err)
	}
	if sec := op.Security; len(sec) != 1 || !slices.Equal(sec[0]["bearer"], []string{"routes:ping"}) {
		t.Errorf("the operation states the security %v, want the bearer scope routes:ping", sec)
	}
	if !strings.Contains(spec.Components.SecuritySchemes["bearer"].Description, "routes:ping") {
		t.Error("the bearer scheme does not list routes:ping")
	}
}

// The scope of a route is a row of Operations, the one source: the row is marked Route, carries "routes:<ID>", and Scopes is the set of the
// Scope column (no Scope field: one action, one operationId, one scope). A public route and an override have no row.
func TestARouteScopeIsARowOfOperations(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	plugin := routedPlugin(
		Route{Method: "GET", Path: "/ping", ID: "ping", Summary: "ping", Handler: h},
		Route{Method: "GET", Path: "/hello", ID: "hello", Public: true, Handler: h},
		Route{Method: "POST", Path: "/mailbags/{id}/seal", ID: "seal_mailbag", Handler: h},
	)
	schemas := []Interface{Mailbag{}}
	ops, err := Operations(schemas, plugin)
	if err != nil {
		t.Fatal(err)
	}
	var routes []Operation
	column := map[string]bool{}
	for _, o := range ops {
		if o.Route {
			routes = append(routes, o)
		}
		if o.Scope != "" {
			column[o.Scope] = true
		}
	}
	if len(routes) != 1 || routes[0].ID != "ping" || routes[0].Scope != "routes:ping" || routes[0].Method != "GET" || routes[0].Path != "/ping" || routes[0].Resource != "" {
		t.Errorf("the route rows are %+v, want one: GET /ping, ID ping, scope routes:ping, no resource", routes)
	}
	plain, err := Operations(schemas)
	if err != nil || slices.ContainsFunc(plain, func(o Operation) bool { return o.Route }) {
		t.Errorf("Operations without the plugin lists a route row (%v)", err)
	}
	scopes, err := Scopes(schemas, plugin)
	if err != nil {
		t.Fatal(err)
	}
	// Operations is of the schemas alone; core's outbox_message (an app has it with its handlers) adds its own scopes, which Scopes lists
	rs, err := newConfig(nil).resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.OnOutbox() {
			for _, s := range r.ScopeNames() {
				column[s] = true
			}
		}
	}
	got := map[string]bool{}
	for _, s := range scopes {
		got[s] = true
	}
	if !maps.Equal(got, column) {
		t.Errorf("Scopes %v is not the set of the Scope column %v", scopes, column)
	}
}

// A Form route's Body.Read decodes the form and runs the Check a JSON body gets (rg3a-8): the same 400 for a bad value, one answer for one
// declaration.
func TestAFormRouteReadsItsBodyAsAForm(t *testing.T) {
	t.Parallel()
	word := Body{String("word").MaxLen(5)}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec, ok := word.Read(w, r)
		if !ok {
			return
		}
		_, _ = io.WriteString(w, "word="+rec["word"].(string))
	})
	_, ts := postgresApp(t, []Interface{Mailbag{}}, routedPlugin(
		Route{Method: "POST", Path: "/form", ID: "form", Public: true, Form: true, Body: word, Handler: h},
		Route{Method: "POST", Path: "/json", ID: "json", Public: true, Body: word, Handler: h},
	))
	const form = "Content-Type"
	post := func(path, body, ct string) (int, string) { return send(t, "POST", ts.URL+path, body, "", form, ct) }
	const urlenc = "application/x-www-form-urlencoded"
	if c, b := post("/form", "word=abc", urlenc); c != 200 || b != "word=abc" {
		t.Errorf("a good form: %d %q", c, b)
	}
	jc, jb := post("/json", `{"word":"toolong"}`, "application/json")
	fc, fb := post("/form", "word=toolong", urlenc)
	if fc != 400 || jc != 400 || !strings.Contains(fb, "invalid_record") || fb != jb {
		t.Errorf("a bad value: form %d %q, JSON %d %q: want the same 400", fc, fb, jc, jb)
	}
	for _, c := range []struct {
		name, path, body, ct string
		code                 int
	}{
		{"a member twice", "/form", "word=a&word=b", urlenc, 400},
		{"a member missing", "/form", "", urlenc, 400},
		{"a member not declared", "/form", "word=a&other=b", urlenc, 400},
		{"JSON to a form route", "/form", `{"word":"abc"}`, "application/json", 415},
		{"a form to a JSON route", "/json", "word=abc", urlenc, 415},
		{"too large", "/form", "word=" + strings.Repeat("a", 10<<10), urlenc, 413},
	} {
		if code, _ := post(c.path, c.body, c.ct); code != c.code {
			t.Errorf("%s: %d, want %d", c.name, code, c.code)
		}
	}
	err := checkOf(routedPlugin(Route{Method: "POST", Path: "/n", ID: "n", Public: true, Form: true, Body: Body{Int("count")}, Handler: h}))
	if err == nil || !strings.Contains(err.Error(), "a form member is text") {
		t.Errorf("a number field of a form: %v", err)
	}
}
