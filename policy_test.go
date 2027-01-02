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
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- allow ----

// rowsOf are the rows of the table of each test resource. The resources about a feature, not about authorization, have the allow-all
// row, so these tests run as a deployed app does (an app with a table); a resource whose tests are about authorization has the rows
// that say the rule. Tests of authorization that switch rows give their own tables.
var rowsOf = map[reflect.Type]string{}

// spyOf are the spies of the test resources that record what their table was asked: allowAllSeed sets each with the rows,
// which alone answer.
var spyOf = map[reflect.Type]func(context.Context, Request){}

// ownRows let an actor do anything to the records whose field holds their id, and a visitor nothing (no id).
func ownRows(field string) string {
	return `[{"key":"own","when":{"field":"` + field + `","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`
}

// noDeleteRows refuse a delete and allow the rest.
const noDeleteRows = `[{"key":"no-delete","when":{"field":"$request.action","eq":"delete"},"then":{"effect":"deny"}},` + allowRow + `]`

func init() {
	for _, s := range []Interface{Order{}, Voucher{}, VoucherLine{}, Tuned{}, Gauge{}, Driver{}, Counter{}, Chit{}, Berth{}, Sku{}, Shipment{},
		Quote{}, QuoteLine{}, Note{}, Strongbox{}, Sale{}, Invoice{}, Hooked{}, Ovr{}, Spy{}, Pinned{}, Pairing{}, Counted{}, Contract{}, Cart{},
		CartLine{}, Bundle{}, Wrong{}, StrictWrong{}, Customer{}, Strongroom{}, Relay{}, RelayLeg{}, Swallow{}, Claim{}, Peek{},
		Plain{}, Stamped{}, Sealer{}, Forgetful{}, Dept{}, DeptLink{}, Transfer{}, Journal{}, Deal{}, Filer{}, Purchase{}, Steered{}, Cellar{}, Deed{}, Jotting{},
		Memoir{}, Leaflet{}, Mint{}, Seal{}, Flyer{}, Turnstile{}, TurnLog{}, Sheet{}} {
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
	spyOf[reflect.TypeOf(Journal{})] = journalSpy   // actions_test
	spyOf[reflect.TypeOf(Deal{})] = dealSpy         // kind_test
	spyOf[reflect.TypeOf(Purchase{})] = purchaseSpy // moves_test, moves_surface_test (rows switched by activate)
	spyOf[reflect.TypeOf(Steered{})] = steeredSpy   // moves_test
	spyOf[reflect.TypeOf(Cellar{})] = cellarSpy     // secret_test
	spyOf[reflect.TypeOf(Verdict{})] = verdictSpy   // allowed_test
	for _, t := range []table{                      // the ported rules, each with the file of its test
		{Job{}, ownRows("owner")},    // hook_test
		{Parcel{}, ownRows("owner")}, // moves_surface_test
		{Coffer{}, ownRows("owner")}, // hook_scope_test
		{Note2{}, noDeleteRows},      // policy_test
		{Owned{}, `[{"key":"not-a-patch","when":{"field":"$request.action","ne":"patch"},"then":{"effect":"allow"}},` + // moves_test
			`{"key":"own-patch","when":{"field":"created_by","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`},
		{Ward{}, `[{"key":"bot-reads-only","when":{"all":[{"field":"$actor.id","ne":null},{"field":"$actor.id","eq":"bot"},` + // handler_test
			`{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"deny"}},` + allowRow + `]`},
		{Verdict{}, verdictRows}, // allowed_test
		{Portal{}, portalRows},   // allowed_test
		{Article{}, articleRows}, // anonymous_test, the visitor's read a row marked anonymous
		{Sealed{}, sealedRows},
		{Poster{}, posterRows}, // anonymous_test
		{Leaflet{}, leafletRows},
		{Chest{}, chestRows},
		{Rack{}, visitorReadsOnly("list")},
		{Plate{}, visitorReadsOnly("get")},
		{Page{}, pageRows}, // policy_test
		{Remark{}, ownRows("author")},
		{Ledger2{}, `[{"key":"new-out-of-tree","when":{"all":[{"field":"$new.status","ne":null},{"field":"$new.status","eq":"approved"}]},"then":{"effect":"deny"}},` + // part_test
			allowRow + `]`}} {
		rowsOf[reflect.TypeOf(t.of)] = t.rows
	}
}

// seededDDL is the DDL of schemas with their allow-all tables (and so the owner table they need), for a database a seeded app
// then serves.
func seededDDL(t *testing.T, schemas []Interface) string {
	t.Helper()
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, schemas, allowAllSeed(schemas)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, e.String())
	}
	return o.String()
}

// allowAllSeed is the option that seeds the table of rowsOf for each of schemas, when every one of them has one; else none (the app's
// other resources keep their own rules, and a table in force would close them).
func allowAllSeed(schemas []Interface) []Option {
	var ts []table
	var spies []Option
	for _, s := range schemas {
		rows, ok := rowsOf[reflect.TypeOf(s)]
		if !ok {
			return nil
		}
		ts = append(ts, table{s, rows})
		if f, ok := spyOf[reflect.TypeOf(s)]; ok {
			r, _, _ := resourceOf(s)
			spies = append(spies, withSpy(r.Name, f))
		}
	}
	return append(seedTables(ts...), spies...)
}

// allowRow is the row that lets every request through.
const allowRow = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`

// allowTables seeds an allow-all table for each of schemas, and no other.
func allowTables(schemas ...Interface) []Option {
	var ts []table
	for _, s := range schemas {
		ts = append(ts, table{s, "[" + allowRow + "]"})
	}
	return seedTables(ts...)
}

// table is the rows of the table of one resource, a JSON array (PRIORITY: a deny row that fires wins; no row, deny).
type table struct {
	of   Interface
	rows string
}

// seedTables seeds the tables ts, and no other: a test's rule, as rows.
func seedTables(ts ...table) []Option {
	var tables []map[string]any
	for _, t := range ts {
		r, _, err := resourceOf(t.of)
		if err != nil {
			return nil
		}
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tableOf(t.rows)})
	}
	b, _ := json.Marshal(tables)
	return []Option{FixtureTables(b)} // no owner: the decision resources stay closed, as in an app with no table
}

// tableOf is the permission table of rows: the first allow or deny by priority (deny first), deny by default.
func tableOf(rows string) map[string]any {
	return map[string]any{"hit": "PRIORITY", "outputs": []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}},
		"default": map[string]any{"effect": "deny"}, "rows": json.RawMessage(rows)}
}

// tableOwner owns the tables of a test that changes its rows while it runs (owned is the option that says so); ownerBearer is its token
// for the verifier of scopes_test (an "n-" actor, whose scopes are not checked).
const tableOwner = "n-owner"

var ownerBearer = base64.RawURLEncoding.EncodeToString([]byte(tableOwner + "|"))

// owned is the option that says an app of a test has tableOwner as its owner. It sets nothing: owners come from Z0_OWNER alone, and a
// parallel test cannot t.Setenv, so ownedEnv reads the option and gives the app an environment that names the owner.
var owned Option = func(*config) {}

// processEnv is the environment of the process, with Z0_OWNER=tableOwner when opts holds owned.
func processEnv(opts []Option) func(string) string { return ownedEnv(os.Getenv, opts) }

// ownedEnv is getenv, with Z0_OWNER=tableOwner when opts holds owned.
func ownedEnv(getenv func(string) string, opts []Option) func(string) string {
	for _, o := range opts {
		if reflect.ValueOf(o).Pointer() == reflect.ValueOf(owned).Pointer() {
			return func(k string) string {
				if k == "Z0_OWNER" {
					return tableOwner
				}
				return getenv(k)
			}
		}
	}
	return getenv
}

// activate puts rows in force as a new version of the table of of, through the API of h, as the tables' owner does: how an app changes
// its rules while it runs. bearer is the owner's token on an app with WithAuth; with none, the owner is the actor
// of the request's context.
func activate(t *testing.T, h http.Handler, bearer string, of Interface, rows string) {
	t.Helper()
	activateTable(t, h, bearer, of, tableOf(rows))
}

// activateTable is activate for a whole table (with its inputs): doc is the table as tableOf makes it, with the members a test adds.
func activateTable(t *testing.T, h http.Handler, bearer string, of Interface, doc map[string]any) {
	t.Helper()
	call := func(method, path, body, match string) map[string]any {
		t.Helper()
		ctx := model.WithActor(t.Context(), model.Actor{ID: tableOwner, Kind: KindPerson})
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if match != "" {
			req.Header.Set("If-Match", match)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code/100 != 2 {
			t.Fatalf("activate: %s %s: %d %s", method, path, w.Code, w.Body)
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	r, _, err := resourceOf(of)
	if err != nil {
		t.Fatal(err)
	}
	ds, _ := call("GET", "/decisions?resource="+r.Name, "", "")["items"].([]any)
	if len(ds) != 1 {
		t.Fatalf("the decision of %s: %v", r.Name, ds)
	}
	d, _ := ds[0].(map[string]any)["id"].(string)
	table, _ := json.Marshal(doc)
	v, _ := call("POST", "/decision_versions", `{"decision_id":"`+d+`","table":`+string(table)+`}`, "")["id"].(string)
	rev, _ := call("GET", "/decisions/"+d, "", "")["version"].(float64) // the pointer of the decision moves by its activate, with the revision it was read at
	call("POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+v+`"}`, `"`+strconv.Itoa(int(rev))+`"`)
}

// denyAction refuses the action (an operation or a move) and allows the rest.
func denyAction(action string) string {
	return `[` + denyRow(action) + `,` + allowRow + `]`
}

// denyRow is the row that refuses the action.
func denyRow(action string) string {
	return `{"key":"deny-` + action + `","when":{"field":"$request.action","eq":"` + action + `"},"then":{"effect":"deny"}}`
}

// ---- allowed ----

// A Verdict is judged by a rule with the floor of a real policy: only a person, an agent or a service with an actor may do anything, and an
// agent may not delete. The rule keeps what it was asked.
type Verdict struct{ Schema }

func (Verdict) Fields() []Field { return []Field{String("body").MaxLen(20).Default("")} }

type verdictAsk struct {
	Req Request
	P   Principal
	Has bool
}

// what a rule meets in the context of a question: kept by a body of "keep<n>" (the context, one body for each test: keepBody) and "write" (what
// a Writer and a Reader answer)
var kept struct {
	sync.Mutex
	ctxs               map[string]context.Context
	writerErr, readErr error
}

var keepSeq atomic.Int32

// keepBody is a body of its own for a question whose rule keeps the context: keptQuestionCtx(body) is that context, and no other test's.
func keepBody() string { return "keep" + strconv.Itoa(int(keepSeq.Add(1))) }

func keptQuestionCtx(body string) context.Context {
	kept.Lock()
	defer kept.Unlock()
	return kept.ctxs[body]
}

var verdictLog struct {
	sync.Mutex
	asks []verdictAsk
}

func verdictAsks() []verdictAsk {
	verdictLog.Lock()
	defer verdictLog.Unlock()
	defer func() { verdictLog.asks = nil }()
	return verdictLog.asks
}

// verdictRows are Verdict's floor: an agent never deletes; a person, an agent or a service with an actor may do the rest.
const verdictRows = `[{"key":"agent-no-delete","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"agent"}]},"then":{"effect":"deny"}},` +
	`{"key":"floor","when":{"all":[{"field":"$actor.id","ne":null},{"field":"$request.kind","in":["person","agent","service"]}]},"then":{"effect":"allow"}}]`

// verdictSpy records what Verdict's table is asked and the principal of its context, and what that context offers: kept by a body of
// "keep" (the context) and "write" (what a Writer and a Reader answer). verdictRows answer.
func verdictSpy(ctx context.Context, req Request) {
	p, has := PrincipalFrom(ctx)
	verdictLog.Lock()
	verdictLog.asks = append(verdictLog.asks, verdictAsk{req, p, has})
	verdictLog.Unlock()
	body, _ := req.New["body"].(string)
	switch {
	case strings.HasPrefix(body, "keep"):
		kept.Lock()
		if kept.ctxs == nil {
			kept.ctxs = map[string]context.Context{}
		}
		kept.ctxs[body] = ctx
		kept.Unlock()
	case body == "write":
		_, werr := WriterFrom(ctx).Create("verdict", map[string]any{"body": "injected"})
		_, rerr := ReaderFrom(ctx).List("verdict", 1)
		kept.Lock()
		kept.writerErr, kept.readErr = werr, rerr
		kept.Unlock()
	}
}

// A Portal is a resource whose hook asks about a Verdict for a second principal, as a flow step would.
type Portal struct{ Schema }

func (Portal) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }

// portalRows let any actor do anything.
const portalRows = `[{"key":"an-actor","when":{"field":"$actor.id","ne":null},"then":{"effect":"allow"}}]`

var portalAnswers struct {
	sync.Mutex
	got map[string]error
	ctx context.Context
}

func (Portal) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		title, _ := rec["title"].(string)
		var p Principal
		switch title {
		case "ann", "read": // a person who holds no scope of the outer token
			p = Principal{Actor: "ann", Kind: KindPerson}
		case "system":
			p = Principal{Actor: "ann", Kind: Kind("system")}
		case "nest": // a write of the hook, whose own hook asks inside the chain
			_, err := WriterFrom(ctx).Create("portal", map[string]any{"title": "inner"})
			return err
		case "inner":
			err := Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "outer"}}, Principal{Actor: "ann", Kind: KindPerson})
			portalAnswers.Lock()
			portalAnswers.got["inner"] = err
			portalAnswers.Unlock()
			return nil
		case "par": // several questions at once, each through a rule that reads, while the hook reads too
			var wg sync.WaitGroup
			var failed atomic.Int32
			for range 4 {
				wg.Go(func() {
					if Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "read"}}, Principal{Actor: "ann", Kind: KindPerson}) != nil {
						failed.Add(1)
					}
					if _, err := ReaderFrom(ctx).List("verdict", 1); err != nil {
						failed.Add(1)
					}
				})
			}
			wg.Wait()
			if failed.Load() != 0 {
				return errors.New("a question failed")
			}
			return nil
		case "writer": // a rule that tries to write through the hook's Writer
			p = Principal{Actor: "ann", Kind: KindPerson}
		default:
			return nil
		}
		body := map[string]any{"body": map[string]string{"writer": "write", "read": "read"}[title]}
		if title == "ann" || title == "system" {
			body["body"] = "x"
		}
		err := Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: body}, p)
		portalAnswers.Lock()
		portalAnswers.got[title], portalAnswers.ctx = err, ctx
		portalAnswers.Unlock()
		return err
	}
}

func verdictPrincipal(tok string) (Principal, error) {
	p := Principal{Actor: "u-" + tok, Scopes: []string{"portals:create"}, Audience: bothAud, Claims: map[string]any{"token_kind": tok}, CheckScopes: tok == "scoped"}
	switch tok {
	case "person":
		p.Kind = KindPerson
	case "agent", "scoped": // scoped is an agent whose token is checked against the names of the schema
		p.Kind = KindAgent
	case "service":
		p.Kind = KindService
	case "delegated":
		p.Kind, p.Via = KindPerson, "bot"
	case "unknown":
	case "system":
		p.Kind = Kind("system")
	default:
		return Principal{}, ErrInvalidToken
	}
	return p, nil
}

func verdictVerifier(_ context.Context, tok string) (Principal, error) { return verdictPrincipal(tok) }

// The answer of Allowed is the answer of the real request of the same principal, whatever its shape, and the rule is asked the same request
// with the same principal: the one builder, no second path.
//
//testhygiene:serial writes portalAnswers, package state other tests share; writes verdictLog, package state other tests share
func TestAllowedAnswersAsTheRealRequestWould(t *testing.T) {
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}})
	for _, tok := range []string{"person", "agent", "service", "delegated", "unknown", "system", "scoped"} {
		for _, op := range []Op{OpCreate, OpDelete} {
			p, _ := verdictPrincipal(tok)
			verdictAsks()
			var real int
			id, tag := "00000000-0000-4000-8000-000000000001", ""
			call := func(as, method, path, body, match string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, path, strings.NewReader(body))
				req.Host, req.Header = "localhost", http.Header{"Authorization": {"Bearer " + as}, "Content-Type": {"application/json"}}
				if match != "" {
					req.Header.Set("If-Match", match)
				}
				w := httptest.NewRecorder()
				f.app.ServeHTTP(w, req)
				return w
			}
			if op == OpDelete { // a stored record to delete, made by a person
				w := call("person", "POST", "/verdicts", `{"body":"x"}`, "")
				var rec struct{ ID string }
				_ = json.Unmarshal(w.Body.Bytes(), &rec)
				id, tag = rec.ID, w.Header().Get("ETag")
			}
			rq := Request{Resource: "verdict", Op: op, ID: "x"}
			if op == OpCreate {
				rq.New = map[string]any{"body": "x"}
			} else {
				rq.Old = map[string]any{"body": "x", "id": id}
			}
			verdictAsks()                                   // forget the asks of the record made above
			err := Allowed(f.app.carry(t.Context()), rq, p) // asked first: once deleted, the record is not found
			ours := verdictAsks()
			if op == OpCreate {
				real = call(tok, "POST", "/verdicts", `{"body":"x"}`, "").Code
			} else {
				real = call(tok, "DELETE", "/verdicts/"+id, "", tag).Code
			}
			realAsks := verdictAsks()
			if real == 204 && !errors.Is(Allowed(f.app.carry(t.Context()), rq, p), ErrForbidden) {
				t.Errorf("%s: a deleted record can still be asked about", tok)
			}
			verdictAsks()
			if refused := real == 403 || real == 404; refused != errors.Is(err, ErrForbidden) || real != 201 && real != 204 && !refused {
				t.Errorf("%s %s: the real request answered %d, Allowed %v", tok, op, real, err)
			}
			if len(ours) == 0 {
				t.Fatalf("%s %s: the rule was not asked", tok, op)
			}
			if len(realAsks) == 0 {
				continue // a delete of an absent id never reaches the rule: nothing to compare
			}
			a, b := realAsks[0], ours[0]
			if a.Req.Kind != b.Req.Kind || a.Req.Actor != b.Req.Actor || a.Req.Via != b.Req.Via || a.Req.Anonymous != b.Req.Anonymous || a.Req.Op != b.Req.Op ||
				a.Req.Resource != b.Req.Resource || !reflect.DeepEqual(a.P.Scopes, b.P.Scopes) || !reflect.DeepEqual(a.P.Claims, b.P.Claims) ||
				!reflect.DeepEqual(a.P.Audience, b.P.Audience) || a.Has != b.Has {
				t.Errorf("%s %s: the rule met %+v by the API and %+v by Allowed", tok, op, a, b)
			}
		}
	}
}

// The floor: a kind no token has, an unknown one, an empty actor and an invalid one are refused; a kind wider than the principal's cannot be
// claimed in the request, and an actor named in it is not the principal.
//
//testhygiene:serial writes portalAnswers, package state other tests share; writes verdictLog, package state other tests share
func TestAllowedKeepsTheFloorAndNeverWidens(t *testing.T) {
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}})
	ctx := f.app.carry(t.Context())
	ask := Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "x"}}
	for name, p := range map[string]Principal{
		"system":        {Actor: "a", Kind: Kind("system")},
		"unknown":       {Actor: "a"},
		"a made-up one": {Actor: "a", Kind: "admin"},
		"empty actor":   {Kind: KindPerson},
		"nul in actor":  {Actor: "a\x00", Kind: KindPerson},
		"bad utf8":      {Actor: "a\xff", Kind: KindPerson},
		"bad via":       {Actor: "a", Via: "b\x00", Kind: KindPerson},
		"chain mark":    {Actor: "a" + model.ViaSep + "b", Kind: KindPerson}, // an actor id is one id: its mark would split it into two of a run's chain
	} {
		if err := Allowed(ctx, ask, p); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
	}
	verdictAsks()
	wide := ask
	wide.Kind, wide.Actor, wide.Via, wide.Anonymous = KindPerson, "root", "other", true
	if err := Allowed(ctx, wide, Principal{Actor: "a", Kind: KindAgent}); err != nil {
		t.Fatalf("an agent creating a verdict: %v", err)
	}
	if got := verdictAsks()[0].Req; got.Kind != KindAgent || got.Actor != "a" || got.Via != "" || got.Anonymous {
		t.Errorf("the rule met %+v, want the kind, the actor and the agent of the principal", got)
	}
	// closed: a context with no app, an unknown resource, a resource with no rule
	if err := Allowed(context.Background(), ask, Principal{Actor: "a", Kind: KindPerson}); !errors.Is(err, ErrForbidden) {
		t.Errorf("no app: %v", err)
	}
	if err := Allowed(ctx, Request{Resource: "nothing", Op: OpGet}, Principal{Actor: "a", Kind: KindPerson}); !errors.Is(err, ErrForbidden) {
		t.Errorf("no such resource: %v", err)
	}
	// the context the caller holds carries no principal after the call, and the answer is all it returns
	if _, ok := PrincipalFrom(ctx); ok {
		t.Error("the caller's context carries a principal")
	}
}

// Inside a Hook it answers about a second principal; the outer request's own token (and its scope check) is not the second principal's, and
// the question asked after the hook has returned is refused.
//
//testhygiene:serial writes portalAnswers, package state other tests share
func TestAllowedInsideAHook(t *testing.T) {
	portalAnswers.got = map[string]error{}
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}})
	post := func(title, tok string) int {
		req := httptest.NewRequest("POST", "/portals", strings.NewReader(`{"title":"`+title+`"}`))
		req.Host, req.Header = "localhost", http.Header{"Authorization": {"Bearer " + tok}, "Content-Type": {"application/json"}}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, req)
		return w.Code
	}
	// the outer token is an agent whose scope check would refuse a verdict (it holds only portals:create)
	if c := post("ann", "scoped"); c != 201 {
		t.Errorf("a hook that asks for a person: %d, want 201 (the outer token's scopes are not ann's)", c)
	}
	// a rule asked inside the hook gets no Writer and no Reader of it: it cannot write as the hook's actor
	if c := post("writer", "scoped"); c != 201 {
		t.Errorf("a hook that asks with a rule that writes: %d", c)
	}
	kept.Lock()
	if !errors.Is(kept.writerErr, ErrNoWriter) || !errors.Is(kept.readErr, model.ErrNoReader) {
		t.Errorf("the rule of a question met a Writer (%v) or a Reader (%v)", kept.writerErr, kept.readErr)
	}
	kept.Unlock()
	if c := post("system", "scoped"); c != 422 {
		t.Errorf("a hook that asks for the system: %d, want 422", c)
	}
	portalAnswers.Lock()
	defer portalAnswers.Unlock()
	if portalAnswers.got["ann"] != nil || !errors.Is(portalAnswers.got["system"], ErrForbidden) {
		t.Errorf("answers %v", portalAnswers.got)
	}
	if err := Allowed(portalAnswers.ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "x"}}, Principal{Actor: "a", Kind: KindPerson}); err == nil {
		t.Error("a question asked with the context of a hook that has returned was answered yes")
	}
}

// A Handler of the app asks as well, outside any request.
func TestAllowedInAHandler(t *testing.T) {
	t.Parallel()
	got := make(chan error, 1)
	h := Handler{Name: "asker", Resources: []string{"portal"}, Func: func(ctx context.Context, _ http.Handler, _ Event) error {
		select {
		case got <- Allowed(ctx, Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": "x"}}, Principal{Actor: "ann", Kind: KindPerson}):
		default:
		}
		return nil
	}}
	a, err := pgNew(t, []Interface{Verdict{}, Portal{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), withHandler(h))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	if c, b := asUser(a, "ann", "POST", "/portals", `{"title":"t"}`); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	select {
	case err := <-got:
		if err != nil {
			t.Errorf("the handler's question: %v", err)
		}
	case <-time.After(pgtest.Patience):
		t.Fatal("the handler did not run")
	}
}

// portalServer serves Verdict and Portal on a scratch PostgreSQL.
func portalServer(t *testing.T) (http.Handler, *pgxpool.Pool) {
	t.Helper()
	portalAnswers.got = map[string]error{}
	schemas := []Interface{Verdict{}, Portal{}}
	pool, err := pgxpool.New(t.Context(), fromDDL(t, seededDDL(t, schemas)))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(allowAllSeed(schemas), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a, pool
}

func createPortal(h http.Handler, title string) int {
	req := httptest.NewRequest("POST", "/portals", strings.NewReader(`{"title":"`+title+`"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(model.WithActor(req.Context(), model.Actor{ID: "u", Kind: KindPerson}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code
}

// On PostgreSQL a Hook that asks about 1,000 requests at once, each inside its SERIALIZABLE transaction, writes nothing (no verdict row) and
// fails none; pg_locks is sampled DURING each run: the question takes no lock beyond what the plain create takes (no waiting lock, no
// relation lock stronger than a write's, no tuple or advisory lock), and the time with and without it is logged.
//
//testhygiene:serial writes portalAnswers, package state other tests share
func TestAllowedInAHookWritesNothingOnPostgres(t *testing.T) {
	h, pool := portalServer(t)
	var bad atomic.Int32
	run := func(title string) (d time.Duration, strong, waiting, siread, samples int) {
		stop := make(chan struct{})
		sampled := make(chan struct{})
		conn, err := pgx.Connect(t.Context(), pool.Config().ConnString()) // its own connection: the pool is busy with the creates
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(context.Background()) }()
		go func() { // the other backends' locks, every few milliseconds
			defer close(sampled)
			for {
				var s, w, r int
				err := conn.QueryRow(t.Context(), `select
				  count(*) filter (where locktype in ('relation','tuple','advisory') and mode not in ('AccessShareLock','RowShareLock','RowExclusiveLock','SIReadLock')),
				  count(*) filter (where not granted),
				  count(*) filter (where mode = 'SIReadLock')
				  from pg_locks l join pg_database d on d.oid = l.database
				  join pg_stat_activity a on a.pid = l.pid and a.backend_type = 'client backend' -- autovacuum's ShareUpdateExclusiveLock is not a write's
				  where d.datname = current_database() and l.pid <> pg_backend_pid()`).Scan(&s, &w, &r)
				if err != nil {
					t.Errorf("the lock sample: %v", err)
					return
				}
				strong, waiting, siread = max(strong, s), max(waiting, w), max(siread, r)
				samples++
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
				}
			}
		}()
		start := time.Now()
		var wg sync.WaitGroup
		for range 1000 {
			wg.Go(func() {
				if createPortal(h, title) != 201 {
					bad.Add(1)
				}
			})
		}
		wg.Wait()
		d = time.Since(start)
		close(stop)
		<-sampled
		return d, strong, waiting, siread, samples
	}
	d0, strong0, wait0, sir0, n0 := run("plain")
	d1, strong1, wait1, sir1, n1 := run("read")
	if bad.Load() != 0 {
		t.Fatalf("%d of 2000 creates failed", bad.Load())
	}
	var verdicts, portals int
	if err := pool.QueryRow(t.Context(), `select (select count(*) from verdicts), (select count(*) from portals)`).Scan(&verdicts, &portals); err != nil {
		t.Fatal(err)
	}
	if verdicts != 0 || portals != 2000 {
		t.Errorf("verdicts %d (want 0), portals %d (want 2000): the question wrote", verdicts, portals)
	}
	if strong1 > strong0 || strong1 > 0 {
		t.Errorf("the question held a lock stronger than a write's: %d, without it %d", strong1, strong0)
	}
	t.Logf("1000 concurrent creates without the question %v, with it %v; strong locks %d/%d, waiting %d/%d, SIRead %d/%d (without/with), %d/%d samples",
		d0, d1, strong0, strong1, wait0, wait1, sir0, sir1, n0, n1)
}

// A Hook that asks from several goroutines at once, through a rule that reads, shares the one connection of its transaction: the questions
// and the hook's own reads go one at a time (run under -race: no data race, no "conn busy").
//
//testhygiene:serial writes portalAnswers, package state other tests share
func TestAllowedFromSeveralGoroutinesOfAHook(t *testing.T) {
	h, _ := portalServer(t)
	var wg sync.WaitGroup
	var bad atomic.Int32
	for range 20 {
		wg.Go(func() {
			if createPortal(h, "par") != 201 {
				bad.Add(1)
			}
		})
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Errorf("%d of 20 creates failed", bad.Load())
	}
}

// The MCP door, which reaches the API in this process, refuses the context of a question as well.
func TestTheContextOfAQuestionDoesNotActThroughMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Verdict{}, Portal{}}, allowAllSeed([]Interface{Verdict{}, Portal{}})...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	keep := keepBody()
	if err := Allowed(a.carry(t.Context()), Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": keep}}, Principal{Actor: "ceo", Kind: KindPerson}); err != nil {
		t.Fatal(err)
	}
	k := keptQuestionCtx(keep)
	rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run","arguments":{"href":"","control":"batch","input":{"operations":[{"resource":"verdicts","op":"create","body":{"body":"x"}}]}}}}`
	post := func(ctx context.Context) string {
		req := httptest.NewRequestWithContext(ctx, "POST", "/mcp", strings.NewReader(rpc))
		req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		return w.Body.String()
	}
	if got := post(model.WithActor(t.Context(), model.Actor{ID: "ceo", Kind: KindPerson})); !strings.Contains(got, `201`) {
		t.Fatalf("the probe does not reach the API through /mcp with an ordinary context: %s", got)
	}
	if got := post(k); strings.Contains(got, `"status":201`) || !strings.Contains(got, `403`) {
		t.Errorf("a request from the context of a question through /mcp: %s", got)
	}
}

// A rule that keeps the context of a question cannot make a request from it as the principal of the question: not through ServeHTTP of an
// app with no authentication, which would trust the actor of the context, and not through the api of a handler.
func TestTheContextOfAQuestionNeverActs(t *testing.T) {
	t.Parallel()
	var apiCode atomic.Int32
	keep := keepBody()
	h := Handler{Name: "acts", Resources: []string{"portal"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
		k := keptQuestionCtx(keep)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequestWithContext(k, "POST", "/verdicts", strings.NewReader(`{"body":"x"}`)))
		apiCode.Store(int32(w.Code))
		return nil
	}}
	a, err := pgNew(t, []Interface{Verdict{}, Portal{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), withHandler(h))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	ceo := Principal{Actor: "ceo", Kind: KindPerson}
	if err := Allowed(a.carry(t.Context()), Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": keep}}, ceo); err != nil {
		t.Fatal(err)
	}
	k := keptQuestionCtx(keep)
	req := httptest.NewRequestWithContext(k, "POST", "/verdicts", strings.NewReader(`{"body":"x"}`))
	req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Errorf("a request made from the context of a question answered %d %s, want 403", w.Code, w.Body)
	}
	if c, b := asUser(a, "ann", "POST", "/portals", `{"title":"t"}`); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	until(t, "the handler to run", func() bool { return apiCode.Load() != 0 })
	if apiCode.Load() != 403 {
		t.Errorf("the api of a handler took the context of a question: %d", apiCode.Load())
	}
}

// A question has the shape of a real request of its operation: a rule's scope with no record to test is not a yes.
func TestAllowedRefusesWhatNoRealRequestIs(t *testing.T) {
	t.Parallel()
	f := newAuth(t, verdictVerifier, []Interface{Verdict{}, Portal{}})
	ctx := f.app.carry(t.Context())
	p := Principal{Actor: "a", Kind: KindPerson}
	rec := map[string]any{"body": "x"}
	q := func(op Op, old, new map[string]any) Request {
		return Request{Resource: "verdict", Op: op, Old: old, New: new}
	}
	for name, c := range map[string]struct {
		req Request
		ok  bool
	}{
		"get":                      {q(OpGet, rec, nil), true},
		"update":                   {q(OpUpdate, rec, rec), true},
		"patch":                    {q(OpPatch, rec, rec), true},
		"delete":                   {q(OpDelete, rec, nil), true},
		"restore":                  {q(OpRestore, rec, nil), true},
		"create":                   {q(OpCreate, nil, rec), true},
		"list":                     {q(OpList, nil, nil), true},
		"get of no record":         {q(OpGet, nil, nil), false},
		"delete of no record":      {q(OpDelete, nil, nil), false},
		"restore of no record":     {q(OpRestore, nil, nil), false},
		"update of no old":         {q(OpUpdate, nil, rec), false},
		"update of no new":         {q(OpUpdate, rec, nil), false},
		"patch of no new":          {q(OpPatch, rec, nil), false},
		"create with an old":       {q(OpCreate, rec, rec), false},
		"create of no new":         {q(OpCreate, nil, nil), false},
		"list with an old":         {q(OpList, rec, nil), false},
		"list with a new":          {q(OpList, nil, rec), false},
		"get with a new":           {q(OpGet, rec, rec), false},
		"delete with a new":        {q(OpDelete, rec, rec), false},
		"a move on a create":       {Request{Resource: "verdict", Op: OpCreate, New: rec, Action: "m"}, false},
		"deleted ones on a delete": {Request{Resource: "verdict", Op: OpDelete, Old: rec, IncludeDeleted: true}, false},
		"writers on a create":      {Request{Resource: "verdict", Op: OpCreate, New: rec, Writers: []Author{{Actor: "a"}}}, false},
		"writers on a list":        {Request{Resource: "verdict", Op: OpList, Writers: []Author{{Actor: "a"}}}, false},
		"an outer chain":           {Request{Resource: "verdict", Op: OpCreate, New: rec, Outer: &Request{Actor: "boss", Kind: KindPerson}}, false},
		// a caller's mark is dropped, not refused: the plain create is asked (TestAllowedDropsACallersMarkAndZ0sOwnQuestionKeepsIt)
		"a handler name": {Request{Resource: "verdict", Op: OpCreate, New: rec, Handler: "h"}, true},
		"an unknown op":  {Request{Resource: "verdict", Op: "frob", Old: rec, New: rec}, false},
	} {
		if err := Allowed(ctx, c.req, p); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok=%v", name, err, c.ok)
		}
	}
}

// A hook of a real request that asks takes no second connection: with a pool smaller than the callers every request is answered (a View of
// its own would wait for a connection the request holds).
//
//testhygiene:serial writes portalAnswers, package state other tests share
func TestAllowedFromAHookTakesNoSecondConnection(t *testing.T) {
	portalAnswers.got = map[string]error{}
	schemas := []Interface{Verdict{}, Portal{}}
	cfg, err := pgxpool.ParseConfig(scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	if _, err := pool.Exec(t.Context(), seededDDL(t, schemas)); err != nil {
		t.Fatal(err)
	}
	a, err := New(schemas, append(allowAllSeed(schemas), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	var wg sync.WaitGroup
	var bad atomic.Int32
	for range 16 { // 4 times the pool
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(model.WithActor(t.Context(), model.Actor{ID: "u", Kind: KindPerson}), pgtest.Patience) // a deadlock on the pool would wait for ever
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, "POST", "/portals", strings.NewReader(`{"title":"read"}`))
			req.Host, req.Header = "localhost", http.Header{"Content-Type": {"application/json"}}
			w := httptest.NewRecorder()
			a.ServeHTTP(w, req)
			if w.Code != 201 {
				bad.Add(1)
			}
		})
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Errorf("%d of 16 requests whose hook asks were not answered 201 (pool of 4)", bad.Load())
	}
}

// The context a rule kept from a question reaches no code of the app that reads a principal: not the middleware (which a module's
// password, e-mail and key paths are), not a public handler, on an app with or without WithAuth and WithAnonymous. App.ServeHTTP refuses it
// first; the visitor and the public paths drop the principal as well, which a call that skips ServeHTTP shows.
func TestTheContextOfAQuestionReachesNoMiddleware(t *testing.T) {
	t.Parallel()
	seen := make(chan string, 8)
	probe := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFrom(r.Context())
			seen <- map[bool]string{true: p.Actor, false: ""}[ok]
			next.ServeHTTP(w, r)
		})
	}
	public := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFrom(r.Context())
		seen <- map[bool]string{true: "public:" + p.Actor, false: ""}[ok]
	})
	ceo := Principal{Actor: "ceo", Kind: KindPerson, Scopes: []string{"any:scope"}, Claims: map[string]any{"token_id": "forged"}}
	for name, opts := range map[string][]Option{
		"no auth":            {WithMiddleware(probe), plugPublic(public, "/pub")},
		"auth and anonymous": {WithAuth(authRes, verdictVerifier, "https://idp.example.com"), WithAnonymous(), WithMiddleware(probe), plugPublic(public, "/pub")},
		"auth, no anonymous": {WithAuth(authRes, verdictVerifier, "https://idp.example.com"), WithMiddleware(probe), plugPublic(public, "/pub")},
	} {
		t.Run(name, func(t *testing.T) {
			// the tables of Verdict and Portal; Article has none, so it is closed
			a, err := pgNew(t, []Interface{Verdict{}, Portal{}, Article{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), opts...)...)
			if err != nil {
				t.Fatal(err)
			}
			after(t, a.Close)
			keep := keepBody()
			if err := Allowed(a.carry(t.Context()), Request{Resource: "verdict", Op: OpCreate, New: map[string]any{"body": keep}}, ceo); err != nil {
				t.Fatal(err)
			}
			k := keptQuestionCtx(keep)
			for len(seen) > 0 {
				<-seen
			}
			for _, path := range []string{"/verdicts", "/pub"} {
				for _, entry := range []struct {
					name string
					h    http.Handler
					want int
				}{{"ServeHTTP", a, 403}, {"the chain", a.h, 0}} {
					if entry.want == 0 && name == "no auth" {
						continue // with no authentication the chain trusts the context it is given; only ServeHTTP, the one public entry, stands before it
					}
					req := httptest.NewRequestWithContext(k, "GET", path, nil)
					req.Host = "localhost"
					w := httptest.NewRecorder()
					entry.h.ServeHTTP(w, req)
					if entry.want != 0 && w.Code != entry.want {
						t.Errorf("%s %s: %d, want %d", entry.name, path, w.Code, entry.want)
					}
					if entry.want != 0 && len(seen) != 0 {
						t.Errorf("%s %s: the middleware ran for a question's context", entry.name, path)
					}
					// a call that skips ServeHTTP: no code that reads a principal sees p (the chain answers 401 where it needs a token)
					for len(seen) > 0 {
						if got := <-seen; got != "" && got != "public:" {
							t.Errorf("%s %s: the app's code saw the principal %q", entry.name, path, got)
						}
					}
				}
			}
		})
	}
}

// A context that carries a principal (and is no question's) reaches no middleware and no public handler on a public path: z0's own public
// paths (/healthz, /_explorer, the metadata), under WithAuth, and the paths of WithPublic, with and without it. A path of the API keeps
// the principal it is given only through the authentication that made it. A principal a middleware puts in the context does not reach the
// public handler either.
func TestAPublicPathSeesNoPrincipalOfTheContext(t *testing.T) {
	t.Parallel()
	seen := make(chan string, 8)
	name := func(ctx context.Context) string {
		if p, ok := PrincipalFrom(ctx); ok {
			return p.Actor
		}
		return "-"
	}
	probe := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen <- "middleware:" + name(r.Context())
			if r.URL.Path == "/pub" { // a middleware that authenticates by its own means and puts a principal in the context
				r = r.WithContext(authConfig{}.into(r.Context(), Principal{Actor: "mw", Kind: KindPerson}))
			}
			next.ServeHTTP(w, r)
		})
	}
	public := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen <- "public:" + name(r.Context()) })
	for _, withAuth := range []bool{false, true} {
		opts := []Option{WithMiddleware(probe), plugPublic(public, "/pub")}
		paths := []string{"/pub"}
		if withAuth {
			opts = append(opts, WithAuth(authRes, verdictVerifier, "https://idp.example.com"))
			paths = append(paths, "/healthz", "/_explorer", "/.well-known/oauth-protected-resource")
		}
		a, err := pgNew(t, []Interface{Verdict{}, Portal{}}, append(allowAllSeed([]Interface{Verdict{}, Portal{}}), opts...)...)
		if err != nil {
			t.Fatal(err)
		}
		after(t, a.Close)
		for _, path := range paths {
			ctx := authConfig{}.into(t.Context(), Principal{Actor: "ceo", Kind: KindPerson, Scopes: []string{"any:scope"}, Claims: map[string]any{"token_id": "forged"}})
			req := httptest.NewRequestWithContext(ctx, "GET", path, nil)
			req.Host = "localhost"
			a.ServeHTTP(httptest.NewRecorder(), req)
			for len(seen) > 0 {
				if got := <-seen; got == "middleware:ceo" || got == "public:ceo" || got == "public:mw" {
					t.Errorf("auth %v, %s: %s saw the principal of the context", withAuth, path, got)
				}
			}
		}
	}
}

// ---- allowed_in ----

// AllowedIn asks the rules through a transaction the caller opened: the question takes no connection of the pool, so a caller that holds the only one
// (a module's issue, which a pool of n deadlocks under n concurrent callers if its question takes a second) is answered; Allowed from the same
// place waits for a connection that is never free.
//
// Law: SessionAsk.asked_keeps_cut
func TestAllowedInTakesNoSecondConnection(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Order{}}
	opts := allowAllSeed(schemas)
	cfg, err := pgxpool.ParseConfig(pgDB(t, schemas, opts...))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	app, err := newApp(context.Background(), resourcesOf(t, schemas...), envOf(), io.Discard, newConfig(append(opts, WithPool(pool))))
	if err != nil {
		t.Fatal(err)
	}
	after(t, app.Close)

	ctx := app.carry(context.Background())
	who := Principal{Actor: "ann", Kind: KindPerson}
	req := Request{Resource: "order", Op: OpCreate, New: map[string]any{}}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable}) // the one connection
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := allowedIn(ctx, tx, req, who); err != nil {
		t.Errorf("AllowedIn with the only connection held by its transaction: %v", err)
	}
	for name, q := range map[string]Request{"a resource that is not there": {Resource: "ghost", Op: OpCreate, New: map[string]any{}}, "a shape no request has": {Resource: "order", Op: OpCreate}} {
		if err := allowedIn(ctx, tx, q, who); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
	}
	if err := allowedIn(context.Background(), tx, req, who); !errors.Is(err, ErrForbidden) {
		t.Errorf("a context that is no app's: %v, want a refusal", err)
	}
	var noTx pgx.Tx
	if err := allowedIn(ctx, noTx, req, who); !errors.Is(err, ErrForbidden) { // a refusal, never a panic on the nil transaction
		t.Errorf("a nil transaction: %v, want a refusal", err)
	}
	// the control: the same question through Allowed needs a connection of its own, and the transaction holds the only one
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if err := Allowed(short, req, who); err == nil || errors.Is(err, ErrForbidden) {
		t.Errorf("Allowed with the only connection held: %v, want a failure to ask that is no refusal", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := Allowed(ctx, req, who); err != nil {
		t.Errorf("Allowed after the transaction ended: %v", err)
	}
}

// ---- allowed_numbers ----

// Till has no table and one Int field: z0.Allowed is asked of records a Go caller builds.
type Till struct{ Schema }

func (Till) Fields() []Field { return []Field{Int("total")} }
func (Till) Unstored() bool  { return true }

// z0.Allowed takes a record a Go caller builds as the JSON body a client would send: a number of any Go kind in an Int field is
// judged as that number (it panicked on a Go int), in New and in an Old no store holds; a Go string there answers as the same string
// in a JSON body, a value JSON cannot hold is a refusal, and nothing panics.
func TestAllowedTakesGoNumbersAsTheJSONBody(t *testing.T) {
	t.Parallel()
	seed := []byte(`[{"name":"tills","resource":"till","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[` +
		`{"key":"small","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$new.total","lt":100}]},"then":{"effect":"allow"}},` +
		`{"key":"was-small","when":{"all":[{"field":"$request.action","eq":"update"},{"field":"$old.total","lt":100}]},"then":{"effect":"allow"}}]}}]`)
	a, err := pgNew(t, []Interface{Till{}}, FixtureTables(seed))
	if err != nil {
		t.Fatal(err)
	}
	ctx := a.carry(t.Context())
	ann := Principal{Actor: "ann", Kind: KindPerson}
	ask := func(op Op, old, nu map[string]any) error {
		return Allowed(ctx, Request{Resource: "till", Op: op, Old: old, New: nu}, ann)
	}
	for _, c := range []struct {
		name       string
		small, big any
	}{
		{"json.Number", json.Number("5"), json.Number("500")},
		{"int", 5, 500},
		{"int64", int64(5), int64(500)},
		{"uint16", uint16(5), uint16(500)},
		{"float64", 5.0, 500.0},
	} {
		for v, want := range map[any]bool{c.small: true, c.big: false} {
			if err := ask(OpCreate, nil, map[string]any{"total": v}); (err == nil) != want || err != nil && !errors.Is(err, ErrForbidden) {
				t.Errorf("%s: a create of total %v: %v, want allowed %v", c.name, v, err, want)
			}
			if err := ask(OpUpdate, map[string]any{"id": "t1", "total": v}, map[string]any{"total": json.Number("1")}); (err == nil) != want || err != nil && !errors.Is(err, ErrForbidden) {
				t.Errorf("%s: an update of a till of total %v: %v, want allowed %v", c.name, v, err, want)
			}
		}
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(`{"total":"5"}`), &body); err != nil {
		t.Fatal(err)
	}
	asJSON, asGo := ask(OpCreate, nil, body), ask(OpCreate, nil, map[string]any{"total": "5"})
	if !errors.Is(asJSON, ErrForbidden) || !errors.Is(asGo, ErrForbidden) {
		t.Errorf("a string in an Int field: %v from a JSON body, %v from Go; want both refused", asJSON, asGo)
	}
	for name, v := range map[string]any{"an infinity": math.Inf(1), "a channel": make(chan int)} {
		if err := ask(OpCreate, nil, map[string]any{"total": v}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s in New: %v, want a refusal", name, err)
		}
		if err := ask(OpUpdate, map[string]any{"id": "t1", "total": v}, map[string]any{"total": 1}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s in Old: %v, want a refusal", name, err)
		}
	}
}

// ---- allowed_stored ----

// Stash is a record its owner alone may use (the rows read the stored field).
type Stash struct{ Schema }

// stashID is the typed id an app may keep for a stash.
type stashID string

func (Stash) Fields() []Field { return []Field{String("owner").MaxLen(20)} }

func init() { rowsOf[reflect.TypeOf(Stash{})] = ownRows("owner") }

// storedWorld is an app over PostgreSQL whose token is the actor's id, and what a test needs to make records and to ask about them.
type storedWorld struct {
	t   *testing.T
	app *App
}

func newStoredWorld(t *testing.T, schemas ...Interface) storedWorld {
	t.Helper()
	asToken := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: tok, Kind: KindPerson, Audience: bothAud, Claims: map[string]any{"token_kind": "person"}}, nil
	}
	return storedWorld{t, newAuth(t, asToken, schemas).app}
}

// call is a request of the actor tok; it answers the status, the id of the record in the body and its ETag.
func (w storedWorld) call(tok, method, path, body, match string) (int, string, string) {
	w.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host, req.Header = "localhost", http.Header{"Authorization": {"Bearer " + tok}, "Content-Type": {"application/json"}}
	if method == "PATCH" {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	if match != "" {
		req.Header.Set("If-Match", match)
	}
	rec := httptest.NewRecorder()
	w.app.ServeHTTP(rec, req)
	var out struct{ ID string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out.ID, rec.Header().Get("ETag")
}

// do is a request that must answer want, with the If-Match of the record as it is now when path names one.
func (w storedWorld) do(tok, method, path, body string, want int) string {
	w.t.Helper()
	match := ""
	if method == "PATCH" || method == "DELETE" || strings.HasSuffix(path, "/restore") {
		_, _, match = w.call(tok, "GET", strings.TrimSuffix(path, "/restore"), "", "")
	}
	code, id, _ := w.call(tok, method, path, body, match)
	if code != want {
		w.t.Fatalf("%s %s by %s: %d, want %d", method, path, tok, code, want)
	}
	return id
}

// ask is z0.Allowed of req for the person actor.
func (w storedWorld) ask(actor string, req Request) error {
	w.t.Helper()
	err := Allowed(w.app.carry(w.t.Context()), req, Principal{Actor: actor, Kind: KindPerson})
	if err != nil && !errors.Is(err, ErrForbidden) {
		w.t.Fatalf("%s asks %+v: %v", actor, req, err)
	}
	return err
}

func (w storedWorld) expect(name, actor string, req Request, yes bool) {
	w.t.Helper()
	if err := w.ask(actor, req); (err == nil) != yes {
		w.t.Errorf("%s: %v, want yes=%v", name, err, yes)
	}
}

// Allowed judges the record the store holds, once: Old (and a masked or stale copy of it, which a flow's step passes) says only which record.
func TestAllowedJudgesTheStoredRecordNotTheGivenOld(t *testing.T) {
	t.Parallel()
	w := newStoredWorld(t, Stash{})
	mine, bobs := w.do("ann", "POST", "/stashes", `{"owner":"ann"}`, 201), w.do("bob", "POST", "/stashes", `{"owner":"bob"}`, 201)
	raw, ok := model.UUIDBytes(bobs)
	if !ok {
		t.Fatalf("%s is no id", bobs)
	}
	bobBytes := [16]byte(raw)
	old := func(id, owner string) map[string]any { return map[string]any{"id": id, "owner": owner} }
	for _, c := range []struct {
		name, actor string
		req         Request
		yes         bool
	}{
		{"get, stored ann's, claimed bob's, by ann", "ann", Request{Op: OpGet, Old: old(mine, "bob")}, true},
		{"get, stored ann's, claimed bob's, by bob", "bob", Request{Op: OpGet, Old: old(mine, "bob")}, false},
		{"get, stored ann's, the field masked out of Old", "ann", Request{Op: OpGet, Old: map[string]any{"id": mine}}, true},
		{"get, stored bob's, claimed ann's, by ann", "ann", Request{Op: OpGet, Old: old(bobs, "ann")}, false},
		{"delete, stored ann's, claimed bob's, by ann", "ann", Request{Op: OpDelete, Old: old(mine, "bob")}, true},
		{"update, stored ann's, claimed bob's, by ann", "ann", Request{Op: OpUpdate, Old: old(mine, "bob"), New: map[string]any{"owner": "ann"}}, true},
		{"update, stored ann's, leaving ann", "ann", Request{Op: OpUpdate, Old: old(mine, "ann"), New: map[string]any{"owner": "bob"}}, false},
		{"update, stored bob's, claimed ann's, by ann", "ann", Request{Op: OpUpdate, Old: old(bobs, "ann"), New: map[string]any{"owner": "ann"}}, false},
		// a patch is the stored record with New laid over it: what Old and New hide of the record is unchanged (a flow's step asks with the masked read)
		{"patch, stored ann's, Old and New hold the id only", "ann", Request{Op: OpPatch, Old: map[string]any{"id": mine}, New: map[string]any{"id": mine}}, true},
		{"patch, stored ann's, the patch leaves ann", "ann", Request{Op: OpPatch, Old: map[string]any{"id": mine}, New: map[string]any{"id": mine, "owner": "bob"}}, false},
		{"patch, stored bob's, Old and New hold the id only, by ann", "ann", Request{Op: OpPatch, Old: map[string]any{"id": bobs}, New: map[string]any{"id": bobs}}, false},
		// an id that is not text names no stored record: the question is refused, never judged on the Old it carries
		{"get, bob's id as a named string type, Old says ann's", "ann", Request{Op: OpGet, Old: map[string]any{"id": stashID(bobs), "owner": "ann"}}, false},
		{"get, bob's id as 16 bytes, Old says ann's", "ann", Request{Op: OpGet, Old: map[string]any{"id": bobBytes, "owner": "ann"}}, false},
		{"get, ann's id as a named string type, by ann", "ann", Request{Op: OpGet, Old: map[string]any{"id": stashID(mine), "owner": "ann"}}, false},
	} {
		c.req.Resource = "stash"
		w.expect(c.name, c.actor, c.req, c.yes)
	}
}

// A deleted record is refused unless a restore or a get that sets IncludeDeleted asks; then it is judged as stored, as the list of the
// deleted ones answers.
func TestAllowedOfADeletedRecordWithIncludeDeletedJudgesIt(t *testing.T) {
	t.Parallel()
	w := newStoredWorld(t, Stash{})
	id := w.do("ann", "POST", "/stashes", `{"owner":"ann"}`, 201)
	w.do("ann", "DELETE", "/stashes/"+id, "", 204)
	claimed := map[string]any{"id": id, "owner": "bob"}
	for _, c := range []struct {
		name, actor string
		req         Request
		yes         bool
	}{
		{"get", "ann", Request{Op: OpGet, Old: claimed}, false},
		{"get with the deleted ones, by ann", "ann", Request{Op: OpGet, IncludeDeleted: true, Old: claimed}, true},
		{"get with the deleted ones, by bob", "bob", Request{Op: OpGet, IncludeDeleted: true, Old: claimed}, false},
		{"update", "ann", Request{Op: OpUpdate, Old: claimed, New: map[string]any{"owner": "ann"}}, false},
		{"restore, by ann", "ann", Request{Op: OpRestore, Old: claimed}, true},
		{"restore, by bob", "bob", Request{Op: OpRestore, Old: claimed}, false},
	} {
		c.req.Resource = "stash"
		w.expect(c.name, c.actor, c.req, c.yes)
	}
}

// A stored record's writers are the stored ones, whatever the question says: Alice wrote a part of the folio, so she may not approve it,
// though the question names no writer or other ones.
func TestAllowedWithStaleWritersJudgesTheStoredWriters(t *testing.T) {
	t.Parallel()
	w := newStoredWorld(t, Folio{}, FolioLine{})
	f := w.do("carol", "POST", "/folios", `{"title":"t"}`, 201)
	w.do("carol", "PATCH", "/folios/"+f, `{"status":"submitted"}`, 200)
	w.do("alice", "PATCH", "/folios/"+f, `{"title":"u"}`, 200)
	submitted := map[string]any{"id": f, "status": "submitted"}
	approved := map[string]any{"id": f, "status": "approved"}
	for _, c := range []struct {
		name, actor string
		writers     []Author
		yes         bool
	}{
		{"alice, no writers named", "alice", nil, false},
		{"alice, the writers omit her", "alice", []Author{{Actor: "carol"}}, false},
		{"carol, the writers name dan only", "carol", []Author{{Actor: "dan"}}, false},
		{"dan wrote nothing, the question says he did", "dan", []Author{{Actor: "dan"}}, true},
		{"dan, no writers named", "dan", nil, true},
	} {
		w.expect(c.name, c.actor, Request{Resource: "folio", Op: OpPatch, Action: "approve", Old: submitted, New: approved, Writers: c.writers}, c.yes)
	}
}

// An Unstored resource has no record to read: a get with IncludeDeleted and a restore are judged on the record given (no read of a table
// that is not there).
func TestAllowedOfAnUnstoredResourceReadsNoTable(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Lobby{}, Mailing{}}, FixtureTables(lobbySeed(allowRow)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	old := map[string]any{"id": "6f1c2c1e-9c0b-4a8e-9a43-0d6b3f7a1b2c", "title": "x"}
	for _, req := range []Request{{Op: OpGet, IncludeDeleted: true, Old: old}, {Op: OpRestore, Old: old}, {Op: OpDelete, Old: old}} {
		req.Resource = "lobby"
		if err := Allowed(a.carry(t.Context()), req, Principal{Actor: "ann", Kind: KindPerson}); err != nil {
			t.Errorf("%s: %v", req.Op, err)
		}
	}
}

// The question's new record of a patch is the one the real write makes: the caller's system keys stripped, version one more, updated_* of the
// asked writer. A row on a stamp of the new record answers the question as it answers the real PATCH.
func TestAllowedOfAPatchJudgesTheNewRecordTheWriteMakes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, cond string
		sent       map[string]any // the caller's New; the real PATCH sends the note alone, as the real write strips the rest
		yes        bool
	}{
		{"version below 2", `{"field":"$new.version","lt":2}`, nil, false},
		{"version as the old one", `{"field":"$new.version","eq":{"ref":"$old.version"}}`, nil, false},
		{"updated_at as the old one", `{"field":"$new.updated_at","eq":{"ref":"$old.updated_at"}}`, nil, false},
		{"version is 2", `{"field":"$new.version","eq":2}`, nil, true},
		{"version is 2, the caller sends version 1", `{"field":"$new.version","eq":2}`, map[string]any{"version": 1}, true},
		{"version is 1, the caller sends version 1", `{"field":"$new.version","eq":1}`, map[string]any{"version": 1}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a, ts := postgresAppWith(t, nil, []Interface{Wslip{}}, wSeed(wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "", c.cond)))
			id := newWslip(t, ts, wBody)
			_, h, _ := hdo(t, "GET", ts.URL+"/wslips/"+id, "")
			note := map[string]any{"note": "m"}
			maps.Copy(note, c.sent)
			err := Allowed(a.carry(t.Context()), Request{Resource: "wslip", Op: OpPatch, Old: map[string]any{"id": id}, New: note}, Principal{Actor: "ann", Kind: KindPerson})
			real, _, out := hdo(t, "PATCH", ts.URL+"/wslips/"+id, `{"note":"m"}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag"))
			if (err == nil) != c.yes || (real == 200) != c.yes || !c.yes && real != 403 {
				t.Errorf("Allowed: %v, real PATCH: %d %.80s; want yes=%v from both", err, real, out, c.yes)
			}
		})
	}
}

// ---- allowed_undetermined ----

// z0.Allowed tells "no row decided" (ErrUndetermined, which also matches ErrForbidden) from "a row refused" (ErrForbidden only).
func TestAllowedUndetermined(t *testing.T) {
	t.Parallel()
	const (
		denyCreate = `{"key":"no-create","when":{"all":[{"field":"$request.action","eq":"create"}]},"then":{"effect":"deny"}}`
		allowGet   = `{"key":"gets","when":{"all":[{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
	)
	ask := Request{Resource: "lobby", Op: OpCreate, New: map[string]any{"title": "x"}}
	ann := Principal{Actor: "ann", Kind: KindPerson}
	for _, c := range []struct {
		name                 string
		opts                 []Option
		forbidden, undecided bool
	}{
		{"no table in force", nil, true, true},
		{"no row matches the request", []Option{FixtureTables(lobbySeed(allowGet))}, true, true},
		{"a table with no row", []Option{FixtureTables(lobbySeed())}, true, true},
		{"a deny row matches", []Option{FixtureTables(lobbySeed(denyCreate, anyoneCreates))}, true, false},
		{"an allow row matches", []Option{FixtureTables(lobbySeed(anyoneCreates))}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := seededOn(t, "postgres", c.opts...)
			err := Allowed(a.carry(t.Context()), ask, ann)
			if got := errors.Is(err, ErrForbidden); got != c.forbidden {
				t.Errorf("ErrForbidden: %v, want %v (%v)", got, c.forbidden, err)
			}
			if got := errors.Is(err, ErrUndetermined); got != c.undecided {
				t.Errorf("ErrUndetermined: %v, want %v (%v)", got, c.undecided, err)
			}
			if c.forbidden != (err != nil) {
				t.Errorf("error %v, want an error: %v", err, c.forbidden)
			}
		})
	}
}

// ---- condition_bind ----

// A GrantOrder is read by a manager of its region: a row of grantRows for each manager reads the region of the record, as data.
type GrantOrder struct{ Schema }

func (GrantOrder) Fields() []Field {
	return []Field{String("region").MaxLen(10).Filter().Optional(), Decimal("amount", 10, 2).Optional()}
}

// grantRows: the admin does anything; a manager gets and lists the orders of the one region it manages, and creates nothing.
const grantRows = `[{"key":"admin","when":{"field":"$actor.id","eq":"admin"},"then":{"effect":"allow"}},` +
	`{"key":"mgr-x","when":{"all":[{"field":"$actor.id","eq":"mgr-x"},{"field":"$request.action","in":["get","list"]},{"field":"region","eq":"x"}]},"then":{"effect":"allow"}},` +
	`{"key":"mgr-y","when":{"all":[{"field":"$actor.id","eq":"mgr-y"},{"field":"$request.action","in":["get","list"]},{"field":"region","eq":"y"}]},"then":{"effect":"allow"}},` +
	`{"key":"mgr-not-y","when":{"all":[{"field":"$actor.id","eq":"mgr-not-y"},{"field":"$request.action","in":["get","list"]},{"field":"region","ne":"y"}]},"then":{"effect":"allow"}}]`

// The row of a manager of region x lists, reads and refuses by the scope the compiler makes of it: only region x's orders come back, a
// region y order is not found, and neither is one with no region, whose comparison is NULL in the list as in the get. The stores agree on any such filter (the BoundCondition store suite).
func TestGrantConditionScopesTheOrdersOfARegion(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{GrantOrder{}}, append(allowAllSeed([]Interface{GrantOrder{}}), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	do := func(user, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	ids := map[string]string{}
	for _, r := range []string{"x", "y", "x"} {
		c, b := do("admin", "POST", "/grant_orders", `{"region":"`+r+`"}`)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		ids[r+string(rune('0'+len(ids)))] = idOf(t, b)
	}
	c, b := do("admin", "POST", "/grant_orders", `{}`) // of no region: the row is neither true nor false of it
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	ids["none"] = idOf(t, b)
	for _, who := range []string{"mgr-x", "mgr-not-y"} { // of x, and of every region but y: an order of none is in neither
		_, list := do(who, "GET", "/grant_orders", "")
		if n := strings.Count(list, `"region":"x"`); n != 2 || strings.Count(list, `"id":`) != 2 {
			t.Errorf("%s lists %d orders of x, want the two alone: %s", who, n, list)
		}
		for k, id := range ids {
			want := 404
			if strings.HasPrefix(k, "x") {
				want = 200
			}
			if c, _ := do(who, "GET", "/grant_orders/"+id, ""); c != want {
				t.Errorf("%s reads the order %s: %d, want %d", who, k, c, want)
			}
		}
	}
}

// ---- decisions_core ----

// TestCoreServesTheDecisionTablesWithoutAModule: an app of its own resources, with no module, has core's two decision resources:
// under an open rule each lists its records; under none, they and a resource with neither a table in force nor a Policy answer 403.
func TestCoreServesTheDecisionTablesWithoutAModule(t *testing.T) {
	t.Parallel()
	_, open := postgresApp(t, []Interface{Bare{}}, withOpenRules())
	for _, p := range []string{"/decisions", "/decision_versions"} {
		if code, _, body := hdo(t, "GET", open.URL+p, ""); code != 200 {
			t.Errorf("GET %s under an open rule: %d %.200s", p, code, body)
		}
	}
	_, closed := postgresApp(t, []Interface{Bare{}})
	for _, p := range []string{"/decisions", "/decision_versions", "/bares"} {
		if code, _, body := hdo(t, "GET", closed.URL+p, ""); code != 403 {
			t.Errorf("GET %s with no table in force and no Policy: %d %.200s, want 403", p, code, body)
		}
	}
}

// ---- last_owner ----

// A Lodge titled "last" stands for the last live owner: a rule of the database (lodgeLastOwner) raises core's SQLSTATE of the last owner on its
// delete, as contrib/identity's trigger does on a user's.
type Lodge struct{ Schema }

func (Lodge) Fields() []Field { return []Field{String("title"), String("owner")} }

// The rows of a lodge are Vestibule's and one more: dan may delete any lodge and get none.
func init() {
	rowsOf[reflect.TypeOf(Lodge{})] = strings.TrimSuffix(vestibuleRows, "]") +
		`,{"key":"dan-deletes","when":{"all":[{"field":"$actor.id","eq":"dan"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}]`
}

// lodgeLastOwner is the rule: the delete of a lodge titled "last" raises Z0O01.
const lodgeLastOwner = `CREATE FUNCTION lodge_last() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF OLD.title = 'last' THEN RAISE EXCEPTION 'the last one' USING ERRCODE = 'Z0O01'; END IF;
  RETURN NEW; END $$;
CREATE TRIGGER lodge_last BEFORE UPDATE OF deleted_at ON lodges FOR EACH ROW WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL)
  EXECUTE FUNCTION lodge_last()`

// The SQLSTATE of the last owner is answered 409 last_owner, in REST and in /batch, and nothing is stored. The rule runs in the write's statement,
// after the rows: a caller they refuse gets their refusal, and a caller who cannot get the record its 404, the same answers as for a delete the
// rule lets through; a caller whose rows allow the delete and not the get (dan) gets the 409. A Go caller of Do gets ErrLastOwner.
func TestARuleOfTheLastOwnerIsA409AfterTheRows(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Lodge{}}
	seed := allowAllSeed(schemas)
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, seed...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	pool, err := pgxpool.New(context.Background(), fromDDL(t, out.String(), lodgeLastOwner))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(seed, WithPool(pool), withTuning(tuneOf(t)))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	do := func(method, path, actor, body string) (int, string) {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if method == "DELETE" {
			r.Header.Set("If-Match", `"1"`)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w.Code, w.Body.String()
	}
	made := func(actor, title string) string {
		code, body := do("POST", "/lodges", actor, `{"title":"`+title+`","owner":"`+actor+`"}`)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
			t.Fatalf("%s makes a lodge: %d %s", actor, code, body)
		}
		return rec.ID
	}
	annLast, annFine, bobLast, bobFine := made("ann", "last"), made("ann", "fine"), made("bob", "last"), made("bob", "fine")
	for _, c := range []struct{ name, actor, last, fine string }{{"the rule refuses", "cal", annLast, annFine}, {"outside the scope", "ann", bobLast, bobFine}} {
		want, wbody := do("DELETE", "/lodges/"+c.fine, c.actor, "")
		got, body := do("DELETE", "/lodges/"+c.last, c.actor, "")
		if got != want || got < 400 || strings.Contains(body, "last_owner") {
			t.Errorf("%s: %d %s, want the answer %d %s", c.name, got, body, want, wbody)
		}
	}
	if code, body := do("DELETE", "/lodges/"+annLast, "ann", ""); code != 409 || !strings.Contains(body, `"last_owner"`) {
		t.Errorf("the rows allow the delete of the last: %d %s, want 409 last_owner", code, body)
	}
	if code, body := do("GET", "/lodges/"+annLast, "dan", ""); code < 400 {
		t.Fatalf("dan gets the lodge: %d %s, want a refusal", code, body)
	}
	if code, body := do("DELETE", "/lodges/"+annLast, "dan", ""); code != 409 || !strings.Contains(body, `"last_owner"`) {
		t.Errorf("rows that allow the delete and not the get: %d %s, want 409 last_owner", code, body)
	}
	batch := `{"operations":[{"resource":"lodges","op":"delete","id":"` + annFine + `","if_match":1},{"resource":"lodges","op":"delete","id":"` + annLast + `","if_match":1}]}`
	if code, body := do("POST", "/batch", "ann", batch); code != 409 || !strings.Contains(body, `"last_owner"`) {
		t.Errorf("a /batch that deletes the last: %d %s, want 409 last_owner", code, body)
	}
	for _, id := range []string{annLast, annFine} {
		if code, body := do("GET", "/lodges/"+id, "ann", ""); code != 200 {
			t.Errorf("a refused delete was stored: %d %s", code, body)
		}
	}
	err = Do(a.Context(context.Background()), As(Principal{Actor: "ann", Kind: KindPerson}), func(tx Tx) error { _, e := tx.Delete("lodge", annLast); return e })
	if !errors.Is(err, ErrLastOwner) {
		t.Errorf("a Do's delete of the last: %v, want ErrLastOwner", err)
	}
}

// ---- owner_declare ----

// The deploy declares the owners (Z0_OWNER, else WithDecisionTables), once per set, at the first step of the start; nothing operates.
// Each test names the item of the PostgreSQL list of the Lean law (z0-laws Kinds.lean, D1 to D9) it carries. Core alone: owners are actor ids.

// ownerStart starts the app of initSchemas over the database u with Z0_OWNER=owners and the options given (no seed of its own), and says
// what it wrote on stderr. The app is closed with the test.
func ownerStart(t *testing.T, u, owners string, opts ...Option) (*App, string, error) {
	t.Helper()
	rs, err := resources(initSchemas)
	if err != nil {
		t.Fatal(err)
	}
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owners), &e, newConfig(opts))
	if a != nil {
		after(t, a.Close)
	}
	return a, e.String(), err
}

// mustStart is ownerStart that fails the test on an error, with the app's own table (Alpha) as its seed.
func mustStart(t *testing.T, u, owners string, opts ...Option) *App {
	t.Helper()
	a, errs, err := ownerStart(t, u, owners, append(allowAllSeed(initSchemas), opts...)...)
	if err != nil {
		t.Fatalf("start with %q: %v %s", owners, err, errs)
	}
	return a
}

// oneText is the one text the query answers.
func oneText(t *testing.T, u, query string) (s string) {
	t.Helper()
	c, err := pgx.Connect(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if err := c.QueryRow(t.Context(), query).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

// namesOf counts the versions in force (the pointers of the decisions) that let id in as an owner: their table reads $actor.owner, and id is of the
// newest declaration.
func namesOf(t *testing.T, u, id string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions WHERE id IN (SELECT active_version_id FROM decisions) AND deleted_at IS NULL AND "table"::text LIKE '%$actor.owner%'
		AND (SELECT ids::jsonb ? $1 FROM z0_owner ORDER BY "at" DESC, id DESC LIMIT 1)`, id)
}

// holding counts the versions in force whose table holds the text id.
func holding(t *testing.T, u, id string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions WHERE id IN (SELECT active_version_id FROM decisions) AND deleted_at IS NULL AND "table"::text LIKE $1`, `%"`+id+`"%`)
}

// startedTables is the number of core's tables the start of ownerStart puts in force: its resources are made by resources alone, with no
// handler's, so core's view of the outbox (an app with a handler's) is not among them.
func startedTables(t *testing.T) int {
	t.Helper()
	return coreTables(t, model.ResOutboxMessage)
}

// D1, D3, D8, D9 (an actor-id owner without identity): the first boot declares ann and puts core's
// tables in force for her beside the app's own; a restart with the same set, in another order or with blanks, writes nothing; bob's set
// hands over: core's tables name bob, none names ann, and the app's table stays as it was. The stored form is pinned.
func TestAnActorIdOwnerWithoutIdentity(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	core := startedTables(t)
	mustStart(t, u, "ann").Close()
	if n := namesOf(t, u, "ann"); n != core {
		t.Fatalf("tables naming ann after the first boot: %d, want %d", n, core)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != core+1 {
		t.Fatalf("versions after the first boot: %d, want core's %d and the app's one", n, core)
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner WHERE owners = '["ann"]' AND length(owners_key) = 64`); n != 1 {
		t.Fatalf("the declaration of ann is not stored as [\"ann\"] with its key")
	}
	mustStart(t, u, " ann , ann,").Close() // D3: the same set
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != core+1 {
		t.Errorf("versions after a restart: %d, want %d", n, core+1)
	}
	mustStart(t, u, "bob,ann").Close()
	mustStart(t, u, "ann,bob").Close() // D1: another order is the same set
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner`); n != 2 {
		t.Errorf("owner rows: %d, want [ann] and [ann,bob]", n)
	}
	mustStart(t, u, "bob").Close() // D8: the hand-over
	if n := namesOf(t, u, "bob"); n != core {
		t.Errorf("tables naming bob: %d, want %d", n, core)
	}
	if n := namesOf(t, u, "ann"); n != 0 {
		t.Errorf("tables naming ann after the hand-over: %d", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha'`); n != 1 {
		t.Errorf("versions of the app's own table: %d, want 1 (D9)", n)
	}
	_, errs, err := ownerStart(t, u, "ann", allowAllSeed(initSchemas)...) // D3: an old replica writes nothing and says so
	if err != nil || !strings.Contains(errs, "not the last") {
		t.Errorf("old replica: %v %q", err, errs)
	}
	if n := namesOf(t, u, "bob"); n != core {
		t.Errorf("an old replica changed the tables: %d name bob", n)
	}
}

func TestAHandOverPutsCoresOwnTableBack(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	appFlows := FixtureTables([]byte(`[{"name":"the-apps-flows","resource":"flow","table":{"hit":"PRIORITY",` +
		`"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[{"key":"dev-reads","when":{"all":[` +
		`{"field":"$request.action","in":["get","list"]},{"field":"$actor.id","eq":"dev"}]},"then":{"effect":"allow"}}]}}]`))
	as := func(a *App, who string, fn func(Tx) error) error { return ownerAs(t, a, who, fn) }
	a := mustStart(t, u, "ann", appFlows)
	flows := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'flow'`)
	var edit string
	if err := as(a, "ann", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": flows, "table": tableOf("[" + allowRow + "]"), "reason": "ann's edit"})
		edit, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := as(a, "ann", func(tx Tx) error {
		_, err := tx.Action("decision", flows, "activate", map[string]any{"active_version_id": edit})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE decision_id::text = $1 AND id IN (SELECT active_version_id FROM decisions) AND reason = $2`, flows, "ann's edit"); n != 1 {
		t.Fatalf("ann's edit is in force before the hand-over: %d", n)
	}
	a.Close()
	mustStart(t, u, "bob").Close()
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE decision_id::text = $1 AND id IN (SELECT active_version_id FROM decisions) AND "table"::text LIKE '%a-person-confirms%'`, flows); n != 1 {
		t.Errorf("active tables of flow from core: %d, want 1", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions WHERE decision_id::text = $1 AND id IN (SELECT active_version_id FROM decisions) AND reason = $2`, flows, "ann's edit"); n != 0 {
		t.Errorf("ann's edit of flow after the hand-over: %d active, want 0 (core's table)", n)
	}
}

// The seeds emit their outbox events: a handler on decision_version gets the versions the first boot put in force.
func TestASeedEmitsItsOutboxEvent(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	got := make(chan Event, 32)
	_, opt := plugHandler(Handler{Name: "seen", Resources: []string{"decision_version"}, Func: func(_ context.Context, _ http.Handler, e Event) error {
		got <- e
		return nil
	}})
	mustStart(t, u, "ann", opt)
	creates := 0
	for deadline := time.After(pgtest.Patience); creates < 8; {
		select {
		case e := <-got:
			if e.Op == OpCreate {
				creates++
			}
		case <-deadline:
			t.Fatalf("the handler got %d creates of decision_version, want 8", creates)
		}
	}
}

// seenBy is a handler on the two decision resources and a wait for n of the events it gets, as "resource/op/action" (the outbox does not keep
// the order across rows, so a test compares sets and counts).
func seenBy() (Option, func(t *testing.T, n int) []string) {
	got := make(chan Event, 256)
	_, opt := plugHandler(Handler{Name: "seen", Resources: []string{"decision", "decision_version"}, Func: func(_ context.Context, _ http.Handler, e Event) error {
		got <- e
		return nil
	}})
	return opt, func(t *testing.T, n int) []string {
		t.Helper()
		var out []string
		for deadline := time.After(pgtest.Patience); len(out) < n; {
			select {
			case e := <-got:
				out = append(out, e.Resource+"/"+string(e.Op)+"/"+e.Action)
			case <-deadline:
				t.Fatalf("the handler got %d events, want %d: %v", len(out), n, out)
			}
		}
		return out
	}
}

// Lean seed line 5: the seed puts a table in force through the versions' own life, so its outbox events are the API's: a first boot
// makes, for each table, the create of the decision and of its version and the activate of the decision (the pointer moves by the
// parent's action alone; nothing is retired). The same activation through the API makes the same events (its create of the draft included),
// so the sets are equal.
func TestASeedActivationEmitsTheAPIEvents(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	opt, next := seenBy()
	a := mustStart(t, u, "ann", opt)
	count := map[string]int{}
	tables := startedTables(t) + 1 // core's and the app's own
	for _, e := range next(t, 3*tables) {
		count[e]++
	}
	for _, k := range []string{"decision/create/", "decision_version/create/", "decision/patch/activate"} {
		if count[k] != tables {
			t.Errorf("first boot: %d events %s, want %d (all: %v)", count[k], k, tables, count)
		}
	}
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	as := func(fn func(Tx) error) {
		t.Helper()
		if err := ownerAs(t, a, "ann", fn); err != nil {
			t.Fatal(err)
		}
	}
	var draft string
	as(func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]"), "reason": "api"})
		draft, _ = v["id"].(string)
		return err
	})
	as(func(tx Tx) error {
		_, err := tx.Action("decision", alpha, "activate", map[string]any{"active_version_id": draft})
		return err
	})
	api := map[string]bool{}
	for _, e := range next(t, 2) {
		api[e] = true
	}
	a.Close()
	opt2, next2 := seenBy()
	mustStart(t, u, "bob", opt2) // the hand-over: core's tables put back, each a version and an activation
	handover := map[string]bool{}
	for _, e := range next2(t, 2*startedTables(t)) {
		handover[e] = true
	}
	if len(api) != 2 || len(handover) != 2 {
		t.Fatalf("the API's events %v, the hand-over's %v: want two kinds each", api, handover)
	}
	for k := range api {
		if !handover[k] {
			t.Errorf("the API makes %s and the seed's hand-over does not: %v", k, handover)
		}
	}
}

// D5, Lean seed line 4: the Needs of a handler run inside the activation of a seed table, in the transaction of the declaration: a
// seed that leaves a Need unmet is refused with the whole start, and no owner row is left.
func TestASeedThatLeavesANeedUnmetIsRefusedAtItsActivation(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	_, opt := plugHandler(Handler{Name: "needy", Needs: []Need{{"alpha", OpCreate}}, Func: func(context.Context, http.Handler, Event) error { return nil }})
	getOnly := FixtureTables([]byte(`[{"name":"alphas","resource":"alpha","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[{"key":"reads","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}]}}]`))
	if _, errs, err := ownerStart(t, u, "ann", getOnly, opt); err == nil {
		t.Fatalf("the start went on with a Need unmet: %s", errs)
	}
	if n := countOf(t, u, `SELECT (SELECT count(*) FROM z0_owner) + (SELECT count(*) FROM decisions)`); n != 0 {
		t.Errorf("a refused start wrote %d rows", n)
	}
}

// Lean seed line 3: the version's check runs on a seed, so a table that warns carries its warnings as the API's save of it would.
func TestASeededVersionIsStampedByItsCheck(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	_, opt := plugHandler(Handler{Name: "seen", Func: func(context.Context, http.Handler, Event) error { return nil }})
	warns := FixtureTables([]byte(`[{"name":"alphas","resource":"alpha","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[{"key":"h","when":{"field":"$request.handler","eq":"seen"},"then":{"effect":"allow"}}]}}]`))
	if _, errs, err := ownerStart(t, u, "ann", warns, opt); err != nil {
		t.Fatalf("%v %s", err, errs)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha' AND v.warnings::text LIKE '%handler_alone%'`); n != 1 {
		t.Errorf("seed versions of alpha carrying handler_alone: %d, want 1", n)
	}
}

// Lean seed line 2: the step mark of the declaration is made by engine.SeedDirect alone, and nothing outside core's declaration calls it
// (an app, a module or a Hook has no path to it).
func TestNoAppPathReachesSeedDirect(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{"internal/engine/handle.go": true, "internal/decision/decisions_seed.go": true}
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || allowed[filepath.ToSlash(p)] {
			return err
		}
		src, err := os.ReadFile(p)
		if err == nil && strings.Contains(string(src), "SeedDirect") {
			t.Errorf("%s names SeedDirect: only core's declaration makes the step mark", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// D2: a start whose tables fail the check writes no owner row (and nothing else).
func TestARefusedStartWritesNoOwnerRow(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	bad := FixtureTables([]byte(`[{"name":"alphas","resource":"alpha","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],` +
		`"default":{"effect":"deny"},"rows":[{"key":"x","when":{"field":"no_such_field","eq":1},"then":{"effect":"allow"}}]}}]`))
	if _, errs, err := ownerStart(t, u, "ann", bad); err == nil {
		t.Fatalf("the start went on: %s", errs)
	}
	if n := countOf(t, u, `SELECT (SELECT count(*) FROM z0_owner) + (SELECT count(*) FROM decisions)`); n != 0 {
		t.Errorf("a refused start wrote %d rows", n)
	}
}

// D2: two starts of one new set on one empty database write one row and one version per table.
func TestOwnerStartsTogetherWriteOnce(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { _, _, errs[i] = ownerStart(t, u, "ann", allowAllSeed(initSchemas)...) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner`); n != 1 {
		t.Errorf("owner rows: %d", n)
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != startedTables(t)+1 {
		t.Errorf("versions: %d, want core's %d and the app's one", n, startedTables(t))
	}
}

// D6: no resource answers for the owner table, as an owner asks.
func TestNoRouteAnswersForTheOwnerTable(t *testing.T) {
	t.Parallel()
	a := mustStart(t, initDB(t), "ann")
	for _, p := range []string{"/z0_owner", "/z0_owners", "/owners", "/owner"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(WithActor(t.Context(), "ann"), http.MethodGet, p, nil)
		r.Host = "localhost"
		a.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
}

// D6: the commands that wrote the tables or the settings outside the API are gone.
func TestTheForceCommandsAreGone(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"policy", "force-activate"}, {"settings", "force"}} {
		if code, _, errs := do(t, envOf(), initSchemas, args...); code != 2 || !strings.Contains(errs, "unknown command") {
			t.Errorf("%v: %d %q", args, code, errs)
		}
	}
}

// D4 is tested with the approval requests: the declaration cancels the open ones (ApprovalRequest.declare_voids_requests).
// A draft is a plain version, never discarded, so no test of a draft voided by a declaration is here.

// D7, D9 (core alone): the owner's API edit of the app's table stays in force across a restart of the same set and across a hand-over.
func TestAHandOverLeavesTheSeedAndAPITables(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a := mustStart(t, u, "ann")
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	var edited string
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]"), "reason": "ann's edit"})
		if err != nil {
			return err
		}
		edited, _ = v["id"].(string)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		_, err := tx.Action("decision", alpha, "activate", map[string]any{"active_version_id": edited})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	for _, owners := range []string{"ann", "bob"} {
		mustStart(t, u, owners).Close()
		if got := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`); got != edited {
			t.Errorf("after the start of %s the version in force of alpha is %s, want ann's edit %s", owners, got, edited)
		}
	}
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha'`); n != 2 {
		t.Errorf("versions of alpha: %d, want the seed's and ann's", n)
	}
}

// ownerAs runs fn as a request of the person who in a.
func ownerAs(t *testing.T, a *App, who string, fn func(Tx) error) error {
	t.Helper()
	return Do(a.Context(t.Context()), byRequest(Principal{Actor: who, Kind: KindPerson}), fn)
}

// D8 (core): at the hand-over the old owner's management writes end: ann made a draft before; after bob is declared she can no longer create
// a version, activate her draft, or create a decision or a flow, and bob can.
func TestAnOldOwnerLosesManagementAtTheHandOver(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a := mustStart(t, u, "ann")
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	var draft string
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
		draft, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	a = mustStart(t, u, "bob")
	for name, fn := range map[string]func(Tx) error{
		"create a version": func(tx Tx) error {
			_, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
			return err
		},
		"activate her draft": func(tx Tx) error {
			_, err := tx.Action("decision", alpha, "activate", map[string]any{"active_version_id": draft})
			return err
		},
		"create a decision": func(tx Tx) error { _, err := tx.Create("decision", map[string]any{"name": "ann-made"}); return err },
		"create a flow":     func(tx Tx) error { _, err := tx.Create("flow", map[string]any{"name": "ann-flow"}); return err },
	} {
		// her own draft is one she may no longer read, so it is a record that is not there for her: the same answer as a person is given
		if err := ownerAs(t, a, "ann", fn); !errors.Is(err, ErrForbidden) && (name != "activate her draft" || !errors.Is(err, ErrNotFound)) {
			t.Errorf("ann after the hand-over, %s: %v, want ErrForbidden", name, err)
		}
	}
	if err := ownerAs(t, a, "bob", func(tx Tx) error {
		_, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "]")})
		return err
	}); err != nil {
		t.Errorf("bob's create of a version: %v", err)
	}
}

// A start of the old set (an old replica) writes nothing and warns; bob, still the owner, hands back through the API: a new
// table of decision that names ann, activated by bob, after which ann creates a decision and bob does not.
func TestAnOldReplicaChangesNothingAndTheOwnerHandsBack(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	a := mustStart(t, u, "bob")
	if _, errs, err := ownerStart(t, u, "ann", allowAllSeed(initSchemas)...); err != nil || !strings.Contains(errs, "not the last") {
		t.Fatalf("old replica: %v %q", err, errs)
	}
	if b, n := namesOf(t, u, "bob"), namesOf(t, u, "ann"); b != startedTables(t) || n != 0 {
		t.Fatalf("after the old replica: %d tables name bob, %d name ann", b, n)
	}
	rule := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'decision'`)
	back := tableOf(`[{"key":"owners","when":{"field":"$actor.id","in":["ann"]},"then":{"effect":"allow"}}]`)
	var handed string
	if err := ownerAs(t, a, "bob", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": rule, "table": back})
		handed, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatalf("bob writes the table that hands back: %v", err)
	}
	if err := ownerAs(t, a, "bob", func(tx Tx) error {
		_, err := tx.Action("decision", rule, "activate", map[string]any{"active_version_id": handed})
		return err
	}); err != nil {
		t.Fatalf("bob activates it: %v", err)
	}
	create := func(name string) func(Tx) error {
		return func(tx Tx) error { _, err := tx.Create("decision", map[string]any{"name": name}); return err }
	}
	if err := ownerAs(t, a, "ann", create("by-ann")); err != nil {
		t.Errorf("ann after the hand-back: %v", err)
	}
	if err := ownerAs(t, a, "bob", create("by-bob")); !errors.Is(err, ErrForbidden) {
		t.Errorf("bob after the hand-back: %v, want ErrForbidden", err)
	}
}

// The declaration is the first committed step of a start. A start refused after it (here a WithStart error) keeps the row and the
// hand-over; the redeploy of the same set then writes nothing.
func TestARefusedStartAfterTheDeclarationKeepsIt(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	refuse := plugStart(func(context.Context) error { return errors.New("the start is refused") })
	if _, _, err := ownerStart(t, u, "bob", append(allowAllSeed(initSchemas), refuse)...); err == nil {
		t.Fatal("the start went on")
	}
	if n := countOf(t, u, `SELECT count(*) FROM z0_owner`); n != 2 {
		t.Errorf("owner rows after the refused start: %d, want ann's and bob's", n)
	}
	if n := namesOf(t, u, "bob"); n != startedTables(t) {
		t.Errorf("tables naming bob: %d, want %d", n, startedTables(t))
	}
	before := countOf(t, u, `SELECT count(*) FROM decision_versions`)
	mustStart(t, u, "bob").Close()
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions`); n != before {
		t.Errorf("the redeploy wrote %d versions", n-before)
	}
}

// A table in force that names a field a release took away admits nobody. A start that is refused, for the row a handler finds no more or for anything
// else, says so beside its error, with the resource, the row and the field; the start of an app that is well says nothing of it.
func TestARefusedStartSaysWhichTableItCannotRead(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	table, _ := json.Marshal(tableOf(`[{"key":"all","when":{"field":"gone_key","ne":null},"then":{"effect":"allow"}}]`))
	if n := countOf(t, u, `WITH v AS (UPDATE decision_versions SET "table" = $1::jsonb WHERE id = (SELECT active_version_id FROM decisions WHERE resource = 'alpha') RETURNING 1)
		SELECT count(*) FROM v`, string(table)); n != 1 {
		t.Fatalf("%d tables of alpha in force", n)
	}
	_, needs := plugHandler(Handler{Name: "writer", Needs: []Need{{"alpha", OpCreate}}})
	for own, refuse := range map[string]Option{
		`the handler "writer" has no row`: needs,
		"the start is refused":            plugStart(func(context.Context) error { return errors.New("the start is refused") }),
	} {
		_, _, err := ownerStart(t, u, "ann", append(allowAllSeed(initSchemas), refuse)...)
		if err == nil {
			t.Fatalf("%s: the start went on", own)
		}
		for _, want := range []string{own, "cannot read a table in force", "alpha: ", `"gone_key" is not a field of the record`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal does not say %q: %v", want, err)
			}
		}
	}
	mustStart(t, u, "ann").Close() // nothing needs a row of it: the start goes on, and the resource is closed
}

// The order of the declarations is the database's clock, not the process's: two rows written in turn, the second newer, whatever their ids
// (the first has the larger id, which broke a tie of at), so the first is not the last when it is declared again.
func TestTheNewestDeclarationIsOrderedByTheDatabaseClock(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	a := mustStart(t, u, "") // no owner: the table exists and holds no row
	st := a.store.(*postgres.Store)
	declare := func(id, key string) (last bool) {
		t.Helper()
		if err := st.Do(t.Context(), func(tx model.Tx) (err error) {
			_, last, err = tx.DeclareOwners(model.OwnerRow{ID: id, Owners: `["x"]`, OwnersKey: key})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return last
	}
	first, second := "ffffffff-ffff-4fff-8fff-ffffffffffff", "00000000-0000-4000-8000-000000000000"
	if !declare(first, "k1") || !declare(second, "k2") {
		t.Fatal("a row that was written is the last one when it is written")
	}
	if declare(first, "k1") {
		t.Error("the first set, declared again after the second, is the last one: the order is not the clock of the database")
	}
}

// The reason of each version a declaration puts in force names the declaration, its owners_key and its request id.
func TestTheSeedVersionNamesItsDeclaration(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	mustStart(t, u, "ann").Close()
	if n := countOf(t, u, `SELECT count(*) FROM decision_versions v, z0_owner o WHERE position(o.owners_key in v.reason) > 0 AND position(o.request_id in v.reason) > 0`); n != startedTables(t)+1 {
		t.Errorf("versions whose reason names the declaration: %d, want core's %d and the app's one", n, startedTables(t))
	}
}

// ---- owner_source ----

// ownersRow lets the owners do everything, and no one else: it names nobody.
const ownersRow = `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`

// ownedNotes is an app of RaceNote over the database u, whose table is rows, started with the owners given; more are its options.
func ownedNotes(t *testing.T, u, owners, rows string, more ...Option) *apFix {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := newEnv(envOf("Z0_OWNER", owners), []Interface{RaceNote{}},
		append(append([]Option{WithPool(pool), WithAuth(authRes, apVerify, "https://idp.example.com")}, seedTables(table{RaceNote{}, rows})...), more...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return &apFix{t, a}
}

func notesDB(t *testing.T, more ...Option) string {
	t.Helper()
	return pgDB(t, []Interface{RaceNote{}}, append(seedTables(table{RaceNote{}, "[" + allowRow + "]"}), more...)...)
}

// The set in force is read at each judgement. One app serves the whole story, so its plan of the table is kept from the first request on, and the
// table is never edited: after bob is declared, by another instance, ann and her agent are refused and bob is served at the very next request; an
// old release that starts again moves nothing.
func TestAHandOverMovesTheOwnersRowWithNoEdit(t *testing.T) {
	t.Parallel()
	u := notesDB(t)
	rows := "[" + ownersRow + "]"
	f := ownedNotes(t, u, "n-ann", rows)
	served := func(when string, want map[string]int) {
		t.Helper()
		for tok, code := range want {
			if got, b := f.do(tok, "POST", "/race_notes", `{"body":"x"}`); got != code {
				t.Errorf("%s, %s: %d %s, want %d", when, tok, got, b, code)
			}
		}
	}
	// the actor is asked and never its chain: ann's agent is an owner, an agent that ann stands behind is not, nor is a service
	served("ann owns it", map[string]int{"n-ann.person": 201, "n-ann.agent.bot": 201, "n-bob.person": 403, "n-bot.agent.n-ann": 403, "n-run.service": 403})
	ownedNotes(t, u, "n-bob,n-carol", rows)
	served("after the hand-over", map[string]int{"n-ann.person": 403, "n-ann.agent.bot": 403, "n-bob.person": 201, "n-bob.agent.bot": 201, "n-carol.person": 201})
	ownedNotes(t, u, "n-ann", rows)
	served("after an old release started again", map[string]int{"n-ann.person": 403, "n-bob.person": 201})
}

// The control of an owner's record follows the set too: the document is drawn by the same question.
func TestTheControlsOfAnOwnerFollowTheSet(t *testing.T) {
	t.Parallel()
	u := notesDB(t)
	rows := "[" + ownersRow + `,{"key":"all-read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]`
	f := ownedNotes(t, u, "n-ann", rows)
	id := f.make("n-ann.person", "/race_notes", `{"body":"x"}`)
	offered := func(tok string) bool {
		t.Helper()
		code, b := f.do(tok, "GET", "/race_notes/"+id, "", "Accept", "application/vnd.z0+json")
		if code != 200 {
			t.Fatalf("the document for %s: %d %s", tok, code, b)
		}
		return strings.Contains(b, `"delete"`)
	}
	if !offered("n-ann.person") || offered("n-bob.person") {
		t.Error("before the hand-over the delete is ann's alone")
	}
	ownedNotes(t, u, "n-bob", rows)
	if offered("n-ann.person") || !offered("n-bob.person") {
		t.Error("after the hand-over the delete is bob's alone")
	}
}

// A write and a hand-over race in two transactions (Sources.racing_write_comes_first). The write of the old owner, judged before the hand-over
// commits, commits after it: it came first, and it ran once. The next is refused. An approval request opened the same way is one the hand-over
// would have cancelled had it seen it: no order of the two gives both answers, so it is run again, is judged by the new set, and none stays open.
func TestAWriteRacingAHandOverComesFirst(t *testing.T) {
	t.Parallel()
	match := func(ctx context.Context, _ Request) []string { raceStep(ctx, "judged"); return nil }
	handler := func() Option {
		return withHandler(Handler{Name: "race", Func: (&sink{}).handle, Resources: []string{"race_note", "approval_request"}, Match: match})
	}
	u, rows := notesDB(t, handler()), "["+ownersRow+"]"
	f := ownedNotes(t, u, "n-ann", rows, handler())
	race := func(path, body, owners string) (code int, judged int) {
		t.Helper()
		ctx := context.WithValue(t.Context(), raceKey{}, func(at string) {
			if at != "judged" {
				return
			}
			if judged++; judged == 1 {
				ownedNotes(t, u, owners, rows, handler())
			}
		})
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
		r.Host = "localhost"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer n-ann.person")
		w := httptest.NewRecorder()
		f.a.ServeHTTP(w, r)
		return w.Code, judged
	}
	if code, n := race("/race_notes", `{"body":"x"}`, "n-bob"); code != 201 || n != 1 {
		t.Errorf("ann's write held across the hand-over: %d after %d judgements, want 201 after one", code, n)
	}
	if code, b := f.do("n-ann.person", "POST", "/race_notes", `{"body":"x"}`); code != 403 {
		t.Errorf("the same write begun after it: %d %s, want 403", code, b)
	}
	ownedNotes(t, u, "n-ann,n-bob", rows, handler()) // ann is back: a set never declared before
	ask := `{"operation":"create_decision","input":{"name":"d2"},"expires_at":"` + inAnHour() + `"}`
	// (503: the start of the other instance, within the request, took all the time a write has, so it is not run again. It is not made either.)
	if code, n := race("/approval_requests", ask, "n-carol"); code != 403 && code != 503 || n != 1 {
		t.Errorf("ann's request held across the hand-over: %d after %d judgements that let it, want 403 after one", code, n)
	}
	if code, b := f.do("n-ann.person", "POST", "/approval_requests", ask); code != 403 {
		t.Errorf("the same request begun after it: %d %s, want 403", code, b)
	}
	if n := countOf(t, u, `SELECT count(*) FROM approval_requests WHERE status = 'open'`); n != 0 {
		t.Errorf("%d requests are open after the hand-over, want none", n)
	}
}

// ---- policy ----

// A Doc belongs to a team; a Member puts a user in a team.
type Doc struct{ Schema }

func (Doc) Fields() []Field {
	return []Field{String("title").MaxLen(50), Enum("team").Values("a", "b").Filter()}
}

type Member struct{ Schema }

func (Member) Fields() []Field {
	return []Field{String("user").MaxLen(20), Enum("team").Values("a", "b")}
}

func asUser(a *App, user, method, path, body string, hdr ...string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req.WithContext(WithActor(req.Context(), user)))
	return w.Code, w.Body.String()
}

type Note2 struct{ Schema }

func (Note2) Fields() []Field { return []Field{String("title").MaxLen(50)} }

// The delete a rule refuses is refused the same way on every surface: the resource path, POST /batch and the MCP run tool.
func TestAPolicyIsNotBypassedByBatchOrMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Note2{}}, allowAllSeed([]Interface{Note2{}})...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	post := func(method, path, body string, hdr ...string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	_, b := post("POST", "/note2s", `{"title":"keep"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); err != nil || rec.ID == "" {
		t.Fatalf("create: %s", b)
	}
	if c, b := post("DELETE", "/note2s/"+rec.ID, "", "If-Match", `"1.z0"`); c != 403 {
		t.Errorf("direct delete: %d %s", c, b)
	}
	ops := `{"operations":[{"resource":"note2s","op":"delete","id":"` + rec.ID + `","if_match":1}]}`
	if c, b := post("POST", "/batch", ops); c != 403 || !strings.Contains(b, `"forbidden"`) {
		t.Errorf("batch delete: %d %s", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	text, _ := tool(t, cs, "run", map[string]any{"href": "", "control": "batch", "input": map[string]any{"operations": []any{
		map[string]any{"resource": "note2s", "op": "delete", "id": rec.ID, "if_match": 1}}}})
	if !strings.Contains(text, `"status":403`) || !strings.Contains(text, "forbidden") {
		t.Errorf("mcp batch delete: %s", text)
	}
	href := hrefOf(t, cs, "/note2s") + "/" + rec.ID
	text, _ = tool(t, cs, "run", map[string]any{"href": href, "control": "delete", "version": 1})
	if !strings.Contains(text, "not offered now") { // the document of the record no longer offers a delete the rule denies
		t.Errorf("mcp delete: %s", text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": href}); isErr || strings.Contains(text, `"delete"`) || !strings.Contains(text, `"patch"`) {
		t.Errorf("mcp open lists the control the rule denies: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "patch", "version": 1, "input": map[string]any{"title": "kept"}}); isErr || !strings.Contains(text, `"title":"kept"`) {
		t.Errorf("mcp patch of a record whose delete is denied: %v %s", isErr, text)
	}
	if c, b := post("GET", "/note2s/"+rec.ID, ""); c != 200 {
		t.Errorf("the record is gone: %d %s", c, b)
	}
}

// A Page belongs to its owner, who reads and writes it; the "auditor" sees every page.
type Page struct{ Schema }

func (Page) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("owner").MaxLen(20).Filter()}
}

// pageRows: the auditor may do anything, an actor what is their own.
const pageRows = `[{"key":"auditor","when":{"field":"$actor.id","eq":"auditor"},"then":{"effect":"allow"}},` +
	`{"key":"own","when":{"field":"owner","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`

// A Remark names a page and is its author's alone (ownRows("author")), whatever page it names.
type Remark struct{ Schema }

func (Remark) Fields() []Field { return []Field{String("author").MaxLen(20).Filter()} }
func (Remark) Edges() []Edge   { return []Edge{To("page", Page{})} }

func idOf(t *testing.T, body string) string {
	t.Helper()
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(body), &rec); err != nil || rec.ID == "" {
		t.Fatalf("no record in %s", body)
	}
	return rec.ID
}

func newPageApp(t *testing.T) *App {
	t.Helper()
	a, err := pgNew(t, []Interface{Page{}, Remark{}}, allowAllSeed([]Interface{Page{}, Remark{}})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// Check A: a write that names a record names one its actor can get under the rule of that record's own resource, else the
// record is as if absent (400 unknown_reference) whatever the write's own rule says. Check B: a delete counts every live
// record that names the one deleted, the ones the actor cannot see too (409 referenced).
func TestAReferenceNamesOnlyWhatTheActorCanGet(t *testing.T) {
	t.Parallel()
	a := newPageApp(t)
	_, b := asUser(a, "alice", "POST", "/pages", `{"title":"t","owner":"alice"}`)
	alices := idOf(t, b)
	_, b = asUser(a, "bob", "POST", "/pages", `{"title":"t","owner":"bob"}`)
	bobs := idOf(t, b)

	if c, b := asUser(a, "alice", "POST", "/remarks", `{"author":"alice","page_id":"`+alices+`"}`); c != 201 {
		t.Fatalf("a remark that names alice's own page: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "POST", "/remarks", `{"author":"alice","page_id":"`+bobs+`"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
		t.Errorf("a remark that names bob's page: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "POST", "/remarks", `{"author":"alice","page_id":"00000000-0000-4000-8000-000000000000"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
		t.Errorf("a page that is not there: %d %s", c, b) // the same answer as bob's page: nothing tells them apart
	}
	_, b = asUser(a, "auditor", "POST", "/remarks", `{"author":"auditor","page_id":"`+bobs+`"}`)
	remark := idOf(t, b) // the auditor can get bob's page, and its own scope for a remark has nothing to do with it

	// bob cannot see the auditor's remark, and still cannot delete his page while it names it.
	if c, b := asUser(a, "bob", "GET", "/remarks/"+remark, ""); c != 404 {
		t.Errorf("bob reads the auditor's remark: %d %s", c, b)
	}
	if c, b := asUser(a, "bob", "DELETE", "/pages/"+bobs, "", "If-Match", `"1.z0"`); c != 409 || !strings.Contains(b, `"referenced"`) {
		t.Errorf("bob deletes a page that a remark he cannot see names: %d %s", c, b)
	}
	if c, _ := asUser(a, "bob", "GET", "/pages/"+bobs, ""); c != 200 {
		t.Errorf("the page is gone: %d", c)
	}
}

// A list under a rule with a filter goes from the first page to the last, and the cursor of one actor is none for another.
func TestAListUnderAPolicyFilterGoesPastThePageOne(t *testing.T) {
	t.Parallel()
	a := newPageApp(t)
	for range 5 {
		asUser(a, "alice", "POST", "/pages", `{"title":"t","owner":"alice"}`)
	}
	asUser(a, "bob", "POST", "/pages", `{"title":"t","owner":"bob"}`)
	var first string
	seen, pages := map[string]bool{}, 0
	for path := "/pages?limit=2"; path != "" && pages < 5; pages++ {
		c, b := asUser(a, "alice", "GET", path, "")
		var p struct {
			Items []struct{ ID, Owner string }
			Next  string
		}
		if err := json.Unmarshal([]byte(b), &p); err != nil || c != 200 {
			t.Fatalf("GET %s: %d %s", path, c, b)
		}
		for _, it := range p.Items {
			if it.Owner != "alice" || seen[it.ID] {
				t.Errorf("a page outside the scope or seen twice: %v", it)
			}
			seen[it.ID] = true
		}
		if first == "" {
			first = p.Next
		}
		path = ""
		if p.Next != "" {
			path = "/pages?limit=2&cursor=" + url.QueryEscape(p.Next)
		}
	}
	if len(seen) != 5 || pages != 3 {
		t.Errorf("alice has 5 pages: %d seen in %d requests, want 5 in 3", len(seen), pages)
	}
	if c, b := asUser(a, "bob", "GET", "/pages?limit=2&cursor="+url.QueryEscape(first), ""); c != 400 {
		t.Errorf("the cursor of alice used by bob: %d %s, want 400", c, b)
	}
}

// hdrRT sets the actor of a request, which the server below turns into the actor of its context.
type hdrRT struct{ user string }

func (h hdrRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-User", h.user)
	return http.DefaultTransport.RoundTrip(r)
}

// A hypermedia read (the explorer and the MCP open tool send it) of a live record asks the rule about a live record: a rule that
// refuses deleted records does not refuse the owner of the page.
func TestAHypermediaGetOfAnOwnLiveRecordIsNotRefused(t *testing.T) {
	t.Parallel()
	a := newPageApp(t)
	_, b := asUser(a, "alice", "POST", "/pages", `{"title":"mine","owner":"alice"}`)
	id := idOf(t, b)
	if c, b := asUser(a, "alice", "GET", "/pages/"+id, "", "Accept", "application/vnd.z0+json"); c != 200 {
		t.Errorf("hypermedia get of her own live page: %d %s", c, b)
	}
	if c, b := asUser(a, "bob", "GET", "/pages/"+id, "", "Accept", "application/vnd.z0+json"); c != 404 {
		t.Errorf("hypermedia get of alice's page by bob: %d %s, want 404", c, b)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), r.Header.Get("X-User"))))
	}))
	after(t, ts.Close)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: hdrRT{"alice"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	text, isErr := tool(t, cs, "open", map[string]any{"href": hrefOf(t, cs, "/pages") + "/" + id})
	if isErr || !strings.Contains(text, `"mine"`) {
		t.Errorf("open of her own live page: %v %s", isErr, text)
	}
}

// A write to a record the actor cannot see is as one to a record that is not there: 404, and the record is as it was.
func TestAWriteToARecordTheActorCannotSeeIsNotFound(t *testing.T) {
	t.Parallel()
	a := newPageApp(t)
	_, b := asUser(a, "alice", "POST", "/pages", `{"title":"keep","owner":"alice"}`)
	id := idOf(t, b)
	for _, w := range []struct{ method, path, body string }{
		{"PUT", "/pages/" + id, `{"title":"x","owner":"bob"}`},
		{"PATCH", "/pages/" + id, `{"title":"x"}`},
		{"DELETE", "/pages/" + id, ""},
		{"POST", "/pages/" + id + "/restore", ""},
	} {
		hdr := []string{"If-Match", `"1.z0"`}
		if w.method == "PATCH" {
			hdr = append(hdr, "Content-Type", "application/merge-patch+json")
		}
		if c, b := asUser(a, "bob", w.method, w.path, w.body, hdr...); c != 404 {
			t.Errorf("bob %s: %d %s, want 404", w.method, c, b)
		}
	}
	if c, b := asUser(a, "alice", "GET", "/pages/"+id, ""); c != 200 || !strings.Contains(b, `"keep"`) || !strings.Contains(b, `"version":1`) {
		t.Errorf("alice's page after bob's writes: %d %s", c, b)
	}
}

// ---- policy_race ----

// A RaceNote is the record of a write that races the activation of its own table. A step of the test, in the context of the request, runs at two
// points of the write's transaction: "begun", in the Hook, after a read has fixed what the transaction sees and before the table is asked; and
// "judged", in the Match of a handler, after the table allowed the record and it was stored, before the commit.
type RaceNote struct{ Schema }

func (RaceNote) Fields() []Field { return []Field{String("body").MaxLen(40).Default("")} }
func (RaceNote) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		if _, err := ReaderFrom(ctx).List("race_note", 1); err != nil {
			return err
		}
		raceStep(ctx, "begun")
		return nil
	}
}

type raceKey struct{}

func raceStep(ctx context.Context, at string) {
	if f, ok := ctx.Value(raceKey{}).(func(string)); ok {
		f(at)
	}
}

// A write and the activation of a table that refuses it race in two transactions, in every order. The write is judged by the table its own
// transaction reads, so the outcome is always that of one after the other: a write that began before the activation committed may commit after it,
// as the one that came first; one whose transaction PostgreSQL could not put first is run again, and meets the new table.
func TestAWriteRacingAnActivationIsJudgedByTheTableItReads(t *testing.T) {
	t.Parallel()
	match := func(ctx context.Context, _ Request) []string { raceStep(ctx, "judged"); return []string{"note"} }
	a, err := pgNew(t, []Interface{RaceNote{}}, append(allowTables(RaceNote{}), owned,
		withHandler(Handler{Name: "race", Func: (&sink{}).handle, Resources: []string{"race_note"}, Match: match}))...)
	if err != nil {
		t.Fatal(err)
	}
	owner := byRequest(Principal{Actor: tableOwner, Kind: KindPerson}) // the activation is a request of the owner
	post := func(t *testing.T, step func(at string)) *httptest.ResponseRecorder {
		t.Helper()
		ctx := WithActor(t.Context(), "ann")
		if step != nil {
			ctx = context.WithValue(ctx, raceKey{}, step)
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/race_notes", strings.NewReader(`{"body":"x"}`))
		r.Host = "localhost"
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	want := func(t *testing.T, what string, w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code || code == http.StatusForbidden && !strings.Contains(w.Body.String(), `"row":"deny-create"`) {
			t.Errorf("%s: %d %s, want %d", what, w.Code, w.Body, code)
		}
	}
	closing := denyAction("create")
	// A protected activation can read the event of a note, never the note itself.
	st := a.store.(*postgres.Store)
	activation := func(fn func(Tx) error) error {
		if !st.Protected() {
			return Do(a.Context(t.Context()), owner, fn)
		}
		ctx, _ := owner.ctx(a.Context(t.Context()))
		ctx = model.WithRequestID(model.WithAt(ctx), model.NewID())
		return st.Control().DoRaw(ctx, postgres.RunOptions{}, func(raw pgx.Tx, tx model.Tx) error { return inTx(ctx, a.peers, raw, tx, nil, fn) })
	}
	// draft makes a version that refuses a create, and is the activation of it in the transaction of a Do.
	draft := func(t *testing.T) func(Tx) error {
		t.Helper()
		var d, v string
		if err := activation(func(tx Tx) error {
			ds, err := tx.List("decision", 1, Eq("resource", "race_note"))
			if err != nil {
				return err
			}
			d, _ = ds[0]["id"].(string)
			rec, err := tx.Create("decision_version", map[string]any{"decision_id": d, "table": tableOf(closing)})
			v, _ = rec["id"].(string)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return func(tx Tx) error {
			_, err := tx.Action("decision", d, "activate", map[string]any{"active_version_id": v})
			return err
		}
	}
	notes := func(t *testing.T, tx Tx) int {
		t.Helper()
		if st.Protected() {
			var n int
			if err := tx.raw.QueryRow(tx.Context(), `SELECT count(*) FROM "public"."z0_outbox" WHERE handler='race' AND resource='race_note'`).Scan(&n); err != nil {
				t.Error(err)
			}
			return n
		}
		ns, err := tx.List("race_note", 200)
		if err != nil {
			t.Error(err)
		}
		return len(ns)
	}

	// the activation commits inside the write's transaction, before the table is asked and after it
	for _, at := range []string{"begun", "judged"} {
		t.Run("the activation commits once the write has "+at, func(t *testing.T) {
			activate(t, a, "", RaceNote{}, "["+allowRow+"]")
			ran := 0
			w := post(t, func(now string) {
				if now != at {
					return
				}
				if ran++; ran == 1 {
					activate(t, a, "", RaceNote{}, closing)
				}
			})
			want(t, "the write, which came first", w, http.StatusCreated)
			if ran != 1 {
				t.Errorf("the write ran %d times, want 1: nothing it read or wrote conflicts with the activation both ways", ran)
			}
			want(t, "the next write", post(t, nil), http.StatusForbidden)
		})
	}

	// A business Do cannot stand in for the activation.
	if a.store.(*postgres.Store).Protected() {
		if err := Do(a.Context(t.Context()), owner, func(tx Tx) error {
			_, err := tx.Create("decision", map[string]any{"name": "wrong_login"})
			return err
		}); err == nil {
			t.Fatal("business transaction changed decisions")
		}
	}
	t.Run("the write commits while the activation is open", func(t *testing.T) {
		activate(t, a, "", RaceNote{}, "["+allowRow+"]")
		put := draft(t)
		if err := activation(func(tx Tx) error {
			if err := put(tx); err != nil {
				return err
			}
			want(t, "the write, judged by the table in force and not by the one that is not committed", post(t, nil), http.StatusCreated)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		want(t, "the next write", post(t, nil), http.StatusForbidden)
	})

	// Here the activation reads the records: its transaction closes the resource because of what it saw. No order of the two could give both
	// answers, so the database refuses the second commit, and its transaction runs again on what the first one left.
	t.Run("the activation that saw no write of ann commits first: the write is judged again", func(t *testing.T) {
		activate(t, a, "", RaceNote{}, "["+allowRow+"]")
		put, before, ran := draft(t), 0, 0
		w := post(t, func(now string) {
			if now != "judged" {
				return
			}
			if ran++; ran > 1 {
				return
			}
			if err := activation(func(tx Tx) error { before = notes(t, tx); return put(tx) }); err != nil {
				t.Errorf("the activation: %v", err)
			}
		})
		want(t, "the write", w, http.StatusForbidden)
		if ran != 1 { // the second run ends at the table, before the Match
			t.Errorf("the write was allowed %d times, want once: its second run meets the new table", ran)
		}
		if err := activation(func(tx Tx) error {
			if n := notes(t, tx); n != before {
				t.Errorf("%d notes, want the %d the activation saw", n, before)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("the write commits first: the activation runs again and sees it", func(t *testing.T) {
		activate(t, a, "", RaceNote{}, "["+allowRow+"]")
		put := draft(t)
		var saw []int
		if err := activation(func(tx Tx) error {
			saw = append(saw, notes(t, tx))
			if err := put(tx); err != nil {
				return err
			}
			if len(saw) == 1 {
				want(t, "the write", post(t, nil), http.StatusCreated)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(saw) != 2 || saw[1] != saw[0]+1 {
			t.Errorf("the activation saw %v notes, want two runs, the second with one more", saw)
		}
		want(t, "the next write", post(t, nil), http.StatusForbidden)
	})
}

// ---- policy_range ----

// A Ticket has an amount; the actor names the range its rule allows.
type Ticket struct{ Schema }

func (Ticket) Fields() []Field { return []Field{Int("amount")} }

// ticketRows: each actor named by a range gets the tickets in it, "owner" the tickets it created (and may create), "all" every ticket, any
// other actor nothing.
func ticketRows() string {
	of := func(actor, scope string) string {
		return `{"key":"` + actor + `","when":{"all":[{"field":"$actor.id","eq":"` + actor + `"},` + scope + `]},"then":{"effect":"allow"}}`
	}
	rng := func(op string) string { return `{"field":"amount","` + op + `":10}` }
	return "[" + strings.Join([]string{
		of("lt", rng("lt")), of("lte", rng("lte")), of("gt", rng("gt")), of("gte", rng("gte")),
		of("owner", `{"any":[{"field":"$request.action","eq":"create"},{"field":"created_by","eq":"owner"}]}`),
		of("all", `{"field":"$request.action","ne":null}`),
	}, ",") + "]"
}

func TestRangesAndTheOwnerInAScope(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Ticket{}}, allowAllSeed([]Interface{Ticket{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, amount := range []string{"5", "10", "15"} {
		if code, body := asUser(a, "all", "POST", "/tickets", `{"amount":`+amount+`}`); code != 201 {
			t.Fatalf("create %s: %d %s", amount, code, body)
		}
	}
	if code, body := asUser(a, "owner", "POST", "/tickets", `{"amount":99}`); code != 201 {
		t.Fatalf("create by the owner: %d %s", code, body)
	}
	for actor, want := range map[string]int{"lt": 1, "lte": 2, "gt": 2, "gte": 3, "owner": 1, "all": 4} {
		code, body := asUser(a, actor, "GET", "/tickets", "")
		if got := strings.Count(body, `"amount"`); code != 200 || got != want {
			t.Errorf("%s lists %d tickets (%d), want %d", actor, got, code, want)
		}
	}
	// The same person sees just one ticket through the API above. A Do's
	// reader counts and sums every match, bypassing that person's row scope.
	err = Do(a.carry(t.Context()), As(Principal{Actor: "lt", Kind: KindPerson}), func(tx Tx) error {
		n, err := tx.Count("ticket")
		if err != nil {
			return err
		}
		total, err := tx.Sum("ticket", "amount")
		if n != 4 || total != "129" {
			t.Errorf("raw totals %d and %q", n, total)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

}

// ticketFilters are the filters a TicketCount may name.
var ticketFilters = map[string]Filter{
	"gt":          Gt("amount", 10),
	"gte":         Gte("amount", 10),
	"any":         Any(Eq("amount", 5), Gt("amount", 10)),
	"all":         All(Gte("amount", 10), Eq("amount", 10)),
	"any of alls": Any(All(Gt("amount", 5), Eq("amount", 5)), All(Gte("amount", 15), Gt("amount", 10))),
	"any of none": Any(),
	"all of none": All(),
}

// A TicketCount counts the tickets its filter keeps: its Hook lists them.
type TicketCount struct{ Schema }

func (TicketCount) Fields() []Field { return []Field{String("filter").MaxLen(20), Int("n").HookSet()} }

func (TicketCount) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		got, err := ReaderFrom(ctx).List("ticket", 200, ticketFilters[rec["filter"].(string)])
		rec["n"] = json.Number(strconv.Itoa(len(got)))
		return err
	}
}

// The filters a Hook gives a Reader's List: a range has its edge, an Any is an OR (of none: no record), an All an AND (of none: every one).
func TestTheFiltersOfAReader(t *testing.T) {
	t.Parallel()
	types := []Interface{Ticket{}, TicketCount{}}
	a, err := pgNew(t, types, allowTables(types...)...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, amount := range []string{"5", "10", "15"} {
		if code, body := asUser(a, "all", "POST", "/tickets", `{"amount":`+amount+`}`); code != 201 {
			t.Fatalf("create %s: %d %s", amount, code, body)
		}
	}
	for name, want := range map[string]string{"gt": "1", "gte": "2", "any": "2", "all": "1", "any of alls": "1", "any of none": "0", "all of none": "3"} {
		if code, body := asUser(a, "all", "POST", "/ticket_counts", `{"filter":"`+name+`"}`); code != 201 || !strings.Contains(body, `"n":`+want) {
			t.Errorf("%s: %d %s, want %s tickets", name, code, body, want)
		}
	}
}

// ---- policy_trash ----

// A table cannot see `include_deleted` as such, and neither `deleted_at` (no row field names either): the rows that judge a live record
// judge a deleted one, by its other fields. These two tests are the row-form ports of the tests of the Go rules that read
// Request.IncludeDeleted: the list that includes deleted records and the get agree, and a refusal says nothing about them.

// A Bin is read by its owner, live or deleted; a write is any actor's.
type Bin struct{ Schema }

func (Bin) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("owner").MaxLen(20).Filter()}
}

// A Vault is written by "writer" and read by its owner "alice" alone.
type Vault struct{ Schema }

func (Vault) Fields() []Field { return []Field{String("owner").MaxLen(20).Filter()} }

const (
	binRows = `[{"key":"writes","when":{"all":[{"field":"$actor.id","ne":null},{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}},` +
		`{"key":"owner-reads","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"owner","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}]`
	vaultRows = `[{"key":"writes","when":{"all":[{"field":"$actor.id","eq":"writer"},{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}},` +
		`{"key":"alice-reads","when":{"all":[{"field":"$actor.id","eq":"alice"},{"field":"$request.action","in":["get","list"]},{"field":"owner","eq":"alice"}]},"then":{"effect":"allow"}}]`
)

func init() {
	rowsOf[reflect.TypeOf(Bin{})] = binRows
	rowsOf[reflect.TypeOf(Vault{})] = vaultRows
}

// trashApp serves the schemas on PostgreSQL, over their tables.
func trashApp(t *testing.T, schemas ...Interface) *App {
	t.Helper()
	url := fromDDL(t, seededDDL(t, schemas))
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// A list that includes deleted records and a get agree (the law list_iff_get): the viewer reads a deleted bin of theirs by its id when the
// list with include_deleted shows it, the list without it does not, and the bin of another, deleted or not, is refused as a missing one is.
func TestAGetOfADeletedRecordAgreesWithTheListOfDeletedOnes(t *testing.T) {
	t.Parallel()
	a := trashApp(t, Bin{})
	mk := func(owner string, del bool) string {
		_, b := asUser(a, "alice", "POST", "/bins", `{"title":"t","owner":"`+owner+`"}`)
		id := idOf(t, b)
		if del {
			if c, b := asUser(a, "alice", "DELETE", "/bins/"+id, "", "If-Match", `"1.z0"`); c != 204 && c != 200 {
				t.Fatalf("delete: %d %s", c, b)
			}
		}
		return id
	}
	gone, live, others := mk("viewer", true), mk("viewer", false), mk("bob", true)
	hm := []string{"Accept", "application/vnd.z0+json"}
	c, b := asUser(a, "viewer", "GET", "/bins?include_deleted=true", "")
	if c != 200 || !strings.Contains(b, gone) || !strings.Contains(b, live) || strings.Contains(b, others) {
		t.Errorf("the viewer lists with deleted: %d %s", c, b)
	}
	if c, b := asUser(a, "viewer", "GET", "/bins", ""); c != 200 || strings.Contains(b, gone) || !strings.Contains(b, live) {
		t.Errorf("the viewer lists without deleted: %d %s", c, b)
	}
	for what, id := range map[string]string{"deleted": gone, "live": live} {
		if c, b := asUser(a, "viewer", "GET", "/bins/"+id, "", hm...); c != 200 || !strings.Contains(b, id) {
			t.Errorf("the viewer gets the %s bin the list shows: %d %s", what, c, b)
		}
	}
	ref, want := asUser(a, "viewer", "GET", "/bins/00000000-0000-4000-8000-000000000000", "", hm...)
	if c, b := asUser(a, "viewer", "GET", "/bins/"+others, "", hm...); c != ref || b != want || (ref != 403 && ref != 404) {
		t.Errorf("the viewer gets the deleted bin of bob: %d %s, want the answer of a missing id: %d %s", c, b, ref, want)
	}
}

// A get that refuses a record answers the same for every id: a deleted record is not told from a live or an absent one, so the refusal
// does not say whether a record exists.
func TestARefusedGetOfADeletedRecordSaysNothingAboutIt(t *testing.T) {
	t.Parallel()
	a := trashApp(t, Vault{})
	mk := func(owner string, del bool) string {
		_, b := asUser(a, "writer", "POST", "/vaults", `{"owner":"`+owner+`"}`)
		id := idOf(t, b)
		if del {
			if c, b := asUser(a, "writer", "DELETE", "/vaults/"+id, "", "If-Match", `"1.z0"`); c != 204 && c != 200 {
				t.Fatalf("delete: %d %s", c, b)
			}
		}
		return id
	}
	ids := map[string]string{"alice's deleted": mk("alice", true), "bob's deleted": mk("bob", true), "bob's live": mk("bob", false), "absent": "00000000-0000-4000-8000-000000000000"}
	hm := []string{"Accept", "application/vnd.z0+json"}
	for _, user := range []string{"bob", "alice", ""} {
		ref, want := asUser(a, user, "GET", "/vaults/"+ids["absent"], "", hm...) // 403 for who reads nothing, 404 for alice, whose scope leaves the id out
		if ref != 403 && ref != 404 {
			t.Fatalf("%q gets an absent id: %d %s", user, ref, want)
		}
		for what, id := range ids {
			c, b := asUser(a, user, "GET", "/vaults/"+id, "", hm...)
			if user == "alice" && what == "alice's deleted" {
				if c != 200 {
					t.Errorf("alice gets her deleted vault: %d %s", c, b)
				}
				continue
			}
			if c != ref || b != want {
				t.Errorf("%q gets %s: %d %s, want the answer of an absent id %s", user, what, c, b, want)
			}
		}
	}
}

// ---- policy_tree ----

// A Folder is read by its owner, by anyone when it is public, and by whoever holds a Share of it; a Share with write also changes it.
type Folder struct{ Schema }

func (Folder) Fields() []Field {
	return []Field{String("name").MaxLen(30), String("owner").MaxLen(20).Filter(), Bool("public").Default(false).Filter()}
}

type Share struct{ Schema }

func (Share) Fields() []Field {
	return []Field{String("user").MaxLen(20).Filter(), Bool("write").Default(false).Filter()}
}
func (Share) Edges() []Edge { return []Edge{To("folder", Folder{})} }

// folderInputs count the shares of the folder judged that the actor holds, and those that let them write.
const folderInputs = `[{"name":"shared","value":{"count":{"resource":"share","where":{"all":[{"field":"folder_id","eq":{"ref":"$record.id"}},` +
	`{"field":"user","eq":{"ref":"$actor.id"}}]}}}},` +
	`{"name":"writable","value":{"count":{"resource":"share","where":{"all":[{"field":"folder_id","eq":{"ref":"$record.id"}},` +
	`{"field":"user","eq":{"ref":"$actor.id"}},{"field":"write","eq":true}]}}}}]`

// folderRows: a person creates a folder of their own, changes one that is theirs or write-shared with them, and reads one that is theirs,
// public or shared with them (a restore reads).
const folderRows = `[{"key":"creates","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},` +
	`{"field":"owner","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` +
	`{"key":"changes","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["update","patch","delete"]},` +
	`{"any":[{"field":"owner","eq":{"ref":"$actor.id"}},{"field":"$input.writable","gte":1}]}]},"then":{"effect":"allow"}},` +
	`{"key":"reads","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["get","list","restore"]},` +
	`{"any":[{"field":"owner","eq":{"ref":"$actor.id"}},{"field":"public","eq":true},{"field":"$input.shared","gte":1}]}]},"then":{"effect":"allow"}}]`

// shareRows: a share is written by a person and never read (an aggregate reads it raw).
const shareRows = `[{"key":"written","when":{"all":[{"field":"$actor.present","eq":true},` +
	`{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}}]`

func treeServer(t *testing.T) (do func(user, method, path, body string, hdr ...string) (int, string), url string) {
	t.Helper()
	a, err := pgNew(t, []Interface{Folder{}, Share{}}, append(seedInputsTables(inputsTable{Folder{}, folderInputs, folderRows}, inputsTable{Share{}, "[]", shareRows}), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return func(user, method, path, body string, hdr ...string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}, ts.URL
}

// The scope of a rule that says "mine, or public, or shared with me" is the same on the resource path, in POST /batch and in the
// MCP tools: a read-shared folder is seen and not changed, a write-shared one is changed, a private one is not found.
func TestAnyAndExistsScopeEverySurface(t *testing.T) {
	t.Parallel()
	do, url := treeServer(t)
	id := func(body string) string {
		c, b := do("bob", "POST", "/folders", body)
		if c != 201 {
			t.Fatalf("create %s: %d %s", body, c, b)
		}
		return idOf(t, b)
	}
	pub, priv := id(`{"name":"pub","owner":"bob","public":true}`), id(`{"name":"priv","owner":"bob"}`)
	ro, rw := id(`{"name":"ro","owner":"bob"}`), id(`{"name":"rw","owner":"bob"}`)
	for _, s := range []string{`{"user":"alice","folder_id":"` + ro + `"}`, `{"user":"alice","folder_id":"` + rw + `","write":true}`} {
		if c, b := do("bob", "POST", "/shares", s); c != 201 {
			t.Fatalf("share %s: %d %s", s, c, b)
		}
	}
	_, list := do("alice", "GET", "/folders", "")
	for name, want := range map[string]bool{pub: true, ro: true, rw: true, priv: false} {
		if strings.Contains(list, name) != want {
			t.Errorf("alice lists %s: %v, want %v", name, !want, want)
		}
	}
	if c, _ := do("alice", "GET", "/folders/"+priv, ""); c != 404 {
		t.Errorf("a private folder: %d, want 404", c)
	}
	// /batch: the rule is asked of each item with its own Old and New
	batch := `{"operations":[{"resource":"folders","op":"patch","id":"` + rw + `","if_match":1,"body":{"name":"rw2"}}]}`
	if c, b := do("alice", "POST", "/batch", batch); c != 200 {
		t.Errorf("batch patch of a write-shared folder: %d %s", c, b)
	}
	batch = `{"operations":[{"resource":"folders","op":"patch","id":"` + ro + `","if_match":1,"body":{"name":"ro2"}}]}`
	if c, b := do("alice", "POST", "/batch", batch); c != 403 {
		t.Errorf("batch patch of a read-shared folder: %d %s, want 403", c, b)
	}
	// MCP: a document offers the controls the scope allows now
	cs := mcpSessionAs(t, url+"/mcp", "alice")
	folders := hrefOf(t, cs, "/folders")
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + ro}); isErr || !strings.Contains(text, `"ro"`) || strings.Contains(text, `"patch"`) {
		t.Errorf("mcp open of a read-shared folder: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + rw}); isErr || !strings.Contains(text, `"patch"`) {
		t.Errorf("mcp open of a write-shared folder: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + priv}); !isErr && strings.Contains(text, `"priv"`) {
		t.Errorf("mcp open of a private folder: %s", text)
	}
}

// ---- rows_helpers ----

// The tables of the test resources: each resource named below has the rows of its rule in
// rowsOf, and the spy of the rule that recorded what it was asked, in spyOf. They are filled here, in one place.

// actorRows let an actor do anything and nobody without one.
const actorRows = portalRows

// memoScopes are the scopes of a token that reads and writes a Memo.
var memoScopes = []string{"memos:read", "memos:list", "memos:create"}

// memoRows: read to see (memos:read), write to change (memos:create), and nobody without an actor.
const memoRows = `[{"key":"no-read","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.scopes","lacks":"memos:read"}]},"then":{"effect":"deny"}},` +
	`{"key":"no-write","when":{"all":[{"field":"$request.action","in":["create","update","patch","delete","restore"]},{"field":"$request.scopes","lacks":"memos:create"}]},"then":{"effect":"deny"}},` +
	`{"key":"an-actor","when":{"field":"$actor.id","ne":null},"then":{"effect":"allow"}}]`

// askedRows deny the plain edit of the note "deny" and allow the rest.
const askedRows = `[{"key":"deny-edit","when":{"all":[{"field":"$request.action","in":["patch","update"]},{"field":"$new.note","eq":"deny"}]},"then":{"effect":"deny"}},` + allowRow + `]`

// askSpy notes each question put to the table of resource, as its Go rule did (internal_test).
func askSpy(resource string) func(context.Context, Request) {
	return func(_ context.Context, req Request) { noteAsk(resource, req) }
}

// wicketSpy notes the questions of Wicket, and whether one met a token of a request in its context.
func wicketSpy(ctx context.Context, req Request) {
	noteAsk("wicket", req)
	if _, ok := PrincipalFrom(ctx); ok && req.Handler != "" && req.New["title"] == "s" { // the one write of that test whose context carries a token
		wicketSawPrincipal.Store(true)
	}
}

// inputsTable is the table of one resource that reads other records: its rows, and the named inputs they read, a JSON array of
// {"name", "value"} (docs/policy-reference.md "Inputs and aggregates"). The rows of rowsOf have none.
type inputsTable struct {
	of           Interface
	inputs, rows string
}

// seedInputsTables seeds the tables ts, and no other: seedTables for tables with inputs.
func seedInputsTables(ts ...inputsTable) []Option {
	var tables []map[string]any
	for _, t := range ts {
		r, _, err := resourceOf(t.of)
		if err != nil {
			return nil
		}
		tb := tableOf(t.rows)
		tb["inputs"] = json.RawMessage(t.inputs)
		tables = append(tables, map[string]any{"name": "allow-" + r.Name, "resource": r.Name, "table": tb})
	}
	b, _ := json.Marshal(tables)
	return []Option{FixtureTables(b)} // no owner: the decision resources stay closed, as in seedTables
}

func init() {
	for _, c := range []table{
		{Memo{}, memoRows},               // auth_test
		{Dryling{}, noDeleteRows},        // batch_dry_run_test
		{GrantOrder{}, grantRows},        // condition_bind_test
		{AskedTwice{}, askedRows},        // auth_challenge_test, auth_scope_test
		{Ledger{}, actorRows},            // auth_scope_test
		{Brochure{}, brochureRows},       // files_test
		{Vestibule{}, vestibuleRows},     // hook_as_rule_test
		{Foyer{}, vestibuleRows},         // hook_as_rule_test
		{Bond{}, bondRows},               // internal_handlers_test
		{Keeper{}, "[" + allowRow + "]"}, // internal_handlers_test
		{Cashbook{}, internalRows},       // internal_test: only the engine's own bookkeeping
		{Conduit{}, internalRows},        // internal_test
		{Wicket{}, "[" + allowRow + "]"}, // internal_test
		{Lockbox{}, "[]"},                // internal_test: a table with no row, closed
		{Ticket{}, ticketRows()},         // policy_range
		{Folio{}, folioRows},             // part (the writers: Request.Writers)
		{Slipnote{}, slipnoteRows},       // unless
		{ProbeClosed{}, probeClosed},     // startprobe
		{ProbeGet{}, probeRowOnAction("get")},
		{ProbeFile{}, probeRowOnAction("create")},
		{ProbeNarrow{}, probeNarrow},
		{ProbeRecord{}, probeRecord},
		{ProbeSaw{}, probeRefuse},
	} {
		rowsOf[reflect.TypeOf(c.of)] = c.rows
	}
	for _, s := range []Interface{Docket{}, FolioLine{}, Variant{}, Alpha{}, HidOvr{}, ProbeOpen{}} { // operations_node, part, rules, setting_resource, startprobe
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
	spyOf[reflect.TypeOf(Bond{})] = askSpy("bond")
	spyOf[reflect.TypeOf(Cashbook{})] = askSpy("cashbook")
	spyOf[reflect.TypeOf(Conduit{})] = askSpy("conduit")
	spyOf[reflect.TypeOf(Wicket{})] = wicketSpy
	spyOf[reflect.TypeOf(Folio{})] = folioSpy
	spyOf[reflect.TypeOf(ProbeSaw{})] = func(_ context.Context, req Request) { // a request with no user that is not a visitor reached the table
		if req.Actor == "" && !req.Anonymous {
			probeSaw.Store(true)
		}
	}
}

// ---- rules ----

// Alpha is a resource whose table allows every request (rowsOf).
type Alpha struct{ Schema }

func (Alpha) Plural() string  { return "alphas" }
func (Alpha) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }

// tableOfIn is the row keys (a JSON array) and the reason of the version of resource's table that is in force ("active") or the newest that is
// not ("draft").
func tableOfIn(t *testing.T, u, resource, status string) (keys, reason string) {
	t.Helper()
	q := `FROM decisions d JOIN decision_versions v ON v.decision_id::text = d.id::text WHERE d.resource = '` + resource + `' AND ` +
		map[string]string{"active": `v.id::text = d.active_version_id::text`, "draft": `v.id::text IS DISTINCT FROM d.active_version_id::text`}[status] +
		` ORDER BY v.created_at DESC LIMIT 1`
	return oneText(t, u, `SELECT jsonb_path_query_array(v."table"::jsonb, '$.rows[*].key')::text `+q), oneText(t, u, `SELECT coalesce(v.reason, '') `+q)
}

// draftsOf counts the versions of resource's table that are not in force.
// ---- seed_numbers ----

// Dial has a number field, for a seed row that holds a number.
type Dial struct{ Schema }

func (Dial) Fields() []Field { return []Field{Int("level").Optional()} }

var dialSchemas = []Interface{Dial{}}

// dialSeed is the seed of the dial's table with one row that holds a number as the seed writes it (3e2: the store keeps 300).
func dialSeed() Option {
	rows := "[" + allowRow + `,{"key":"low","when":{"field":"level","lt":3e2},"then":{"effect":"allow"}}]`
	table, _ := json.Marshal(tableOf(rows))
	return FixtureTables([]byte(`[{"name":"dials","resource":"dial","table":` + string(table) + `}]`))
}

func versionsOfDial(t *testing.T, u string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id::text = v.decision_id::text WHERE d.resource = 'dial'`)
}

// A seed that writes 3e2 and the store that keeps 300 are one table: restarted twice, the seed adds no draft.
func TestASeedNumberIsComparedByValue(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, dialSchemas))
	for i := range 3 {
		if err := startSeededOf(t, dialSchemas, u, "ann", dialSeed()); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	if n := versionsOfDial(t, u); n != 1 {
		t.Errorf("%d versions after three starts of one seed, want 1", n)
	}
}

// The seed's version is looked for among the newest 500 versions of the table: with 500 older ones of other tables (the seed's the newest of
// 501) a restart finds it and adds nothing.
func TestASeedVersionNewestOf501IsFound(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, dialSchemas))
	if err := startSeededOf(t, dialSchemas, u, "ann", dialSeed()); err != nil {
		t.Fatal(err)
	}
	exec(t, u, `INSERT INTO decision_versions SELECT (jsonb_populate_record(v, jsonb_build_object('id', gen_random_uuid(), 'table', '[]'::jsonb,
		'created_at', v.created_at - make_interval(secs => g)))).* FROM decision_versions v, generate_series(1, 500) g`)
	if err := startSeededOf(t, dialSchemas, u, "ann", dialSeed()); err != nil {
		t.Fatal(err)
	}
	if n := versionsOfDial(t, u); n != 501 {
		t.Errorf("%d versions, want 501: the seed's, the newest, was offered again", n)
	}
}

// An edit does not carry forward the reason of the first version. Even a mark
// older than the 500 versions searched for a matching draft protects the edit.
func TestAnEditKeepsTheAddedRows(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	exec(t, u, seededDDL(t, dialSchemas))
	start := func() {
		t.Helper()
		if err := startSeededOf(t, dialSchemas, u, "ann", dialSeed()); err != nil {
			t.Fatal(err)
		}
	}
	start()
	exec(t, u, `INSERT INTO decision_versions SELECT (jsonb_populate_record(v, jsonb_build_object('id', gen_random_uuid(),
		'table', jsonb_set(v."table", '{rows,0,key}', '"earlier"'), 'reason', CASE WHEN g = 500 THEN 'put in force by the start; rows added by the seed entry a' ELSE 'edited' END,
		'created_at', v.created_at - make_interval(secs => g)))).* FROM decision_versions v JOIN decisions d ON d.id = v.decision_id
		CROSS JOIN generate_series(1, 500) g WHERE d.resource = 'dial'`)
	exec(t, u, `UPDATE decision_versions SET reason = 'edited', "table" = jsonb_set("table", '{rows,0,key}', '"edited"')
		WHERE id = (SELECT active_version_id FROM decisions WHERE resource = 'dial')`)
	start()
	if n := versionsOfDial(t, u); n != 501 {
		t.Errorf("%d versions, want the 501 already there", n)
	}
}

// ---- seed_record ----

// seedBadge is a resource of the plugin badger below.
type seedBadge struct{ Schema }

func (seedBadge) Fields() []Field { return []Field{String("code").MaxLen(20).Unique()} }

const (
	badgerCreates = `{"key":"badger-creates","when":{"all":[{"field":"$request.handler","eq":"badger"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
)

func badgeTable(rows ...string) string {
	return `{"name":"badges","resource":"seed_badge","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
}

// badgerOpts are the options of an app with the plugin badger (it declares seedBadge) and the seed entries given, each a JSON object.
func badgerOpts(entries ...string) []Option {
	_, plug := WithPlugin(Plugin{Name: "badger", Schemas: []Interface{seedBadge{}}})
	return []Option{plug, FixtureTables([]byte("[" + strings.Join(entries, ",") + "]"))}
}

// startOn starts an app of schemas on the database u with opts and closes it at once, and gives its error.
func startOn(t *testing.T, u string, schemas []Interface, opts []Option) error {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	a, err := New(schemas, append(slices.Clone(opts), WithPool(pool))...)
	if err == nil {
		a.Close()
	}
	return err
}

func badgeCodes(t *testing.T, u string) []string {
	t.Helper()
	c, err := pgx.Connect(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	rows, err := c.Query(context.Background(), `SELECT code FROM seed_badges WHERE deleted_at IS NULL ORDER BY code`)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return codes
}

func TestAPluginSchemaTheAppListsItselfIsOneResource(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Mailing{}, seedBadge{}}
	opts := badgerOpts(badgeTable(badgerCreates))
	u := pgDB(t, schemas, opts...)
	if err := startOn(t, u, schemas, opts); err != nil {
		t.Fatalf("the same type in both lists: %v", err)
	}
}

// A seed that changed is saved and not in force, and every start says so while no later version is in force: with the version, and what decides
// meanwhile. A start of the seed in force says nothing of it, nor does one after an owner put a version of their own in force.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestEveryStartSaysThatAChangedSeedIsNotInForce(t *testing.T) {
	u := initDB(t)
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	const line = "a version from z0 is saved and is NOT in force"
	from := 0
	start := func(rows string) string { // what the start says of the seed, "" for nothing
		t.Helper()
		table, _ := json.Marshal([]map[string]any{{"name": "alphas", "resource": "alpha", "table": tableOf(rows)}})
		if _, errs, err := ownerStart(t, u, "ann", FixtureTables(table)); err != nil {
			t.Fatalf("%v %s", err, errs)
		}
		out := logs.String()[from:]
		from += len(out)
		for l := range strings.Lines(out) {
			if strings.Contains(l, line) {
				return l
			}
		}
		return ""
	}
	first := "[" + allowRow + "]"
	changed := `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}]`
	for _, c := range []string{"the first start", "the same seed again"} {
		if said := start(first); said != "" {
			t.Errorf("%s: %s", c, said)
		}
	}
	alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
	for _, c := range []string{"the start that saves it", "the next one"} {
		said := start(changed)
		draft := oneText(t, u, `SELECT v.id::text FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha' ORDER BY v.created_at DESC LIMIT 1`)
		active := oneText(t, u, `SELECT active_version_id::text FROM decisions WHERE resource = 'alpha'`)
		for _, want := range []string{"level=WARN", "table=alpha", "version=" + draft, "in_force=" + active, "the older version in force still holds", "z0's table", "replaces yours", "do nothing to keep yours"} {
			if !strings.Contains(said, want) {
				t.Errorf("%s does not say %q: %s", c, want, said)
			}
		}
	}
	a, _, err := ownerStart(t, u, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + allowRow + "," + strings.Replace(allowRow, `"key":"`, `"key":"her-`, 1) + "]")})
		if err != nil {
			return err
		}
		_, err = tx.Action("decision", alpha, "activate", map[string]any{"active_version_id": v["id"]})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	from = len(logs.String())
	if said := start(changed); said != "" {
		t.Errorf("after ann put her own version in force: %s", said)
	}
	// The current version is an edit. If an earlier one records added rows,
	// a different draft must not be offered.
	exec(t, u, `UPDATE decision_versions SET reason = 'put in force by the start; rows added by the seed entry a'
		WHERE id = (SELECT id FROM decision_versions WHERE decision_id = '`+alpha+`' ORDER BY created_at LIMIT 1)`)
	if said := start(strings.Replace(first, `"key":"`, `"key":"later-`, 1)); said != "" {
		t.Errorf("the start offered to replace the edit: %s", said)
	}
	if n := countOf(t, u, "SELECT count(*) FROM decision_versions WHERE decision_id=$1", alpha); n != 3 {
		t.Errorf("the start left %d versions, want the original, the draft and the edit", n)
	}
}

// A handler that finds no row is told why: the table in force lacks it, or no table is in force; and which version waits, when one does.
func TestTheStartSaysWhyAHandlerHasNoRow(t *testing.T) {
	t.Parallel()
	_, needs := plugHandler(Handler{Name: "writer", Needs: []Need{{"alpha", OpCreate}}})
	refused := func(u string, opts ...Option) string {
		t.Helper()
		_, _, err := ownerStart(t, u, "ann", append(opts, needs)...)
		if err == nil {
			t.Fatal("the start went on")
		}
		return err.Error()
	}
	const has, write = `the handler "writer" has no row: `, `; an owner chooses the rule on the screen, over the API or over MCP`
	people := `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}]`
	seed := func(rows string) Option {
		table, _ := json.Marshal([]map[string]any{{"name": "alphas", "resource": "alpha", "table": tableOf(rows)}})
		return FixtureTables(table)
	}
	waits := func(u string) string {
		return write + " (the newest version of the table, " + oneText(t, u, `SELECT v.id::text FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'alpha' ORDER BY v.created_at DESC LIMIT 1`) +
			", waits and is not in force: read whether it has the row)"
	}

	u := initDB(t)
	if got := refused(u); !strings.Contains(got, has+"no table of alpha is in force, so nothing admits it to create"+write) {
		t.Errorf("with no table: %s", got)
	}
	if a, _, err := ownerStart(t, u, "ann"); err != nil { // served with no table: a table that comes later waits
		t.Fatal(err)
	} else {
		a.Close()
	}
	if got := refused(u, seed("["+allowRow+"]")); !strings.Contains(got, has+"no table of alpha is in force, so nothing admits it to create"+waits(u)) {
		t.Errorf("with a table that waits: %s", got)
	}
	u = initDB(t)
	if a, _, err := ownerStart(t, u, "ann", seed(people)); err != nil {
		t.Fatal(err)
	} else {
		a.Close()
	}
	if got := refused(u, seed(people)); !strings.Contains(got, has+"no row of the table of alpha admits it to create"+write) {
		t.Errorf("with a table that lacks it: %s", got)
	}
	if got := refused(u, seed("["+allowRow+"]")); !strings.Contains(got, has+"no row of the table of alpha admits it to create"+waits(u)) {
		t.Errorf("with a table that lacks it and one that waits: %s", got)
	}
	nobody := `[{"key":"nobody","then":{"effect":"deny"}}]`
	if got := refused(u, seed(nobody)); !strings.Contains(got, has+"no row of the table of alpha admits it to create"+waits(u)) || strings.Contains(got, "activates") {
		t.Errorf("with one that waits and shuts everybody out, which nobody may be told to activate: %s", got)
	}
}

// The way in for a handler that needs a row the table in force lacks, as docs/deploy.md says it: the release that knows the handler and lists no
// Needs starts, an owner puts the table with its row in force there, and the release that lists them starts. The release before refuses the row.
func TestTheRowOfANewHandlerTakesTwoReleases(t *testing.T) {
	t.Parallel()
	u := initDB(t)
	people := `{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`
	writer := `{"key":"writer","when":{"all":[{"field":"$request.handler","eq":"writer"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	first, _ := json.Marshal([]map[string]any{{"name": "alphas", "resource": "alpha", "table": tableOf("[" + people + "]")}})
	activate := func(a *App) error {
		return ownerAs(t, a, "ann", func(tx Tx) error {
			alpha := oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'alpha'`)
			v, err := tx.Create("decision_version", map[string]any{"decision_id": alpha, "table": tableOf("[" + people + "," + writer + "]")})
			if err != nil {
				return err
			}
			_, err = tx.Action("decision", alpha, "activate", map[string]any{"active_version_id": v["id"]})
			return err
		})
	}
	start := func(opts ...Option) (*App, error) {
		a, _, err := ownerStart(t, u, "ann", append(opts, FixtureTables(first))...)
		return a, err
	}
	before, err := start()
	if err != nil {
		t.Fatal(err)
	}
	if err := activate(before); err == nil {
		t.Error("the release that does not know the handler took its row")
	}
	_, needs := plugHandler(Handler{Name: "writer", Needs: []Need{{"alpha", OpCreate}}})
	if _, err := start(needs); err == nil {
		t.Fatal("the release that needs the row started without it")
	}
	_, knows := plugHandler(Handler{Name: "writer"})
	between, err := start(knows)
	if err != nil {
		t.Fatal(err)
	}
	if err := activate(between); err != nil {
		t.Fatalf("the release that knows the handler: %v", err)
	}
	if _, err := start(needs); err != nil {
		t.Errorf("the release that needs the row, which is in force: %v", err)
	}
}

// The line of a flow: a first start that leaves it out for a table that is missing says so and names the resource, and so does the next; a flow whose
// definition changed is the older version's still; a hand-over says it once. With nobody declared the line says who has to be first.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestEveryStartSaysThatASeedFlowIsNotInForce(t *testing.T) {
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	from := 0
	start := func(u, owners string, want int, entries ...string) string { // the lines of the seed that waits
		t.Helper()
		if err := startSeeded(t, u, owners, seedOf(entries...)); err != nil {
			t.Fatal(err)
		}
		out, said, n := logs.String()[from:], "", 0
		from += len(out)
		for l := range strings.Lines(out) {
			if strings.Contains(l, "is saved and is NOT in force") {
				said += l
				n++
			}
		}
		if n != want {
			t.Errorf("the start of %q says %d lines, want %d: %s", owners, n, want, said)
		}
		return said
	}
	holds := func(said string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(said, want) {
				t.Errorf("the line does not say %q: %s", want, said)
			}
		}
	}
	version := func(u, flow string) string {
		return oneText(t, u, `SELECT v.id::text FROM flow_versions v JOIN flows f ON f.id = v.flow_id WHERE f.name = '`+flow+`' ORDER BY v.created_at DESC LIMIT 1`)
	}

	u := seedFlowDB(t)
	for range 2 { // and the flow behind the one that waits is in force: one that waits ends nothing
		said := start(u, "ann", 1, alphaTableEntry(), flowEntry("reads_lobby", "lobby"), flowEntry("reads_alpha", "alpha"))
		if n := countOf(t, u, `SELECT count(*) FROM flows WHERE name = 'reads_alpha' AND active_version_id IS NOT NULL`); n != 1 {
			t.Errorf("the flow behind the one that waits is in force %d times, want 1", n)
		}
		holds(said, "flow=reads_lobby", "version="+version(u, "reads_lobby"), "a flow does not run", "no table in force (lobby)", "an owner activates the version")
		if strings.Contains(said, "make the database again") || strings.Contains(said, "init --owner") {
			t.Errorf("the line advises what does not help: %s", said)
		}
	}

	u = seedFlowDB(t)
	start(u, "ann", 0, alphaTableEntry(), flowEntry("reads_alpha", "alpha"))
	start(u, "ann", 0, alphaTableEntry(), flowEntry("reads_alpha", "alpha"))
	later := strings.Replace(flowEntry("reads_alpha", "alpha"), `"stepId":"a"`, `"stepId":"b"`, 1)
	for _, owners := range []string{"ann", "ann", "bob"} {
		holds(start(u, owners, 1, alphaTableEntry(), later), "flow=reads_alpha", "version="+version(u, "reads_alpha"), "the older version in force still holds", "make the database again")
	}
	if n := countOf(t, u, `SELECT count(*) FROM flow_versions`); n != 2 {
		t.Errorf("%d versions of the flow, want the first and the later one", n)
	}

	u = seedFlowDB(t)
	holds(start(u, "", 1, alphaTableEntry(), flowEntry("reads_lobby", "lobby")), "flow=reads_lobby", "No owner is declared yet: <app> init --owner OWNER")
	holds(start(u, "", 2, alphaTableEntry(`{"key":"one","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}`), flowEntry("reads_lobby", "lobby")), "table=alpha", "No owner is declared yet")
}

// ---- table_members ----

// A Hamper and a Trunk have the tables of TestEachMemberOfATableDoesWhatThePageSays.
type Hamper struct{ Schema }

func (Hamper) Fields() []Field {
	return []Field{String("label").MaxLen(20), Int("weight").Filter(), String("note").MaxLen(20).Optional()}
}

type Trunk struct{ Hamper }

// The table of a release that is written out as docs/policy-reference.md has it, with every member there is: hit, outputs with fields, inputs, and rows with
// key, when, then; a row with no when is of every request, the fields of a row are what a get shows and a patch changes, and a deny row wins from the last
// place. The table of a Trunk has none that may be left out, and refuses what no row allows with the row default.
func TestEachMemberOfATableDoesWhatThePageSays(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Hamper{}, Trunk{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), FixtureTables([]byte(`[
		{"name": "hampers", "resource": "hamper", "table": {
			"hit": "PRIORITY",
			"outputs": [{"name": "effect", "values": ["deny", "allow"]}, {"name": "fields", "type": "list"}],
			"inputs": [{"name": "heavy", "value": {"count": {"resource": "hamper", "where": {"field": "weight", "gt": 100}}}}],
			"rows": [
				{"key": "everything", "then": {"effect": "allow", "fields": ["label", "weight"]}},
				{"key": "makes", "when": {"field": "$request.action", "eq": "create"}, "then": {"effect": "allow"}},
				{"key": "one-heavy", "when": {"all": [{"field": "$request.action", "eq": "create"}, {"field": "$input.heavy", "gte": 1}]}, "then": {"effect": "deny"}}
			]}},
		{"name": "trunks", "resource": "trunk", "table": {"hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
			"rows": [{"key": "reads", "when": {"field": "$request.action", "eq": "list"}, "then": {"effect": "allow"}}]}}]`)))
	hamper := ts.URL + "/hampers/" + idOf(t, asPerson(t, "POST", ts.URL+"/hampers", `{"label":"a","weight":5,"note":"n"}`, 201))
	if got := asPerson(t, "GET", hamper, "", 200); !strings.Contains(got, `"label":"a"`) || !strings.Contains(got, `"weight":5`) || strings.Contains(got, `"note"`) {
		t.Errorf("a get shows %s, want the label and the weight alone", got)
	}
	if got := asPerson(t, "PATCH", hamper, `{"note":"m"}`, 403, "If-Match", `"1"`); !strings.Contains(got, `"row":"default"`) {
		t.Errorf("a patch of a field that no row lists: %s", got)
	}
	asPerson(t, "PATCH", hamper, `{"weight":101}`, 200, "If-Match", `"1"`)
	if got := asPerson(t, "POST", ts.URL+"/hampers", `{"label":"b","weight":1}`, 403); !strings.Contains(got, `"row":"one-heavy"`) || !strings.Contains(got, `"decision":"hampers"`) {
		t.Errorf("a create that two rows allow and the last one denies: %s", got)
	}
	asPerson(t, "DELETE", hamper, "", 204, "If-Match", `"2"`)

	asPerson(t, "GET", ts.URL+"/trunks", "", 200)
	if got := asPerson(t, "POST", ts.URL+"/trunks", `{"label":"b","weight":1}`, 403); !strings.Contains(got, `"row":"default"`) || !strings.Contains(got, `"decision":"trunks"`) {
		t.Errorf("what no row allows: %s", got)
	}
}

// ---- seed_twice ----

// The modules give one document each. Their entries are taken in the
// order given; a resource or a name seeded twice stops the start (exit 2) naming both entries.

var seedSchemas = []Interface{Lobby{}, Mailing{}}

// seededOn opens the app of seedSchemas with opts over a PostgreSQL database of its own (store is not read; the test is skipped when no
// PostgreSQL answers), with a pool of its own on it, and gives the URL of that database.
func seededOn(t *testing.T, store string, opts ...Option) (*App, string) {
	t.Helper()
	u := scratch(t)
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, seedSchemas, opts...); code != 0 {
		t.Fatalf("ddl: %d %s", code, e.String())
	}
	exec(t, u, o.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(seedSchemas, append(opts, WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	return a, u
}

// Two Rules, one resource each: both tables are in force after the start, the second does not drop the first.
func TestSeedTwiceConcatenated(t *testing.T) {
	t.Parallel()
	a, _ := seededOn(t, "postgres", FixtureTables(lobbySeed(anyoneCreates)), FixtureTables(mailingSeed(anyoneCreates)))
	ann := Principal{Actor: "ann", Kind: KindPerson}
	for _, resource := range []string{"lobby", "mailing"} {
		ask := Request{Resource: resource, Op: OpCreate, New: map[string]any{"title": "x"}}
		if err := Allowed(a.carry(t.Context()), ask, ann); err != nil {
			t.Errorf("%s: its table is not in force: %v", resource, err)
		}
	}
}

// Two documents with a table of one resource stop the start. The error names both entries.
func TestSeedOfTwoModulesSameResource(t *testing.T) {
	t.Parallel()
	again := []byte(strings.Replace(string(lobbySeed(anyoneCreates)), `"lobbies"`, `"lobbies-b"`, 1))
	seed := []Option{FixtureTables(lobbySeed(anyoneCreates)), FixtureTables(again)}
	_, err := pgNew(t, seedSchemas, seed...)
	if err == nil || !strings.Contains(err.Error(), "Rules 1, entry 1") || !strings.Contains(err.Error(), "Rules 2, entry 1") {
		t.Fatalf("err = %v", err)
	}
}

// One resource seeded twice, or one name given twice, is a setup error (exit 2) of every command that reads the seed, and the message names
// both entries.
func TestSeedSameResourceTwice(t *testing.T) {
	t.Parallel()
	again := []byte(strings.Replace(string(lobbySeed(anyoneCreates)), `"lobbies"`, `"lobbies-again"`, 1))
	sameName := []byte(strings.Replace(string(mailingSeed(anyoneCreates)), `"mailings"`, `"lobbies"`, 1))
	for name, c := range map[string]struct {
		opts []Option
		want []string
	}{
		"a resource": {[]Option{FixtureTables(lobbySeed(anyoneCreates)), FixtureTables(again)}, []string{`"lobby"`, `"lobbies"`, `"lobbies-again"`, "Rules 1", "Rules 2"}},
		"a name":     {[]Option{FixtureTables(lobbySeed(anyoneCreates)), FixtureTables(sameName)}, []string{`"lobbies"`, `"lobby"`, `"mailing"`, "Rules 1", "Rules 2"}},
	} {
		if _, err := pgNew(t, seedSchemas, c.opts...); err == nil {
			t.Errorf("%s: New started", name)
		} else {
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%s: the error does not name %s: %v", name, w, err)
				}
			}
		}
		for _, args := range [][]string{{"serve"}, {"ddl"}, {"init", "--owner", "ann"}} {
			var o, e syncBuffer
			if code := run(context.Background(), args, pgEnv(t, seedSchemas), nil, &o, &e, seedSchemas, c.opts...); code != 2 || !strings.Contains(e.String(), "Rules") {
				t.Errorf("%s, %v: exit %d, %q", name, args, code, e.String())
			}
		}
	}
}

// ---- unless ----

// A Slipnote is read by anyone but its creator, and, while it has an approver, only when the approver is not the reader.
type Slipnote struct{ Schema }

func (Slipnote) Fields() []Field {
	return []Field{String("title").MaxLen(30), String("approver").MaxLen(20).Optional().Filter()}
}

// slipnoteRows: a reader is denied the record they created or approve (an OR of two atoms, NULL where the approver is empty), a signed-in
// actor does the rest.
const slipnoteRows = `[{"key":"not-mine","when":{"all":[{"field":"$request.action","in":["get","list"]},` +
	`{"any":[{"field":"created_by","eq":{"ref":"$actor.id"}},{"field":"approver","eq":{"ref":"$actor.id"}}]}]},"then":{"effect":"deny"}},` +
	`{"key":"signed-in","when":{"field":"$actor.present","eq":true},"then":{"effect":"allow"}}]`

// A get and a list give the same answer for every record: a deny that is an OR of two atoms keeps what is definitely not denied, and a
// record whose deny field is empty is denied.
func TestUnlessGetAndListAgreeOnEveryRecord(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Slipnote{}}, append(allowAllSeed([]Interface{Slipnote{}}), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	do := func(user, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	make1 := func(user, body string) string {
		c, b := do(user, "POST", "/slipnotes", body)
		if c != 201 {
			t.Fatalf("create %s: %d %s", body, c, b)
		}
		return idOf(t, b)
	}
	// by whom, with which approver: the deny of alice is created_by = alice OR approver = alice
	mine := make1("alice", `{"title":"mine","approver":"bob"}`)         // creator is alice: true OR false, denied
	approved := make1("bob", `{"title":"approved","approver":"alice"}`) // false OR true, denied
	open := make1("bob", `{"title":"open"}`)                            // false OR NULL, unknown, denied
	cleared := make1("bob", `{"title":"cleared","approver":"carol"}`)   // false OR false, kept
	got, list := do("alice", "GET", "/slipnotes", "")
	if got != 200 {
		t.Fatalf("list: %d %s", got, list)
	}
	for id, want := range map[string]bool{mine: false, approved: false, open: false, cleared: true} {
		code, _ := do("alice", "GET", "/slipnotes/"+id, "")
		if inList := strings.Contains(list, id); inList != want || (code == 200) != want {
			t.Errorf("record %s: listed %v, got %d, want kept %v", id, inList, code, want)
		}
	}
}

// ---- unstored ----

// Lobby has no table: only z0.Allowed and the permission tables see it.
type Lobby struct{ Schema }

func (Lobby) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }
func (Lobby) Unstored() bool  { return true }

func lobbySeed(rows ...string) []byte {
	return []byte(`[{"name":"lobbies","resource":"lobby","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
}

// An Unstored resource has no table in the DDL, no route, no OpenAPI path, no link of the entry (so /mcp, which reads the entry,
// cannot reach it), and no operation in the catalogue, whose vocabulary still names it.
func TestUnstoredHasNoTableNoRouteNoPath(t *testing.T) {
	t.Parallel()
	code, ddl, e := do(t, pgEnv(t, []Interface{Lobby{}, Mailing{}}), []Interface{Lobby{}, Mailing{}}, "ddl")
	if code != 0 || strings.Contains(ddl, `"lobbies"`) || !strings.Contains(ddl, `"mailings"`) {
		t.Errorf("ddl: exit %d, %s\n%s", code, e, ddl)
	}
	a, err := pgNew(t, []Interface{Lobby{}, Mailing{}}, FixtureTables(lobbySeed(anyoneCreates)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ts := httptest.NewServer(a)
	defer ts.Close()
	get := func(path, accept string) (int, string) {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		req.Header.Set("Accept", accept)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if c, b := get("/lobbies", "application/json"); c != http.StatusNotFound {
		t.Errorf("GET /lobbies: %d %s", c, b)
	}
	if c, b := send(t, "POST", ts.URL+"/lobbies", `{"title":"x"}`, ""); c != http.StatusNotFound {
		t.Errorf("POST /lobbies: %d %s", c, b)
	}
	if c, b := send(t, "POST", ts.URL+"/batch", `{"operations":[{"resource":"lobbies","op":"create","body":{"title":"x"}}]}`, ""); c != http.StatusBadRequest {
		t.Errorf("a batch create of a lobby: %d %s", c, b)
	}
	if _, spec := get("/openapi.json", "application/json"); strings.Contains(spec, "lobbies") || strings.Contains(spec, `"lobby"`) || !strings.Contains(spec, "/mailings") {
		t.Errorf("the OpenAPI document names the lobby, or not the mailing")
	}
	if _, doc := get("/", "application/vnd.z0+json"); strings.Contains(doc, "lobb") || !strings.Contains(doc, "/mailings") {
		t.Errorf("the entry: %s", doc)
	}
	_, cat := get("/catalogue.json", "application/json")
	var c struct {
		Operations []struct{ Resource string }
		Resources  []struct{ Name string }
	}
	if err := json.Unmarshal([]byte(cat), &c); err != nil {
		t.Fatal(err)
	}
	named := false
	for _, r := range c.Resources {
		named = named || r.Name == "lobby"
	}
	for _, o := range c.Operations {
		if o.Resource == "lobby" {
			t.Errorf("the catalogue lists an operation of the lobby")
		}
	}
	if !named {
		t.Error("the catalogue's vocabulary does not name the lobby")
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	if text, _ := tool(t, cs, "open", nil); strings.Contains(text, "lobb") {
		t.Errorf("/mcp reaches the lobby: %s", text)
	}
}

// Kiosk is Unstored but declares what needs a table or a route: an edge, a file, Writers and an action.
type Kiosk struct{ Schema }

func (Kiosk) Fields() []Field {
	return []Field{File("doc").MaxSize(1024).Accept("text/plain"), Enum("state").Values("a", "b").Default("a")}
}
func (Kiosk) Edges() []Edge     { return []Edge{To("mailing", Mailing{})} }
func (Kiosk) Unstored() bool    { return true }
func (Kiosk) Writers() bool     { return true }
func (Kiosk) Actions() []Action { return []Action{Act("close").Sets("state", "b").From("a")} }

// Stay has an edge to the Unstored Lobby, which has no table to refer to.
type Stay struct{ Schema }

func (Stay) Fields() []Field { return []Field{String("title").MaxLen(20).Default("")} }
func (Stay) Edges() []Edge   { return []Edge{To("lobby", Lobby{})} }

// New refuses an Unstored resource that is an edge's target or declares an edge, a file, Writers or moves: one fault each,
// naming all it declares.
func TestUnstoredRefusesWhatNeedsATable(t *testing.T) {
	t.Parallel()
	_, err := pgNew(t, []Interface{Kiosk{}, Mailing{}})
	if err == nil || strings.Count(err.Error(), "Unstored") != 1 {
		t.Fatalf("a kiosk: %v", err)
	}
	for _, s := range []string{"edge mailing", "file doc", "Writers", "action close"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("the fault does not name %s: %v", s, err)
		}
	}
	if _, err := pgNew(t, []Interface{Lobby{}, Stay{}}); err == nil || !strings.Contains(err.Error(), "edge lobby of stay") {
		t.Errorf("an edge to a lobby: %v", err)
	}
}

// A permission table judges an Unstored resource through z0.Allowed; with no table in force it is closed.
func TestUnstoredIsJudgedByItsTable(t *testing.T) {
	t.Parallel()
	ask := Request{Resource: "lobby", Op: OpCreate, New: map[string]any{"title": "x"}}
	ann := Principal{Actor: "ann", Kind: KindPerson}
	for name, opts := range map[string][]Option{"a row": {FixtureTables(lobbySeed(anyoneCreates))}, "no table": nil} {
		a, err := pgNew(t, []Interface{Lobby{}, Mailing{}}, opts...)
		if err != nil {
			t.Fatal(err)
		}
		err = Allowed(a.carry(t.Context()), ask, ann)
		if want := name == "a row"; (err == nil) != want || !want && !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
		a.Close()
	}
}

// On PostgreSQL the app starts on the tables of its DDL, which hold none for an Unstored resource, and z0.Allowed refuses it with no
// table in force.
func TestUnstoredStartsWithNoTableOnPostgreSQL(t *testing.T) {
	t.Parallel()
	u := scratch(t)
	code, ddl, _ := do(t, envOf(), []Interface{Lobby{}, Mailing{}}, "ddl")
	if code != 0 {
		t.Fatalf("ddl: %d", code)
	}
	exec(t, u, ddl)
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	a, err := New([]Interface{Lobby{}, Mailing{}}, WithPool(pool))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var none bool
	if err := pool.QueryRow(context.Background(), `SELECT to_regclass('"lobbies"') IS NULL`).Scan(&none); err != nil || !none {
		t.Errorf("a table of lobbies: %v %v", none, err)
	}
	if err := Allowed(a.carry(t.Context()), Request{Resource: "lobby", Op: OpCreate, New: map[string]any{"title": "x"}}, Principal{Actor: "ann", Kind: KindPerson}); !errors.Is(err, ErrForbidden) {
		t.Errorf("no table in force: %v", err)
	}
}

// WriteStepUp is the 401 of RFC 9470 section 3: the challenge and the problem carry acr_values, max_age, or both, and the metadata
// document under WithAuth.
func TestWriteStepUp(t *testing.T) {
	t.Parallel()
	const mfa = "http://schemas.openid.net/pape/policies/2007/06/multi-factor"
	for _, c := range []struct {
		name, acr string
		age       int
		meta      bool
		header    string
		body      map[string]any
	}{
		{"acr", mfa, -1, true, `Bearer error="insufficient_user_authentication", acr_values="` + mfa + `", resource_metadata="https://api.example/.well-known/oauth-protected-resource"`, map[string]any{"acr_values": mfa}},
		{"max_age", "", 0, true, `Bearer error="insufficient_user_authentication", max_age="0", resource_metadata="https://api.example/.well-known/oauth-protected-resource"`, map[string]any{"max_age": 0.0}},
		{"both", mfa, 600, false, `Bearer error="insufficient_user_authentication", acr_values="` + mfa + `", max_age="600"`, map[string]any{"acr_values": mfa, "max_age": 600.0}},
		{"quoted", `a"b\c`, -1, false, `Bearer error="insufficient_user_authentication", acr_values="a\"b\\c"`, map[string]any{"acr_values": `a"b\c`}},
	} {
		req := httptest.NewRequest("GET", "/x", nil)
		if c.meta {
			req = req.WithContext(rest.WithMetadata(req.Context(), "https://api.example/.well-known/oauth-protected-resource"))
		}
		w := httptest.NewRecorder()
		WriteStepUp(w, req, c.acr, c.age)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != c.header || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: %d %q %v", c.name, w.Code, w.Header().Get("WWW-Authenticate"), w.Header())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["code"] != "insufficient_user_authentication" || body["status"] != 401.0 || body["acr_values"] != c.body["acr_values"] || body["max_age"] != c.body["max_age"] {
			t.Errorf("%s: the problem %v", c.name, body)
		}
	}
}

// ---- versions ----

// A version of a decision or a flow is immutable; the parent names the version in force by an Immutable edge that only its activate action
// writes, with If-Match, judged by the parent's table in force.

// verKind is one of the two users of the version frame.
type verKind struct {
	name, parent, version, resource, key, content string // paths, the resource of a version, the field naming the parent, the content field
	a, b                                          string // two contents that differ
}

var verKinds = []verKind{
	{"decision", "/decisions", "/decision_versions", "decision_version", "decision_id", "table",
		`{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`, `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":8},"rows":[]}`},
	{"flow", "/flows", "/flow_versions", "flow_version", "flow_id", "definition",
		`{"steps":[{"stepId":"d","delay":"1h"}]}`, `{"steps":[{"stepId":"b","delay":"2h"}]}`},
}

// VerPoke is a resource whose create Hook writes a version through its Writer, as a Hook of an app could.
type VerPoke struct{ Schema }

func (VerPoke) Fields() []Field {
	return []Field{String("resource").MaxLen(40), String("target").MaxLen(36), JSON("patch")}
}

func (VerPoke) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		patch, _ := rec["patch"].(map[string]any)
		return WriterFrom(ctx).Patch(rec["resource"].(string), rec["target"].(string), patch)
	}
}

// withOpenVerPoke opens ver_poke to every request.
func withOpenVerPoke() Option {
	b, _ := json.Marshal([]map[string]any{{"name": "allow-ver_poke", "resource": "ver_poke", "table": tableOf("[" + allowRow + "]")}})
	return FixtureTables(b)
}

// verEnv is one app of a test, served for one kind, with the person ann.
type verEnv struct {
	t   *testing.T
	app *App
	url string
	k   verKind
	seq int
}

// newVerEnv is an app with the rules given, or with every rule open.
func newVerEnv(t *testing.T, mk appMaker, k verKind, rules ...Option) *verEnv {
	t.Helper()
	if rules == nil {
		rules = []Option{withOpenRules(), withOpenFlowRules()}
	}
	app, ts := mk(t, []Interface{VerPoke{}}, append(rules, withOpenVerPoke(), asAnn)...)
	return &verEnv{t: t, app: app, url: ts.URL, k: k}
}

// noActivate is the rules of an app that lets every request of ann through but the activate of a decision and of a flow.
func noActivate() []Option {
	deny := `[{"key":"no-activate","when":{"field":"$request.action","eq":"activate"},"then":{"effect":"deny"}},` + allowRow + `]`
	var ts []map[string]any
	for _, r := range append([]string{"decision", "decision_version"}, flowResources...) {
		rows := "[" + allowRow + "]"
		if r == "decision" || r == "flow" {
			rows = deny
		}
		ts = append(ts, map[string]any{"name": "allow-" + r, "resource": r, "table": tableOf(rows)})
	}
	b, _ := json.Marshal(ts)
	return []Option{FixtureTables(b)}
}

func (e *verEnv) do(method, path, body string, h ...string) (int, string) {
	e.t.Helper()
	code, _, b := hdo(e.t, method, e.url+path, body, h...)
	return code, b
}

// match is the If-Match header of the record at path as it is now.
func (e *verEnv) match(path string) []string {
	e.t.Helper()
	_, h, _ := hdo(e.t, "GET", e.url+path, "")
	return []string{"If-Match", h.Get("ETag")}
}

func (e *verEnv) raw(path string) string {
	e.t.Helper()
	code, b := e.do("GET", path, "")
	if code != 200 {
		e.t.Fatalf("GET %s: %d %s", path, code, b)
	}
	return b
}

func (e *verEnv) get(path string) map[string]any {
	e.t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(e.raw(path)), &m); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *verEnv) post(path, body string) string {
	e.t.Helper()
	code, b := e.do("POST", path, body)
	var r struct{ ID string }
	if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
		e.t.Fatalf("POST %s %s: %d %s", path, body, code, b)
	}
	return r.ID
}

// parent makes a parent with a name of its own.
func (e *verEnv) parent() string {
	e.seq++
	return e.post(e.k.parent, `{"name":"p`+strconv.Itoa(e.seq)+`"}`)
}

func (e *verEnv) version(p, content string) string {
	return e.post(e.k.version, `{"`+e.k.key+`":"`+p+`","`+e.k.content+`":`+content+`}`)
}

func (e *verEnv) pointer(p string) any { return e.get(e.k.parent + "/" + p)["active_version_id"] }

// activate posts the activate action of p with the body and the ETag p has now.
func (e *verEnv) activate(p, body string) (int, string) {
	e.t.Helper()
	return e.do("POST", e.k.parent+"/"+p+"/activate", body, e.match(e.k.parent+"/"+p)...)
}

func (e *verEnv) activateOK(p, v string) {
	e.t.Helper()
	if code, b := e.activate(p, `{"active_version_id":"`+v+`"}`); code != 200 {
		e.t.Fatalf("activate %s: %d %s", v, code, b)
	}
}

func eachKind(t *testing.T, test func(*testing.T, *verEnv)) { eachKindWith(t, nil, test) }

// eachKindWith is eachKind on an app with the rules given.
func eachKindWith(t *testing.T, rules []Option, test func(*testing.T, *verEnv)) {
	for _, k := range verKinds {
		t.Run(k.name, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) { test(t, newVerEnv(t, mk, k, rules...)) })
		})
	}
}

func obj(s string) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

// TestAVersionIsNeverWritten: a version, in force or not, refuses every write but create and delete, by every road; its row is unchanged.
func TestAVersionIsNeverWritten(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		p := e.parent()
		v, w := e.version(p, k.a), e.version(p, k.b)
		e.activateOK(p, v)
		for _, id := range []string{v, w} { // the version in force, and one that is not
			path := k.version + "/" + id
			before := e.raw(path)
			refused := func(road string, code int, body string) {
				t.Helper()
				if code < 400 || code >= 500 && !strings.Contains(road, "mcp") || strings.Contains(body, `"status":200`) {
					t.Errorf("%s of %s: %d %.200s, want a refusal", road, id, code, body)
				}
			}
			c, b := e.do("PATCH", path, `{"`+k.content+`":`+k.b+`}`, append(e.match(path), "Content-Type", "application/merge-patch+json")...)
			refused("PATCH", c, b)
			c, b = e.do("PUT", path, `{"`+k.key+`":"`+p+`","`+k.content+`":`+k.b+`}`, e.match(path)...)
			refused("PUT", c, b)
			c, b = e.do("POST", path+"/restore", "", e.match(path)...)
			refused("restore", c, b)
			for _, op := range []string{"patch", "update"} {
				c, b = e.do("POST", "/batch", `{"operations":[{"resource":"`+k.version[1:]+`","op":"`+op+`","id":"`+id+`","if_match":1,"body":{"`+k.key+`":"`+p+`","`+k.content+`":`+k.b+`}}]}`)
				refused("batch "+op, c, b)
			}
			// MCP: the control is not offered, or refused
			cs := mcpSession(t, e.url+"/mcp")
			for _, control := range []string{"update", "patch"} {
				text, isErr := tool(t, cs, "run", map[string]any{"href": path, "control": control, "input": obj(`{"` + k.content + `":` + k.b + `}`)})
				if !isErr && strings.Contains(text, `"status":200`) {
					t.Errorf("MCP %s of %s: %.200s", control, id, text)
				}
			}
			// a Do: Tx.Patch, Tx.Update, Tx.Restore
			ctx := e.app.Context(t.Context())
			for name, f := range map[string]func(Tx) error{
				"Tx.Patch": func(tx Tx) error { _, err := tx.Patch(k.resource, id, obj(`{"`+k.content+`":`+k.b+`}`)); return err },
				"Tx.Update": func(tx Tx) error {
					_, err := tx.Update(k.resource, id, obj(`{"`+k.key+`":"`+p+`","`+k.content+`":`+k.b+`}`))
					return err
				},
				"Tx.Restore": func(tx Tx) error { _, err := tx.Restore(k.resource, id); return err },
			} {
				if err := Do(ctx, As(Principal{Actor: "ann", Kind: KindPerson}), f); err == nil {
					t.Errorf("%s of %s: no error", name, id)
				}
			}
			// a Hook's Writer
			c, b = e.do("POST", "/ver_pokes", `{"resource":"`+k.resource+`","target":"`+id+`","patch":{"`+k.content+`":`+k.b+`}}`)
			refused("Writer", c, b)
			if after := e.raw(path); after != before {
				t.Errorf("the version %s changed:\n%s\n%s", id, before, after)
			}
		}
	})
}

// TestThePointerMovesByActivateAlone: the pointer is written by the action of the parent: no PATCH, PUT or create names it; the action
// refuses null, the version in force, another parent's version and a version that is not there.
func TestThePointerMovesByActivateAlone(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		p, q := e.parent(), e.parent()
		v, w, other := e.version(p, k.a), e.version(p, k.b), e.version(q, k.a)
		e.activateOK(p, v)
		path := k.parent + "/" + p
		name, _ := e.get(path)["name"].(string)
		if c, b := e.do("PATCH", path, `{"active_version_id":"`+w+`"}`, append(e.match(path), "Content-Type", "application/merge-patch+json")...); c != 400 || !strings.Contains(b, "immutable") {
			t.Errorf("PATCH of the pointer: %d %.200s, want 400 immutable", c, b)
		}
		if c, b := e.do("PUT", path, `{"name":"`+name+`","active_version_id":"`+w+`"}`, e.match(path)...); c != 400 || !strings.Contains(b, "immutable") {
			t.Errorf("PUT of the pointer: %d %.200s, want 400 immutable", c, b)
		}
		if c, b := e.do("PUT", path, `{"name":"`+name+`"}`, e.match(path)...); c != 400 || !strings.Contains(b, "immutable") { // omitting it is changing it
			t.Errorf("PUT that omits the pointer: %d %.200s, want 400 immutable", c, b)
		}
		for i, id := range []string{v, w, other} { // a create naming any version: of this parent or another's
			if c, b := e.do("POST", k.parent, `{"name":"c`+strconv.Itoa(i)+`","active_version_id":"`+id+`"}`); c < 400 || c >= 500 {
				t.Errorf("create naming %s: %d %.200s, want a 4xx", id, c, b)
			}
		}
		for what, body := range map[string]string{
			"another parent's version": `{"active_version_id":"` + other + `"}`,
			"null":                     `{"active_version_id":null}`,
			"the version in force":     `{"active_version_id":"` + v + `"}`,
			"no version":               `{}`,
			"a version not there":      `{"active_version_id":"5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"}`,
		} {
			if c, b := e.activate(p, body); c < 400 || c >= 500 {
				t.Errorf("activate with %s: %d %.200s, want a 4xx", what, c, b)
			}
		}
		if got := e.pointer(p); got != v {
			t.Errorf("the pointer is %v, want %s: nothing above moved it", got, v)
		}
		e.activateOK(p, w)
		if got := e.pointer(p); got != w {
			t.Errorf("the pointer is %v after the activate of %s", got, w)
		}
	})
}

// TestARefusedActivateLearnsNothingOfTheVersion: a caller who may get the parent but whose table refuses activate is answered 403 whatever
// version it names: one of this parent, another parent's, one that is not there (no 422 that tells them apart).
func TestARefusedActivateLearnsNothingOfTheVersion(t *testing.T) {
	t.Parallel()
	eachKindWith(t, noActivate(), func(t *testing.T, e *verEnv) {
		k := e.k
		p, q := e.parent(), e.parent()
		v, other := e.version(p, k.a), e.version(q, k.a)
		for what, id := range map[string]string{"its own version": v, "another parent's": other, "none there": "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11", "null": ""} {
			body := `{"active_version_id":"` + id + `"}`
			if id == "" {
				body = `{"active_version_id":null}`
			}
			if c, b := e.activate(p, body); c != 403 {
				t.Errorf("activate naming %s: %d %.200s, want 403", what, c, b)
			}
		}
		if got := e.pointer(p); got != nil {
			t.Errorf("the pointer is %v after refused activates", got)
		}
	})
}

// TestTwoActivatesOneRevision: two activates with one If-Match end with one 200 and one 412; without If-Match the answer is 428.
func TestTwoActivatesOneRevision(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		for range 6 {
			p := e.parent()
			a, b := e.version(p, k.a), e.version(p, k.b)
			path := k.parent + "/" + p
			tag := e.match(path)
			codes := make([]int, 2)
			var wg sync.WaitGroup
			for i, v := range []string{a, b} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					codes[i], _ = e.do("POST", path+"/activate", `{"active_version_id":"`+v+`"}`, tag...)
				}()
			}
			wg.Wait()
			slices.Sort(codes)
			if codes[0] != 200 || codes[1] != http.StatusPreconditionFailed {
				t.Fatalf("two activates of one revision answered %v, want [200 412]", codes)
			}
			if got := e.pointer(p); got != a && got != b {
				t.Errorf("the pointer is %v", got)
			}
		}
		p := e.parent()
		v := e.version(p, k.a)
		if c, b := e.do("POST", k.parent+"/"+p+"/activate", `{"active_version_id":"`+v+`"}`); c != http.StatusPreconditionRequired {
			t.Errorf("activate without If-Match: %d %.200s, want 428", c, b)
		}
	})
}

// TestActivateCrossingDeleteOfV: an activate of V and a delete of V that cross never leave a pointer to a deleted V.
func TestActivateCrossingDeleteOfV(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		for range 12 {
			p := e.parent()
			v1, v2 := e.version(p, k.a), e.version(p, k.b)
			e.activateOK(p, v1)
			path, vpath := k.parent+"/"+p, k.version+"/"+v2
			ptag, vtag := e.match(path), e.match(vpath)
			var act, del int
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				act, _ = e.do("POST", path+"/activate", `{"active_version_id":"`+v2+`"}`, ptag...)
			}()
			go func() { defer wg.Done(); del, _ = e.do("DELETE", vpath, "", vtag...) }()
			wg.Wait()
			if act == 200 && del < 300 {
				t.Errorf("the activate (%d) and the delete (%d) of %s both went through", act, del, v2)
			}
			if code, _ := e.do("GET", vpath, ""); e.pointer(p) == v2 && code != 200 {
				t.Fatalf("the pointer names %s, which answers %d: a pointer to a deleted version", v2, code)
			}
		}
	})
}

// TestDeleteOfTheVersionInForce: the version in force is 409 referenced; any other is deleted.
func TestDeleteOfTheVersionInForce(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		p := e.parent()
		v, w := e.version(p, k.a), e.version(p, k.b)
		e.activateOK(p, v)
		if c, b := e.do("DELETE", k.version+"/"+v, "", e.match(k.version+"/"+v)...); c != 409 || !strings.Contains(b, "referenced") {
			t.Errorf("delete of the version in force: %d %.200s, want 409 referenced", c, b)
		}
		if c, b := e.do("DELETE", k.version+"/"+w, "", e.match(k.version+"/"+w)...); c != 204 {
			t.Errorf("delete of another version: %d %.200s, want 204", c, b)
		}
	})
}

// TestRollbackIsActivateOfAnOldVersion: an old version is put in force again by the same action, then the version after it is not in force.
func TestRollbackIsActivateOfAnOldVersion(t *testing.T) {
	t.Parallel()
	eachKind(t, func(t *testing.T, e *verEnv) {
		k := e.k
		p := e.parent()
		v1, v2 := e.version(p, k.a), e.version(p, k.b)
		for _, v := range []string{v1, v2, v1} {
			e.activateOK(p, v)
			if got := e.pointer(p); got != v {
				t.Fatalf("the pointer is %v, want %s", got, v)
			}
		}
		if c, _ := e.do("DELETE", k.version+"/"+v2, "", e.match(k.version+"/"+v2)...); c != 204 {
			t.Errorf("the version rolled back from is not in force: delete answered %d, want 204", c)
		}
	})
}

// TestActivateIsJudgedByTheParentsTable: the table in force of decision judges the activate (a person it does not allow is refused), and the
// Needs of a handler are asked of the table the activation would put in force.
//
//testhygiene:serial writes modSeen, package state other tests share
func TestActivateIsJudgedByTheParentsTable(t *testing.T) {
	_, opt := plugHandler(Handler{Name: "app_mod", Needs: []Need{{"mod_rowed", OpCreate}}})
	a, _ := modApp(t, owned, opt)
	ctx := a.Context(t.Context())
	owner, bob := Principal{Actor: tableOwner, Kind: KindPerson}, Principal{Actor: "bob", Kind: KindPerson}
	table := map[string]any{"hit": "FIRST", "outputs": []any{map[string]any{"name": "n", "type": "int"}}, "default": map[string]any{"n": 7}, "rows": []any{}}
	var d, v, nd, nv string
	if err := Do(ctx, byRequest(owner), func(tx Tx) error {
		rec, err := tx.Create("decision", map[string]any{"name": "judged"})
		if err != nil {
			return err
		}
		d, _ = rec["id"].(string)
		ds, err := tx.List("decision", 1, Eq("resource", "mod_rowed"))
		if err != nil || len(ds) != 1 {
			return errors.Join(err, errors.New("no decision of mod_rowed"))
		}
		nd = ds[0]["id"].(string)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := Do(ctx, byRequest(owner), func(tx Tx) error { // a record is written once in a Do: the versions are made in another
		rec, err := tx.Create("decision_version", map[string]any{"decision_id": d, "table": table})
		if err != nil {
			return err
		}
		v, _ = rec["id"].(string)
		bad, err := tx.Create("decision_version", map[string]any{"decision_id": nd, "table": tableOf("[]")}) // no row: the handler's Need is unmet
		nv, _ = bad["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	activate := func(who Principal, parent, version string) error {
		return Do(ctx, byRequest(who), func(tx Tx) error {
			_, err := tx.Action("decision", parent, "activate", map[string]any{"active_version_id": version})
			return err
		})
	}
	if err := activate(bob, d, v); !errors.Is(err, ErrForbidden) && !errors.Is(err, ErrNotFound) { // bob may not even get the decision
		t.Errorf("a person the table of decision does not allow activated: %v, want ErrForbidden or ErrNotFound", err)
	}
	if err := activate(owner, nd, nv); err == nil {
		t.Errorf("a table that leaves a Need of a handler unmet was activated")
	}
	if err := activate(owner, d, v); err != nil {
		t.Errorf("the owner's activate: %v", err)
	}
}

// ---- first_rules ----

// The first tables of a module that an application lists when it runs already (docs/plugins.md). The application has harbour, the module crew has
// sailor and lookout; testdata/v0.7.0 holds what the release before z0_known left of them, made by that release (main.go there says how).

type Harbour struct{ Schema }

func (Harbour) Fields() []Field { return []Field{String("n").MaxLen(20)} }

type Sailor struct{ Schema }

func (Sailor) Fields() []Field { return []Field{String("n").MaxLen(20)} }

type Lookout struct{ Schema }

func (Lookout) Fields() []Field { return []Field{String("n").MaxLen(20)} }

// firstTable is the seed entry of the first table of resource; key is the key of its one row, which when limits ("" lets everybody).
func firstTable(resource, key, when string) string {
	if when == "" {
		when = `{"field":"$request.action","ne":null}`
	}
	b, _ := json.Marshal(tableOf(`[{"key":"` + key + `","when":` + when + `,"then":{"effect":"allow"}}]`))
	return fmt.Sprintf(`{"name":"%ss","resource":%q,"table":%s}`, resource, resource, b)
}

// noTable is the seed entry of a table of resource that refuses everything, with a row to know it by.
func noTable(resource, key string) string {
	return strings.Replace(firstTable(resource, key, ""), `{"effect":"allow"}}]`, `{"effect":"deny"}}]`, 1)
}

var (
	harbourTable = firstTable("harbour", "app-harbour", "")
	sailorTable  = firstTable("sailor", "crew-sailor", "")
	lookoutTable = firstTable("lookout", "crew-lookout", "")
	crewNeeds    = []Need{{"sailor", OpCreate}}
)

// module is the option of a plugin that brings schemas, the seed entries tables and a handler with needs.
func module(name string, schemas []Interface, needs []Need, tables ...string) Option {
	_, o := WithPlugin(Plugin{Name: name, Schemas: schemas, Rules: platform.Of([]byte("[" + strings.Join(tables, ",") + "]")), Handler: Handler{Needs: needs}})
	return o
}

func crew(needs []Need, tables ...string) Option {
	return module("crew", []Interface{Sailor{}, Lookout{}}, needs, tables...)
}

// crewDDL is what this release prints for the application with the module.
func crewDDL(t *testing.T) string {
	t.Helper()
	var o, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, []Interface{Harbour{}}, crew(nil)); code != 0 {
		t.Fatalf("ddl: %d %s", code, e.String())
	}
	return o.String()
}

// knownDDL adds the current tables and columns to the fixture.
func knownDDL(t *testing.T) string {
	t.Helper()
	ddl := crewDDL(t)
	from := strings.Index(ddl, `CREATE TABLE "z0_known"`)
	end := strings.Index(ddl, `CREATE INDEX "z0_flow_triggers_record_idx"`)
	return ddl[from:end+strings.Index(ddl[end:], ";")+1] + "\nALTER TABLE approval_requests ADD " + sealedApprovals.FindString(ddl) + ";\nALTER TABLE decision_versions ADD COLUMN template jsonb;\nALTER TABLE approval_requests ADD COLUMN reason text;"
}

// sealedApprovals is the check of the seals of core's approval_requests in the DDL.
var sealedApprovals = regexp.MustCompile(`CONSTRAINT "approval_requests_secrets_sealed" CHECK .*`)

// oldDB is a database that v0.7.0 made and left as name says, with the migration of this release applied.
func oldDB(t *testing.T, name string) string {
	t.Helper()
	var parts []string
	for _, f := range []string{"ddl", name} {
		b, err := os.ReadFile("testdata/v0.7.0/" + f + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, string(b))
	}
	return fromDDL(t, append(parts, knownDDL(t))...)
}

// port starts the application of schemas and closes it again with the test; the error holds what the start said.
func port(t *testing.T, u, owners string, schemas []Interface, opts ...Option) (*App, error) {
	t.Helper()
	c := newConfig(opts)
	rs, err := c.resources(schemas)
	if err == nil {
		err = c.bindSQL(schemas) // as New
	}
	if err != nil {
		t.Fatal(err)
	}
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owners), &e, c)
	if err != nil {
		return nil, fmt.Errorf("%w\n%s", err, e.String())
	}
	after(t, a.Close)
	return a, nil
}

// runs is port of the application of harbour for the owner ann, with its own table, that must start.
func runs(t *testing.T, u string, opts ...Option) *App {
	t.Helper()
	a, err := port(t, u, "ann", []Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, opts...)...)
	if err != nil {
		t.Fatalf("the start: %v", err)
	}
	return a
}

// turnedAway is a start of the application of harbour for owners that must be refused, naming every one of wants.
func turnedAway(t *testing.T, u, owners string, wants []string, opts ...Option) {
	t.Helper()
	_, err := port(t, u, owners, []Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, opts...)...)
	if err == nil {
		t.Fatal("the start went on")
	}
	if code := exitCode(err); code != 2 {
		t.Errorf("exit %d, want 2, a wrong setup: %v", code, err)
	}
	if strings.Contains(err.Error(), "the newest version of the table") {
		t.Errorf("the refusal names a version, which is gone with the start or was left on purpose: %v", err)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
}

// berths says of each of the three resources what its table is: open (the key of the first row in force), closed (a decision with no version in
// force), gone (every decision deleted) or none, with a * when the name is known.
func berths(t *testing.T, u string) string {
	t.Helper()
	return oneText(t, u, `SELECT string_agg(r || '=' || coalesce(
		(SELECT CASE WHEN d.active_version_id IS NULL THEN 'closed' ELSE (SELECT v."table"->'rows'->0->>'key' FROM decision_versions v WHERE v.id = d.active_version_id) END
			FROM decisions d WHERE d.resource = r AND d.deleted_at IS NULL),
		(SELECT 'gone' FROM decisions d WHERE d.resource = r LIMIT 1), 'none') ||
		CASE WHEN EXISTS (SELECT FROM z0_known k WHERE k.resource = r) THEN '*' ELSE '' END, ' ' ORDER BY i)
		FROM unnest(ARRAY['harbour', 'sailor', 'lookout']) WITH ORDINALITY x(r, i)`)
}

func isBerths(t *testing.T, when, u, want string) {
	t.Helper()
	if got := berths(t, u); got != want {
		t.Errorf("%s: %s, want %s", when, got, want)
	}
}

// ledger is every row of every table, as one digest; the heartbeats of the instances alone are left out, which come and go with a program.
func ledger(t *testing.T, u string) string {
	t.Helper()
	return oneText(t, u, `SELECT string_agg(tablename || ' ' || md5(query_to_xml(format('SELECT x::text FROM %I x ORDER BY 1', tablename), true, false, '')::text), E'\n' ORDER BY tablename)
		FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'z0_outbox_instances'`)
}

// writesNothing runs f and says when it left something.
func writesNothing(t *testing.T, u string, f func()) {
	t.Helper()
	before := ledger(t, u)
	f()
	if now := ledger(t, u); now != before {
		t.Errorf("the refused start wrote something:\n%s\nwas\n%s", now, before)
	}
}

func inForceOf(t *testing.T, u, resource string) string {
	t.Helper()
	return oneText(t, u, `SELECT coalesce((SELECT active_version_id::text FROM decisions WHERE deleted_at IS NULL AND resource = '`+resource+`'), 'none')`)
}

func savedOf(t *testing.T, u, resource string) int {
	t.Helper()
	return countOf(t, u, `SELECT count(*) FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = $1`, resource)
}

// putBy makes a version of the table of resource as ann, through the running app a, and puts it in force.
func putBy(t *testing.T, a *App, u, resource, entry string) string {
	t.Helper()
	var e struct {
		Table map[string]any `json:"table"`
	}
	if err := json.Unmarshal([]byte(entry), &e); err != nil {
		t.Fatal(err)
	}
	d := oneText(t, u, `SELECT id::text FROM decisions WHERE deleted_at IS NULL AND resource = '`+resource+`'`)
	var id string
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		v, err := tx.Create("decision_version", map[string]any{"decision_id": d, "table": e.Table})
		id, _ = v["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	activateBy(t, a, d, id)
	return id
}

func activateBy(t *testing.T, a *App, decision, version string) {
	t.Helper()
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		_, err := tx.Action("decision", decision, "activate", map[string]any{"active_version_id": version})
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// docBlock is the first block of lang of a document after the text at, as it is printed, with the names in it replaced.
func docBlock(t *testing.T, doc, at, lang string, names ...string) string {
	t.Helper()
	b, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), at)
	_, rest, ok2 := strings.Cut(rest, "```"+lang+"\n")
	text, _, ok3 := strings.Cut(rest, "```")
	if !ok || !ok2 || !ok3 {
		t.Fatalf("%s has no %s after %q", doc, lang, at)
	}
	return strings.NewReplacer(names...).Replace(text)
}

const (
	bothOpen   = "harbour=app-harbour* sailor=crew-sailor* lookout=crew-lookout*"
	noCrew     = "harbour=app-harbour* sailor=none lookout=none"
	crewClosed = "harbour=app-harbour* sailor=closed* lookout=closed*"
)

// Law: FirstRules.first_rules_open
func TestAModuleThatIsAddedStartsWithItsTablesInForce(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	isBerths(t, "installed", u, noCrew)
	was := inForceOf(t, u, "harbour")
	started := 0
	_, plug := WithPlugin(Plugin{Name: "crew", Schemas: []Interface{Sailor{}, Lookout{}}, Rules: platform.Of([]byte("[" + sailorTable + "," + lookoutTable + "]")),
		Handler: Handler{Needs: []Need{{"sailor", OpCreate}, {"lookout", OpPatch}}}, Start: func(context.Context) error { started++; return nil }})
	a, err := port(t, u, "ann", []Interface{Harbour{}}, seedOf(firstTable("harbour", "app-changed", "")), plug)
	if err != nil {
		t.Fatal(err)
	}
	isBerths(t, "the start with the module", u, bothOpen)
	if started != 1 {
		t.Errorf("the module's Start ran %d times", started)
	}
	if now := inForceOf(t, u, "harbour"); now != was || savedOf(t, u, "harbour") != 2 {
		t.Errorf("the changed table of the application: %s in force, was %s, of %d versions; want a draft", now, was, savedOf(t, u, "harbour"))
	}
	if err := ownerAs(t, a, "ann", func(tx Tx) error { _, err := tx.Create("sailor", map[string]any{"n": "x"}); return err }); err != nil {
		t.Errorf("a sailor of the module's table: %v", err)
	}
	a.Close()
	writesNothing(t, u, func() { runs(t, u, crew(crewNeeds, sailorTable, lookoutTable)).Close() }) // start_again

	// a later version's changed table is a draft (nothing_moves)
	was = inForceOf(t, u, "sailor")
	runs(t, u, crew(crewNeeds, firstTable("sailor", "crew-later", ""), lookoutTable))
	if now := inForceOf(t, u, "sailor"); now != was || savedOf(t, u, "sailor") != 2 {
		t.Errorf("the module's later table: %s in force, was %s, of %d versions; want a draft", now, was, savedOf(t, u, "sailor"))
	}
}

// Law: FirstRules.gained_resource_opens
func TestAModuleThatGainsAResourceStartsWithItsTableInForce(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	runs(t, u, module("crew", []Interface{Sailor{}}, crewNeeds, sailorTable)).Close()
	isBerths(t, "installed with one resource", u, "harbour=app-harbour* sailor=crew-sailor* lookout=none")
	runs(t, u, crew([]Need{{"sailor", OpCreate}, {"lookout", OpCreate}}, sailorTable, lookoutTable))
	isBerths(t, "the version with two", u, bothOpen)
}

// The first start on a database of v0.7.0 opens nothing: whatever the module seeds, with the module's one table in force or with none at all, and with
// owners or without. It keeps every name, so the second opens nothing either.
// Law: FirstRules.older_opens_nothing
func TestAnOlderInstallationOpensNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ db, owners, want string }{
		{"listed", "ann", "harbour=all* sailor=all* lookout=closed*"},
		{"alone", "ann", "harbour=all* sailor=closed* lookout=closed*"}, // the module ran with no table at all: a start of v0.7.0 left no trace of it
		{"ownerless", "", "harbour=all* sailor=closed* lookout=closed*"},
	} {
		for name, seed := range map[string][]string{"both": {sailorTable, lookoutTable}, "lookout": {lookoutTable}, "none": nil} {
			t.Run(c.db+"/"+name, func(t *testing.T) {
				t.Parallel()
				u, want := oldDB(t, c.db), c.want
				if name != "both" {
					want = strings.Replace(want, "sailor=closed", "sailor=none", 1)
				}
				if name == "none" {
					want = strings.Replace(want, "lookout=closed", "lookout=none", 1)
				}
				was := inForceOf(t, u, "sailor")
				for _, start := range []string{"the first start", "the second"} {
					a, err := port(t, u, c.owners, []Interface{Harbour{}}, seedOf(harbourTable), crew(nil, seed...))
					if err != nil {
						t.Fatalf("%s: %v", start, err)
					}
					isBerths(t, start, u, want)
					if n := countOf(t, u, `SELECT count(*) FROM z0_known`); n != len(a.peers) {
						t.Errorf("%s: %d names, want each of the %d resources served", start, n, len(a.peers))
					}
					a.Close()
				}
				if now := inForceOf(t, u, "sailor"); now != was {
					t.Errorf("the table of sailor in force: %s, was %s", now, was)
				}
			})
		}
	}
}

// A resource that was served with no table is one somebody may rely on: a later version that seeds it saves a draft, also after a start without
// the module, and after a hand-over.
// Law: FirstRules.known_only_opened_opens
func TestAResourceServedWithNoTableStaysClosed(t *testing.T) {
	t.Parallel()
	for name, between := range map[string]func(t *testing.T, u string){
		"the next start":        func(*testing.T, string) {},
		"a start without it":    func(t *testing.T, u string) { runs(t, u).Close() },
		"a hand-over between":   func(t *testing.T, u string) { handedTo(t, u, "bob", crew(nil, sailorTable)) },
		"a hand-over and alone": func(t *testing.T, u string) { handedTo(t, u, "bob") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := fromDDL(t, crewDDL(t))
			runs(t, u).Close()
			runs(t, u, crew(nil, sailorTable)).Close()
			between(t, u)
			runs(t, u, crew(nil, sailorTable, lookoutTable))
			isBerths(t, "the version that seeds it", u, "harbour=app-harbour* sailor=crew-sailor* lookout=closed*")
		})
	}
}

func handedTo(t *testing.T, u, owner string, opts ...Option) {
	t.Helper()
	a, err := port(t, u, owner, []Interface{Harbour{}}, append([]Option{seedOf(harbourTable)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
}

// The new release ran alone, was rolled back to v0.7.0, which was given the module (a decision of sailor, none of lookout, z0_known as it was), and
// runs again: neither opens. half.sql is what v0.7.0 left, and the first start on it is the one that kept the names without the module's.
// Law: FirstRules.sibling_keeps_closed
func TestWhatARolledBackReleaseServedStaysClosed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ then, want string }{
		"a draft": {`SELECT 1`, "sailor=closed* lookout=closed*"},
		"deleted": {`UPDATE decisions SET deleted_at = now() WHERE resource = 'sailor'`, "sailor=closed* lookout=closed*"},
		"in force": {`UPDATE decisions d SET active_version_id = (SELECT id FROM decision_versions v WHERE v.decision_id = d.id) WHERE resource = 'sailor'`,
			"sailor=all* lookout=closed*"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := oldDB(t, "half")
			runs(t, u).Close()
			isBerths(t, "the release that is rolled back", u, "harbour=all* sailor=closed lookout=none")
			exec(t, u, c.then)
			runs(t, u, crew(nil, sailorTable, lookoutTable))
			isBerths(t, "the new release again", u, "harbour=all* "+c.want)
		})
	}
}

// What the owners did to a table a start opened stays over later starts, with the module taken away and listed again.
// Law: FirstRules.once
func TestWhatTheOwnersDidStays(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		do   func(t *testing.T, a *App, u string)
		want string
	}{
		"closed":          {func(t *testing.T, a *App, u string) { putBy(t, a, u, "sailor", noTable("sailor", "shut")) }, "sailor=shut*"},
		"another version": {func(t *testing.T, a *App, u string) { putBy(t, a, u, "sailor", firstTable("sailor", "hers", "")) }, "sailor=hers*"},
		"deleted": {func(t *testing.T, _ *App, u string) { // the API deletes no decision with a version in force, whatever the application's table of it says
			exec(t, u, `UPDATE decisions SET deleted_at = now() WHERE resource = 'sailor'`)
			isBerths(t, "deleted", u, strings.Replace(bothOpen, "crew-sailor", "gone", 1))
		}, "sailor=closed*"},
		"removed by SQL": {func(t *testing.T, _ *App, u string) {
			exec(t, u, `SET session_replication_role = replica; DELETE FROM decision_versions v USING decisions d WHERE d.id = v.decision_id AND d.resource = 'sailor'; DELETE FROM decisions WHERE resource = 'sailor'`)
		}, "sailor=closed*"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := fromDDL(t, crewDDL(t))
			runs(t, u).Close()
			a := runs(t, u, crew(nil, sailorTable, lookoutTable))
			c.do(t, a, u)
			a.Close()
			for range 2 {
				runs(t, u).Close()
				runs(t, u, crew(nil, sailorTable, lookoutTable)).Close()
				isBerths(t, "after later starts", u, "harbour=app-harbour* "+c.want+" lookout=crew-lookout*")
			}
		})
	}
}

var fleetTables = []string{firstTable("harbour", "fleet-harbour", ""), firstTable("sailor", "fleet-sailor", ""), firstTable("decision", "fleet-decision", ""), firstTable("flow", "fleet-flow", "")}

// ruling is the key of the first row in force of resource, "none" when nothing is.
func ruling(t *testing.T, u, resource string) string {
	t.Helper()
	return oneText(t, u, `SELECT coalesce((SELECT v."table"->'rows'->0->>'key' FROM decisions d JOIN decision_versions v ON v.id = d.active_version_id WHERE d.deleted_at IS NULL AND d.resource = '`+resource+`'), 'none')`)
}

// installs is the first start of the application of harbour as way says, with opts alone: no table of its own but what they give.
func installs(t *testing.T, u, way string, opts ...Option) error {
	t.Helper()
	if way == "init" {
		var o, e syncBuffer
		if code := run(t.Context(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Harbour{}}, opts...); code != 0 {
			return fmt.Errorf("exit %d: %s", code, e.String())
		}
		return nil
	}
	a, err := port(t, u, map[string]string{"start": "ann"}[way], []Interface{Harbour{}}, opts...)
	if err == nil {
		a.Close()
	}
	return err
}

// An application of a release that put such a table in force at its first install keeps it: a start writes nothing. A hand-over moves core's resources alone,
// whose tables are core's own again.
// Law: FirstRules.seed_away
func TestAnUpgradeKeepsATableOfAnotherPlugin(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	all := func() []Option { return []Option{crew(nil, lookoutTable)} }
	if err := installs(t, u, "start", seedOf(fleetTables...), crew(nil, lookoutTable)); err != nil {
		t.Fatal(err)
	}
	// as v0.8.0 left it: every table of the program in force, and none beside it
	exec(t, u, `UPDATE decisions d SET active_version_id = v.id FROM decision_versions v WHERE v.decision_id = d.id AND v."table"::text LIKE '%fleet-%'`,
		`SET session_replication_role = replica; DELETE FROM decision_versions v USING decisions d WHERE d.id = v.decision_id AND d.resource IN ('harbour', 'sailor', 'decision', 'flow') AND d.active_version_id <> v.id`)
	const kept = "harbour=fleet-harbour* sailor=fleet-sailor* lookout=crew-lookout*"
	writesNothing(t, u, func() {
		if err := installs(t, u, "start", all()...); err != nil {
			t.Error(err)
		}
	})
	isBerths(t, "the upgrade", u, kept)
	if d, f := ruling(t, u, "decision"), ruling(t, u, "flow"); d != "fleet-decision" || f != "fleet-flow" {
		t.Errorf("core's resources after the upgrade: %s and %s in force", d, f)
	}
	if a, err := port(t, u, "bob", []Interface{Harbour{}}, all()...); err != nil {
		t.Fatal(err)
	} else {
		a.Close()
	}
	isBerths(t, "a hand-over", u, kept)
	if d, f := ruling(t, u, "decision"), ruling(t, u, "flow"); d != "a-person-confirms" || f != d {
		t.Errorf("core's resources after a hand-over: %s and %s in force, want core's own", d, f)
	}
}

func problemDetail(t *testing.T, body string) string {
	t.Helper()
	var p struct{ Detail string }
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return p.Detail
}

// With an owner declared the words end with what the owner does.
func TestAClosedResourceOfAnApplicationWithOwnersNamesNoMissingOwner(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	a := runs(t, u, crew(nil))
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "http://localhost/sailors", nil)
	a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), "ann")))
	if got := problemDetail(t, w.Body.String()); w.Code != 403 || !strings.HasPrefix(got, "no rule is in force for sailor") || !strings.HasSuffix(got, "nothing in the code has to change") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// A 403 of a resource with no table in force says so to whoever is signed in, and what to do: over REST, in a batch and over MCP. One of a table that refuses
// names its row, as before. Who sends no token cannot tell the two.
func TestAClosedResourceSaysThatNoRuleIsInForce(t *testing.T) {
	t.Parallel()
	const none, plain = "no rule is in force for bare, so every request to it is refused until an owner chooses in the application who may use it: nothing in the code has to change", `"detail":"a policy refused the request"`
	verify := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: tok, Kind: KindPerson, Audience: bothAud}, nil
	}
	_, ts := postgresApp(t, []Interface{Bare{}, Harbour{}}, seedOf(noTable("harbour", "shut")), WithAuth(authRes, verify, "https://idp.test"), WithAnonymous())
	ann := []string{"Authorization", "Bearer ann"}
	for _, c := range []struct {
		what, method, path, body string
		says                     string
	}{
		{"a list", "GET", "/bares", "", none},
		{"a create", "POST", "/bares", `{"n":"a"}`, none},
		{"a batch", "POST", "/batch", `{"operations":[{"resource":"bares","op":"create","body":{"n":"a"}}]}`, none},
		{"a table that refuses", "GET", "/harbours", "", plain},
	} {
		code, _, body := hdo(t, c.method, ts.URL+c.path, c.body, ann...)
		if code != 403 || !strings.Contains(body, c.says) || !strings.Contains(body, `"code":"forbidden"`) || strings.Contains(body, `"row":"shut"`) != (c.says == plain) || strings.Contains(body, `"decision"`) != (c.says == plain) {
			t.Errorf("%s: %d %s", c.what, code, body)
		}
	}
	code, h, closed := hdo(t, "GET", ts.URL+"/bares", "")
	code2, h2, shut := hdo(t, "GET", ts.URL+"/harbours", "")
	if code != 401 || code2 != 401 || closed != shut || h.Get("WWW-Authenticate") != h2.Get("WWW-Authenticate") {
		t.Errorf("who sends no token tells a closed resource from one that refuses: %d %s, %d %s", code, closed, code2, shut)
	}
	const nobody = none + ". No owner is declared yet, so first whoever runs the application declares one: Z0_OWNER, or <app> init --owner OWNER"
	if _, _, body := hdo(t, "GET", ts.URL+"/bares", "", ann...); !strings.Contains(problemDetail(t, body), nobody) {
		t.Errorf("with no owner: %s", body)
	}
	if _, _, body := hdo(t, "GET", ts.URL+"/decisions", "", ann...); !strings.Contains(problemDetail(t, body), "No owner is declared yet") {
		t.Errorf("the decisions with no owner: %s", body)
	}
	cs := mcpAs(t, ts.URL, "ann")
	if text, isErr := tool(t, cs, "open", map[string]any{"href": "/bares"}); !strings.Contains(text, none) {
		t.Errorf("mcp open of a closed resource: %t %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": "/harbours"}); strings.Contains(text, "no rule is in force") || !strings.Contains(text, "shut") {
		t.Errorf("mcp open of one whose table refuses: %t %s", isErr, text)
	}
}

type ableSailor = Sailor

// A Need on a resource that is new here and that no table of the start meets refuses it with nothing written, so the repaired module is as new.
// Law: FirstRules.refused_then_repaired
func TestAnUnmetNeedOfANewModuleLeavesNothing(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	for name, c := range map[string]struct {
		tables []string
		wants  []string
	}{
		"no table": {[]string{lookoutTable}, []string{`the handler "crew" has no row`, "no table of sailor is in force", "nothing of it is written", `sailor, of the module "crew", is new here`}},
		"no row": {[]string{firstTable("sailor", "people", `{"field":"$request.kind","eq":"person"}`), lookoutTable},
			[]string{`the handler "crew" has no row`, "no row of the table of sailor admits it to create", "nothing of it is written", `the module "crew"`}},
	} {
		for _, owners := range []string{"ann", "bob"} { // a hand-over is rolled back with the rest
			writesNothing(t, u, func() { turnedAway(t, u, owners, c.wants, crew(crewNeeds, c.tables...)) })
			isBerths(t, name, u, noCrew)
		}
	}
	runs(t, u, crew(crewNeeds, sailorTable, lookoutTable))
	isBerths(t, "the repaired module", u, bothOpen)
	// a new resource of the application itself, with a handler that needs it: its table would be a draft
	u = fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	writesNothing(t, u, func() {
		_, err := port(t, u, "ann", []Interface{Harbour{}, Lookout{}}, seedOf(harbourTable, lookoutTable), module("fleet", nil, []Need{{"lookout", OpCreate}}))
		if err == nil || !strings.Contains(err.Error(), "lookout is a resource of no module") {
			t.Errorf("a Need on a new resource of the application: %v", err)
		}
	})
}

// A first install that leaves a Need unmet is refused with nothing written, by the start and by init --owner, also where an earlier start of a program
// with no table left the names; the repaired program is then the first install, or init --owner is.
// Law: FirstRules.first_install_ready
func TestAFirstInstallMeetsEveryNeed(t *testing.T) {
	t.Parallel()
	people := firstTable("sailor", "people", `{"field":"$request.kind","eq":"person"}`) // a table that lacks the row is refused as one that is not there
	u := fromDDL(t, crewDDL(t))
	writesNothing(t, u, func() {
		turnedAway(t, u, "ann", []string{`the handler "crew" has no row`, "no row of the table of sailor admits it to create", "nothing of it is written"}, crew(crewNeeds, people))
		var o, e syncBuffer
		if code := run(t.Context(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Harbour{}}, seedOf(harbourTable), crew(crewNeeds, people)); code != 2 ||
			!strings.Contains(e.String(), "nothing of it is written") {
			t.Errorf("init --owner: exit %d, want 2: %s", code, e.String())
		}
	})
	for _, named := range []bool{false, true} {
		for _, byInit := range []bool{false, true} {
			t.Run(fmt.Sprintf("names %t init %t", named, byInit), func(t *testing.T) {
				t.Parallel()
				u := fromDDL(t, crewDDL(t))
				if named {
					a, err := port(t, u, "", []Interface{Harbour{}}, crew(nil))
					if err != nil {
						t.Fatal(err)
					}
					a.Close()
					isBerths(t, "no owner and no table", u, "harbour=none* sailor=none* lookout=none*")
				}
				initAs := func(tables ...string) (int, string) {
					var o, e syncBuffer
					code := run(t.Context(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Harbour{}}, seedOf(harbourTable), crew(crewNeeds, tables...))
					return code, e.String()
				}
				wants := []string{`the handler "crew" has no row`, "nothing of it is written", "the first install has no row", "check the versions of z0"}
				writesNothing(t, u, func() {
					if !byInit {
						turnedAway(t, u, "ann", wants, crew(crewNeeds, lookoutTable))
						return
					}
					code, said := initAs(lookoutTable)
					for _, want := range wants {
						if code != 2 || !strings.Contains(said, want) {
							t.Errorf("init --owner: exit %d, want 2 and %q: %s", code, want, said)
						}
					}
				})
				if byInit {
					if code, said := initAs(sailorTable, lookoutTable); code != 0 {
						t.Fatalf("init --owner of the repaired program: %d %s", code, said)
					}
					isBerths(t, "init --owner", u, bothOpen)
				}
				runs(t, u, crew(crewNeeds, sailorTable, lookoutTable))
				isBerths(t, "the repaired program", u, bothOpen)
			})
		}
	}
}

// The upgrade and a new module in one deploy: refused, nothing written. The upgrade alone, then the module: open.
// Law: FirstRules.upgraded_then_new
func TestAnUpgradeAloneThenAModule(t *testing.T) {
	t.Parallel()
	u := oldDB(t, "alone")
	writesNothing(t, u, func() {
		turnedAway(t, u, "ann", []string{"an older release of z0 served this database last", "If it never ran here, leave it out of this deploy and add it in the next", "nothing of it is written"},
			crew(crewNeeds, sailorTable, lookoutTable))
	})
	runs(t, u).Close()
	runs(t, u, crew(crewNeeds, sailorTable, lookoutTable))
	isBerths(t, "the module after the upgrade", u, "harbour=all* sailor=crew-sailor* lookout=crew-lookout*")
}

// The module ran under v0.7.0, and its next version, which needs a resource that was closed there, comes with the upgrade: refused with both cures, for
// the start cannot tell a module that ran without a table from one that never did. The version that ran, then the next one: what was closed stays.
// Law: FirstRules.older_opens_nothing
func TestAnUpgradeKeepsWhatWasClosed(t *testing.T) {
	t.Parallel()
	for db, c := range map[string]struct {
		ran  Option
		says string
		want string
	}{
		"alone":  {crew(nil), "", "harbour=all* sailor=closed* lookout=closed*"},
		"listed": {crew(crewNeeds, sailorTable), `the module "crew" has permission tables here (sailor)`, "harbour=all* sailor=all* lookout=closed*"},
	} {
		u := oldDB(t, db)
		next := func() Option { return crew([]Need{{"lookout", OpCreate}}, sailorTable, lookoutTable) }
		writesNothing(t, u, func() {
			turnedAway(t, u, "ann", []string{`If the module "crew" ran here before, deploy this release with the version of it that ran, and its next version in a deploy after that`,
				"to leave it out would open what was closed", "If it never ran here", c.says}, next())
		})
		runs(t, u, c.ran).Close()
		if _, err := port(t, u, "ann", []Interface{Harbour{}}, seedOf(harbourTable), next()); err == nil || !strings.Contains(err.Error(), "the newest version of the table, ") {
			t.Errorf("%s: the next version, whose table waits for an owner: %v", db, err)
		}
		isBerths(t, db, u, c.want)
	}
}

// The drafts of a module that was tried under v0.7.0 refuse every start with it, deleted ones too, until the SQL of docs/operating.md removes them.
// Law: FirstRules.leftovers_refuse
func TestTheLeftoversOfAModuleRefuseIt(t *testing.T) {
	t.Parallel()
	u := oldDB(t, "tried")
	all := crew(crewNeeds, sailorTable, lookoutTable)
	const tables, page = `the module "crew" has permission tables here (lookout, sailor)`, `"A module that was tried under an older release"`
	wants := []string{tables, "closed on purpose", page}
	writesNothing(t, u, func() { // with the upgrade
		turnedAway(t, u, "ann", []string{tables, page, "if it was tried under the older release and refused", "If it never ran here"}, all)
	})
	runs(t, u).Close()
	for range 2 {
		writesNothing(t, u, func() { turnedAway(t, u, "ann", wants, all) })
	}
	isBerths(t, "refused", u, "harbour=all* sailor=closed lookout=closed")
	exec(t, u, `UPDATE decisions SET deleted_at = now() WHERE resource IN ('sailor', 'lookout')`)
	writesNothing(t, u, func() { turnedAway(t, u, "ann", wants, all) })
	exec(t, u, docBlock(t, "docs/operating.md", "### A module that was tried under an older release", "sql", "'user'", "'sailor'", "'session'", "'lookout'"))
	isBerths(t, "the leftovers removed", u, "harbour=all* sailor=none lookout=none")
	runs(t, u, all)
	isBerths(t, "the module after them", u, "harbour=all* sailor=crew-sailor* lookout=crew-lookout*")
}

// A Need that a table in force lacks, or on a resource that was closed, is asked after the commit: the draft that has the row stays, and the error
// names it. An owner puts it in force from the program that still runs, and the next start passes.
// Law: FirstRules.need_of_another_waits
func TestANeedOfATableInForceWaitsForItsDraft(t *testing.T) {
	t.Parallel()
	people, wider := firstTable("sailor", "people", `{"field":"$request.kind","eq":"person"}`), firstTable("sailor", "wider", `{"field":"$request.kind","in":["person","unknown"]}`)
	u := fromDDL(t, crewDDL(t))
	old := runs(t, u, crew(nil, people))
	refused := func(u, resource string, needs []Need, tables ...string) (draft string) {
		t.Helper()
		_, err := port(t, u, "ann", []Interface{Harbour{}}, seedOf(harbourTable), crew(needs, tables...))
		draft = oneText(t, u, `SELECT v.id::text FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = '`+resource+`' ORDER BY v.created_at DESC LIMIT 1`)
		if err == nil || !strings.Contains(err.Error(), "the newest version of the table, "+draft+", waits") || strings.Contains(err.Error(), "nothing of it is written") {
			t.Errorf("the refusal: %v, want the draft %s named, which stays", err, draft)
		}
		return draft
	}
	draft := refused(u, "sailor", crewNeeds, wider)
	isBerths(t, "refused after the commit", u, "harbour=app-harbour* sailor=people* lookout=none*")
	activateBy(t, old, oneText(t, u, `SELECT id::text FROM decisions WHERE resource = 'sailor'`), draft)
	runs(t, u, crew(crewNeeds, wider))
	// lookout was served with no table: closed, on purpose or not
	refused(u, "lookout", []Need{{"lookout", OpCreate}}, wider, lookoutTable)
	isBerths(t, "a Need on a closed resource", u, "harbour=app-harbour* sailor=wider* lookout=closed*")

	u = oldDB(t, "listed") // and on the first start after v0.7.0
	exec(t, u, `UPDATE decision_versions SET "table" = replace("table"::text, '"$request.action"', '"$actor.id"')::jsonb WHERE decision_id = (SELECT id FROM decisions WHERE resource = 'sailor')`)
	refused(u, "sailor", crewNeeds, wider)
	isBerths(t, "a Need on an older installation", u, "harbour=all* sailor=all* lookout=none*")
}

// A start that hands over and adds the module: core's tables for the new owners, the module's in force, the rest as it was.
// Law: FirstRules.handover_moves_core_only
func TestAHandOverThatAddsAModuleMovesCoreOnly(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	a := runs(t, u, module("fleet", []Interface{Lookout{}}, nil))
	was, flows := putBy(t, a, u, "harbour", noTable("harbour", "shut")), inForceOf(t, u, "flow")
	a.Close()
	handedTo(t, u, "bob", module("crew", []Interface{Sailor{}}, crewNeeds, sailorTable), module("fleet", []Interface{Lookout{}}, nil, lookoutTable))
	isBerths(t, "the hand-over", u, "harbour=shut* sailor=crew-sailor* lookout=closed*")
	if now := inForceOf(t, u, "harbour"); now != was {
		t.Errorf("the table of harbour in force: %s, was %s", now, was)
	}
	if now := inForceOf(t, u, "flow"); now == flows || namesOf(t, u, "bob") != coreTables(t) {
		t.Errorf("core's tables: that of flow %s, was %s; %d of them know bob, want %d", now, flows, namesOf(t, u, "bob"), coreTables(t))
	}
}

// Two instances start together with the new module: one version for each table, and both run.
// Law: FirstRules.start_again
func TestTwoInstancesAddAModuleOnce(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = port(t, u, "ann", []Interface{Harbour{}}, seedOf(harbourTable), crew(crewNeeds, sailorTable, lookoutTable))
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	isBerths(t, "both", u, bothOpen)
	if s, l := savedOf(t, u, "sailor"), savedOf(t, u, "lookout"); s != 1 || l != 1 {
		t.Errorf("versions of sailor %d and of lookout %d, want one each", s, l)
	}
}

// Two starts have read that the module is new. The first commits, an owner closes a resource, then the second goes on: it is run again from its reads,
// and what the owner did stays. A trigger holds the second between its reads and its first look at a decision, at the flow it seeds: later, the unique
// index of the decisions would run it again at any isolation, and the test would say nothing of the one it needs.
// Law: FirstRules.stale_read_reopens
func TestAStartThatReadBeforeAnOwnerClosedDoesNotOpen(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	exec(t, u, `CREATE FUNCTION hold() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF current_setting('application_name') = 'second' THEN PERFORM pg_advisory_xact_lock(4107); END IF; RETURN NULL; END $$`,
		`CREATE TRIGGER hold BEFORE INSERT ON flows FOR EACH STATEMENT EXECUTE FUNCTION hold()`)
	c, err := pgx.Connect(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if _, err := c.Exec(t.Context(), `SELECT pg_advisory_lock(4107)`); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		_, err := port(t, u+sep+"application_name=second", "ann", []Interface{Harbour{}}, seedOf(harbourTable), crew(crewNeeds, sailorTable, lookoutTable, flowEntry("reads_sailor", "sailor")))
		second <- err
	}()
	eventually(t, "the second start waits at its first write", func() bool {
		return countOf(t, u, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`) == 1
	})
	first := runs(t, u, crew(nil, sailorTable, lookoutTable))
	shut := putBy(t, first, u, "lookout", noTable("lookout", "shut"))
	if _, err := c.Exec(t.Context(), `SELECT pg_advisory_unlock(4107)`); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatalf("the second start: %v", err)
	}
	if now := inForceOf(t, u, "lookout"); now != shut || savedOf(t, u, "lookout") != 2 {
		t.Errorf("in force of lookout %s of %d versions, want the owner's %s", now, savedOf(t, u, "lookout"), shut)
	}
}

// What a start says of the tables it opened and of the seed that waits is of the run that committed: PostgreSQL refuses the first run of the
// transaction at its end. An older installation is told once that nothing was opened; a start with nothing new says nothing.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAStartSaysWhatItOpenedOnce(t *testing.T) {
	pgtest.Own(t)
	var logs syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	from := 0
	said := func(what string) (lines []string) { // the lines of the last start that hold what
		for l := range strings.Lines(logs.String()[from:]) {
			if strings.Contains(l, what) {
				lines = append(lines, l)
			}
		}
		return lines
	}
	const opened, older, waits = "starts with its first table in force", "an older release of z0 served this database last", "is saved and is NOT in force"
	u := oldDB(t, "alone")
	runs(t, u).Close()
	if n := len(said(older)); n != 1 {
		t.Errorf("the first start of an older installation says %d lines of it, want 1", n)
	}
	from = len(logs.String())
	exec(t, u, `CREATE SEQUENCE runs`, `CREATE FUNCTION again() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF nextval('runs') = 1 THEN RAISE EXCEPTION 'run again' USING ERRCODE = '40001'; END IF; RETURN NULL; END $$`,
		`CREATE TRIGGER again AFTER INSERT ON z0_known FOR EACH STATEMENT EXECUTE FUNCTION again()`)
	const declared = "the owners are declared"
	changed := seedOf(firstTable("harbour", "app-changed", ""), flowEntry("reads_sailor", "sailor"))
	if _, err := port(t, u, "ann", []Interface{Harbour{}}, changed, crew(crewNeeds, sailorTable, lookoutTable)); err != nil {
		t.Fatal(err)
	}
	if n := countOf(t, u, `SELECT last_value FROM runs`); n != 2 {
		t.Fatalf("the transaction ran %d times, want 2", n)
	}
	if ls := said(opened); len(ls) != 2 || !strings.Contains(ls[0], "resource=sailor module=crew") || !strings.Contains(ls[1], "resource=lookout module=crew") {
		t.Errorf("of the tables put in force: %q, want one line each of sailor and lookout, with the module", ls)
	}
	draft := oneText(t, u, `SELECT v.id::text FROM decision_versions v JOIN decisions d ON d.id = v.decision_id WHERE d.resource = 'harbour' ORDER BY v.created_at DESC LIMIT 1`)
	// the flow was looked at before the table it calls was in force: the line does not say that the table is missing
	// This older database is also offered the platform's flow_version update.
	if ls := said(waits); len(ls) != 3 || !strings.Contains(ls[0], "flow=reads_sailor") || strings.Contains(ls[0], "no table in force") || !strings.Contains(ls[1], draft) || !strings.Contains(ls[2], "table=flow_version") {
		t.Errorf("of the seed that waits: %q, want a line of the flow, one that names %s and one of flow_version", ls, draft)
	}
	if n := len(said(older)); n != 0 {
		t.Errorf("the second start says %d lines of an older installation", n)
	}
	from = len(logs.String())
	runs(t, u, crew(crewNeeds, sailorTable, lookoutTable))
	if n := len(said(opened)) + len(said(older)); n != 0 {
		t.Errorf("a start with nothing new says %d lines", n)
	}
	// a hand-over whose first run PostgreSQL refuses at its COMMIT
	exec(t, u, `ALTER SEQUENCE runs RESTART`, `CREATE CONSTRAINT TRIGGER again AFTER INSERT ON z0_owner DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION again()`)
	from = len(logs.String())
	if _, err := port(t, u, "bob", []Interface{Harbour{}}, seedOf(harbourTable), crew(nil, sailorTable, lookoutTable)); err != nil {
		t.Fatal(err)
	}
	if n, ls := countOf(t, u, `SELECT last_value FROM runs`), said(declared); n != 2 || len(ls) != 1 || !strings.Contains(ls[0], "managed by: bob") {
		t.Errorf("a hand-over of %d runs, want 2, says of the owners: %q, want one line", n, ls)
	}
	from = len(logs.String())
	turnedAway(t, fromDDL(t, crewDDL(t)), "ann", nil, crew(crewNeeds))
	if n := len(said(declared)); n != 0 {
		t.Errorf("a refused first install says %d times that the owners are declared", n)
	}
	// nobody is told to open what is closed
	exec(t, u, `UPDATE decisions SET active_version_id = NULL WHERE resource = 'sailor'`)
	from = len(logs.String())
	handedTo(t, u, "bob", crew(nil, sailorTable, lookoutTable))
	if ls := said("table=sailor"); len(ls) != 1 || !strings.Contains(ls[0], "an owner activates the version, if the resource is to be open") {
		t.Errorf("of a closed resource: %q, want one line that leaves it to the owner", ls)
	}
}

// Every way to install keeps every name: with owners, with none, by init --owner. With no owner and no decision the next start is a first install.
// Law: FirstRules.first_install
func TestAFirstInstallKeepsEveryName(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"the start", "no owner", "init"} {
		u := fromDDL(t, crewDDL(t))
		opts := []Option{seedOf(harbourTable), crew(crewNeeds, sailorTable, lookoutTable)}
		if way == "init" {
			var o, e syncBuffer
			if code := run(t.Context(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Harbour{}}, opts...); code != 0 {
				t.Fatalf("init: %d %s", code, e.String())
			}
		} else if _, err := port(t, u, map[string]string{"the start": "ann"}[way], []Interface{Harbour{}}, opts...); err != nil {
			t.Fatal(err)
		}
		isBerths(t, way, u, bothOpen)
		core := oneText(t, u, `SELECT count(*) FILTER (WHERE resource IN ('decision', 'flow_task', 'approval', 'outbox_message'))::text FROM z0_known`)
		if core != "4" {
			t.Errorf("%s: %s of four resources of core are known", way, core)
		}
	}
	u := fromDDL(t, crewDDL(t))
	if _, err := port(t, u, "", []Interface{Harbour{}}, crew(nil)); err != nil {
		t.Fatal(err)
	}
	runs(t, u, crew(crewNeeds, sailorTable, lookoutTable))
	isBerths(t, "after a start that made no decision", u, bothOpen)
}

// The two rows a migration changes for a resource that is renamed, as docs/plugins.md prints them: what was open is, by the same version, and what was
// closed stays closed.
// Law: FirstRules.rename_keeps
func TestARenamedResourceKeepsWhatItHad(t *testing.T) {
	t.Parallel()
	rename := docBlock(t, "docs/operating.md", "\n### A resource that is renamed\n", "sql", "'old'", "'sailor'", "'new'", "'lookout'")
	before := func(tables ...string) Option { return module("crew", []Interface{Sailor{}}, nil, tables...) }
	after := func(needs ...Need) Option { return module("crew", []Interface{Lookout{}}, needs, lookoutTable) }
	u := fromDDL(t, crewDDL(t))
	runs(t, u, before(sailorTable)).Close()
	was := inForceOf(t, u, "sailor")
	exec(t, u, rename)
	runs(t, u, after(Need{"lookout", OpCreate}))
	if now := inForceOf(t, u, "lookout"); now != was {
		t.Errorf("the table in force under the new name: %s, was %s", now, was)
	}
	u = fromDDL(t, crewDDL(t))
	runs(t, u, before()).Close()
	exec(t, u, rename)
	runs(t, u, after())
	isBerths(t, "a closed resource renamed", u, "harbour=app-harbour* sailor=none lookout=closed*")
}

// The names and the decisions are read whole: behind three thousand of each, a known name and a deleted decision still keep their resource closed.
// Law: FirstRules.nothing_moves
func TestTheStartReadsEveryNameAndEveryDecision(t *testing.T) {
	t.Parallel()
	const many = `INSERT INTO z0_known SELECT 'a' || i FROM generate_series(1, 3000) i;
		INSERT INTO decisions (id, version, created_at, updated_at, name) SELECT gen_random_uuid(), 1, '2020-01-01', '2020-01-01', 'v' || i FROM generate_series(1, 3000) i;`
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	exec(t, u, many+`INSERT INTO z0_known VALUES ('sailor')`)
	runs(t, u, module("crew", []Interface{Sailor{}}, nil, sailorTable))
	isBerths(t, "a known name", u, "harbour=app-harbour* sailor=closed* lookout=none")
	u = fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	exec(t, u, many+`INSERT INTO decisions (id, version, created_at, updated_at, deleted_at, name, resource) VALUES (gen_random_uuid(), 1, now(), now(), now(), 'last', 'sailor')`)
	runs(t, u, crew(nil, sailorTable, lookoutTable))
	isBerths(t, "a deleted decision", u, crewClosed)
}

// A database without the table is refused, and one that is started all the same (Z0_SCHEMA_CHECK=warn) is refused by the read: a list that cannot be read
// is no empty one. An emptied list opens nothing.
// Law: FirstRules.older_unasked_opens
func TestAStartThatCannotReadTheNamesIsRefused(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	exec(t, u, `DELETE FROM z0_known`)
	runs(t, u, crew(nil, sailorTable, lookoutTable)).Close()
	isBerths(t, "an emptied list", u, crewClosed)
	exec(t, u, `ALTER TABLE z0_known RENAME COLUMN resource TO name`)
	for i, c := range []struct{ mode, want string }{{"", `"z0_known"`}, {"warn", "the table z0_known cannot be read"}, {"", `table "z0_known" is missing`}, {"warn", `"z0_known"`}} {
		if i == 2 {
			exec(t, u, `DROP TABLE z0_known`)
		}
		mode, want := c.mode, c.want
		c := newConfig([]Option{seedOf(harbourTable), crew(nil, sailorTable, lookoutTable)})
		rs, err := c.resources([]Interface{Harbour{}})
		if err != nil {
			t.Fatal(err)
		}
		var e syncBuffer
		a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", "ann", "Z0_SCHEMA_CHECK", mode), &e, c)
		if err == nil {
			a.Close()
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Z0_SCHEMA_CHECK=%q: %v, want it refused with %q", mode, err, want)
		}
	}
}

// Every decision was removed and the owners are known: no start puts a table in force for them, and the refusal says so, not that a table is missing.
// A set that was never declared installs the program.
func TestAnEmptiedDatabaseWaitsForNewOwners(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	all := func() Option { return crew(crewNeeds, sailorTable, lookoutTable) }
	runs(t, u, all()).Close()
	exec(t, u, `SET session_replication_role = replica; DELETE FROM decision_versions; DELETE FROM decisions`)
	writesNothing(t, u, func() {
		turnedAway(t, u, "ann", []string{"every decision of this database was removed", "a set of owners that was never declared"}, all())
	})
	runs(t, u, crew(nil, sailorTable, lookoutTable)).Close()
	isBerths(t, "the owners of before", u, "harbour=none* sailor=none* lookout=none*")
	handedTo(t, u, "bob", all())
	isBerths(t, "new owners", u, bothOpen)
}

// A Need on a resource of core's: with no owner its table is not in force, and the refusal asks for one; where the table is there and lacks the row, for the
// row. The program that asks for an owner is the one that declares it.
func TestANeedOnAResourceOfCore(t *testing.T) {
	t.Parallel()
	needs := []Need{{"flow", OpGet}}
	const owner, noRow = "flow is a resource of core, whose table goes in force with a set of owners", "no row of the table of flow admits it to get"
	for name, u := range map[string]string{"an older database with no owner": oldDB(t, "ownerless"), "a new one": fromDDL(t, crewDDL(t))} {
		writesNothing(t, u, func() { turnedAway(t, u, "", []string{owner}, crew(needs)) })
		writesNothing(t, u, func() { turnedAway(t, u, "ann", []string{noRow}, crew(needs)) })
		handedTo(t, u, "ann", seedOf(firstTable("flow", "crew", "")), crew(needs))
		if n := holding(t, u, "crew"); n != 1 {
			t.Errorf("%s: %d tables in force with the row of the handler, want that of flow", name, n)
		}
	}
}

// init --owner of an owner that is known, from a program with a new module: the owners are not changed, and it does not say that nothing is.
func TestInitOfAKnownOwnerSpeaksOfTheOwners(t *testing.T) {
	t.Parallel()
	u := fromDDL(t, crewDDL(t))
	runs(t, u).Close()
	var o, e syncBuffer
	code := run(t.Context(), []string{"init", "--owner", "ann"}, envOf("DATABASE_URL", u), nil, &o, &e, []Interface{Harbour{}}, seedOf(harbourTable), crew(crewNeeds, sailorTable, lookoutTable))
	if code != 0 || !strings.Contains(o.String(), "ann already declared: the owners are not changed") {
		t.Errorf("init: %d %q %q", code, o.String(), e.String())
	}
	isBerths(t, "init", u, bothOpen)
}

// Two programs with different application resources, records and handlers install the same control data.
// Law: FirstRules.others_write_none
func TestTwoProgramsOneBootstrap(t *testing.T) {
	t.Parallel()
	install := func(s Interface, name string) string {
		_, plugin := WithPlugin(Plugin{Name: "local", Schemas: []Interface{s}, Handler: Handler{Needs: []Need{{name, OpCreate}}}})
		schemas := []Interface{Harbour{}}
		u := pgDB(t, schemas, plugin)
		for range 2 {
			a, err := port(t, u, "ann", schemas, plugin)
			if err != nil {
				t.Fatal(err)
			}
			if opens(t, a, name) {
				t.Fatal("opened", name)
			}
			a.Close()
			exec(t, u, "INSERT INTO "+name+"s (id,version,created_at,updated_at,n) VALUES (gen_random_uuid(),1,now(),now(),'"+name+"')")
		}
		if n := countOf(t, u, `SELECT count(*) FROM decisions WHERE resource IN ('harbour','sailor','lookout')`); n != 0 {
			t.Fatal("application drafts", n)
		}
		if n := countOf(t, u, `SELECT (SELECT count(*) FROM flows)+(SELECT count(*) FROM flow_versions)+(SELECT count(*) FROM approvals)+(SELECT count(*) FROM approval_requests)`); n != 0 {
			t.Fatal("unexpected objects", n)
		}
		return oneText(t, u, `SELECT jsonb_agg(jsonb_build_array(d.name,d.resource,d.active_version_id=v.id,v."table") ORDER BY d.name)::text FROM decisions d FULL JOIN decision_versions v ON v.decision_id=d.id`)
	}
	if install(Sailor{}, "sailor") != install(Lookout{}, "lookout") {
		t.Error("different bootstrap tables")
	}
}

type Petition struct{ Folio }

func (Petition) Fields() []Field {
	return []Field{String("title").MaxLen(50), Enum("status").Values("draft", "submitted", "approved").Default("draft").Strict()}
}

func TestNewIsOfferedUnderEveryTemplate(t *testing.T) {
	t.Parallel()
	for _, resource := range []Interface{Petition{}, Folio{}} {
		name := ResourceName(resource)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rs := []Interface{resource}
			a, err := port(t, pgDB(t, rs), "ann", rs)
			if err != nil {
				t.Fatal(err)
			}
			as := func(who string) asker {
				return via(model.WithActor(t.Context(), model.Actor{ID: who, Kind: KindPerson}), a)
			}
			code, b := as("ann")("POST", "/decisions", map[string]any{"name": name + "s", "resource": name})
			if code != 201 {
				t.Fatalf("decision %d %s", code, b)
			}
			d := idOf(t, b)
			for i, template := range []string{"owners", "read", "read-own", "own", "together"} {
				choice := map[string]any{"name": template}
				if template == "together" {
					choice["steps"] = map[string]any{"approve": map[string]any{"by": "somebody_else"}}
				}
				code, b = as("ann")("POST", "/decision_versions", map[string]any{"decision_id": d, "table": map[string]any{"template": choice}})
				if code != 201 {
					t.Fatalf("%s: %d %s", template, code, b)
				}
				code, b = as("ann")("POST", "/decisions/"+d+"/activate", map[string]any{"active_version_id": idOf(t, b)}, "If-Match", fmt.Sprintf(`"%d"`, i+1))
				if code != 200 {
					t.Fatalf("%s: %d %s", template, code, b)
				}
				for _, who := range []string{"ann", "pat"} {
					want := who == "ann" || template != "owners" && template != "read"
					code, b = as(who)("GET", "/"+name+"s", nil, "Accept", "application/vnd.z0+json")
					controls, _ := defOfJSON(t, b)["_controls"].(map[string]any)
					if (controls["create"] != nil) != want {
						t.Errorf("%s %s: create offered, want %t: %d %s", template, who, want, code, b)
					}
					code, b = as(who)("POST", "/"+name+"s", map[string]any{"title": "new"})
					if (code == 201) != want || !want && code != 403 {
						t.Errorf("%s %s: create %d %s", template, who, code, b)
					}
					if want {
						if got := defOfJSON(t, b)["status"]; got != "draft" {
							t.Errorf("%s %s: starts in %v", template, who, got)
						}
						code, b = as(who)("POST", "/"+name+"s", map[string]any{"title": "new", "status": "approved"})
						_, strict := resource.(Petition)
						if strict && (code != 400 || !strings.Contains(b, "action_refused")) || !strict && code != 403 {
							t.Errorf("%s %s: create approved %d %s", template, who, code, b)
						}
					}
				}
			}
		})
	}
}

func TestInputOrderAtTheWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk, withOpenFlowRules("decision", "decision_version"))
		id := w.make("/decisions", `{"name":"prices"}`)
		// The pointer identifies the cell even if its name contains both escapes.
		code, _, raw := hdo(t, "POST", w.base+"/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","outputs":[{"name":"a/b~c","type":"decimal"}],"default":{"a/b~c":false},"rows":[{"key":"r","then":{"a/b~c":1}}]}}`)
		if code != 422 || !strings.Contains(raw, `"field":"/table/default/a~1b~0c"`) || !strings.Contains(raw, `"code":"bad_value"`) {
			t.Fatalf("escaped cell: %d %s", code, raw)
		}
		var bad []string
		for i := range 21 {
			bad = append(bad, fmt.Sprintf(`{"name":"x%d","value":{"ref":"$input.x%d"}}`, i, i))
		}
		save := func(inputs string) map[string]any {
			code, res := w.call("POST", "/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","inputs":[`+inputs+`],"outputs":[{"name":"per","type":"decimal"}],"default":{"per":0},"rows":[{"key":"r","then":{"per":1}}]}}`)
			if code != 422 || res["code"] != "hook_refused" || res["id"] != nil {
				t.Fatalf("%d %+v", code, res)
			}
			return res
		}
		for _, n := range []int{1, 20, 21} {
			res := save(strings.Join(bad[:n], ","))
			faults, _ := res["errors"].([]any)
			if len(faults) != min(20, n) || res["errors_truncated"] != (n > 20) {
				t.Fatal(res)
			}
			for i, x := range faults {
				f := x.(map[string]any)
				if f["code"] != "input_cycle" || f["field"] != fmt.Sprintf("/table/inputs/%d/value/ref", i) {
					t.Fatal(f)
				}
			}
		}
	})
}

func TestValueExpressionControl(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk, withOpenFlowRules("decision", "decision_version"))
		id := w.make("/decisions", `{"name":"copies"}`)
		version := w.make("/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","inputs":[{"name":"price","type":"decimal"}],"outputs":[{"name":"net","type":"decimal"}],"default":{"net":0},"rows":[{"key":"echo","then":{"net":{"ref":"$input.price"}}}]}}`)
		path := "/decisions/" + id
		status, _, doc := hdo(t, "GET", w.base+path, "", "Accept", "application/vnd.z0+json")
		if status != 200 || !strings.Contains(doc, `"contract":"expression.v1"`) {
			t.Errorf("read %d: %.650s", status, doc)
		}
		cs := mcpSession(t, w.base+"/mcp")
		href := hrefOf(t, cs, "/decisions") + "/" + id
		opened, failed := tool(t, cs, "open", map[string]any{"href": href})
		if failed || !strings.Contains(opened, `"contract":"expression.v1"`) {
			t.Errorf("open %.650s", opened)
		}
		for _, price := range []string{"10.5", "9007199254740993", "0.12345678901234567", `"10.5"`, "null"} {
			body := `{"version_id":"` + version + `","inputs":{"price":` + price + `}}`
			code, _, rest := hdo(t, "POST", w.base+path+"/evaluate", body)
			answer, fail := tool(t, cs, "run", map[string]any{"href": href, "control": "evaluate", "input": json.RawMessage(body)})
			if price == "null" || price == `"10.5"` {
				if code != 400 || !fail || !strings.Contains(answer, "invalid_body") {
					t.Errorf("invalid %s: %d %s %.400s", price, code, rest, answer)
				}
				continue
			}
			if code != 200 || fail || !strings.Contains(rest, `"net":`+price) || !strings.Contains(answer, `"net":`+price) || !strings.Contains(answer, version) {
				t.Errorf("valid %s: %d %s %.400s", price, code, rest, answer)
			}
		}
	})
}

func TestDecisionFaultsKeepTheirCodesAndPointers(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk, withOpenFlowRules("decision", "decision_version"))
		id := w.make("/decisions", `{"name":"faults"}`)
		save := func(inputs, rows string, n int, cut bool) []any {
			t.Helper()
			code, doc := w.call("POST", "/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","inputs":[`+inputs+`],"outputs":[{"name":"a/b~c","type":"decimal"}],"default":{"a/b~c":0},"rows":[`+rows+`]}}`)
			fs, _ := doc["errors"].([]any)
			if code != 422 || doc["code"] != "hook_refused" || doc["id"] != nil || len(fs) != n || doc["errors_truncated"] != cut {
				t.Fatalf("save: %d %+v", code, doc)
			}
			return fs
		}
		check := func(x any, code, at string) {
			t.Helper()
			f := x.(map[string]any)
			if f["code"] != code || f["field"] != at {
				t.Fatalf("got %v want %s at %s", x, code, at)
			}
		}
		const missing = `{"key":"row"}`
		const cycle = `{"name":"bad","value":{"ref":"$input.bad"}}`
		const forward = `{"name":"first","value":{"ref":"$input.later"}},{"name":"later","value":1}`
		fwd := save(forward, `{"key":"row","then":{"a/b~c":1}}`, 1, false)
		check(fwd[0], "input_forward_reference", "/table/inputs/0/value/ref")
		fs := save(cycle, missing, 2, false)
		check(fs[0], "input_cycle", "/table/inputs/0/value/ref")
		check(fs[1], "required", "/table")
		const text = `{"name":"s","type":"string"}`
		var rows []string
		for i := range 21 {
			rows = append(rows, fmt.Sprintf(`{"key":"row%d","then":{"a/b~c":{"ref":"$input.s"}}}`, i))
		}
		for i, x := range save(text, strings.Join(rows, ","), 20, true) {
			check(x, "wrong_type", fmt.Sprintf("/table/rows/%d/then/a~1b~0c", i))
		}
		fs = save(text, `{"key":"nested","then":{"a/b~c":{"+":[1,{"ref":"$input.s"}]}}}`, 1, false)
		check(fs[0], "kind_mismatch", "/table/rows/0/then/a~1b~0c/+/1")
	})
}

func TestIntOutputRangeOnRESTAndMCP(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk, withOpenFlowRules("decision", "decision_version"))
		id := w.make("/decisions", `{"name":"bounds"}`)
		version := w.make("/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","inputs":[{"name":"n","type":"int"},{"name":"step","type":"int"}],"outputs":[{"name":"amount","type":"int"}],"default":{"amount":0},"rows":[{"key":"calc","then":{"amount":{"+":[{"ref":"$input.n"},{"ref":"$input.step"}]}}}]}}`)
		path := "/decisions/" + id
		if c, doc := w.call("POST", path+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", w.etag(path)); c != 200 {
			t.Fatal(c, doc)
		}
		cs := mcpSession(t, w.base+"/mcp")
		href := hrefOf(t, cs, "/decisions") + "/" + id
		for _, tc := range []struct {
			n, step string
			exceeds bool
		}{
			{"9223372036854775807", "0", false}, {"9223372036854775807", "1", true},
			{"-9223372036854775808", "0", false}, {"-9223372036854775808", "-1", true},
		} {
			body := `{"inputs":{"n":` + tc.n + `,"step":` + tc.step + `}}`
			code, _, rest := hdo(t, "POST", w.base+path+"/evaluate", body)
			answer, failed := tool(t, cs, "run", map[string]any{"href": href, "control": "evaluate", "input": json.RawMessage(body)})
			want := 200
			if tc.exceeds {
				want = 422
			}
			if code != want || failed != tc.exceeds {
				t.Fatalf("%+v HTTP %d %s MCP error=%t %s", tc, code, rest, failed, answer)
			}
			var envelope struct {
				Status   int
				Document json.RawMessage
			}
			if err := json.Unmarshal([]byte(answer), &envelope); err != nil || envelope.Status != want {
				t.Fatalf("MCP result: %v %s", err, answer)
			}
			for _, doc := range []string{rest, string(envelope.Document)} {
				var a struct {
					Version   string `json:"version_id"`
					Row, Code string
					Outputs   map[string]json.Number
				}
				if err := json.Unmarshal([]byte(doc), &a); err != nil || a.Version != version || a.Row != "calc" {
					t.Fatalf("%+v: %v %s", tc, err, doc)
				}
				if tc.exceeds {
					if a.Code != "undetermined" || a.Outputs != nil {
						t.Fatalf("overflow %+v: %s", tc, doc)
					}
				} else if a.Outputs["amount"] != json.Number(tc.n) {
					t.Fatalf("endpoint %+v: %s", tc, doc)
				}
			}
		}
	})
}

// ---- a rule tried as somebody else, before it is in force ----

// Payslip is a bill that somebody approves. Colleague is who acts, and Controller a list that few may see.
type Payslip struct{ Schema }

func (Payslip) Fields() []Field {
	return []Field{Int("amount"), String("memo").MaxLen(40).Optional(), Enum("status").Values("new", "approved").Default("new").Strict(), String("pin").Secret().Optional(), String("code").MaxLen(20).Immutable().Optional(), Int("serial").Generated()}
}

func (Payslip) Writers() bool { return true }

func (Payslip) Actions() []Action {
	return []Action{Act("approve").Sets("status", "approved").From("new").Input("memo")}
}

// tryFix is an application where lan reads every payslip whole, mai all of one but its amount, and both read and save rules; only an owner lists the controllers.
type tryFix struct {
	*apFix
	rule string // the decision of payslip
	bob  string // the id of a colleague that both may see
}

const (
	lan = "lan.person"
	mai = "mai.person"
	boo = "n-alice.person" // the owner
)

func newTry(t *testing.T) *tryFix {
	t.Helper()
	opts := []Option{WithAuth(authRes, func(ctx context.Context, tok string) (Principal, error) { // "who.kind~levels/read~..." is a token whose scopes are checked
		who, scopes, checked := strings.Cut(tok, "~")
		p, err := apVerify(ctx, who)
		if checked {
			p.Scopes, p.CheckScopes = strings.Split(strings.ReplaceAll(scopes, "/", ":"), "~"), true
		}
		return p, err
	}, "https://idp.example.com"), seedOf(
		firstTableOf("payslip", `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`,
			`{"key":"lan","when":{"all":[{"field":"$actor.id","eq":"lan"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`,
			`{"key":"mai","when":{"all":[{"field":"$actor.id","eq":"mai"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["status","memo","code"]}}`,
			`{"key":"ned","when":{"all":[{"field":"$actor.id","eq":"ned"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["amount","status","memo","code"]}}`,
			`{"key":"mai-makes","when":{"all":[{"field":"$actor.id","eq":"mai"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`,
			`{"key":"her-own","when":{"all":[{"field":"$actor.id","eq":"eve"},{"field":"$request.action","in":["get","list"]},{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`,
			`{"key":"not-shown","when":{"all":[{"field":"code","eq":"hidden"},{"field":"$request.action","in":["get","list"]},{"field":"$actor.id","eq":"mai"}]},"then":{"effect":"deny"}}`),
		firstTableOf("colleague", `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`,
			`{"key":"open","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"name","ne":"Hidden"}]},"then":{"effect":"allow"}}`),
		firstTable("controller", "owners", `{"field":"$actor.owner","eq":true}`), firstTable("coat_rack", "owners", `{"field":"$actor.owner","eq":true}`))}
	schemas := []Interface{Payslip{}, Colleague{}, Controller{}, CoatRack{}}
	a, err := newEnv(envOf("Z0_OWNER", "n-alice"), schemas, append([]Option{WithKeyEncryptionKey(make([]byte, 32)), pgStore(t, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f := &tryFix{apFix: &apFix{t, a}}
	const readers = `[` + `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}},{"key":"readers","when":{"all":[{"field":"$actor.id","in":["lan","mai","eve","ned"]},{"field":"$request.action","in":["get","list","evaluate","create"]}]},"then":{"effect":"allow"}},` +
		`{"key":"cat","when":{"all":[{"field":"$actor.id","eq":"cat"},{"field":"$request.action","in":["get","evaluate"]}]},"then":{"effect":"allow"}}]`
	activate(t, a, boo, decisionVersion{}, strings.NewReplacer(`"cat"`, `"nobody"`, `"evaluate",`, "", `,"evaluate"`, "").Replace(readers))
	activate(t, a, boo, decision{}, readers)
	var ds struct{ Items []struct{ ID string } }
	if _, b := f.do(boo, "GET", "/decisions?resource=payslip", ""); json.Unmarshal([]byte(b), &ds) != nil || len(ds.Items) != 1 {
		t.Fatalf("the rule of payslip: %s", b)
	}
	f.rule, f.bob = ds.Items[0].ID, f.make(boo, "/colleagues", `{"name":"Bob"}`)
	return f
}

// try sends the members body of an evaluate, with the table rows (none: the one in force).
func (f *tryFix) try(tok, rows, body string) (int, map[string]any) {
	f.t.Helper()
	if rows != "" {
		body += `,"table":` + permTable(rows)
	}
	if strings.Contains(body, `"action":"approve"`) && !strings.Contains(body, `"new":`) { // an approval takes a memo, and sends none
		body += `,"new":{}`
	}
	code, b := f.do(tok, "POST", "/decisions/"+f.rule+"/evaluate", "{"+strings.TrimPrefix(body, ",")+"}")
	var m map[string]any
	if err := json.Unmarshal([]byte(b), &m); err != nil {
		f.t.Fatalf("%s: %d %s", body, code, b)
	}
	return code, m
}

// permTable is a permission table of the rows, "inputs…" before a bar.
func permTable(rows string) string {
	inputs, rest, has := strings.Cut(rows, "|")
	if !has {
		inputs, rest = "", rows
	}
	return `{"hit":"PRIORITY","inputs":[` + inputs + `],"outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + rest + `]}`
}

// trying is the member facts of somebody with the facts more.
// inForce puts the rows, as [permTable] takes them, in force for the resource of.
func (f *tryFix) inForce(of Interface, rows string) {
	f.t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(permTable(rows)), &doc); err != nil {
		f.t.Fatal(err)
	}
	activateTable(f.t, f.a, boo, of, doc)
}

func trying(id, more string) string { return `,"facts":{"$actor.id":"` + id + `"` + more + `}` }

func say(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }

// The trial says what the request meets: of an amount that a patch and an update leave, and of the one that they find; of a step that the record is past; of who waits for
// others; and of the fields the subject would see. Then the table is in force, and each request is made.
// Law: Trial.trial_is_the_write
func TestARuleIsTriedAsBobAndThenBobAsks(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	bill := func(amount int) string {
		return f.make(boo, "/payslips", fmt.Sprintf(`{"amount":%d,"memo":"a","pin":"1234"}`, amount))
	}
	const rows = `{"key":"sees","when":{"field":"$request.action","in":["get"]},"then":{"effect":"allow","fields":["amount","status","memo"]}},` +
		`{"key":"up-to-200","title":"Up to 200","when":{"all":[{"field":"$actor.id","ne":null},{"field":"$request.action","eq":"approve"},{"field":"amount","lte":200}]},"then":{"effect":"allow"}},` +
		`{"key":"edits","when":{"all":[{"field":"$request.action","in":["patch","update"]},{"field":"amount","lte":100}]},"then":{"effect":"allow","fields":["amount"]}},` +
		`{"key":"over-1000","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"amount","gt":1000}]},"then":{"effect":"deny"}}`
	small, large, huge, done := bill(150), bill(500), bill(5000), bill(50)
	if code, b := f.do(boo, "POST", "/payslips/"+done+"/approve", `{}`, "If-Match", `"1"`); code/100 != 2 {
		t.Fatalf("approve: %d %s", code, b)
	}
	cases := []struct {
		name, id, method, action, sends string
		status                          int // of the request
		want                            map[string]any
	}{
		{"150 with the rule to 200", small, "POST", "approve", `{}`, 200, map[string]any{"effect": "allow", "row": "up-to-200", "row_title": "Up to 200"}},
		{"500", large, "POST", "approve", `{}`, 403, map[string]any{"effect": "deny", "row": "default", "near": map[string]any{"row": "up-to-200", "row_title": "Up to 200", "failed": []any{"/rows/1/when/all/2"}}}},
		{"5000", huge, "POST", "approve", `{}`, 403, map[string]any{"effect": "deny", "row": "over-1000"}},
		{"one that is approved", done, "POST", "approve", `{}`, 400, map[string]any{"effect": "allow", "row": "up-to-200", "row_title": "Up to 200", "state": map[string]any{"field": "status", "value": "approved", "from": []any{"new"}}}},
		{"500 made 50", large, "PATCH", "patch", `{"amount":50}`, 403, map[string]any{"effect": "deny", "row": "default", "near": map[string]any{"row": "edits", "failed": []any{"/rows/2/when/all/1"}}}},
		{"50 made 500", done, "PATCH", "patch", `{"amount":500}`, 403, map[string]any{"effect": "deny", "row": "default", "near": map[string]any{"row": "edits", "failed": []any{"/rows/2/when/all/1"}}}},
		{"50 made 60", done, "PATCH", "patch", `{"amount":60}`, 200, map[string]any{"effect": "allow", "row": "edits"}},
		{"another field", done, "PATCH", "patch", `{"memo":"b"}`, 403, map[string]any{"effect": "deny", "row": "default"}},
		{"a field left out", done, "PUT", "update", `{"amount":60,"status":"approved"}`, 403, map[string]any{"effect": "deny", "row": "default"}},
		{"all of it sent", done, "PUT", "update", `{"amount":60,"memo":"a","status":"approved"}`, 200, map[string]any{"effect": "allow", "row": "edits"}},
	}
	for _, c := range cases {
		for _, of := range []string{f.bob, "n-alice"} { // the owner tries her own table by herself too
			body := `"action":"` + c.action + `","record_id":"` + c.id + `"` + map[bool]string{true: trying(of, ""), false: ""}[of == f.bob]
			body += `,"new":` + c.sends
			who := map[bool]string{true: lan, false: boo}[of == f.bob]
			if c.action == "update" && who == lan { // what it does to the code is hers to see, and nobody but the owner's: a Secret that is left out stays
				who = boo
			}
			code, got := f.try(who, rows, body)
			fields := got["fields"]
			delete(got, "fields")
			if code != 200 || !reflect.DeepEqual(got, c.want) || !reflect.DeepEqual(fields, []any{"amount", "memo", "status"}) {
				t.Errorf("%s, of %s: %d %v sees %v, want %v", c.name, of, code, got, fields, c.want)
			}
		}
	}
	activateTable(t, f.a, boo, Payslip{}, map[string]any{"hit": "PRIORITY", "outputs": json.RawMessage(`[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}]`), "default": map[string]any{"effect": "deny"}, "rows": json.RawMessage("[" + rows + "]")})
	for _, c := range cases {
		path := "/payslips/" + c.id
		if c.method == "POST" {
			path += "/" + c.action
		}
		_, version := f.do(f.bob+".person", "GET", "/payslips/"+c.id, "")
		var rec struct{ Version int }
		_ = json.Unmarshal([]byte(version), &rec)
		code, b := f.do(f.bob+".person", c.method, path, c.sends, "If-Match", fmt.Sprintf(`"%d"`, rec.Version))
		if code/100 == 2 {
			code = 200
		}
		if mustHave(t, c.name+", in earnest", code, b, c.status); code == 403 && !strings.Contains(b, `"row":"`+c.want["row"].(string)+`"`) {
			t.Errorf("%s: %s, want the row %v", c.name, b, c.want["row"])
		}
	}
}

// Whatever a trial answers mai, who sees no amount, is the same whatever is stored that she may not see: the amount, a colleague and a bill that are hidden from her or not
// there, a list of controllers.
// Law: Trial.trial_tells_only_seen
// Law: Trial.stop_in_every_world
func TestATrialTellsNothingThatIsHidden(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const (
		nobody   = "44444444-4444-4444-8444-444444444444"
		approves = `{"field":"$request.action","eq":"approve"}`
		amount   = `{"key":"small","when":{"all":[` + approves + `,{"field":"amount","lte":100}]},"then":{"effect":"allow"}}`
		some     = `{"key":"edits","when":{"field":"$request.action","in":["patch","update"]},"then":{"effect":"allow","fields":["memo"]}}`
		anyone   = `{"key":"all","when":{"field":"$request.kind","ne":"service"},"then":{"effect":"allow"}}`
		counts   = `{"name":"many","value":{"count":{"resource":"controller"}}}|{"key":"few","when":{"field":"$input.many","lt":1},"then":{"effect":"allow"}}`
		mine     = `{"name":"made","value":{"count":{"resource":"payslip","where":{"all":[{"field":"created_by","ne":null},{"field":"created_by","eq":{"ref":"$actor.id"}},{"field":"amount","gt":100}]}}}}|{"key":"few","when":{"field":"$input.made","lt":1},"then":{"effect":"allow"}}`
	)
	bill, hidden := f.make(boo, "/payslips", `{"amount":50,"code":"open"}`), f.make(boo, "/payslips", `{"amount":50,"code":"hidden"}`)
	ghost := f.make(boo, "/colleagues", `{"name":"Hidden"}`)
	person := `,"$request.kind":"person"`
	asks := []struct {
		name, rows, body string
		status           int
		says             string
	}{
		{"a rule on the amount", amount, `"action":"approve","record_id":"` + bill + `"` + trying(f.bob, ""), 422, `"field":"/rows/0/when/all/1"`},
		{"for herself", amount, `"action":"approve","record_id":"` + bill + `"`, 422, `"code":"not_shown"`},
		{"on a bill that is not there", amount, `"action":"approve","record_id":"` + nobody + `"` + trying(f.bob, ""), 422, `"code":"not_shown"`},
		{"an amount that is sent", some, `"action":"patch","record_id":"` + bill + `","new":{"amount":50}` + trying(f.bob, ""), 422, `"field":"/new/amount"`},
		{"an update that says nothing of it", some, `"action":"update","record_id":"` + bill + `","new":{"amount":1}` + trying(f.bob, ""), 422, `"not_shown"`},
		{"a count of what she may not list", counts, `"action":"approve","record_id":"` + bill + `"` + trying(f.bob, ""), 422, `"field":"/rows/0/when"`},
		{"and a made-up bill does not help", counts, `"action":"approve","record":{"status":"new"}` + trying(f.bob, ""), 422, `"field":"/rows/0/when"`},
		{"a count about Bob by an amount", mine, `"action":"approve","record":{"status":"new"}` + trying(f.bob, ""), 422, `"field":"/rows/0/when"`},
		{"a colleague who is hidden", anyone, `"action":"approve","record_id":"` + bill + `"` + trying(ghost, person), 404, `"/facts/$actor.id"`},
		{"one who is not there", anyone, `"action":"approve","record_id":"` + bill + `"` + trying(nobody, person), 404, `"/facts/$actor.id"`},
		{"a bill that is hidden", anyone, `"action":"approve","record_id":"` + hidden + `"` + trying(f.bob, person), 404, `"not_found"`},
		{"a bill that is not there", anyone, `"action":"approve","record_id":"` + nobody + `"` + trying(f.bob, person), 404, `"not_found"`},
		{"what she may read", anyone, `"action":"approve","record_id":"` + bill + `"` + trying(f.bob, person), 200, `"effect":"allow"`},
		{"a bill that she makes up", amount, `"action":"approve","record":{"amount":150,"status":"new"}` + trying(f.bob, ""), 200, `"near"`},
	}
	ask := func() (out []string) {
		for _, a := range asks {
			code, got := f.try(mai, a.rows, a.body)
			if code != a.status || !strings.Contains(say(got), a.says) {
				t.Errorf("%s: %d %s, want %d with %s", a.name, code, say(got), a.status, a.says)
			}
			if want := map[bool]any{true: "list_not_shown", false: "not_shown"}[a.rows == counts || a.rows == mine]; code == 422 && got["code"] != want { // a sample helps with a field alone
				t.Errorf("%s: %v, want %v", a.name, got["code"], want)
			}
			out = append(out, fmt.Sprint(code, say(got)))
		}
		return out
	}
	// the place is one in a version, which is named where there is one
	var saved struct{ ID string }
	if code, b := f.do(boo, "POST", "/decision_versions", `{"decision_id":"`+f.rule+`","table":`+permTable(amount)+`}`); code != 201 || json.Unmarshal([]byte(b), &saved) != nil {
		t.Fatalf("a version: %d %s", code, b)
	}
	for rows, more := range map[string]string{amount: "", "": `,"version_id":"` + saved.ID + `"`} {
		want := map[bool]any{true: saved.ID, false: nil}[more != ""]
		if code, got := f.try(mai, rows, `"action":"approve","record_id":"`+bill+`"`+trying(f.bob, "")+more); code != 422 || got["field"] != "/rows/0/when/all/1" || got["version_id"] != want {
			t.Errorf("a trial%s: %d %v, want the version %v", more, code, got, want)
		}
	}
	was := ask()
	alike := func(a, b int) { // of the asks: one answer for the hidden one and the one that is not there
		if was[a] != was[b] {
			t.Errorf("%s: %s\n%s: %s", asks[a].name, was[a], asks[b].name, was[b])
		}
	}
	alike(0, 2)
	alike(8, 9)
	alike(10, 11)
	// the other world: another amount, another secret, a controller, no hidden colleague and no hidden bill
	for _, c := range []struct{ method, path, body, version string }{
		{"PATCH", "/payslips/" + bill, `{"amount":5000,"pin":"99"}`, `"1"`},
		{"POST", "/controllers", `{"user_id":"` + f.bob + `"}`, ""},
		{"DELETE", "/colleagues/" + ghost, "", `"1"`},
		{"DELETE", "/payslips/" + hidden, "", `"1"`},
		{"POST", "/payslips", `{"amount":700}`, ""},
	} {
		hdr := []string{}
		if c.version != "" {
			hdr = []string{"If-Match", c.version}
		}
		if code, b := f.do(boo, c.method, c.path, c.body, hdr...); code/100 != 2 {
			t.Fatalf("%s %s: %d %s", c.method, c.path, code, b)
		}
	}
	for i, now := range ask() {
		if now != was[i] {
			t.Errorf("%s hangs on what is hidden:\n%s\n%s", asks[i].name, was[i], now)
		}
	}
	// what the caller could read is told: a count about Bob of the bills that lan sees whole; and her eyes are the caller's, not Bob's
	if code, got := f.try(lan, mine, `"action":"approve","record_id":"`+bill+`"`+trying(f.bob, "")); code != 200 || got["effect"] != "allow" {
		t.Errorf("lan, who sees every bill: %d %v", code, got)
	}
	if code, got := f.try(mai, anyone, `"action":"approve","record":{"status":"new"}`+trying("somebody|from.outside", person)); code != 200 || got["effect"] != "allow" {
		t.Errorf("somebody who signs in elsewhere, on a record made up: %d %v", code, got)
	}
	// nobody's id picks nobody: a count of what a visitor made has no value, and is not everybody's
	if code, got := f.try(lan, mine, `"action":"approve","record":{"status":"new","amount":1},"facts":{"$actor.id":null}`); code != 200 && code != 422 || got["effect"] == "allow" {
		t.Errorf("nobody's bills: %d %v", code, got)
	}
}

// The eyes are the caller's and the person of a read is whoever is tried: eve, who lists what she made herself, is told of a count of hers, and of one of Bob's not, whatever
// other way there is to be told of one's own records.
// Law: Trial.about_bob_is_not_about_her
func TestATrialOfBobIsNotAboutTheCaller(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const eve = "eve.person"
	made := func(more string) string {
		return `{"name":"made","value":{"count":{"resource":"payslip","where":{"all":[{"field":"created_by","ne":null},{"field":"created_by","eq":{"ref":"$actor.id"}}` + more + `]}}}}|{"key":"few","when":{"field":"$input.made","lt":1},"then":{"effect":"allow"}}`
	}
	for name, rows := range map[string]string{"how many": made(""), "how many above an amount": made(`,{"field":"amount","gt":100}`)} {
		for who, status := range map[string]int{"eve": 200, f.bob: 422} {
			if code, got := f.try(eve, rows, `"action":"approve","record":{"status":"new"}`+trying(who, "")); code != status {
				t.Errorf("%s %s made: %d %v, want %d", name, who, code, got, status)
			}
		}
	}
}

// A line that cannot match the request is not there for it: it is neither near nor read, however its action is said. And what the body of an update names is compared with what
// is stored, though the write keeps it: whoever is not shown it guesses nothing.
// Law: Trial.trial_tells_only_seen
func TestATrialReadsNoLineThatNobodyAskedAbout(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const (
		others = `{"not":{"field":"$request.action","in":["approve","get"]}}`
		many   = `{"name":"many","value":{"count":{"resource":"controller"}}}|`
	)
	cheap, dear := f.make(boo, "/payslips", `{"amount":50,"code":"open"}`), f.make(boo, "/payslips", `{"amount":5000,"code":"open"}`)
	worlds := func() (out []string) {
		for name, rows := range map[string]string{
			"a field": `{"key":"rest","when":{"all":[` + others + `,{"field":"amount","lte":100}]},"then":{"effect":"allow"}}`,
			"a list":  many + `{"key":"rest","when":{"all":[` + others + `,{"field":"$input.many","lt":1}]},"then":{"effect":"allow"}}`,
		} {
			for _, id := range []string{cheap, dear} {
				code, got := f.try(mai, rows, `"action":"approve","record_id":"`+id+`"`+trying(f.bob, ""))
				if code != 200 || got["effect"] != "deny" || got["row"] != "default" || got["near"] != nil {
					t.Errorf("%s of a line about other steps: %d %v", name, code, got)
				}
				out = append(out, fmt.Sprint(code, say(got)))
			}
		}
		return out
	}
	was := worlds()
	f.make(boo, "/controllers", `{"user_id":"`+f.bob+`"}`)
	if now := append(was, worlds()...); len(slices.Compact(now)) != 1 {
		t.Errorf("the answers hang on what is hidden: %v", now)
	}

	guess := func(n string) string {
		code, got := f.try("ned.person", `{"key":"all","then":{"effect":"allow"}}`, `"action":"update","record_id":"`+cheap+`","new":{"amount":50,"code":"open","serial":`+n+`}`+trying("ned", ""))
		return fmt.Sprint(code, say(got))
	}
	// (the database of this test numbers nothing, so the right guess is null)
	if right, wrong := guess("null"), guess("7"); right != wrong || !strings.HasPrefix(right, "422") || !strings.Contains(right, `"/new/serial"`) {
		t.Errorf("a guess of the serial number:\nright %s\nwrong %s", right, wrong)
	}
}

// Of a request that has no writers of a record, a get and a create, the trial knows none either: the rule of the maker who sees what they made lets nobody in, in earnest and
// when it is tried, and what the subject of a write would see is what a get of theirs shows.
// Law: Trial.trial_is_the_write
func TestATrialKnowsNoWriterWhereTheRequestHasNone(t *testing.T) {
	t.Parallel()
	const (
		wrote = `{"field":"$request.writers","has":{"ref":"$actor.id"}}`
		makes = `{"key":"makes","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.writers","eq":null}]},"then":{"effect":"allow"}}`
		own   = makes + `,{"key":"see-own","when":{"all":[{"field":"$request.action","in":["get","list"]},` + wrote + `]},"then":{"effect":"allow"}}`
		four  = `{"key":"own","when":` + wrote + `,"then":{"effect":"deny"}},{"key":"all","then":{"effect":"allow"}}`
	)
	const body = `{"amount":1,"code":"x"}`
	for _, c := range []struct {
		name, rows, action, sends string
		writes                    bool // Bob is a writer of the record
		allowed                   bool
	}{
		{"what one made oneself", own, "get", "", true, false},
		{"what another made", own, "get", "", false, false},
		{"a new one", own, "create", body, false, true},
		{"a get beside a deny on the writers", four, "get", "", false, false},
		{"an approval beside it", four, "approve", `{}`, false, true},
		{"an update beside it", four, "update", `{"amount":2,"code":"x"}`, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newTry(t)
			f.inForce(Payslip{}, own)
			who := map[bool]string{true: f.bob + ".person", false: "n-alice.person"}[c.writes]
			id := f.make(who, "/payslips", body)
			f.inForce(Payslip{}, `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`)
			ask := `"action":"` + c.action + `"`
			if c.action != "create" {
				ask += `,"record_id":"` + id + `"`
			}
			if c.sends != "" {
				ask += `,"new":` + c.sends
			}
			code, got := f.try(boo, c.rows, ask+trying(f.bob, `,"$request.writers":["`+strings.TrimSuffix(who, ".person")+`"]`))
			if allows := code == 200 && got["effect"] == "allow"; allows != c.allowed {
				t.Errorf("the trial: %d %v, want it allowed: %v", code, got, c.allowed)
			}
			if c.writes && !strings.Contains(say(got), `"near":{"failed":["/rows/1/when/all/1"]`) {
				t.Errorf("the condition on the writers is not named: %v", got)
			}
			f.inForce(Payslip{}, c.rows)
			method, path := map[string]string{"get": "GET", "update": "PUT"}[c.action], "/payslips/"+id
			switch c.action {
			case "create":
				method, path = "POST", "/payslips"
			case "approve":
				method, path = "POST", path+"/approve"
			}
			real, b := f.do(f.bob+".person", method, path, c.sends, "If-Match", `"1"`)
			if (real/100 == 2) != c.allowed {
				t.Errorf("in earnest: %d %s, want it allowed: %v", real, b, c.allowed)
			}
			if c.allowed {
				var shown map[string]any
				_ = json.Unmarshal([]byte(b), &shown)
				seen, _ := got["fields"].([]any)
				for _, name := range []string{"amount", "memo", "status", "code"} {
					if _, is := shown[name]; is != slices.Contains(seen, any(name)) {
						t.Errorf("%s is shown in the answer: %v, and the trial has %v", name, is, seen)
					}
				}
			}
		})
	}
}

// Whether others could approve it is said wherever the 403 says so: where a row reads the votes alone, and where the table cannot be computed without them.
func TestATrialSaysThatItWaitsAsTheRefusalDoes(t *testing.T) {
	t.Parallel()
	const votes = `{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"}]}}}}|`
	const sees = `{"key":"sees","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}},`
	f := newTry(t)
	bill := f.make(boo, "/payslips", `{"amount":1}`)
	for name, c := range map[string]struct {
		rows   string
		status int
	}{
		"an allow row by the votes":                {votes + sees + `{"key":"voted","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$input.votes","gte":1}]},"then":{"effect":"allow"}}`, 200},
		"a deny row by the votes":                  {votes + sees + `{"key":"few","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$input.votes","lt":1}]},"then":{"effect":"deny"}},{"key":"all","then":{"effect":"allow"}}`, 422},
		"a deny row that knows that there is none": {votes + sees + `{"key":"few","when":{"all":[{"field":"$request.action","eq":"approve"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}},{"key":"all","then":{"effect":"allow"}}`, 200},
	} {
		f.inForce(Payslip{}, `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`)
		code, got := f.try(boo, c.rows, `"action":"approve","record_id":"`+bill+`"`+trying(f.bob, `,"$request.approval_request":null`))
		if code != c.status || got["effect"] == "allow" || got["approvable"] != true {
			t.Errorf("%s: %d %v, want that it waits", name, code, got)
		}
		f.inForce(Payslip{}, c.rows)
		if code, b := f.do(f.bob+".person", "POST", "/payslips/"+bill+"/approve", `{}`, "If-Match", `"1"`); code != 403 || !strings.Contains(b, `"approvable":true`) {
			t.Errorf("%s, in earnest: %d %s", name, code, b)
		}
	}
}

// A condition that core does not ask, for it nests too deep once the votes are put in, gives no word of an approval: the write is refused as the rows refuse it, and no
// answer is a fault of the service.
func TestAConditionThatIsTooDeepIsNoFaultOfTheService(t *testing.T) {
	t.Parallel()
	const rows = `{"key":"sees","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}},` +
		`{"key":"voted","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.approval_request","ne":null},{"not":{"any":[{"field":"amount","gt":5},{"all":[{"field":"amount","gt":2},{"field":"memo","eq":"x"}]}]}}]},"then":{"effect":"allow","fields":["amount"]}},` +
		`{"key":"cheap","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"amount","lt":0}]},"then":{"effect":"allow","fields":["amount"]}},` +
		`{"key":"words","when":{"all":[{"field":"$request.action","eq":"patch"},{"any":[{"field":"amount","lt":9},{"field":"memo","eq":"y"}]}]},"then":{"effect":"allow","fields":["memo"]}},` +
		`{"key":"never","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"amount","gt":100},{"field":"memo","eq":"z"}]},"then":{"effect":"deny"}}`
	f := newTry(t)
	bill := f.make(boo, "/payslips", `{"amount":1,"memo":"a"}`)
	const sends = `{"amount":2,"memo":"b"}`
	code, got := f.try(boo, rows, `"action":"patch","record_id":"`+bill+`","new":`+sends+trying(f.bob, `,"$request.approval_request":null`))
	if code != 200 || got["effect"] != "deny" || got["approvable"] != nil {
		t.Errorf("the trial: %d %v", code, got)
	}
	f.inForce(Payslip{}, rows)
	if code, b := f.do(f.bob+".person", "PATCH", "/payslips/"+bill, sends, "If-Match", `"1"`); code != 403 || strings.Contains(b, "approvable") {
		t.Errorf("in earnest: %d %s", code, b)
	}
}

// Sachet has a paper, a step that sets no state and one that does.
type Sachet struct{ Schema }

func (Sachet) Fields() []Field {
	return []Field{Int("size"), String("note").MaxLen(40).Optional(), Enum("state").Values("new", "sent").Default("new"), File("paper").Accept("image/png").MaxSize(1 << 10).Optional()}
}

func (Sachet) Actions() []Action {
	return []Action{Act("weigh").Input("note"), Act("send").Sets("state", "sent").From("new")}
}

// A trial of any operation that a resource has says what the request says when it is made: of a file, whose routes are asked about as a get, a create or an update; of a
// step without a state; and of an operation that only reads. The file may be one that the rule hides, on every record or on some, or there may be none; and the record may be
// deleted, or hidden from Bob, who tries the rule in force by himself too and is then told no more than that it is not there, or that nothing can be said.
// Law: Trial.trial_is_the_write
func TestATrialOfEachOperationSaysWhatTheRequestSays(t *testing.T) {
	t.Parallel()
	const png = "\x89PNG\r\n\x1a\n"
	schemas := []Interface{Sachet{}, Colleague{}}
	opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com"), seedOf(firstTable("sachet", "owners", `{"field":"$actor.owner","eq":true}`), firstTable("colleague", "owners", `{"field":"$actor.owner","eq":true}`))}
	a, err := newEnv(envOf("Z0_OWNER", "n-alice"), schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f := &apFix{t, a}
	bob := f.make(boo, "/colleagues", `{"name":"Bob"}`)
	rules := map[string]string{}
	for _, d := range f.get(boo, "/decisions?limit=200")["items"].([]any) {
		rules[fmt.Sprint(d.(map[string]any)["resource"])] = d.(map[string]any)["id"].(string)
	}
	// same asks for the operation o on the record at path, first in a trial of Bob's and then by himself.
	same := func(name, resource, path, id string, o model.Operation, new, body string, hdr ...string) (effect any) {
		t.Helper()
		ask := fmt.Sprintf(`{"action":%q,"facts":{"$actor.id":%q,"$actor.owner":false}`, o.Name, bob)
		switch {
		case o.Body == model.BodyFile: // (any record will do)
			ask += `,"record":{"size":1}`
		case o.Name != "create":
			ask += fmt.Sprintf(`,"record_id":%q`, id)
		}
		if new != "" {
			ask += `,"new":` + new
		}
		try := func(who, ask string) (code int, said map[string]any) {
			code, b := f.do(who, "POST", "/decisions/"+rules[resource]+"/evaluate", ask+"}")
			if err := json.Unmarshal([]byte(b), &said); err != nil {
				t.Errorf("%s, a trial of %s: %d %s", name, o.Name, code, b)
			}
			return code, said
		}
		status, said := try(boo, ask)
		if status == 404 { // (the record is deleted)
			said["effect"] = "deny"
		} else if status != 200 {
			t.Errorf("%s, a trial of %s: %d %v", name, o.Name, status, said)
			return nil
		}
		status, own := 422, map[string]any(nil)
		if resource == "sachet" && o.Body != model.BodyFile {
			facts, _, _ := strings.Cut(ask, `,"facts":`)
			_, rest, _ := strings.Cut(ask, `"$actor.owner":false}`)
			status, own = try(bob+".person", facts+rest)
		}
		code, b := f.do(bob+".person", o.Method, path+strings.Replace(o.Path, "{id}", id, 1), body, hdr...)
		want := map[bool]string{true: "allow", false: "deny"}[code/100 == 2]
		if code/100 != 2 && code != 403 && code != 404 || said["effect"] != want || (want == "allow") != strings.HasPrefix(fmt.Sprint(said["row"]), "bob") {
			t.Errorf("%s, %s: the trial says %v, and the request %d %s", name, o.Name, said, code, b)
		}
		if strings.HasPrefix(name, "the paper of the small ones, {size:50 empty:true") && o.Result == model.ResultFile { // he is not shown the paper of every record: that this one has none is not told
			want = "allow"
		}
		if status == 200 && own["effect"] != want || status != 200 && status != 404 && status != 422 {
			t.Errorf("%s, %s: the trial of his own says %d %v, and the request %d %s", name, o.Name, status, own, code, b)
		}
		return said["effect"]
	}
	all := model.Catalogue(a.peers["sachet"])
	he := `{"field":"$actor.id","eq":"` + bob + `"}`
	const owners = `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`
	small := `{"all":[` + he + `,{"field":"size","lte":100}]}`
	lets := func(key, when, more string) string {
		return `,{"key":"` + key + `","when":` + when + `,"then":{"effect":"allow"` + more + `}}`
	}
	noPaper := lets("bob", he, `,"fields":["size","note","state"]`)
	tables := map[string]string{"nothing": "", "everything": lets("bob", he, ""), "the small ones": lets("bob", small, ""), "all but the paper": noPaper, "the paper of the small ones": noPaper + lets("bob-small", small, "")}
	for _, o := range all {
		if o.Field != "" { // (no row names an operation of a file: the get, the create and the update let it through)
			continue
		}
		tables["only "+o.Name] = lets("bob", `{"all":[`+he+`,{"field":"$request.action","eq":"`+o.Name+`"}]}`, "")
	}
	activate(t, a, boo, decision{}, "["+owners+lets("bob", `{"all":[`+he+`,{"field":"$request.action","eq":"evaluate"}]}`, "")+"]")
	passed := map[string]int{}
	for name, rows := range tables {
		table := tableOf("[" + owners + rows + "]")
		table["outputs"] = append(table["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
		activateTable(t, a, boo, Sachet{}, table)
		for _, one := range []struct {
			size           int
			empty, deleted bool
		}{{size: 50}, {size: 500}, {size: 50, empty: true}, {size: 50, deleted: true}} {
			size := one.size
			for _, o := range all {
				if o.Name == "list" {
					continue
				}
				code, b := f.do(boo, "POST", "/sachets/paper/upload", png, "Content-Type", "image/png")
				var file struct{ ID string }
				if err := json.Unmarshal([]byte(b), &file); err != nil || code != 201 {
					t.Fatalf("upload: %d %s", code, b)
				}
				id, version, whole := f.make(boo, "/sachets", strings.Replace(fmt.Sprintf(`{"size":%d,"paper":%q}`, size, file.ID), map[bool]string{true: `,"paper":"` + file.ID + `"`}[one.empty], "", 1)), 1, fmt.Sprintf(`{"size":%d,"note":"n"}`, size)
				if o.Needs == model.StateDeleted || one.deleted {
					if code, b := f.do(boo, "DELETE", "/sachets/"+id, "", "If-Match", `"1"`); code != 204 {
						t.Fatalf("delete: %d %s", code, b)
					}
					version++
				}
				new, body, hdr := "", "", []string(nil)
				if o.Version {
					hdr = []string{"If-Match", fmt.Sprintf(`"%d"`, version)}
				}
				switch o.Body {
				case model.BodyCreate, model.BodyRecord:
					new, body = whole, whole
				case model.BodyPatch:
					new, body = `{"note":"n"}`, `{"note":"n"}`
				case model.BodyAction:
					body = `{}`
					if o.Name == "weigh" {
						new, body = `{"note":"n"}`, `{"note":"n"}`
					}
				case model.BodyFile:
					body, hdr = png, []string{"Content-Type", "image/png"}
				}
				if same(fmt.Sprintf("%s, %+v", name, one), "sachet", "/sachets", id, o, new, body, hdr...) == "allow" {
					passed[o.Name]++
				}
			}
		}
	}
	for _, o := range all {
		if o.Name != "list" && passed[o.Name] == 0 {
			t.Errorf("no rule of the test lets %s through", o.Name)
		}
	}
	// the row that a trial names: of an upload, which has no record, the first that some record meets, and of a get the one that this record meets
	big := strings.Replace(small, "lte", "gt", 1)
	for action, row := range map[string]string{"upload_paper": "small", "get": "big", "download_paper": "big"} {
		ask := `{"action":"` + action + `","record":{"size":500},"facts":{"$actor.id":"` + bob + `"},"table":` + permTable(strings.TrimPrefix(lets("small", small, "")+lets("big", big, ""), ",")) + `}`
		if code, b := f.do(boo, "POST", "/decisions/"+rules["sachet"]+"/evaluate", ask); code != 200 || !strings.Contains(b, `"effect":"allow"`) || !strings.Contains(b, `"row":"`+row+`"`) {
			t.Errorf("the row that lets %s through: %d %s, want %s", action, code, b, row)
		}
	}
	for _, may := range []string{"", `,{"key":"bob","when":` + he + `,"then":{"effect":"allow"}}`, `,{"key":"bob","when":{"all":[` + he + `,{"field":"$request.action","eq":"evaluate"}]},"then":{"effect":"allow"}}`} {
		activate(t, a, boo, decision{}, `[{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`+may+`]`)
		for _, o := range model.Catalogue(a.peers["decision"]) {
			if o.Read != nil {
				same("the rules, with "+may, "decision", "/decisions", rules["sachet"], o, "", `{"action":"create","new":{"size":1}}`)
			}
		}
	}
}

// CoatRack has a holder that its Hook writes, a code that no answer shows and a paper to go with it.
type CoatRack struct{ Schema }

func (CoatRack) Fields() []Field {
	return []Field{String("holder").HookSet(), String("pin").Secret(), Int("size")}
}
func (CoatRack) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			rec["holder"] = req.Actor
		}
		return nil
	}
}

// What the application fills in by itself a trial does not know: it says which field that is, and promises no refusal. And it does without a secret, which no rule reads.
func TestATrialNamesWhatTheApplicationFillsIn(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	var ds struct{ Items []struct{ ID string } }
	if _, b := f.do(boo, "GET", "/decisions?resource=coat_rack", ""); json.Unmarshal([]byte(b), &ds) != nil || len(ds.Items) != 1 {
		t.Fatalf("the rule of the racks: %s", b)
	}
	rack := &tryFix{f.apFix, ds.Items[0].ID, f.bob}
	const rows = `{"key":"own","when":{"field":"holder","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}`
	code, got := rack.try(boo, rows, `"action":"create","new":{"size":1}`+trying(f.bob, ""))
	if code != 422 || got["code"] != "undetermined" || !strings.Contains(say(got), `"hook_set":["holder"]`) {
		t.Errorf("a rule on the holder: %d %v", code, got)
	}
	code, got = rack.try(boo, `{"key":"small","when":{"field":"size","lte":2},"then":{"effect":"allow"}}`, `"action":"create","new":{"size":1}`+trying(f.bob, ""))
	if code != 200 || got["effect"] != "allow" || got["hook_set"] != nil {
		t.Errorf("a rule on the size, without the pin: %d %v", code, got)
	}
	if code, got = rack.try(boo, `{"key":"small","when":{"field":"size","lte":2},"then":{"effect":"allow"}}`, `"action":"create","new":{}`+trying(f.bob, "")); code != 400 || !strings.Contains(say(got), `"/new/size"`) || strings.Contains(say(got), "pin") {
		t.Errorf("without the size: %d %v", code, got)
	}
	f.inForce(CoatRack{}, rows)
	// who may ask the rule and not read it is not told which fields it reads
	if code, b := f.do("cat.person", "POST", "/decisions/"+rack.rule+"/evaluate", `{"action":"create","new":{"size":1}}`); code != 422 || !strings.Contains(b, `"undetermined"`) || strings.Contains(b, "hook_set") || strings.Contains(b, "holder") {
		t.Errorf("a rule on the holder, for who does not read it: %d %s", code, b)
	}
	if code, b := f.do(f.bob+".person", "POST", "/coat_racks", `{"size":1,"pin":"1234"}`); code != 201 {
		t.Errorf("in earnest the holder is Bob: %d %s", code, b)
	}
}

// A value that is not there is unknown in every comparison but the two that ask for it, under a not and in a group too; and a division by nothing there is unknown, where one by zero
// cannot be computed whatever stands beside it.
func TestATrialKeepsWhatIsNotThereApartFromAFault(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const self = `{"field":"$input.b","eq":{"ref":"$input.b"}}`
	terms := []string{`{"field":"$input.n","ne":null}`, `{"field":"$input.n","eq":null}`, `{"field":"$input.n","ne":{"ref":"$input.b"}}`}
	checks := []string{terms[0], terms[2], self, `{"not":` + self + `}`}
	for _, key := range []string{"all", "any"} {
		for _, x := range terms {
			for _, y := range terms {
				checks = append(checks, `{"`+key+`":[`+x+`,`+y+`]}`)
			}
		}
	}
	for _, x := range terms {
		checks = append(checks, `{"not":`+x+`}`)
	}
	want := "TUUUTFUFFFUFUTTTTFUTUUFTU"
	for _, sum := range []string{`{"/":[{"ref":"$input.one"},{"ref":"$input.zero"}]}`, `{"/":[{"ref":"$input.one"},{"ref":"$input.b"}]}`, `{"/":[{"ref":"$input.b"},{"ref":"$input.zero"}]}`,
		`{"*":[{"ref":"$input.b"},{"/":[{"ref":"$input.one"},{"ref":"$input.zero"}]}]}`} {
		checks = append(checks, `{"field":"$input.x`+fmt.Sprint(len(checks))+`","eq":null}|`+sum)
	}
	want += "UTUU"
	id := f.make(boo, "/decisions", `{"name":"nothing-there"}`)
	for i, check := range checks {
		when, sum, computes := strings.Cut(check, "|")
		inputs := `{"name":"n","type":"int"},{"name":"b","value":null},{"name":"one","type":"int"},{"name":"zero","type":"int"}`
		if computes {
			inputs += `,{"name":"x` + fmt.Sprint(i) + `","value":` + sum + `}`
		}
		body := `{"inputs":{"n":5,"one":1,"zero":0},"table":{"hit":"FIRST","inputs":[` + inputs + `],"outputs":[{"name":"is","type":"bool"}],"default":{"is":false},"rows":[{"key":"it","when":` + when + `,"then":{"is":true}}]}}`
		code, b := f.do(boo, "POST", "/decisions/"+id+"/evaluate", body)
		got := "?"
		switch {
		case code == 422 && strings.Contains(b, `"undetermined"`):
			got = "U"
		case code == 200:
			got = map[bool]string{true: "T", false: "F"}[strings.Contains(b, `"is":true`)]
		}
		if got != want[i:i+1] {
			t.Errorf("%s: %s, want %s: %d %s", check, got, want[i:i+1], code, b)
		}
	}
}

// An id is that of the person who is found by it, however it is typed; and a trial in a batch lists all that is missing, as one by itself does.
func TestATrialFindsThePersonAndListsWhatIsMissingInABatch(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	bill := f.make(boo, "/payslips", `{"amount":1}`)
	const rows = `{"key":"bob","when":{"field":"$actor.id","eq":"%s"},"then":{"effect":"allow"}}`
	for _, on := range []string{`"record_id":"` + bill + `"`, `"record":{"status":"new"}`} {
		if code, got := f.try(boo, fmt.Sprintf(rows, f.bob), `"action":"approve",`+on+trying(strings.ToUpper(f.bob), "")); code != 200 || got["effect"] != "allow" {
			t.Errorf("Bob by his id in capitals, %s: %d %v", on, code, got)
		}
	}
	body := `{"action":"approve","new":{},"record":{},"facts":{"$actor.id":"x"},"table":` + permTable(`{"key":"x","when":{"all":[{"field":"$actor.owner","eq":true},{"field":"amount","gt":1},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`) + `}`
	code, b := f.do(boo, "POST", "/batch", `{"dry_run":true,"operations":[{"resource":"decisions","op":"evaluate","id":"`+f.rule+`","body":`+body+`}]}`)
	for _, at := range []string{"/facts/$actor.owner", "/facts/$request.kind", "/record/amount", "/record/status"} {
		if code != 400 || !strings.Contains(b, `"field":"`+at+`"`) || strings.Count(b, `"index":0`) != 4 {
			t.Errorf("%s: %d %s", at, code, b)
		}
	}
}

// All that the table reads is said, and nothing else: each thing that is missing is listed at its place, at once, so a form can be made of the answer.
// Law: Trial.nothing_unsaid
func TestATrialSaysWhatIsMissing(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const rows = `{"name":"age","value":{"ref":"$request.auth_age"}},{"name":"half","value":{"/":[{"ref":"$old.amount"},2]}}|` +
		`{"key":"a","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$actor.owner","eq":false},{"field":"$input.half","lte":50},{"field":"$input.age","lte":60},{"field":"$request.writers","lacks":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` +
		`{"key":"b","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.kind","eq":"person"},{"field":"memo","ne":null}]},"then":{"effect":"allow"}}`
	places := func(body string) (int, string) {
		t.Helper()
		code, got := f.try(lan, rows, body)
		var out []string
		items, _ := got["errors"].([]any)
		for _, x := range items {
			m := x.(map[string]any)
			out = append(out, fmt.Sprint(m["field"], " ", m["code"]))
		}
		slices.Sort(out)
		return code, strings.Join(out, ", ")
	}
	bill := f.make(boo, "/payslips", `{"amount":50}`)
	for name, c := range map[string]struct {
		body, want string
		status     int
	}{
		"a step, and nothing said":     {`"action":"approve","record":{}` + trying(f.bob, ""), "/facts/$actor.owner required, /facts/$request.auth_age required, /facts/$request.writers required, /record/amount required, /record/status required", 400},
		"another action, other facts":  {`"action":"patch","record":{},"new":{"memo":"x"}` + trying(f.bob, `,"$actor.owner":false`), "/facts/$actor.owner not_read, /facts/$request.kind required, /record/memo required", 400},
		"whole":                        {`"action":"approve","record":{"amount":80,"status":"new"}` + trying(f.bob, `,"$actor.owner":false,"$request.auth_age":5,"$request.writers":[]`), "", 200},
		"whole, and written by cal":    {`"action":"approve","record":{"amount":80,"status":"new"}` + trying(f.bob, `,"$actor.owner":false,"$request.auth_age":5,"$request.writers":["cal"]`), "", 200},
		"who wrote a stored one":       {`"action":"approve","record_id":"` + bill + `"`, "/facts/$request.writers required", 400},
		"a fact that the trial sets":   {`"action":"approve","record":{}` + trying(f.bob, `,"$request.action":"get"`), "/facts/$request.action unknown_fact", 400},
		"a body for an update":         {`"action":"update","record":{}` + trying(f.bob, ""), "/new required", 400},
		"a body for a create":          {`"action":"create"` + trying(f.bob, ""), "/new required", 400},
		"a create by the write's code": {`"action":"create","new":{"amount":"x","nope":1}` + trying(f.bob, ""), "/new/amount wrong_type, /new/nope unknown_field", 400},
		"a stamp that is none":         {`"action":"approve","record":{"created_at":"soon","version":"x","id":"7"}` + trying(f.bob, ""), "/record/created_at wrong_type, /record/id wrong_type, /record/version wrong_type", 400},
		"a field of no record":         {`"action":"approve","record":{"amout":1}` + trying(f.bob, ""), "/record/amout unknown_field", 400},
		"what is hidden from him":      {`"action":"patch","record":{"memo":"m","code":"a"},"new":{"code":"b"}` + trying(f.bob, `,"$request.kind":"person"`), "/new/code unknown_field", 400},
		"an input that the step lacks": {`"action":"approve","record":{},"new":{"amount":1}` + trying(f.bob, ""), "/new/amount unknown_field", 400},
	} {
		if code, got := places(c.body); code != c.status || got != c.want {
			t.Errorf("%s: %d %q, want %d %q", name, code, got, c.status, c.want)
		}
	}
}

// What every write is held to after the rules is said too, of the fields that the request sets alone.
func TestATrialIsHeldToTheFieldsOfTheWrite(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const rows = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
	bill := f.make(boo, "/payslips", `{"amount":50,"code":"a","pin":"1"}`)
	for name, c := range map[string]struct {
		sends, says string
		status      int
	}{
		"a field that is set once":     {`"action":"patch","new":{"code":"b"}`, `"/new/code"`, 400},
		"the same value":               {`"action":"patch","new":{"code":"a"}`, `"effect":"allow"`, 200},
		"a step made by hand":          {`"action":"patch","new":{"status":"approved"}`, `"effect":"allow"`, 200},
		"an update that leaves it out": {`"action":"update","new":{"amount":1,"status":"new"}`, `"/new/code"`, 400},
		"one with no amount":           {`"action":"update","new":{"code":"a","status":"new"}`, `"/new/amount"`, 400},
		"one that keeps the secret":    {`"action":"update","new":{"amount":1,"code":"a","status":"new"}`, `"effect":"allow"`, 200},
		"one that sets the secret":     {`"action":"update","new":{"amount":1,"code":"a","status":"new","pin":"2"}`, `"field":"/new/pin"`, 422},
	} {
		if code, got := f.try(lan, rows, `"record_id":"`+bill+`",`+c.sends); code != c.status || !strings.Contains(say(got), c.says) {
			t.Errorf("%s: %d %s, want %d with %s", name, code, say(got), c.status, c.says)
		}
	}
	if _, b := f.do(boo, "GET", "/payslips/"+bill, ""); !strings.Contains(b, `"version":1`) {
		t.Errorf("a trial wrote: %s", b)
	}
	gone := f.make(boo, "/payslips", `{"amount":50,"code":"a"}`)
	if code, b := f.do(boo, "DELETE", "/payslips/"+gone, "", "If-Match", `"1"`); code/100 != 2 {
		t.Fatalf("delete: %d %s", code, b)
	}
	for _, c := range []struct {
		action, id string
		status     int
	}{{"restore", gone, 200}, {"erase", gone, 200}, {"restore", bill, 404}, {"get", gone, 404}, {"delete", bill, 200}} {
		if code, got := f.try(lan, rows, `"record_id":"`+c.id+`","action":"`+c.action+`"`); code != c.status {
			t.Errorf("%s: %d %v, want %d", c.action, code, got, c.status)
		}
	}
}

// A row that asks for an approval is told of with the votes put in, to whoever may not list the votes either: none is cited, so none is read.
// Law: Trial.uncited_votes_are_not_read
func TestATrialSaysThatItWaits(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const rows = `{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":false}]}}}}|` +
		`{"key":"asks","when":{"all":[{"field":"$request.action","eq":"approve"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}},` +
		`{"key":"small","when":{"field":"amount","lte":100},"then":{"effect":"allow"}}`
	for _, c := range []struct {
		amount int
		waits  any
	}{{50, true}, {500, nil}} {
		code, got := f.try(lan, rows, fmt.Sprintf(`"action":"approve","record":{"amount":%d,"status":"new"}`, c.amount)+trying(f.bob, `,"$request.approval_request":null`))
		if code != 200 || got["effect"] != "deny" || got["row"] != "asks" || got["approvable"] != c.waits {
			t.Errorf("%d: %d %v, want it to wait: %v", c.amount, code, got, c.waits)
		}
	}
	if code, got := f.try(lan, rows, `"action":"approve","record":{"amount":50,"status":"new"}`+trying(f.bob, `,"$request.approval_request":"`+f.bob+`"`)); code != 422 || got["code"] != "list_not_shown" {
		t.Errorf("a request that is cited is counted, and lan lists no votes: %d %v", code, got)
	}
	// Votes that are compared with who made the bill, which mai is not shown: of one that she made and one that she did not, she is told the same, and not that it waits.
	const by = `{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"created_by","eq":{"ref":"$record.created_by"}}]}}}}|` +
		`{"key":"asks","when":{"all":[{"field":"$request.action","eq":"approve"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}},` +
		`{"key":"all","when":{"field":"$request.action","eq":"approve"},"then":{"effect":"allow"}}`
	hers, others := f.make(mai, "/payslips", `{"amount":1,"code":"open"}`), f.make(boo, "/payslips", `{"amount":1,"code":"open"}`)
	for _, c := range []struct {
		name, tok, of string
		waits         any
	}{
		{"hers", mai, `"record_id":"` + hers + `"`, nil},
		{"another's", mai, `"record_id":"` + others + `"`, nil},
		{"one that she makes up", mai, `"record":{"status":"new","created_by":"n-alice"}`, true},
		{"one that she makes up as her own", mai, `"record":{"status":"new","created_by":"mai"}`, nil},
		{"one whose maker is shown", lan, `"record_id":"` + others + `"`, true},
	} {
		code, got := f.try(c.tok, by, `"action":"approve",`+c.of+trying(strings.TrimSuffix(c.tok, ".person"), `,"$request.approval_request":null`))
		if code != 200 || got["effect"] != "deny" || got["row"] != "asks" || got["approvable"] != c.waits {
			t.Errorf("%s: %d %v, want it to wait: %v", c.name, code, got, c.waits)
		}
	}
}

// The eyes are the token's too: an assistant with the scope to evaluate and none for the list that the rule counts, or for the record, is told no more than anybody without.
func TestATrialIsAskedWithTheTokenOfTheCaller(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	bill := f.make(boo, "/payslips", `{"amount":50}`)
	const counts = `{"name":"all","value":{"count":{"resource":"payslip"}}}|{"key":"few","when":{"field":"$input.all","lt":9},"then":{"effect":"allow"}}`
	const base = "lan.agent#decisions:evaluate decisions:read decision_versions:create decision_versions:read"
	made := `"action":"approve","record":{"status":"new"}`
	for name, c := range map[string]struct {
		scopes, rows, body string
		status             int
	}{
		"no list":              {" payslips:read colleagues:read", counts, made, 422},
		"a list":               {" payslips:list", counts, made, 200},
		"no get of the record": {" payslips:list", `{"key":"all","then":{"effect":"allow"}}`, `"action":"approve","record_id":"` + bill + `"`, 404},
		"no get of Bob":        {" payslips:read", `{"key":"all","then":{"effect":"allow"}}`, `"action":"approve","record_id":"` + bill + `"` + trying(f.bob, ""), 404},
		"every one":            {" payslips:read colleagues:read", `{"key":"all","then":{"effect":"allow"}}`, `"action":"approve","record_id":"` + bill + `"` + trying(f.bob, ""), 200},
	} {
		if code, got := f.try(strings.NewReplacer("#", "~", " ", "~", ":", "/").Replace(base+c.scopes), c.rows, c.body); code != c.status {
			t.Errorf("%s: %d %v, want %d", name, code, got, c.status)
		}
	}
	if code, got := f.try("lan.agent~decisions/evaluate", counts, made); code != 403 {
		t.Errorf("a token that saves no version tries no table: %d %v", code, got)
	}
}

// A table that is not saved is for whoever may save it, and has the faults of its save, at the same places. One in force that the caller does not read answers for them as it
// did, and is tried by nobody.
func TestATableIsTriedByWhoeverMaySaveIt(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const cat = "cat.person"
	const ok = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
	if code, got := f.try(cat, ok, `"action":"get","record":{}`); code != 403 || got["code"] != "forbidden" {
		t.Errorf("who saves no version: %d %v", code, got)
	}
	if code, got := f.try(cat, "", `"action":"get","record":{}`); code != 403 {
		t.Errorf("a rule that the caller does not read, on a record made up: %d %v", code, got)
	}
	bad := `{"key":"all","when":{"field":"amout","lt":5},"then":{"effect":"allow"}}`
	code, got := f.try(lan, bad, `"action":"get","record":{}`)
	saved, b := f.do(lan, "POST", "/decision_versions", `{"decision_id":"`+f.rule+`","table":`+permTable(bad)+`}`)
	var save map[string]any
	_ = json.Unmarshal([]byte(b), &save)
	if code != saved || code != 422 || !reflect.DeepEqual(got, save) || !strings.Contains(b, `"/table/rows/0/when`) {
		t.Errorf("the faults of a table that is tried: %d %v\nand saved: %d %v", code, got, saved, save)
	}
	if _, b := f.do(lan, "GET", "/decision_versions?decision_id="+f.rule, ""); strings.Count(b, `"decision_id"`) != 1 {
		t.Errorf("a trial saved something: %s", b)
	}
	if code, got := f.try(lan, ok, `"action":"get","record":{}`); code != 200 || got["version_id"] != nil {
		t.Errorf("a table with no version: %d %v", code, got)
	}
}

// A table of values takes the inputs that have a type and computes the others, by the version in force, a saved one or one that is not saved: the last two for whoever could
// read what they count.
func TestATableOfValuesIsTriedToo(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	d := f.make(boo, "/decisions", `{"name":"prices"}`)
	table := func(of string) string {
		return `{"hit":"PRIORITY","inputs":[{"name":"n","type":"int"},{"name":"many","value":{"count":{"resource":"` + of + `"}}}],"outputs":[{"name":"level","values":["high","low"]}],"default":{"level":"low"},` +
			`"rows":[{"key":"boss","when":{"field":"$actor.owner","eq":true},"then":{"level":"high"}},{"key":"some","when":{"all":[{"field":"$input.n","gt":1},{"field":"$input.many","gte":1}]},"then":{"level":"high"}}]}`
	}
	f.make(boo, "/payslips", `{"amount":1}`)
	f.make(boo, "/controllers", `{"user_id":"`+f.bob+`"}`)
	version := f.make(boo, "/decision_versions", `{"decision_id":"`+d+`","table":`+table("controller")+`}`)
	if code, b := f.do(boo, "POST", "/decisions/"+d+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", `"1"`); code/100 != 2 {
		t.Fatalf("activate: %d %s", code, b)
	}
	for name, c := range map[string]struct {
		body   string
		status int
		says   string
	}{
		"in force, which is the application's to tell": {`{"inputs":{"n":2}}`, 200, `"row":"some"`},
		"the same, tried for somebody":                 {`{"inputs":{"n":2},"facts":{"$actor.id":"x","$actor.owner":true}}`, 422, `"list_not_shown"`},
		"a saved one":                                  {`{"version_id":"` + version + `","inputs":{"n":2}}`, 422, `"field":"/rows/1/when/all/1"`},
		"one that is not saved":                        {`{"table":` + table("payslip") + `,"inputs":{"n":2},"facts":{"$actor.id":"x","$actor.owner":false}}`, 200, `"level":"high"`},
		"its default":                                  {`{"table":` + table("payslip") + `,"inputs":{"n":1},"facts":{"$actor.id":"x","$actor.owner":false}}`, 200, `"level":"low"`},
		"an owner":                                     {`{"table":` + table("payslip") + `,"inputs":{"n":1},"facts":{"$actor.id":"x","$actor.owner":true}}`, 200, `"row":"boss"`},
		"a fact that is missing":                       {`{"table":` + table("payslip") + `,"inputs":{"n":1},"facts":{"$actor.id":"x"}}`, 400, `"/facts/$actor.owner"`},
		"an input that is computed":                    {`{"inputs":{"n":1,"many":4}}`, 400, "inputs/many"},
		"an input that is missing":                     {`{"inputs":{}}`, 400, `"/inputs/n"`},
	} {
		if code, b := f.do(lan, "POST", "/decisions/"+d+"/evaluate", c.body); code != c.status || !strings.Contains(b, c.says) {
			t.Errorf("%s: %d %s, want %d with %s", name, code, b, c.status, c.says)
		}
	}
}

// TripTicket has a step that takes any value beside one that ends in a value of its own: the first with that value is judged as the second, by what is stored.
type TripTicket struct{ Schema }

func (TripTicket) Fields() []Field {
	return []Field{Int("price"), Enum("state").Values("open", "held", "closed").Default("open")}
}

func (TripTicket) Actions() []Action {
	return []Action{Act("move").Sets("state"), Act("close").Sets("state", "closed").From("open")}
}

// A step is tried as every step that it may be judged as: the rows of the other one read a price that the caller may not see, so she is told so, and not what the price is;
// and where she may not see the state either, not whether it is the other one.
// Law: Trial.trial_tells_only_seen
func TestATrialForeseesTheStepThatItIsJudgedAs(t *testing.T) {
	t.Parallel()
	opts := []Option{WithAuth(authRes, apVerify, "https://idp.example.com"), seedOf(firstTableOf("trip_ticket", `{"key":"owners","when":{"field":"$actor.owner","eq":true},"then":{"effect":"allow"}}`,
		`{"key":"mai","when":{"all":[{"field":"$actor.id","eq":"mai"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["state"]}}`,
		`{"key":"lan","when":{"all":[{"field":"$actor.id","eq":"lan"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["price"]}}`))}
	a, err := newEnv(envOf("Z0_OWNER", "n-alice"), []Interface{TripTicket{}}, append([]Option{pgStore(t, []Interface{TripTicket{}}, opts...)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	f := &apFix{t, a}
	const readers = `[{"key":"all","when":{"field":"$request.action","in":["get","list","create","activate"%s]},"then":{"effect":"allow"}}]`
	activate(t, a, boo, decisionVersion{}, strings.Replace(fmt.Sprintf(readers, ""), `,"activate"`, "", 1))
	activate(t, a, boo, decision{}, fmt.Sprintf(readers, `,"evaluate"`))
	var ds struct{ Items []struct{ ID string } }
	if _, b := f.do(boo, "GET", "/decisions?resource=trip_ticket", ""); json.Unmarshal([]byte(b), &ds) != nil || len(ds.Items) != 1 {
		t.Fatalf("the rule of the tickets: %s", b)
	}
	const rows = `{"key":"moves","when":{"field":"$request.action","in":["move","patch"]},"then":{"effect":"allow"}},` +
		`{"key":"cheap","when":{"all":[{"field":"$request.action","eq":"close"},{"field":"price","lte":100}]},"then":{"effect":"allow"}}`
	try := func(tok, id, body string) string {
		t.Helper()
		code, b := f.do(tok, "POST", "/decisions/"+ds.Items[0].ID+"/evaluate", `{"record_id":"`+id+`",`+body+`,"table":`+permTable(rows)+`}`)
		return fmt.Sprint(code, b)
	}
	make1 := func(price int, state string) string {
		return f.make(boo, "/trip_tickets", fmt.Sprintf(`{"price":%d,"state":%q}`, price, state))
	}
	cheap, dear, held := make1(50, "open"), make1(5000, "open"), make1(50, "held")
	for name, c := range map[string]struct {
		tok, body, field string
		worlds           []string
	}{
		"the price, by the step that takes any value": {mai, `"action":"move","new":{"state":"closed"}`, "/rows/1/when/all/1", []string{cheap, dear, held}},
		"the price, by a patch":                       {mai, `"action":"patch","new":{"state":"closed"}`, "/rows/1/when/all/1", []string{cheap, dear, held}},
		"the state":                                   {lan, `"action":"move","new":{"state":"closed"}`, "/new/state", []string{cheap, held}},
	} {
		first := try(c.tok, c.worlds[0], c.body)
		if !strings.HasPrefix(first, "422") || !strings.Contains(first, `"field":"`+c.field+`"`) {
			t.Errorf("%s: %s, want a 422 of %s", name, first, c.field)
		}
		for _, id := range c.worlds[1:] {
			if got := try(c.tok, id, c.body); got != first {
				t.Errorf("%s hangs on what is stored:\n%s\n%s", name, first, got)
			}
		}
	}
	if got := try(mai, cheap, `"action":"move","new":{"state":"held"}`); !strings.HasPrefix(got, "200") || !strings.Contains(got, `"row":"moves"`) {
		t.Errorf("to another value it is no other step: %s", got)
	}
}

// Whoever may ask a rule and not read it is told of their own request what it would meet, and by no refusal what the rule reads: neither a name, nor a place, nor which of
// the reasons it is.
func TestARuleThatIsNotReadIsNotTold(t *testing.T) {
	t.Parallel()
	f := newTry(t)
	const cat = "cat.person"
	bill := f.make(boo, "/payslips", `{"amount":70,"code":"open"}`)
	action := func(name string) string { return `{"field":"$request.action","eq":"` + name + `"}` }
	activateTable(t, f.a, boo, Payslip{}, map[string]any{"hit": "PRIORITY", "outputs": json.RawMessage(`[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}]`), "default": map[string]any{"effect": "deny"},
		"inputs": json.RawMessage(`[{"name":"secretly","value":{"count":{"resource":"controller"}}}]`),
		"rows": json.RawMessage(`[{"key":"owners","when":{"all":[{"field":"$actor.id","eq":"n-alice"}]},"then":{"effect":"allow"}},{"key":"see","when":{"all":[{"field":"$actor.id","eq":"cat"},` + action("get") + `]},"then":{"effect":"allow","fields":["status","memo"]}},` +
			`{"key":"wrote","when":{"all":[` + action("approve") + `,{"field":"$request.writers","has":"cat"}]},"then":{"effect":"allow"}},` +
			`{"key":"rich","when":{"all":[` + action("patch") + `,{"field":"amount","gt":60}]},"then":{"effect":"allow"}},` +
			`{"key":"many","when":{"all":[` + action("delete") + `,{"field":"$input.secretly","gt":3}]},"then":{"effect":"allow"}}]`)})
	inside := regexp.MustCompile(`\$|amount|secretly|controller|writers|wrote|rich|many|/rows|near|not_shown|field|condition|list`)
	var first string
	for _, c := range []struct{ name, body string }{
		{"who wrote it", `{"record_id":"` + bill + `","action":"approve","new":{}}`},
		{"a field that is hidden", `{"record_id":"` + bill + `","action":"patch","new":{"memo":"x"}}`},
		{"a list", `{"record_id":"` + bill + `","action":"delete"}`},
		{"a field that is hidden and sent", `{"record_id":"` + bill + `","action":"patch","new":{"amount":70}}`},
	} {
		code, b := f.do(cat, "POST", "/decisions/"+f.rule+"/evaluate", c.body)
		if code != 422 || !strings.Contains(b, `"undetermined"`) || inside.MatchString(b) {
			t.Errorf("%s: %d %s", c.name, code, b)
		}
		if first == "" {
			first = b
		}
		if b != first {
			t.Errorf("%s is told from the first: %s, and %s", c.name, b, first)
		}
	}
	own := `"record_id":"` + bill + `","action":"get"`
	if code, b := f.do(cat, "POST", "/decisions/"+f.rule+"/evaluate", "{"+own+"}"); code != 200 || !strings.Contains(b, `"effect":"allow"`) || strings.Contains(b, "near") {
		t.Errorf("a request that is told: %d %s", code, b)
	}
	version := f.get(boo, "/decisions/"+f.rule)["active_version_id"].(string)
	refused := map[string]bool{}
	for name, body := range map[string]string{
		"the version by its id": `{"version_id":"` + version + `",` + own + `}`,
		"facts":                 `{` + own + trying(f.bob, "") + `}`,
		"facts that are none":   `{` + own + `,"facts":{"nope":1}}`,
		"a record made up":      `{"action":"approve","new":{},"record":{}}`,
		"a table":               `{` + own + `,"table":` + permTable(`{"key":"x","then":{"effect":"allow"}}`) + `}`,
		"a table with a fault":  `{` + own + `,"table":{}}`,
	} {
		code, b := f.do(cat, "POST", "/decisions/"+f.rule+"/evaluate", body)
		if code != 403 && (name != "the version by its id" || code != 404) || inside.MatchString(b) {
			t.Errorf("%s: %d %s", name, code, b)
		}
		refused[b] = true
	}
	if len(refused) > 3 { // no such version, a version that is not read, a table that is not saved
		t.Errorf("the refusals differ by the body: %v", refused)
	}
}
