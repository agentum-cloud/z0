// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- hook ----

var hookCalls atomic.Int64

// A Hooked has no rule; its hook fills the tag of a create and refuses the title "refuse".
type Hooked struct{ Schema }

func (Hooked) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("tag").MaxLen(50).Optional()}
}
func (Hooked) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		hookCalls.Add(1)
		if rec["title"] == "refuse" {
			return errors.New("the title is refused")
		}
		if req.Op == OpCreate {
			rec["tag"] = "hooked"
		}
		return nil
	}
}

// A Job is its owner's; its hook sets the owner of a create from the actor, and makes the record invalid when the title is "bad".
type Job struct{ Schema }

func (Job) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("owner").MaxLen(20).Optional().Filter(), Int("n").Optional()}
}
func (Job) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		hookCalls.Add(1)
		if rec["title"] == "bad" {
			rec["n"] = "not a number"
		}
		if req.Op == OpCreate {
			rec["owner"] = req.Actor
		}
		return nil
	}
}

// The hook runs in /batch and in the MCP run tool, as it does on the resource path: they call the same engine.
func TestAHookRunsInBatchAndMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Hooked{}}, allowAllSeed([]Interface{Hooked{}})...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	do := func(path, body string) (int, string) {
		req, _ := http.NewRequest("POST", ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if c, b := do("/batch", `{"operations":[{"resource":"hookeds","op":"create","body":{"title":"t"}}]}`); c != 200 || !strings.Contains(b, `"tag":"hooked"`) {
		t.Errorf("batch create: %d %s, want the tag of the hook", c, b)
	}
	if c, b := do("/batch", `{"operations":[{"resource":"hookeds","op":"create","body":{"title":"refuse"}}]}`); c != 422 || !strings.Contains(b, `"hook_refused"`) || !strings.Contains(b, "the title is refused") {
		t.Errorf("batch refusal: %d %s, want 422 hook_refused", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	href := hrefOf(t, cs, "/hookeds")
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"title": "m"}}); isErr || !strings.Contains(text, `"tag":"hooked"`) {
		t.Errorf("mcp create: %v %s, want the tag of the hook", isErr, text)
	}
	if text, _ := tool(t, cs, "run", map[string]any{"href": href, "control": "create", "input": map[string]any{"title": "refuse"}}); !strings.Contains(text, `"status":422`) || !strings.Contains(text, "hook_refused") {
		t.Errorf("mcp refusal: %s, want 422 hook_refused", text)
	}
}

// An idempotent replay runs neither the hook nor the rule; a Check that fails on the record the hook left is a 400 where the actor
// can get the record and a 404 where not.
//
//testhygiene:serial hookCalls counts the hook of every Job in the package: a parallel test that writes a Job would count here
func TestAHookHasOneRunAndItsCheckIsHidden(t *testing.T) {
	a, err := pgNew(t, []Interface{Job{}}, allowAllSeed([]Interface{Job{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	before := hookCalls.Load()
	c, b := asUser(a, "alice", "POST", "/jobs", `{"title":"t"}`, "Idempotency-Key", "k1")
	if c != 201 || !strings.Contains(b, `"owner":"alice"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	if c2, b2 := asUser(a, "alice", "POST", "/jobs", `{"title":"t"}`, "Idempotency-Key", "k1"); c2 != 201 || b2 != b || hookCalls.Load() != before+1 {
		t.Errorf("replay: %d, %d calls of the hook, want the first answer and 1 call", c2, hookCalls.Load()-before)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "alice", "PATCH", "/jobs/"+id, `{"title":"bad"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, "invalid_record") {
		t.Errorf("the hook leaves an invalid record on a visible one: %d %s, want 400 invalid_record", c, b)
	}
	if c, b := asUser(a, "bob", "PATCH", "/jobs/"+id, `{"title":"bad"}`, "If-Match", `"1"`); c != 404 || strings.Contains(b, "invalid") {
		t.Errorf("the hook leaves an invalid record on an invisible one: %d %s, want 404", c, b)
	}
}

type wrongHook struct{ Schema }

func (wrongHook) Fields() []Field { return []Field{String("a").MaxLen(5)} }
func (wrongHook) Hook() func()    { return nil }

type nilHook struct{ Schema }

func (nilHook) Fields() []Field { return []Field{String("a").MaxLen(5)} }
func (nilHook) Hook() Hook      { return nil }

func TestAHookDeclarationFaults(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		s    Interface
		want string
	}{
		{wrongHook{}, `resource "wrong_hook": Hook is func(*z0.wrongHook) func() (receiver first), want func (wrongHook) Hook() z0.Hook`},
		{nilHook{}, `resource "nil_hook": Hook() returned no hook`},
	} {
		if _, err := pgNew(t, []Interface{c.s}, allowAllSeed([]Interface{c.s})...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%T: %v, want %q", c.s, err, c.want)
		}
	}
}

func TestTheOpenAPIOfAHookedResourceHasItsRefusal(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Hooked{}}, allowAllSeed([]Interface{Hooked{}})...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	req := httptest.NewRequest("GET", "/openapi.json", nil)
	req.Host = "localhost"
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	if got := strings.Count(w.Body.String(), "the hook of the resource refused the record"); got < 3 { // create, update and patch
		t.Errorf("%d responses of a hook in the OpenAPI document, want 3 or more", got)
	}
}

// ---- hook_as_rule ----

// Vestibule's hook refuses a titled "no" with ErrAsRule before it would read anything; its rows (vestibuleRows) refuse cal, and show a
// create only to a scope of the owner.
type Vestibule struct{ Schema }

// vestibuleRows: cal is refused (the row "no-cal"); an actor does anything to the records that name them as owner.
const vestibuleRows = `[{"key":"no-cal","when":{"field":"$actor.id","eq":"cal"},"then":{"effect":"deny"}},` + `{"key":"own","when":{"field":"owner","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`

func (Vestibule) Fields() []Field { return []Field{String("title"), String("owner")} }
func (Vestibule) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["title"] == "no" {
			return fmt.Errorf("no: %w", ErrAsRule)
		}
		return nil
	}
}

// An update or a patch Hook that returns ErrAsRule gets the answer of the rule, as a create's does: the same refusal as the rule's for a caller it
// refuses (and the 404 of a record it hides), and a plain 403 where the rule would allow; nothing is stored.
func TestAHookRefusesAnUpdateAsTheRule(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Vestibule{}}, allowAllSeed([]Interface{Vestibule{}})...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	do := func(method, path, actor, body string) (int, string) {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if method == "PATCH" {
			r.Header.Set("Content-Type", "application/merge-patch+json")
		}
		if method == "PATCH" || method == "PUT" {
			r.Header.Set("If-Match", `"1"`)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w.Code, w.Body.String()
	}
	made := func(actor, owner string) string {
		code, body := do("POST", "/vestibules", actor, `{"title":"yes","owner":"`+owner+`"}`)
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
			t.Fatalf("%s makes a vestibule: %d %s", actor, code, body)
		}
		return rec.ID
	}
	mine, theirs := made("ann", "ann"), made("bob", "bob")
	// a patch names what changes, an update (PUT) the whole record: both are refused as the rule does
	write := func(method, id, actor, title, owner string) (int, string) {
		if method == "PUT" {
			return do(method, "/vestibules/"+id, actor, `{"title":"`+title+`","owner":"`+owner+`"}`)
		}
		return do(method, "/vestibules/"+id, actor, `{"title":"`+title+`"}`)
	}
	for _, method := range []string{"PATCH", "PUT"} {
		for _, c := range []struct{ name, actor, id, owner string }{{"the rule refuses", "cal", mine, "ann"}, {"outside the scope", "ann", theirs, "bob"}} {
			code, body := write(method, c.id, c.actor, "yes", c.owner)
			got, text := write(method, c.id, c.actor, "no", c.owner)
			if got != code || code < 400 || got == 422 || strings.Contains(text, "hook_refused") || strings.Contains(text, "no-cal") != strings.Contains(body, "no-cal") {
				t.Errorf("%s %s: %d %s, want the answer %d %s", method, c.name, got, text, code, body)
			}
		}
		if code, body := write(method, mine, "ann", "no", "ann"); code != 403 || !strings.Contains(body, `"forbidden"`) {
			t.Errorf("%s: the rule would allow and the hook forbids: %d %s", method, code, body)
		}
	}
	if code, body := do("GET", "/vestibules/"+mine, "ann", ""); code != 200 || !strings.Contains(body, `"yes"`) {
		t.Errorf("a refused write was stored: %d %s", code, body)
	}
}

// Foyer is a Vestibule with a field no write changes.
type Foyer struct{ Schema }

func (Foyer) Fields() []Field {
	return []Field{String("title"), String("owner"), String("code").MaxLen(8).Optional().Immutable()}
}
func (Foyer) Hook() Hook { return Vestibule{}.Hook() }

// A Hook that refuses an update as the rule does is answered by the rule on the record as the hook got it: the check of an Immutable field,
// which would answer 400 for the same write, is not asked first (it would tell a caller the rule refuses what the record holds). A write the
// hook lets through is still refused for the field.
func TestAHookRefusesAsTheRuleBeforeTheImmutableCheck(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Foyer{}}, allowAllSeed([]Interface{Foyer{}})...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	do := func(method, path, actor, body string) (int, string) {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if method == "PATCH" {
			r.Header.Set("Content-Type", "application/merge-patch+json")
		}
		if method == "PATCH" || method == "PUT" {
			r.Header.Set("If-Match", `"1"`)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w.Code, w.Body.String()
	}
	code, body := do("POST", "/foyers", "ann", `{"title":"yes","owner":"ann","code":"first"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(body), &rec); code != 201 || err != nil {
		t.Fatalf("ann makes a foyer: %d %s", code, body)
	}
	for method, bodies := range map[string][2]string{
		"PATCH": {`{"title":"yes","code":"second"}`, `{"title":"no","code":"second"}`},
		"PUT":   {`{"title":"yes","owner":"ann","code":"second"}`, `{"title":"no","owner":"ann","code":"second"}`},
	} {
		if code, body := do(method, "/foyers/"+rec.ID, "ann", bodies[0]); code != 400 || !strings.Contains(body, `"immutable"`) {
			t.Errorf("%s: a write the hook lets through changes an immutable field: %d %s, want the 400 of the field", method, code, body)
		}
		if code, body := do(method, "/foyers/"+rec.ID, "ann", bodies[1]); code != 403 || !strings.Contains(body, `"forbidden"`) || strings.Contains(body, "immutable") {
			t.Errorf("%s: the hook refuses as the rule: %d %s, want the 403 of the rule and nothing of the field", method, code, body)
		}
	}
	if code, body := do("GET", "/foyers/"+rec.ID, "ann", ""); code != 200 || !strings.Contains(body, `"first"`) {
		t.Errorf("a refused write was stored: %d %s", code, body)
	}
}

// A create Hook that returns ErrAsRule gets the answer of the rule, and is refused even where the rule would allow.
func TestAHookRefusesAsTheRule(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Vestibule{}}, allowAllSeed([]Interface{Vestibule{}})...)
	if err != nil {
		t.Fatal(err)
	}
	after(t, a.Close)
	post := func(actor, body string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "http://localhost/vestibules", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w.Code, w.Body.String()
	}
	for _, c := range []struct{ name, actor, owner string }{{"the rule refuses", "cal", "cal"}, {"outside the scope", "ann", "bob"}} {
		code, body := post(c.actor, `{"title":"yes","owner":"`+c.owner+`"}`)
		got, text := post(c.actor, `{"title":"no","owner":"`+c.owner+`"}`)
		if got != 403 || code != 403 || strings.Contains(text, "hook_refused") || strings.Contains(text, "no-cal") != strings.Contains(body, "no-cal") {
			t.Errorf("%s: %d %s, want the answer %d %s", c.name, got, text, code, body)
		}
	}
	if code, body := post("ann", `{"title":"no","owner":"ann"}`); code != 403 || !strings.Contains(body, `"forbidden"`) {
		t.Errorf("the rule would allow and the hook forbids: %d %s", code, body)
	}
}

// ---- hook_delete ----

// A Pinned note cannot be deleted or restored while it is pinned: its hook says so on a delete and a restore.
type Pinned struct{ Schema }

func (Pinned) Fields() []Field {
	return []Field{String("title").MaxLen(20), Bool("pinned").Default(false)}
}
func (Pinned) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if (req.Op == OpDelete || req.Op == OpRestore) && rec["pinned"] == true {
			return errors.New("a pinned note cannot be " + string(req.Op) + "d")
		}
		return nil
	}
}

// The hook of a delete refuses in REST, in /batch and in the MCP run tool, with its text, and the record stays.
func TestAHookRefusesADeleteInRESTBatchAndMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Pinned{}}, allowAllSeed([]Interface{Pinned{}})...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	c, b := asUser(a, "", "POST", "/pinneds", `{"title":"t","pinned":true}`)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	id := idOf(t, b)
	const text = "a pinned note cannot be deleted"
	if c, _, b := saleCall(t, "DELETE", ts.URL+"/pinneds/"+id, `"1"`, ""); c != 422 || !strings.Contains(b, text) {
		t.Errorf("delete: %d %s, want 422 with the text", c, b)
	}
	if c, b := asUser(a, "", "POST", "/batch", `{"operations":[{"resource":"pinneds","op":"delete","id":"`+id+`","if_match":1}]}`); c != 422 || !strings.Contains(b, text) {
		t.Errorf("batch: %d %s, want 422 with the text", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	if out, _ := tool(t, cs, "run", map[string]any{"href": "/pinneds/" + id, "control": "delete", "version": 1}); !strings.Contains(out, `"status":422`) || !strings.Contains(out, text) {
		t.Errorf("mcp delete: %s, want 422 with the text", out)
	}
	// the probe runs no Hook: the document still offers the delete the hook refuses (docs/policy-reference.md: the offer is no promise)
	req, _ := http.NewRequest("GET", ts.URL+"/pinneds/"+id, nil)
	req.Header.Set("Accept", "application/vnd.z0+json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if !strings.Contains(string(doc), `"delete"`) {
		t.Errorf("the document of a record whose delete the hook refuses: %s, want the delete control offered", doc)
	}
	if c, b := asUser(a, "", "GET", "/pinneds/"+id, ""); c != 200 {
		t.Errorf("the record after the refusals: %d %s, want it live", c, b)
	}
}

// ---- hook_reader ----

// A Cart is submitted once it has a line: its hook reads the lines through ReaderFrom.
type Cart struct{ Schema }

func (Cart) Fields() []Field { return []Field{String("state").MaxLen(20).Default("open")} }
func (Cart) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpDelete && (rec["state"] != "submitted" || req.Op == OpCreate) {
			return nil
		}
		lines, err := ReaderFrom(ctx).List("cart_line", 1, Eq("cart_id", rec["id"]))
		if err != nil {
			return err
		}
		if len(lines) == 0 && req.Op != OpDelete {
			return errors.New("a cart with no lines cannot be submitted")
		}
		return nil
	}
}

type CartLine struct{ Schema }

func (CartLine) Fields() []Field { return []Field{String("sku").MaxLen(20)} }
func (CartLine) Edges() []Edge   { return []Edge{To("cart", Cart{})} }

// cartServer serves Cart and CartLine on PostgreSQL.
func cartServer(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	rs, err := resources([]Interface{Cart{}, CartLine{}})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), fromDDL(t, ddl))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	store, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(rs, store, newConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	after(t, ts.Close)
	return ts.URL, pool
}

// A hook reads: a cart with no lines is refused (422 with the author's text) and one with a line is not, and a /batch item reads what
// the item before it wrote, in the same transaction.
func TestAHookReadsInTheTransactionOfTheWrite(t *testing.T) {
	t.Parallel()
	url, _ := cartServer(t)
	_, tag, b := saleCall(t, "POST", url+"/carts", "", `{}`)
	id := idOf(t, b)
	if c, _, b := saleCall(t, "PATCH", url+"/carts/"+id, tag, `{"state":"submitted"}`); c != 422 || !strings.Contains(b, "hook_refused") || !strings.Contains(b, "a cart with no lines cannot be submitted") {
		t.Fatalf("submit with no line: %d %s, want 422 hook_refused with the text", c, b)
	}
	batch := `{"operations":[{"resource":"cart_lines","op":"create","body":{"sku":"A","cart_id":"` + id + `"}},` +
		`{"resource":"carts","op":"patch","id":"` + id + `","if_match":1,"body":{"state":"submitted"}}]}`
	if c, _, b := saleCall(t, "POST", url+"/batch", "", batch); c != 200 || !strings.Contains(b, `"submitted"`) {
		t.Errorf("batch of a line then the submit: %d %s, want 200: the item sees the line the one before wrote", c, b)
	}
}

type Spy struct{ Schema }

var (
	spied      Reader
	spiedCtx   context.Context
	spiedNow   time.Time
	spiedClock error
)

func (Spy) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (Spy) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		spied, spiedCtx = ReaderFrom(ctx), ctx
		spiedNow, spiedClock = NowFrom(ctx)
		_, err := spied.Count("spy")
		return err
	}
}

// A Reader a hook keeps answers an error after the hook has returned, and the Reader of a context that is no hook's answers one. The
// database's clock (NowFrom) is the same: the transaction's inside the call, an error after it and outside a hook.
func TestTheReaderOfAHookIsValidOnlyInsideTheCall(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Spy{}}, allowAllSeed([]Interface{Spy{}})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if c, b := asUser(a, "", "POST", "/spies", `{"name":"x"}`); c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	if _, _, err := spied.Get("spy", "x"); err == nil {
		t.Error("a kept Reader answered after the hook returned")
	}
	if _, err := spied.List("spy", 1); err == nil {
		t.Error("a kept Reader listed after the hook returned")
	}
	for _, r := range []Reader{spied, ReaderFrom(context.Background())} {
		if _, err := r.Count("spy"); err == nil {
			t.Error("count outside a hook")
		}
		if _, err := r.Sum("spy", "version"); err == nil {
			t.Error("sum outside a hook")
		}
	}
	if _, err := ReaderFrom(context.Background()).List("spy", 1); err == nil {
		t.Error("the Reader of a plain context answered")
	}
	if spiedClock != nil || spiedNow.IsZero() || time.Since(spiedNow).Abs() > time.Minute {
		t.Errorf("NowFrom inside the hook = %v %v, want the transaction's clock", spiedNow, spiedClock)
	}
	if _, err := NowFrom(spiedCtx); err == nil {
		t.Error("NowFrom of a kept context answered after the hook returned")
	}
	if _, err := NowFrom(context.Background()); err == nil {
		t.Error("NowFrom of a plain context answered")
	}
}

type logSink struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logSink) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logSink) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// On PostgreSQL, an error of the Reader of a hook (here the table of the lines is gone: 42P01, which aborts the transaction) is answered
// as the database's, a 500 whose logged cause is the error itself and not "current transaction is aborted", for a create, an update, a
// patch and a delete: the engine does not read the aborted transaction to decide what to answer.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestADatabaseErrorOfTheHookReaderKeepsItsCauseOnPostgreSQL(t *testing.T) {
	pgtest.Own(t) // the test drops a table
	url, pool := cartServer(t)
	_, tag, b := saleCall(t, "POST", url+"/carts", "", `{}`)
	id := idOf(t, b)
	if _, err := pool.Exec(t.Context(), `DROP TABLE cart_lines`); err != nil {
		t.Fatal(err)
	}
	logs := &logSink{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	for name, c := range map[string]struct{ method, path, body string }{
		"patch":  {"PATCH", "/carts/" + id, `{"state":"submitted"}`},
		"put":    {"PUT", "/carts/" + id, `{"state":"submitted"}`},
		"delete": {"DELETE", "/carts/" + id, ""},
	} {
		if code, _, body := saleCall(t, c.method, url+c.path, tag, c.body); code != 500 {
			t.Errorf("%s: %d %s, want 500", name, code, body)
		}
	}
	if out := logs.String(); !strings.Contains(out, "does not exist") || strings.Contains(out, "aborted") {
		t.Errorf("the log: %s, want the cause (the missing table) and no 25P02", out)
	}
}

// ---- hook_scope ----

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
func (Coffer) Actions() []Action { return []Action{Act("close").Sets("status", "closed").From("open")} }
func (Coffer) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		op := string(req.Op)
		if req.Action != "" {
			op = req.Action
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
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAHookThatAsksForScopesRefusesAsARuleDoes(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
	t.Parallel()
	f := newAuth(t, scopeVerifier, []Interface{Strongroom{}})
	ts := httptest.NewServer(f.app)
	after(t, ts.Close)
	cs, err := mcpWithToken(ts, "reader")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	got := refusedRun(t, cs, map[string]any{"href": hrefOf(t, cs, "/strongrooms"), "control": "create", "input": map[string]any{"text": "no"}})
	if got.Status != 403 || got.Document["code"] != "insufficient_scope" || got.Document["scope"] != "strongrooms:write" {
		t.Errorf("the refusal: %v", got)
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
	t.Parallel()
	url := writerServer(t, Relay{}, RelayLeg{})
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
	t.Parallel()
	url := writerServer(t, Swallow{})
	c, _, b := saleCall(t, "POST", url+"/swallows", "", `{"text":"x"}`)
	if code, scope := problemOf(b); c != 422 || code != "hook_refused" || scope != "" {
		t.Errorf("%d %s, want the 422 hook_refused of the Writer's fault", c, b)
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
	t.Parallel()
	rs, err := resources([]Interface{Gate{}, GateLog{}})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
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
	after(t, ts.Close)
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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

// ---- hook_scope_hidden ----

func headersWithoutTheClock(h http.Header) string {
	c := h.Clone()
	c.Del("Date")
	c.Del("X-Request-Id")
	b, _ := json.Marshal(c)
	return string(b)
}

// Disclosure: the full answer (status, headers but Date, body with the id masked) of a hook scope refusal on a record the actor
// cannot get equals the one of an absent id, for put, patch, a move, delete, restore.
func TestAHiddenHookScopeRefusalIsTheAnswerOfAnAbsentIdByteForByte(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Coffer{}})
		const alice, bob = "n-alice|", "n-bob|"
		mk1 := func(tok, owner, mode string) string {
			_, _, b := f.call(tok, "POST", "/coffers", `{"owner":"`+owner+`","mode":"`+mode+`"}`)
			return idOf(t, b)
		}
		ops := map[string]func(tok, id string) (int, http.Header, string){
			"update": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "PUT", "/coffers/"+id, `{"owner":"n-alice","mode":"update:scope"}`, "If-Match", `"1"`)
			},
			"patch": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "PATCH", "/coffers/"+id, `{"note":"x"}`, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
			},
			"close": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "POST", "/coffers/"+id+"/close", "", "If-Match", `"1"`)
			},
			"delete": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "DELETE", "/coffers/"+id, "", "If-Match", `"1"`)
			},
			"restore": func(tok, id string) (int, http.Header, string) {
				return f.call(tok, "POST", "/coffers/"+id+"/restore", "", "If-Match", `"2"`)
			},
		}
		for op, do := range ops {
			theirs := mk1(bob, "n-bob", op+":scope")
			mine := mk1(alice, "n-alice", op+":scope")
			if op == "restore" {
				f.call(bob, "DELETE", "/coffers/"+theirs, "", "If-Match", `"1"`)
				f.call(alice, "DELETE", "/coffers/"+mine, "", "If-Match", `"1"`)
			}
			c1, h1, b1 := do(alice, theirs)
			c0, h0, b0 := do(alice, uuid0)
			b1 = strings.ReplaceAll(b1, theirs, "X")
			b0 = strings.ReplaceAll(b0, uuid0, "X")
			if c1 != c0 || b1 != b0 || headersWithoutTheClock(h1) != headersWithoutTheClock(h0) {
				t.Errorf("%s hidden: %d %s %s\nabsent: %d %s %s", op, c1, headersWithoutTheClock(h1), b1, c0, headersWithoutTheClock(h0), b0)
			}
			c, h, b := do(alice, mine)
			wantScope(t, op+" visible", c, h, b, "coffers:update")
			t.Logf("%s: hidden=%d visible=%d %s", op, c1, c, h.Get("WWW-Authenticate"))
		}
	})
}

// Without WithAuth: the body has the scope member and no header.
func TestAHookScopeRefusalWithoutWithAuthHasNoChallengeHeader(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Coffer{}})
		req, _ := http.NewRequest("POST", ts.URL+"/coffers", strings.NewReader(`{"owner":"x","mode":"create:scope"}`))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var p map[string]any
		_ = json.NewDecoder(res.Body).Decode(&p)
		_ = res.Body.Close()
		if res.StatusCode != 403 || p["code"] != "insufficient_scope" || p["scope"] != "coffers:update" || res.Header.Get("WWW-Authenticate") != "" {
			t.Errorf("no auth: %d %v %v", res.StatusCode, p, res.Header)
		}
	})
}

// A batch: the errors item of a create refused for scopes.
func TestAHookScopeRefusalOfABatchCreateNamesItsItem(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Coffer{}})
		c, h, b := f.call("n-alice|", "POST", "/batch", `{"operations":[{"resource":"coffers","op":"create","body":{"owner":"n-alice"}},{"resource":"coffers","op":"create","body":{"owner":"n-alice","mode":"create:scope"}}]}`)
		wantScope(t, "batch create", c, h, b, "coffers:update")
		if !strings.Contains(b, `"index":1`) || !strings.Contains(b, `"status":403`) {
			t.Errorf("batch item: %s", b)
		}
		t.Logf("%d %s %s", c, h.Get("WWW-Authenticate"), b)
	})
}

// A closed resource (another has a policy, this one none): its hook's scope refusal on a create.
type Ajar struct{ Schema }

func (Ajar) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Ajar) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["text"] == "no" {
			return InsufficientScope("opens:x")
		}
		return nil
	}
}
func TestTheHookOfAClosedResourceAsksForScopesOnACreate(t *testing.T) {
	t.Parallel()
	f := newScoped(t, postgresApp, []Interface{Coffer{}, Ajar{}})
	c, h, b := f.call("n-alice|", "POST", "/ajars", `{"text":"no"}`)
	wantScope(t, "closed create, hook asks", c, h, b, "opens:x")
	// the hook passes: the closed resource's own refusal stands, a plain 403 that asks for no scope
	c, _, b = f.call("n-alice|", "POST", "/ajars", `{"text":"yes"}`)
	if code, scope := problemOf(b); c != 403 || code != "forbidden" || scope != "" {
		t.Errorf("closed create, hook ok: %d %s, want the plain 403 forbidden", c, b)
	}
}

// The retry: a hook whose Reader met a real 40001 and that asks for scopes anyway; the write is run again (second attempt allowed).
var (
	r18Attempts  atomic.Int32
	r18Wait      = make(chan struct{})
	r18Ready     = make(chan struct{})
	r18ReaderErr atomic.Value
)

type Turnstile struct{ Schema }

func (Turnstile) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Turnstile) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		rd := ReaderFrom(ctx)
		if rec["text"] != "t1" {
			_, err := rd.List("turn_log", 100)
			return err
		}
		n := r18Attempts.Add(1)
		if n > 1 {
			return nil // the second attempt passes
		}
		if _, err := rd.List("turn_log", 100); err != nil {
			return err
		}
		close(r18Ready)
		<-r18Wait
		if _, err := rd.List("turn_log", 100); err != nil {
			r18ReaderErr.Store(err.Error())
		}
		return InsufficientScope("gates:first")
	}
}

type TurnLog struct{ Schema }

func (TurnLog) Fields() []Field { return []Field{String("text").MaxLen(20)} }

func TestAHookScopeRefusalAfterARealSerializationFailureIsRetried(t *testing.T) {
	t.Parallel()
	// the Turnstile hook reads package globals; this is their only test, so each run makes them new (a second run closed the closed channels)
	r18Attempts.Store(0)
	r18Wait, r18Ready = make(chan struct{}), make(chan struct{})
	r18ReaderErr.Store("")
	url := writerServer(t, Turnstile{}, TurnLog{})
	batch := func(tag string) (int, string) {
		c, _, b := saleCall(t, "POST", url+"/batch", "", fmt.Sprintf(`{"operations":[{"resource":"turn_logs","op":"create","body":{"text":"%s"}},{"resource":"turnstiles","op":"create","body":{"text":"%s"}}]}`, tag, tag))
		return c, b
	}
	var wg sync.WaitGroup
	var c1 int
	var b1 string
	wg.Go(func() { c1, b1 = batch("t1") })
	select {
	case <-r18Ready:
	case <-time.After(pgtest.Patience):
		t.Fatal("t1 never reached its hook")
	}
	c2, b2 := batch("t2")
	close(r18Wait)
	wg.Wait()
	t.Logf("t2: %d %s", c2, b2)
	t.Logf("t1: %d %s; attempts %d; reader error %v", c1, b1, r18Attempts.Load(), r18ReaderErr.Load())
	if v, _ := r18ReaderErr.Load().(string); v == "" {
		t.Skip("no 40001 met by the reader")
	}
	if c1 != 200 || r18Attempts.Load() != 2 {
		t.Errorf("the refusal beat the 40001: %d %s", c1, b1)
	}
}

// An app with a Hook and no policy: the 403 the hook answers, against what /openapi.json declares.

// ---- hook_scope_openapi ----

// A Pail has a hook that asks for scopes and no policy, and no other resource has one: the API answers the 403 insufficient_scope, so
// /openapi.json declares the 403 of its writes and the two codes of a refusal.
type Pail struct{ Schema }

func (Pail) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (Pail) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		if rec["text"] == "no" {
			return InsufficientScope("opens:x")
		}
		return nil
	}
}

func TestTheOpenAPIOfAHookAppWithNoPolicyDeclaresTheScopeRefusal(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Pail{}}, withOpenRules()) // the subject is an app with no rule anywhere
	if c, _, b := saleCall(t, "POST", ts.URL+"/pails", "", `{"text":"no"}`); c != 403 || !strings.Contains(b, `"insufficient_scope"`) {
		t.Fatalf("create: %d %s, want the 403 insufficient_scope", c, b)
	}
	res, err := http.Get(ts.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var doc struct {
		Paths      map[string]map[string]any
		Components struct {
			Schemas struct {
				Problem struct {
					Properties struct{ Code struct{ Enum []string } }
				}
			}
		}
	}
	if err := json.NewDecoder(res.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	for path, m := range map[string]string{"/pails": "post", "/pails/{id}": "put"} {
		op, _ := doc.Paths[path][m].(map[string]any)
		if rs, _ := op["responses"].(map[string]any); rs["403"] == nil {
			t.Errorf("%s %s declares no 403", m, path)
		}
	}
	enum := fmt.Sprint(doc.Components.Schemas.Problem.Properties.Code.Enum)
	for _, c := range []string{"insufficient_scope", "forbidden"} {
		if !strings.Contains(enum, c) {
			t.Errorf("the code enum %s lacks %s", enum, c)
		}
	}
}

// ---- hook_stepup ----

// StepUpNote's hook asks for a recent login by the note of the record: "fresh" wants one at most 300 seconds old, "any" a new one
// (a negative age), any other note passes.
type StepUpNote struct{ Schema }

func (StepUpNote) Fields() []Field { return []Field{String("note").MaxLen(50).Optional()} }
func (StepUpNote) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		switch rec["note"] {
		case "fresh":
			return StepUp(300)
		case "any":
			return StepUp(-1)
		}
		return nil
	}
}

func init() { rowsOf[reflect.TypeOf(StepUpNote{})] = "[" + allowRow + "]" } // the rows of an actor allowed: the hook is what asks

// TestAHookStepUpIsThe401OfRFC9470: a Hook that returns StepUp refuses its write with 401 insufficient_user_authentication (RFC 9470
// section 3) and a WWW-Authenticate challenge that names max_age (none for a negative age), with the same member in the problem;
// nothing is stored, and a note the hook lets through is created.
func TestAHookStepUpIsThe401OfRFC9470(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{StepUpNote{}})
		const tok = "n-u|"
		for _, c := range []struct {
			note, challenge string
			maxAge          *int // the member max_age of the problem
		}{
			{"fresh", `Bearer error="insufficient_user_authentication", max_age="300", resource_metadata=`, new(300)},
			{"any", `Bearer error="insufficient_user_authentication", resource_metadata=`, nil},
		} {
			code, h, b := f.call(tok, "POST", "/step_up_notes", `{"note":"`+c.note+`"}`)
			var p struct {
				Code   string
				MaxAge *int `json:"max_age"`
			}
			_ = json.Unmarshal([]byte(b), &p)
			if code != 401 || p.Code != "insufficient_user_authentication" || !strings.HasPrefix(h.Get("WWW-Authenticate"), c.challenge) || (p.MaxAge == nil) != (c.maxAge == nil) || p.MaxAge != nil && *p.MaxAge != *c.maxAge {
				t.Errorf("%s: want 401 insufficient_user_authentication, got %d %s %q", c.note, code, b, h.Get("WWW-Authenticate"))
			}
		}
		if code, _, b := f.call(tok, "GET", "/step_up_notes", ""); code != 200 || strings.Contains(b, `"note"`) {
			t.Errorf("a challenged create stored a record: %d %s", code, b)
		}
		if code, _, b := f.call(tok, "POST", "/step_up_notes", `{"note":"ok"}`); code != 201 {
			t.Errorf("a note the hook lets through: %d %s", code, b)
		}
	})
}

// ---- hook_writer ----

// A Voucher is submitted by a move whose hook writes two ledger lines through the Writer.
type Voucher struct{ Schema }

func (Voucher) Fields() []Field {
	return []Field{Enum("status").Values("draft", "submitted").Default("draft"), String("memo").MaxLen(20).Default("")}
}
func (Voucher) Actions() []Action {
	return []Action{Act("submit").Sets("status", "submitted").From("draft")}
}
func (Voucher) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action != "submit" {
			return nil
		}
		w := WriterFrom(ctx)
		for _, side := range []string{"debit", "credit"} {
			if _, err := w.Create("voucher_line", map[string]any{"side": side, "memo": rec["memo"], "voucher_id": rec["id"]}); err != nil {
				return err
			}
		}
		return nil
	}
}

type VoucherLine struct{ Schema }

func (VoucherLine) Fields() []Field {
	return []Field{String("side").MaxLen(10), String("memo").MaxLen(20).Default("")}
}
func (VoucherLine) Edges() []Edge { return []Edge{To("voucher", Voucher{})} }
func (VoucherLine) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		note(func() { noted.moves = append(noted.moves, req.Action) })
		if rec["memo"] == "bad" {
			return errors.New("a bad line")
		}
		return nil
	}
}

// writerServer serves the schemas on PostgreSQL.
func writerServer(t *testing.T, schemas ...Interface) string {
	t.Helper()
	// the assembly, as an app runs it (its tables seeded: the rule of a resource is its table), over a scratch database
	url := fromDDL(t, seededDDL(t, schemas))
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	ts := httptest.NewServer(a)
	after(t, ts.Close)
	return ts.URL
}

// A submit writes its two ledger lines in the transaction of the submit: both are there after it, and the answer is the invoice as a
// GET shows it. A line the hook of the ledger refuses fails the submit with that text: the invoice stays a draft and no line is kept.
func TestAHookWritesThroughTheWriterAtomically(t *testing.T) {
	t.Parallel()
	url := writerServer(t, Voucher{}, VoucherLine{})
	lines := func() int {
		_, _, b := saleCall(t, "GET", url+"/voucher_lines", "", "")
		return strings.Count(b, `"side"`)
	}
	_, tag, b := saleCall(t, "POST", url+"/vouchers", "", `{}`)
	id := idOf(t, b)
	c, tag2, b := saleCall(t, "POST", url+"/vouchers/"+id+"/submit", tag, "")
	if c != 200 || lines() != 2 {
		t.Fatalf("submit: %d %s, lines %d, want 200 and 2", c, b, lines())
	}
	if _, got, _ := saleCall(t, "GET", url+"/vouchers/"+id, "", ""); got != tag2 {
		t.Errorf("the ETag of the answer %s is not that of a GET %s", tag2, got)
	}
	_, tag, b = saleCall(t, "POST", url+"/vouchers", "", `{"memo":"bad"}`)
	bad := idOf(t, b)
	if c, _, b := saleCall(t, "POST", url+"/vouchers/"+bad+"/submit", tag, ""); c != 422 || !strings.Contains(b, "a bad line") {
		t.Errorf("submit with a refused line: %d %s, want 422 with its text", c, b)
	}
	if _, _, b := saleCall(t, "GET", url+"/vouchers/"+bad, "", ""); !strings.Contains(b, `"draft"`) || lines() != 2 {
		t.Errorf("after the refusal: %s, lines %d, want a draft and still 2 lines", b, lines())
	}
}

// An agent runs the submit by its control: the lines of the hook are written in the same call, and a line the ledger refuses is the
// 422 of the run, with no line kept.
func TestAnAgentSubmitsThroughMCPAndTheHookWritesItsLines(t *testing.T) {
	t.Parallel()
	url := writerServer(t, Voucher{}, VoucherLine{})
	cs := mcpSession(t, url+"/mcp")
	for _, c := range []struct{ memo, want string }{{"", `"status":200`}, {"bad", `"status":422`}} {
		_, _, b := saleCall(t, "POST", url+"/vouchers", "", `{"memo":"`+c.memo+`"}`)
		href := "/vouchers/" + idOf(t, b)
		if text, _ := tool(t, cs, "run", map[string]any{"href": href, "control": "submit", "version": 1}); !strings.Contains(text, c.want) {
			t.Errorf("run submit (memo %q): %s, want %s", c.memo, text, c.want)
		}
	}
	_, _, b := saleCall(t, "GET", url+"/voucher_lines", "", "")
	if n := strings.Count(b, `"side"`); n != 2 {
		t.Errorf("%d lines after a submit and a refused one, want 2: %s", n, b)
	}
}

// A Driver is a record whose hook does the write its mode names through the Writer.
type Driver struct{ Schema }

func (Driver) Fields() []Field {
	return []Field{String("mode").MaxLen(12), String("target").MaxLen(40).Default("")}
}
func (Driver) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op != OpCreate {
			return nil
		}
		w := WriterFrom(ctx)
		switch rec["mode"] {
		case "patch": // a patch along an edge of the voucher
			return w.Patch("voucher", rec["target"].(string), map[string]any{"status": "submitted"})
		case "strict": // a create the Strict field of the dock refuses when it runs
			_, err := w.Create("berth", map[string]any{"state": "done"})
			return err
		case "swallow": // an invalid body whose error the hook drops
			_, _ = w.Create("voucher_line", map[string]any{"nope": 1})
		case "keep": // a patch names one field of the gauge: the others stay
			return w.Patch("gauge", rec["target"].(string), map[string]any{"a": "z"})
		case "restore": // an id nobody has
			return w.Restore("gauge", rec["target"].(string))
		case "seecreate", "seeupdate": // the hook gets the error of an invalid body at the call, not only when the write runs
			var err error
			switch rec["mode"] {
			case "seecreate":
				_, err = w.Create("gauge", map[string]any{"nope": 1})
			case "seeupdate":
				err = w.Update("gauge", rec["target"].(string), map[string]any{"nope": 1})
			}
			note(func() { noted.errs = append(noted.errs, err) })
		case "nilbody": // no body at all: the defaults
			_, err := w.Create("gauge", nil)
			return err
		case "numbers": // Go numbers, as a JSON body would carry them
			for _, n := range []any{5, int64(6), float64(7)} {
				if _, err := w.Create("counter", map[string]any{"n": n}); err != nil {
					return err
				}
			}
		case "goroutines":
			var wg sync.WaitGroup
			errs := make(chan error, 8)
			for i := range 8 {
				wg.Go(func() { _, err := w.Create("counter", map[string]any{"n": i}); errs <- err })
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					return err
				}
			}
		}
		return nil
	}
}

type Berth struct{ Schema }

func (Berth) Fields() []Field {
	return []Field{Enum("state").Values("new", "done").Default("new").Strict()}
}
func (Berth) Actions() []Action { return []Action{Act("finish").Sets("state", "done").From("new")} }

// A Gauge notes what its Hook is told of the write that asked for it.
type Gauge struct{ Schema }

func (Gauge) Fields() []Field {
	return []Field{String("a").MaxLen(10).Default(""), String("b").MaxLen(10).Default("")}
}
func (Gauge) Hook() Hook {
	return func(_ context.Context, req Request, _ map[string]any) error {
		if o := req.Outer; o != nil && req.Op == OpCreate {
			note(func() {
				noted.seen = append(noted.seen, fmt.Sprintf("move=%s old=%v new=%v", o.Action, o.Old["status"], o.New["status"]))
			})
		}
		return nil
	}
}

// A Chit closes by a move whose hook writes a gauge.
type Chit struct{ Schema }

func (Chit) Fields() []Field {
	return []Field{Enum("status").Values("draft", "done").Default("draft")}
}
func (Chit) Actions() []Action { return []Action{Act("close").Sets("status", "done").From("draft")} }
func (Chit) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Action != "close" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("gauge", map[string]any{"a": "x"})
		return err
	}
}

type Counter struct{ Schema }

func (Counter) Fields() []Field { return []Field{Int("n")} }

var fixSchemas = []Interface{Voucher{}, VoucherLine{}, Driver{}, Berth{}, Counter{}, Gauge{}, Chit{}}

func count(t *testing.T, url, path, what string) int {
	t.Helper()
	_, _, b := saleCall(t, "GET", url+path, "", "")
	return strings.Count(b, what)
}

func eachStore(t *testing.T, f func(t *testing.T, url string)) {
	f(t, writerServer(t, fixSchemas...))
}

// A raw PATCH that makes the edge is the move for the Hook as it is for the Rule: the submit writes its two lines.
func TestARawPatchOfAnEdgeRunsTheHookOfTheMove(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, url string) {
		_, tag, b := saleCall(t, "POST", url+"/vouchers", "", `{}`)
		id := idOf(t, b)
		if c, _, b := saleCall(t, "PATCH", url+"/vouchers/"+id, tag, `{"status":"submitted"}`); c != 200 {
			t.Fatalf("raw patch: %d %s", c, b)
		}
		if n := count(t, url, "/voucher_lines", `"side"`); n != 2 {
			t.Errorf("lines after a raw patch to submitted: %d, want 2", n)
		}
	})
}

// An inner Patch along an edge runs the Hook of the target with that move, as a client's patch does.
func TestAnInnerPatchOfAnEdgeRunsTheHookOfTheMove(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, url string) {
		_, _, b := saleCall(t, "POST", url+"/vouchers", "", `{}`)
		id := idOf(t, b)
		if c, _, b := saleCall(t, "POST", url+"/drivers", "", `{"mode":"patch","target":"`+id+`"}`); c != 201 {
			t.Fatalf("driver: %d %s", c, b)
		}
		if n := count(t, url, "/voucher_lines", `"side"`); n != 2 {
			t.Errorf("lines after an inner patch to submitted: %d, want 2", n)
		}
		if _, _, b := saleCall(t, "GET", url+"/vouchers/"+id, "", ""); !strings.Contains(b, `"submitted"`) {
			t.Errorf("voucher: %s", b)
		}
	})
}

// An inner write that Strict refuses answers 422 hook_refused, not the 400 a client's would, and writes nothing; so does an invalid
// body whose error the hook swallowed.
func TestAnInnerRefusalOfTheMovesIsA422(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, url string) {
		for _, mode := range []string{"strict", "swallow"} {
			c, _, b := saleCall(t, "POST", url+"/drivers", "", `{"mode":"`+mode+`"}`)
			if c != 422 || !strings.Contains(b, "hook_refused") {
				t.Errorf("%s: %d %s, want 422 hook_refused", mode, c, b)
			}
		}
		if n := count(t, url, "/berths", `"state"`) + count(t, url, "/drivers", `"mode"`); n != 0 {
			t.Errorf("%d records kept after the refusals", n)
		}
	})
}

// The numbers of a Writer body may be of any Go kind: they are stored as the same JSON numbers would be.
func TestAWriterBodyTakesGoNumbers(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, url string) {
		if c, _, b := saleCall(t, "POST", url+"/drivers", "", `{"mode":"numbers"}`); c != 201 {
			t.Fatalf("numbers: %d %s", c, b)
		}
		if c, _, b := saleCall(t, "POST", url+"/drivers", "", `{"mode":"nilbody"}`); c != 201 || count(t, url, "/gauges", `"a"`) != 1 {
			t.Errorf("a nil body: %d %s, gauges %d", c, b, count(t, url, "/gauges", `"a"`))
		}
		_, _, b := saleCall(t, "GET", url+"/counters", "", "")
		for _, want := range []string{`"n":5`, `"n":6`, `"n":7`} {
			if !strings.Contains(b, want) {
				t.Errorf("counters %s lack %s", b, want)
			}
		}
	})
}

// The Writer used from goroutines does not race (run with -race), and every call is kept.
func TestTheWriterIsSafeFromGoroutines(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, url string) {
		if c, _, b := saleCall(t, "POST", url+"/drivers", "", `{"mode":"goroutines"}`); c != 201 {
			t.Fatalf("goroutines: %d %s", c, b)
		}
		if n := count(t, url, "/counters", `"n"`); n != 8 {
			t.Errorf("%d counters, want 8", n)
		}
	})
}

const nobody = "0a1b2c3d-9999-4222-8333-444455556666"

// The Hook of a write a hook asks for sees the outer write as the route made it: a raw PATCH is the move "close" (the derived one), from
// the stored record (Old) to the new one (New).
//
//testhygiene:serial writes noted, package state other tests share
func TestTheOuterOfAnInnerWriteIsTheDerivedMoveFromTheStoredRecord(t *testing.T) {
	eachStore(t, func(t *testing.T, url string) {
		noted.Lock()
		noted.seen = nil
		noted.Unlock()
		_, tag, b := saleCall(t, "POST", url+"/chits", "", `{}`)
		if c, _, b := saleCall(t, "PATCH", url+"/chits/"+idOf(t, b), tag, `{"status":"done"}`); c != 200 {
			t.Fatalf("raw patch: %d %s", c, b)
		}
		note(func() {
			if len(noted.seen) != 1 || noted.seen[0] != "move=close old=draft new=done" {
				t.Errorf("the Hook of the gauge saw %q, want one: move=close old=draft new=done", noted.seen)
			}
		})
	})
}

// An inner Patch changes the fields it names and keeps the others; an inner Restore of an id nobody has is a 404; the hook gets the
// error of an invalid body at the call.
//
//testhygiene:serial writes noted, package state other tests share
func TestAnInnerWriteIsAPatchAndARestoreOfAnAbsentIDIsNotFound(t *testing.T) {
	eachStore(t, func(t *testing.T, url string) {
		_, _, b := saleCall(t, "POST", url+"/gauges", "", `{"a":"x","b":"y"}`)
		id := idOf(t, b)
		if c, _, b := saleCall(t, "POST", url+"/drivers", "", `{"mode":"keep","target":"`+id+`"}`); c != 201 {
			t.Fatalf("keep: %d %s", c, b)
		}
		if _, _, b := saleCall(t, "GET", url+"/gauges/"+id, "", ""); !strings.Contains(b, `"a":"z"`) || !strings.Contains(b, `"b":"y"`) {
			t.Errorf("gauge after an inner patch of a: %s", b)
		}
		if c, _, b := saleCall(t, "POST", url+"/drivers", "", `{"mode":"restore","target":"`+nobody+`"}`); c != 404 {
			t.Errorf("restore of an absent id: %d %s, want 404", c, b)
		}
		for _, mode := range []string{"seecreate", "seeupdate"} {
			note(func() { noted.errs = nil })
			saleCall(t, "POST", url+"/drivers", "", `{"mode":"`+mode+`","target":"`+id+`"}`)
			note(func() {
				if len(noted.errs) != 1 || noted.errs[0] == nil {
					t.Errorf("%s: the hook got %v, want the error of the body", mode, noted.errs)
				}
			})
		}
	})
}

// A Mint keeps its writers; the hook of its patch writes two seals.
type Mint struct{ Schema }

func (Mint) Fields() []Field { return []Field{String("memo").MaxLen(5).Default("")} }
func (Mint) Writers() bool   { return true }
func (Mint) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Op != OpPatch {
			return nil
		}
		for range 2 {
			if _, err := WriterFrom(ctx).Create("seal", map[string]any{}); err != nil {
				return err
			}
		}
		return nil
	}
}

// A Seal notes the writers of the outer write it is asked for, then changes them in place: it is a copy.
type Seal struct{ Schema }

func (Seal) Fields() []Field { return []Field{String("memo").MaxLen(5).Default("")} }
func (Seal) Hook() Hook {
	return func(_ context.Context, req Request, _ map[string]any) error {
		if o := req.Outer; o != nil && len(o.Writers) > 0 {
			note(func() { noted.seen = append(noted.seen, fmt.Sprint(o.Writers)) })
			o.Writers[0] = Author{Actor: "zed"}
		}
		return nil
	}
}

// What a hook does to the outer request it is shown does not reach the next write: each is given its own copy of the writers.
//
//testhygiene:serial writes noted, package state other tests share
func TestTheOuterWritersOfEachInnerWriteAreItsOwnCopy(t *testing.T) {
	onEachStoreAs(t, []Interface{Mint{}, Seal{}}, func(t *testing.T, u string, _ model.Store, _ string) {
		note(func() { noted.seen = nil })
		id := partID(t, as(t, u, "ann", "POST", "/mints", `{}`, 201))
		as(t, u, "ann", "PATCH", "/mints/"+id, `{"memo":"x"}`, 200, "If-Match", `"1"`)
		note(func() {
			if len(noted.seen) != 2 || noted.seen[0] != "[{ann }]" || noted.seen[1] != noted.seen[0] {
				t.Errorf("the seals saw the writers %q, want [{ann }] twice", noted.seen)
			}
		})
	})
}

// noted is what the hooks of these tests note for the test to read: the hooks run on the server's goroutines.
var noted struct {
	sync.Mutex
	kept  Writer
	errs  []error
	moves []string
	seen  []string
}

func note(f func()) { noted.Lock(); defer noted.Unlock(); f() }

func numOf(v any) int { n, _ := strconv.Atoi(fmt.Sprint(v)); return n }

const fixedID = "0a1b2c3d-1111-4222-8333-444455556666"

// Tick is a record anyone writes; it keeps its writers.
type Tick struct{ Schema }

func (Tick) Fields() []Field { return []Field{String("note").MaxLen(10).Default("")} }
func (Tick) Writers() bool   { return true }

// Probe: its mode says what its hook asks of the Writer.
type Probe struct{ Schema }

func (Probe) Fields() []Field {
	return []Field{String("mode").MaxLen(10).Default(""), Int("n").Default(0), String("target").MaxLen(40).Default(""), String("other").MaxLen(40).Default("")}
}
func (Probe) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		w := WriterFrom(ctx)
		if req.Op == OpDelete || req.Op == OpRestore { // a delete's Writer works; a restore writes nothing
			_, err := w.Create("tick", map[string]any{})
			note(func() { noted.errs = append(noted.errs, err) })
			return nil
		}
		id, _ := rec["id"].(string)
		target, _ := rec["target"].(string)
		switch rec["mode"] {
		case "chain":
			if n := numOf(rec["n"]); n > 0 {
				_, err := w.Create("probe", map[string]any{"mode": "chain", "n": json.Number(strconv.Itoa(n - 1))})
				return err
			}
		case "forever":
			_, err := w.Create("probe", map[string]any{"mode": "forever"})
			return err
		case "fan":
			for range numOf(rec["n"]) {
				if _, err := w.Create("tick", map[string]any{}); err != nil {
					return err
				}
			}
		case "self":
			return w.Patch("probe", id, map[string]any{"mode": ""})
		case "twice":
			if _, err := w.Create("tick", map[string]any{"id": fixedID}); err != nil {
				return err
			}
			_, err := w.Create("tick", map[string]any{"id": fixedID})
			return err
		case "dup": // a tick written here, and the same tick by a write below it
			if _, err := w.Create("tick", map[string]any{"id": fixedID}); err != nil {
				return err
			}
			_, err := w.Create("probe", map[string]any{"mode": "dup2"})
			return err
		case "dup2":
			_, err := w.Create("tick", map[string]any{"id": fixedID})
			return err
		case "fan2": // n ticks here and n below it: the total counts both levels
			for range numOf(rec["n"]) {
				if _, err := w.Create("tick", map[string]any{}); err != nil {
					return err
				}
			}
			_, err := w.Create("probe", map[string]any{"mode": "fan", "n": json.Number(strconv.Itoa(numOf(rec["n"])))})
			return err
		case "case": // one id in two spellings is one record
			if err := w.Patch("tick", strings.ToUpper(target), map[string]any{"note": "p"}); err != nil {
				return err
			}
			return w.Patch("tick", target, map[string]any{"note": "q"})
		case "ret": // the id Create answers is the id of the record it stores
			tick, err := w.Create("tick", map[string]any{})
			if err != nil {
				return err
			}
			_, err = w.Create("leaf", map[string]any{"tick_id": tick})
			return err
		case "restore2": // a restore, then a create: the create runs once
			if err := w.Restore("tick", target); err != nil {
				return err
			}
			_, err := w.Create("tick", map[string]any{})
			return err
		case "mutate": // a hook may change its maps after the call: the write is the one it asked for
			m := map[string]any{"note": "aa"}
			if _, err := w.Create("tick", m); err != nil {
				return err
			}
			m["note"] = "bb"
			p := map[string]any{"note": "pp"}
			if err := w.Patch("tick", target, p); err != nil {
				return err
			}
			p["note"] = "qq"
			u := map[string]any{"note": "uu"}
			if err := w.Update("tick", rec["other"].(string), u); err != nil {
				return err
			}
			u["note"] = "vv"
		case "swallow": // a hook that goes on after the Writer refused: its next call is refused too
			_, _ = w.Create("nothing", map[string]any{})
			_, err := w.Create("tick", map[string]any{})
			note(func() { noted.errs = append(noted.errs, err) })
		case "badref": // a body the Writer cannot store: its parent is not there
			_, err := w.Create("leaf", map[string]any{"tick_id": fixedID})
			return err
		case "keep":
			note(func() { noted.kept = w })
		case "update":
			return w.Update("tick", target, map[string]any{"note": "u"})
		case "patch":
			return w.Patch("tick", target, map[string]any{"note": "p"})
		case "delete":
			return w.Delete("tick", target)
		case "restore":
			return w.Restore("tick", target)
		}
		return nil
	}
}

// Leaf hangs from a Tick.
type Leaf struct{ Schema }

func (Leaf) Fields() []Field { return []Field{String("n").MaxLen(10).Default("")} }
func (Leaf) Edges() []Edge   { return []Edge{To("tick", Tick{})} }

var probeSchemas = []Interface{Probe{}, Tick{}, Leaf{}}

func ticks(t *testing.T, u string) int {
	t.Helper()
	_, _, b := saleCall(t, "GET", u+"/ticks", "", "")
	return strings.Count(b, `"note"`)
}

// A hook that writes its own resource: four levels below the client's write pass, the fifth is refused, and a hook that does it on
// every call commits nothing.
func TestTheWritesOfHooksNestFourDeepAndNoMore(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		as(t, u, "ann", "POST", "/probes", `{"mode":"chain","n":4}`, 201)
		if got := strings.Count(as(t, u, "ann", "GET", "/probes", "", 200), `"mode"`); got != 5 {
			t.Fatalf("depth 4: %d probes, want 5", got)
		}
		if b := as(t, u, "ann", "POST", "/probes", `{"mode":"chain","n":5}`, 422); !strings.Contains(b, "hook_refused") {
			t.Errorf("depth 5: %s", b)
		}
		as(t, u, "ann", "POST", "/probes", `{"mode":"forever"}`, 422)
		if got := strings.Count(as(t, u, "ann", "GET", "/probes", "", 200), `"mode"`); got != 5 {
			t.Errorf("after the refusals: %d probes, want 5", got)
		}
	})
}

// At most 1,000 writes for one client write, all levels together; the 1,001st refuses the whole write.
func TestAClientWriteAsksForAThousandWritesAndNoMore(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		as(t, u, "ann", "POST", "/probes", `{"mode":"fan","n":1001}`, 422)
		if got := ticks(t, u); got != 0 {
			t.Fatalf("a refused write kept %d ticks", got)
		}
		as(t, u, "ann", "POST", "/probes", `{"mode":"fan","n":1000}`, 201)
	})
}

// A write to a record the chain already wrote (the outer's own, or one a sibling wrote) is refused at the call; a hook that
// swallows the error of its Writer fails all the same.
//
//testhygiene:serial writes noted, package state other tests share
func TestAWriteToARecordOfItsOwnChainIsRefusedAndASwallowedErrorStillFails(t *testing.T) {
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		note(func() { noted.errs = nil })
		for _, c := range []struct{ mode, text string }{{"self", "already wrote"}, {"twice", "already wrote"}, {"swallow", "does not have"}, {"badref", "wrote an invalid leaf"}} {
			if b := as(t, u, "ann", "POST", "/probes", `{"mode":"`+c.mode+`"}`, 422); !strings.Contains(b, c.text) {
				t.Errorf("%s: %s, want %q", c.mode, b, c.text)
			}
		}
		if got := ticks(t, u); got != 0 {
			t.Errorf("refused writes kept %d ticks", got)
		}
		note(func() {
			if len(noted.errs) != 1 || noted.errs[0] == nil {
				t.Errorf("the call after a refused one answered %v, want an error", noted.errs)
			}
		})
	})
}

// The Writer of a delete's hook writes (its tick is kept with the delete); it answers ErrNoWriter in a restore hook and after the hook
// returned, in a Rule and in a plain context.
//
//testhygiene:serial writes noted, package state other tests share
func TestTheWriterOfAnythingButAWritingHookAnswersErrNoWriter(t *testing.T) {
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		note(func() { noted.errs = nil })
		id := partID(t, as(t, u, "ann", "POST", "/probes", `{"mode":"keep"}`, 201))
		as(t, u, "ann", "DELETE", "/probes/"+id, "", 204, "If-Match", `"1"`)
		as(t, u, "ann", "POST", "/probes/"+id+"/restore", "", 200, "If-Match", `"2"`)
		note(func() {
			if len(noted.errs) != 2 || noted.errs[0] != nil || !errors.Is(noted.errs[1], ErrNoWriter) {
				t.Errorf("delete and restore hooks: %v, want nil then ErrNoWriter", noted.errs)
			}
			if _, err := noted.kept.Create("tick", map[string]any{}); !errors.Is(err, ErrNoWriter) {
				t.Errorf("a Writer kept after the call: %v", err)
			}
		})
		if _, err := WriterFrom(context.Background()).Create("tick", nil); !errors.Is(err, ErrNoWriter) {
			t.Errorf("a plain context: %v", err)
		}
		if got := ticks(t, u); got != 1 {
			t.Errorf("%d ticks written, want the one the delete's hook wrote", got)
		}
	})
}

// Update, Patch, Delete and Restore of a hook reach the record through the operations of a client; an absent record is a 404 for the whole write.
func TestAHookUpdatesPatchesDeletesAndRestoresThroughTheWriter(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		tick := func() string { return partID(t, as(t, u, "ann", "POST", "/ticks", `{"note":"o"}`, 201)) }
		probe := func(mode, target string, want int) string {
			return as(t, u, "ann", "POST", "/probes", `{"mode":"`+mode+`","target":"`+target+`"}`, want)
		}
		a, b, c := tick(), tick(), tick()
		probe("update", a, 201)
		probe("patch", b, 201)
		probe("delete", c, 201)
		for id, want := range map[string]string{a: `"u"`, b: `"p"`} {
			if body := as(t, u, "ann", "GET", "/ticks/"+id, "", 200); !strings.Contains(body, want) {
				t.Errorf("tick %s: %s, want %s", id, body, want)
			}
		}
		as(t, u, "ann", "GET", "/ticks/"+c, "", 404)
		probe("restore", c, 201)
		as(t, u, "ann", "GET", "/ticks/"+c, "", 200)
		probe("update", fixedID, 404)
		if body := as(t, u, "ann", "GET", "/probes", "", 200); strings.Count(body, `"mode"`) != 4 {
			t.Errorf("probes %s: the refused write must not stay", body)
		}
	})
}

// An idempotent replay runs no hook: the lines are written once. A /batch that fails rolls back the lines of its first item.
func TestAReplayAndARefusedBatchWriteNoLines(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		first := as(t, u, "ann", "POST", "/probes", `{"mode":"fan","n":2}`, 201, "Idempotency-Key", "k1")
		again := as(t, u, "ann", "POST", "/probes", `{"mode":"fan","n":2}`, 201, "Idempotency-Key", "k1")
		if partID(t, first) != partID(t, again) || ticks(t, u) != 2 {
			t.Fatalf("a replay: %s then %s, %d ticks, want one probe and 2 ticks", first, again, ticks(t, u))
		}
		item := `{"resource":"probes","op":"create","body":{"mode":"fan","n":3}}`
		as(t, u, "ann", "POST", "/batch", `{"operations":[`+item+`,{"resource":"probes","op":"create","body":{"n":"x"}}]}`, 400)
		if got := ticks(t, u); got != 2 {
			t.Fatalf("a refused batch: %d ticks, want 2", got)
		}
		as(t, u, "ann", "POST", "/batch", `{"operations":[`+item+`]}`, 200)
		if got := ticks(t, u); got != 5 {
			t.Errorf("a batch: %d ticks, want 5", got)
		}
	})
}

// The inner write has the writers set of a client's write: the person and the agent they acted through, apart.
func TestTheInnerWriteKeepsThePersonAndTheAgentApart(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, store model.Store, _ string) {
		as(t, u, "ann", "POST", "/probes", `{"mode":"fan","n":1}`, 201, "X-Via", "bot")
		ws := model.WritersOf(storedRows(t, store, "tick")[0])
		if len(ws) != 1 || ws[0] != (model.Author{Actor: "ann", Via: "bot"}) {
			t.Errorf("writers %v, want ann via bot", ws)
		}
	})
}

// Slip is submitted by a move whose hook writes a line; a line is accepted only through a submit.
type Slip struct{ Schema }

func (Slip) Fields() []Field {
	return []Field{Enum("status").Values("draft", "submitted").Default("draft")}
}
func (Slip) Actions() []Action {
	return []Action{Act("submit").Sets("status", "submitted").From("draft")}
}
func (Slip) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action != "submit" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("slip_line", map[string]any{"slip_id": rec["id"]})
		return err
	}
}

type SlipLine struct{ Schema }

func (SlipLine) Fields() []Field { return []Field{String("memo").MaxLen(10).Default("")} }
func (SlipLine) Edges() []Edge   { return []Edge{To("slip", Slip{})} }

// The token of a clerk holds the scope of the slip and not that of its line: the submit commits and writes the line, since the scope of an
// action covers the writes it makes inside; the rows of the line judge the inner write, and a client that writes a line itself is
// still asked for its scope.
func TestAnInnerWriteIsCoveredByTheScopeOfItsAction(t *testing.T) {
	t.Parallel()
	v := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: tok, Scopes: []string{"slips:create", "slips:read", "slips:submit", "slip_lines:list"}, Audience: bothAud, CheckScopes: true}, nil
	}
	f := newAuth(t, v, []Interface{Slip{}, SlipLine{}}, allowTables(Slip{}, SlipLine{})...)
	do := func(method, path, body string, h ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer clerk")
		for i := 0; i+1 < len(h); i += 2 {
			req.Header.Set(h[i], h[i+1])
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, req)
		return w
	}
	w := do("POST", "/slips", `{}`, "Content-Type", "application/json")
	id := partID(t, w.Body.String())
	if w = do("POST", "/slips/"+id+"/submit", "", "If-Match", `"1"`); w.Code != 200 {
		t.Fatalf("submit with the slip's scope alone: %d %s", w.Code, w.Body)
	}
	if b := do("GET", "/slip_lines", "").Body.String(); strings.Count(b, `"slip_id"`) != 1 {
		t.Errorf("the line of the submit: %s", b)
	}
	if w = do("POST", "/slip_lines", `{"slip_id":"`+id+`"}`, "Content-Type", "application/json"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "slip_lines:create") {
		t.Errorf("a client's own write of a line: %d %s", w.Code, w.Body)
	}
}

// Carton is sealed by a move whose hook writes an item, a part of the carton: the item's write bumps the carton.
type Carton struct{ Schema }

func (Carton) Fields() []Field {
	return []Field{Enum("state").Values("open", "sealed").Default("open")}
}
func (Carton) Actions() []Action { return []Action{Act("seal").Sets("state", "sealed").From("open")} }
func (Carton) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action != "seal" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("carton_item", map[string]any{"carton_id": rec["id"]})
		return err
	}
}

type CartonItem struct{ Schema }

func (CartonItem) Fields() []Field { return []Field{String("sku").MaxLen(10).Default("")} }
func (CartonItem) Edges() []Edge   { return []Edge{To("carton", Carton{}).Part()} }

// An inner write of a part bumps the carton after the move was stored: the answer is the carton as a GET shows it, ETag included.
func TestTheAnswerHoldsTheVersionAnInnerPartWriteBumped(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, []Interface{Carton{}, CartonItem{}}, func(t *testing.T, u string, _ model.Store, _ string) {
		id := partID(t, as(t, u, "ann", "POST", "/cartons", `{}`, 201))
		_, tag, body := saleCall(t, "POST", u+"/cartons/"+id+"/seal", `"1"`, "")
		if _, got, _ := saleCall(t, "GET", u+"/cartons/"+id, "", ""); got != tag || versionOf(t, body) != 3 || tag != `"3"` {
			t.Errorf("answer %s tag %s, a GET has %s: want version 3 and equal tags", body, tag, got)
		}
	})
}

// The inner write is not the move of the outer: its hook sees no move, and its event names none.
//
//testhygiene:serial writes noted, package state other tests share
func TestTheInnerWriteDoesNotInheritTheMoveOfTheOuter(t *testing.T) {
	note(func() { noted.moves = nil })
	s := &sink{}
	_, ts := postgresApp(t, []Interface{Voucher{}, VoucherLine{}}, withHandler(th("h1", s.handle)), quick)
	_, tag, b := saleCall(t, "POST", ts.URL+"/vouchers", "", `{}`)
	id := idOf(t, b)
	if c, _, b := saleCall(t, "POST", ts.URL+"/vouchers/"+id+"/submit", tag, ""); c != 200 {
		t.Fatalf("submit: %d %s", c, b)
	}
	note(func() {
		if len(noted.moves) != 2 || noted.moves[0] != "" || noted.moves[1] != "" {
			t.Errorf("the hooks of the lines saw the moves %q, want none", noted.moves)
		}
	})
	for _, e := range s.waitN(t, 4) { // by content: the submit's patch names its move, the voucher's create and its two lines none
		if want := map[Op]string{"patch": "submit"}[e.Op]; e.Action != want {
			t.Errorf("%s of %s: action %q, want %q", e.Op, e.Resource, e.Action, want)
		}
	}
}

// Each inner write has its event, in the commit of the outer and with its request id; a refused submit leaves none.
//
//testhygiene:serial writes noted, package state other tests share
func TestEveryInnerWriteHasItsEventWithTheRequestOfTheOuter(t *testing.T) {
	s := &sink{}
	_, ts := postgresApp(t, []Interface{Voucher{}, VoucherLine{}}, withHandler(th("h2", s.handle)), quick)
	_, tag, b := saleCall(t, "POST", ts.URL+"/vouchers", "", `{}`)
	saleCall(t, "POST", ts.URL+"/vouchers/"+idOf(t, b)+"/submit", tag, "")
	_, tag, b = saleCall(t, "POST", ts.URL+"/vouchers", "", `{"memo":"bad"}`)
	if c, _, _ := saleCall(t, "POST", ts.URL+"/vouchers/"+idOf(t, b)+"/submit", tag, ""); c != 422 {
		t.Fatalf("a refused submit: %d", c)
	}
	var patch Event
	var lines, vouchers []Event
	for _, e := range s.waitN(t, 5) {
		switch {
		case e.Op == "patch":
			patch = e
		case e.Resource == "voucher_line":
			lines = append(lines, e)
		default:
			vouchers = append(vouchers, e)
		}
	}
	if patch.RequestID == "" || len(lines) != 2 || len(vouchers) != 2 {
		t.Fatalf("a patch %q, %d lines, %d vouchers, want a patch with a request id, 2 and 2", patch.RequestID, len(lines), len(vouchers))
	}
	for _, l := range lines {
		if l.Op != "create" || l.RequestID != patch.RequestID {
			t.Errorf("line %s %q, want a create with the request id %q of the submit", l.Op, l.RequestID, patch.RequestID)
		}
	}
	for _, v := range vouchers {
		if v.Op != "create" || v.RequestID == patch.RequestID {
			t.Errorf("voucher %s %q, want a create of its own request", v.Op, v.RequestID)
		}
	}
}

// A tick written at one level and again below it, 600 and 600 ticks at two levels, and one id in two spellings are refused on the
// chain of the client's write, not on the chain of each level.
func TestTheChainAndTheCountAreOneForAllTheLevelsAndSpellings(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		for _, c := range []struct{ body, text string }{
			{`{"mode":"dup"}`, "already wrote"}, {`{"mode":"fan2","n":600}`, "too many"}, {`{"mode":"case","target":"` + fixedID + `"}`, "already wrote"},
		} {
			if b := as(t, u, "ann", "POST", "/probes", c.body, 422); !strings.Contains(b, c.text) {
				t.Errorf("%s: %s, want %q", c.body, b, c.text)
			}
		}
		if got := ticks(t, u); got != 0 {
			t.Errorf("refused writes kept %d ticks", got)
		}
	})
}

// A hook that changes its maps after it called the Writer changes nothing of the writes it asked for.
func TestTheWriteIsTheOneTheHookAskedForWhateverItDoesToItsMapsAfter(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		target := partID(t, as(t, u, "ann", "POST", "/ticks", `{"note":"o"}`, 201))
		other := partID(t, as(t, u, "ann", "POST", "/ticks", `{"note":"o"}`, 201))
		as(t, u, "ann", "POST", "/probes", `{"mode":"mutate","target":"`+target+`","other":"`+other+`"}`, 201)
		b := as(t, u, "ann", "GET", "/ticks", "", 200)
		for _, want := range []string{"aa", "pp", "uu"} {
			if !strings.Contains(b, `"`+want+`"`) {
				t.Errorf("ticks %s: no %q", b, want)
			}
		}
		for _, no := range []string{"bb", "qq", "vv"} {
			if strings.Contains(b, `"`+no+`"`) {
				t.Errorf("ticks %s: %q, the hook's later change", b, no)
			}
		}
	})
}

// Latch opens by a move whose hook patches a tick: the patch is no move "open" of the tick.
type Latch struct{ Schema }

func (Latch) Fields() []Field {
	return []Field{Enum("state").Values("shut", "open").Default("shut"), String("target").MaxLen(40).Default("")}
}
func (Latch) Actions() []Action { return []Action{Act("open").Sets("state", "open").From("shut")} }
func (Latch) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action != "open" {
			return nil
		}
		return WriterFrom(ctx).Patch("tick", rec["target"].(string), map[string]any{"note": "p"})
	}
}

// The move the route asks for is the outer's: an inner patch of another record is judged as a patch, not as that move.
func TestTheInnerPatchIsNotJudgedAsTheMoveOfTheOuter(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, []Interface{Latch{}, Tick{}}, func(t *testing.T, u string, _ model.Store, _ string) {
		tick := partID(t, as(t, u, "ann", "POST", "/ticks", `{"note":"o"}`, 201))
		id := partID(t, as(t, u, "ann", "POST", "/latches", `{"target":"`+tick+`"}`, 201))
		as(t, u, "ann", "POST", "/latches/"+id+"/open", "", 200, "If-Match", `"1"`)
		if b := as(t, u, "ann", "GET", "/ticks/"+tick, "", 200); !strings.Contains(b, `"p"`) {
			t.Errorf("tick %s: not patched", b)
		}
	})
}

// The id Create answers is the id of the record it stores: a leaf that hangs from it is accepted.
func TestTheIdCreateAnswersIsTheIdOfTheStoredRecord(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		as(t, u, "ann", "POST", "/probes", `{"mode":"ret"}`, 201)
		if got := strings.Count(as(t, u, "ann", "GET", "/leafs", "", 200), `"tick_id"`); got != 1 {
			t.Errorf("%d leaves, want 1", got)
		}
	})
}

// An inner restore runs the queue of the write that asked for it, not its own: the write after it in that queue is made once.
func TestAnInnerRestoreLeavesTheRestOfTheQueueToItsOwn(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		target := partID(t, as(t, u, "ann", "POST", "/ticks", `{"note":"o"}`, 201))
		as(t, u, "ann", "DELETE", "/ticks/"+target, "", 204, "If-Match", `"1"`)
		as(t, u, "ann", "POST", "/probes", `{"mode":"restore2","target":"`+target+`"}`, 201)
		if got := ticks(t, u); got != 2 {
			t.Errorf("%d ticks, want 2", got)
		}
	})
}

// ---- hookset ----

type Stamped struct{ Schema }

func (Stamped) Fields() []Field {
	return []Field{String("name"), String("serial").MaxLen(20).HookSet()}
}
func (Stamped) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			rec["serial"] = "S-1"
		}
		return nil
	}
}

type Forgetful struct{ Schema }

func (Forgetful) Fields() []Field { return []Field{String("serial").HookSet()} }
func (Forgetful) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

type HookSetNoHook struct{ Schema }

func (HookSetNoHook) Fields() []Field { return []Field{String("serial").HookSet()} }

type HookSetOptional struct{ Schema }

func (HookSetOptional) Fields() []Field { return []Field{String("serial").HookSet().Optional()} }
func (HookSetOptional) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

// A HookSet field is filled by the Hook of a create: the body is not held to it before the hook, naming it is 400 generated, a hook that
// leaves it out is the usual 400, a replace or a patch keeps it, and the declaration needs a Hook.
func TestAHookSetFieldIsFilledByTheHookOfACreate(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Stamped{}, Forgetful{}}, allowAllSeed([]Interface{Stamped{}, Forgetful{}})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	c, b := asUser(a, "", "POST", "/stampeds", `{"name":"x"}`)
	if c != 201 || !strings.Contains(b, `"serial":"S-1"`) {
		t.Fatalf("create: %d %s, want 201 with the serial the hook gave", c, b)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "", "POST", "/stampeds", `{"name":"x","serial":"mine"}`); c != 400 || !strings.Contains(b, `"generated"`) || !strings.Contains(b, "/serial") {
		t.Errorf("create naming serial: %d %s, want 400 generated on /serial", c, b)
	}
	if c, b := asUser(a, "", "POST", "/forgetfuls", `{}`); c != 400 || !strings.Contains(b, "/serial") || !strings.Contains(b, "required") {
		t.Errorf("a hook that leaves it out: %d %s, want 400 required on /serial", c, b)
	}
	if c, b := asUser(a, "", "PATCH", "/stampeds/"+id, `{"serial":"other"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("patch naming another serial: %d %s, want 400 generated", c, b)
	}
	if c, b := asUser(a, "", "PATCH", "/stampeds/"+id, `{"name":"y"}`, "If-Match", `"1"`); c != 200 || !strings.Contains(b, `"serial":"S-1"`) {
		t.Errorf("patch of the name: %d %s, want 200 with the serial kept", c, b)
	}
	if c, b := asUser(a, "", "PUT", "/stampeds/"+id, `{"name":"z"}`, "If-Match", `"2"`); c != 200 || !strings.Contains(b, `"serial":"S-1"`) {
		t.Errorf("replace that leaves serial out: %d %s, want 200 with the serial kept", c, b)
	}
	if c, b := asUser(a, "", "PUT", "/stampeds/"+id, `{"name":"z","serial":"other"}`, "If-Match", `"3"`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("replace naming another serial: %d %s, want 400 generated", c, b)
	}
	if _, err := pgNew(t, []Interface{HookSetNoHook{}}, allowAllSeed([]Interface{HookSetNoHook{}})...); err == nil || !strings.Contains(err.Error(), "HookSet") {
		t.Errorf("a HookSet field without a Hook: %v, want a refusal that names HookSet", err)
	}
}

type HookSetDefault struct{ Schema }

func (HookSetDefault) Fields() []Field { return []Field{String("serial").HookSet().Default("S-0")} }
func (HookSetDefault) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return nil }
}

// A HookSet field with a Default starts at it, and a create whose body names it, with the default as its value too, is a 400 generated:
// the check judges the client's body, before the defaults go in.
func TestACreateNamingAHookSetDefaultIsRefused(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{HookSetDefault{}}, allowTables(HookSetDefault{})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if c, b := asUser(a, "", "POST", "/hook_set_defaults", `{}`); c != 201 || !strings.Contains(b, `"serial":"S-0"`) {
		t.Fatalf("create: %d %s, want 201 at the default", c, b)
	}
	if c, b := asUser(a, "", "POST", "/hook_set_defaults", `{"serial":"S-0"}`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("create naming serial with its default: %d %s, want 400 generated", c, b)
	}
}

// An Optional HookSet field may stay empty: the Hook leaves it unset, the create succeeds with it null, and a body naming it is a 400
// on create and on patch.
func TestAnOptionalHookSetFieldMayStayEmpty(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{HookSetOptional{}}, allowTables(HookSetOptional{})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	c, b := asUser(a, "", "POST", "/hook_set_optionals", `{}`)
	if c != 201 || strings.Contains(b, `"serial":"`) {
		t.Fatalf("create: %d %s, want 201 with serial empty", c, b)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "", "POST", "/hook_set_optionals", `{"serial":"mine"}`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("create naming serial: %d %s, want 400 generated", c, b)
	}
	if c, b := asUser(a, "", "PATCH", "/hook_set_optionals/"+id, `{"serial":"mine"}`, "If-Match", `"1"`); c != 400 || !strings.Contains(b, `"generated"`) {
		t.Errorf("patch naming serial: %d %s, want 400 generated", c, b)
	}
}

// ---- hookset_edit ----

// The tests of Lean L4c (z0-laws Z0laws/HookSetEdit.lean, H1 to H4): a HookSet field is no edit of the request. An action whose Hook
// changes one is asked of the rows as the action alone; no body writes one.

// A Casket is the law's witness: seal and code are HookSet, rewrap and retag have no Input, recode's Input is name (an Input that is HookSet is
// refused by New). Its Hook re-seals on
// rewrap and retag, and retag changes the plain tag too. A create named w-create, w-patch or w-update writes seal through its Writer, on a
// new locker or on the one its tag names (H4).
type Casket struct{ Schema }

func (Casket) Fields() []Field {
	return []Field{String("name").MaxLen(20).Default(""), String("tag").MaxLen(40).Default(""), String("seal").MaxLen(20).HookSet().Default("s0"),
		String("code").MaxLen(20).Optional().HookSet()}
}
func (Casket) Actions() []Action {
	return []Action{Act("rewrap"), Act("retag"), Act("recode").Input("name")}
}
func (Casket) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action == "rewrap" || req.Action == "retag" {
			rec["seal"] = rec["seal"].(string) + "+"
		}
		if req.Action == "retag" {
			rec["tag"] = "t"
		}
		if req.Op != OpCreate {
			return nil
		}
		w, target := WriterFrom(ctx), rec["tag"].(string)
		switch rec["name"] {
		case "w-create":
			_, err := w.Create("casket", map[string]any{"seal": "forged"})
			return err
		case "w-patch":
			return w.Patch("casket", target, map[string]any{"seal": "forged"})
		case "w-update":
			return w.Update("casket", target, map[string]any{"name": "", "tag": "", "seal": "forged"})
		}
		return nil
	}
}

// lockerApp is an App of the lockers under rows.
func lockerApp(t *testing.T, rows string) *App {
	t.Helper()
	a, casketApp := pgNew(t, []Interface{Casket{}}, seedTables(table{Casket{}, rows})...)
	if casketApp != nil {
		t.Fatal(casketApp)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// noPatchRows deny a plain patch (the second ask of an action that carries another edit) and allow the rest.
const noPatchRows = `[{"key":"no-patch","when":{"field":"$request.action","eq":"patch"},"then":{"effect":"deny"}},` + allowRow + `]`

// H1 and H3: under rows that deny a patch, rewrap, whose Hook changes the HookSet seal alone, passes on its own row; retag, whose Hook
// changes the plain tag too, is asked as a patch and refused.
func TestH1H3AHookSetFieldIsNoEditOfTheRequest(t *testing.T) {
	t.Parallel()
	a := lockerApp(t, noPatchRows)
	c, b := asUser(a, "", "POST", "/caskets", `{}`)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "", "POST", "/caskets/"+id+"/rewrap", `{}`, "If-Match", `"1"`); c != 200 || !strings.Contains(b, `"seal":"s0+"`) {
		t.Errorf("H1 rewrap: %d %s, want 200 with the seal the Hook made", c, b)
	}
	if c, b := asUser(a, "", "POST", "/caskets/"+id+"/retag", `{}`, "If-Match", `"2"`); c != 403 {
		t.Errorf("H3 retag: %d %s, want 403 (the patch row denies the tag)", c, b)
	}
}

// H2: a body naming a HookSet field with another value than the stored one is 400 generated on a create (any value), a patch, a replace
// and a batch item; the route of an action answers unknown_field for a HookSet field, which is no Input of any action (New refuses one); a replace that repeats the stored value passes, and a replace that leaves the field out keeps it, never its Default.
func TestH2NoBodyWritesAHookSetField(t *testing.T) {
	t.Parallel()
	a := lockerApp(t, "["+allowRow+"]")
	c, b := asUser(a, "", "POST", "/caskets", `{}`)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	id := idOf(t, b)
	for _, s := range []struct{ what, method, path, body, code string }{
		{"create at the Default", "POST", "/caskets", `{"seal":"s0"}`, model.CodeGenerated},
		{"patch", "PATCH", "/caskets/" + id, `{"seal":"x"}`, model.CodeGenerated},
		{"replace", "PUT", "/caskets/" + id, `{"name":"a","tag":"","seal":"x"}`, model.CodeGenerated},
		{"batch item", "POST", "/batch", `{"operations":[{"resource":"caskets","op":"patch","id":"` + id + `","if_match":1,"body":{"seal":"x"}}]}`, model.CodeGenerated},
		{"recode naming seal", "POST", "/caskets/" + id + "/recode", `{"seal":"x"}`, model.CodeUnknownField}, // seal is no Input of recode
		{"recode naming code", "POST", "/caskets/" + id + "/recode", `{"code":"x"}`, model.CodeUnknownField},
	} {
		if c, b := asUser(a, "", s.method, s.path, s.body, "If-Match", `"1"`); c == 200 || c == 201 || !strings.Contains(b, `"`+s.code+`"`) {
			t.Errorf("%s: %d %s, want a refusal %s", s.what, c, b, s.code)
		}
	}
	if c, b := asUser(a, "", "PUT", "/caskets/"+id, `{"name":"a","tag":"","seal":"s0"}`, "If-Match", `"1"`); c != 200 {
		t.Errorf("replace repeating the stored seal: %d %s, want 200", c, b)
	}
	if c, b := asUser(a, "", "POST", "/caskets/"+id+"/rewrap", `{}`, "If-Match", `"2"`); c != 200 {
		t.Fatalf("rewrap: %d %s", c, b)
	}
	if c, b := asUser(a, "", "PUT", "/caskets/"+id, `{"name":"b","tag":""}`, "If-Match", `"3"`); c != 200 || !strings.Contains(b, `"seal":"s0+"`) {
		t.Errorf("replace leaving seal out: %d %s, want 200 with the seal kept", c, b)
	}
}

// H4: a Hook's Writer that names another record's HookSet field with a new value fails the outer write, and so does z0.Do.
func TestH4AWriterOrADoCannotWriteAHookSetField(t *testing.T) {
	t.Parallel()
	a := lockerApp(t, "["+allowRow+"]")
	ctx := a.Context(t.Context())
	var id string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, err := tx.Create("casket", map[string]any{})
		id, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"w-create", "w-patch", "w-update"} {
		if c, b := asUser(a, "", "POST", "/caskets", `{"name":"`+name+`","tag":"`+id+`"}`); c != 422 || !strings.Contains(b, "hook_refused") {
			t.Errorf("the Writer's %s: %d %s, want the outer write refused (422 hook_refused)", name, c, b)
		}
	}
	for what, f := range map[string]func(Tx) error{
		"create": func(tx Tx) error { _, err := tx.Create("casket", map[string]any{"seal": "x"}); return err },
		"patch":  func(tx Tx) error { _, err := tx.Patch("casket", id, map[string]any{"seal": "x"}); return err },
		"update": func(tx Tx) error {
			_, err := tx.Update("casket", id, map[string]any{"name": "", "tag": "", "seal": "x"})
			return err
		},
	} {
		if err := Do(ctx, As(ann), f); err == nil || !strings.Contains(err.Error(), "seal") {
			t.Errorf("z0.Do %s naming seal: %v, want an error on seal", what, err)
		}
	}
}

// A Tally has an action close and an action rebase, and none that leads to the Default: a patch claim alone is a good declaration for it
// (a Chore's reopen leads to the Default, so New asks {chore, create} too).
type Tally struct{ Schema }

func (Tally) Fields() []Field {
	return []Field{String("ref").MaxLen(20).Default(""), Enum("stage").Values("open", "closed").Default("open")}
}
func (Tally) Actions() []Action {
	return []Action{Act("close").Sets("stage", "closed").From("open"), Act("rebase").Input("ref")}
}

func init() { rowsOf[reflect.TypeOf(Tally{})] = "[" + allowRow + "]" }

// Q-c2: a {tally, patch} claim takes every action of the resource, so each is Only for the effect too: ann's create born at close's To,
// or with rebase's Input, is refused.
func TestOnlyAPatchClaimGuardsTheEffectOfEveryAction(t *testing.T) {
	t.Parallel()
	_, o := plugHandler(Handler{Name: "tallies", Only: []Need{{"tally", OpPatch}}})
	w := worldOf(t, postgresApp, []Interface{Tally{}}, o, asAnnUnlessOwner)
	code, _, b := hdo(t, "POST", w.base+"/tallies", `{"stage":"closed"}`)
	wantBad(t, "ann's create born closed", code, b, model.CodeActionRefused)
	code, _, b = hdo(t, "POST", w.base+"/tallies", `{"ref":"x"}`)
	wantBad(t, "ann's create with ref", code, b, model.CodeImmutable)
	if code, _, b := hdo(t, "POST", w.base+"/tallies", `{}`); code != 201 {
		t.Errorf("ann's create: %d %s, want 201", code, b)
	}
}

// ---- p10 ----

// The tests of Lean P10 (z0-laws Z0laws/HookSetEdit.lean p10_reads, p10_hook_unread, p10_input_witness, the undeclared-keys scope of
// changedAll): a row that lists fields reads the write's edits alone (model.Resource.Edits): no HookSet field, no field or Input of the
// action it is the plain ask of; a changed key the resource does not declare is kept, so such a row refuses it.

// A Quire is the witness: seal is HookSet, shut moves stage, renote's Input is note, rewrap has none. Its Hook sets seal on a PATCH of the
// name "seal", the name on shut, renote's Input on rewrap, and a key no field declares on a PATCH of the name "extra".
type Quire struct{ Schema }

func (Quire) Fields() []Field {
	return []Field{String("name").MaxLen(20).Default(""), String("tag").MaxLen(20).Default(""), Enum("stage").Values("open", "shut").Default("open"),
		String("note").MaxLen(20).Default(""), String("seal").MaxLen(20).HookSet().Default("s0")}
}
func (Quire) Actions() []Action {
	return []Action{Act("shut").Sets("stage", "shut").From("open"), Act("renote").Input("note"), Act("rewrap")}
}
func (Quire) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		switch {
		case req.Op == OpPatch && req.Action == "" && rec["name"] == "seal":
			rec["seal"] = "s1"
		case req.Op == OpPatch && req.Action == "" && rec["name"] == "extra":
			rec["zzz"] = "1"
		case req.Action == "shut":
			rec["name"] = "by-shut"
		case req.Action == "rewrap":
			rec["note"] = "by-rewrap"
		}
		return nil
	}
}

// p10Rows allow a create and a read, the three actions, and a patch of name alone.
const p10Rows = `[{"key":"make","when":{"field":"$request.action","in":["create","get","list"]},"then":{"effect":"allow"}},` +
	`{"key":"acts","when":{"field":"$request.action","in":["shut","renote","rewrap"]},"then":{"effect":"allow"}},` +
	`{"key":"names","when":{"field":"$request.action","eq":"patch"},"then":{"effect":"allow","fields":["name"]}}]`

// Items 7 and 8: under a row that gives patch of [name], each write is answered by its edits alone.
func TestP10ARowOfFieldsReadsTheEditsAlone(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Quire{}}, FixtureTables([]byte(`[{"name":"allow-quire","resource":"quire","table":{"hit":"PRIORITY","outputs":[`+
		`{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":`+p10Rows+`}}]`)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	for _, s := range []struct {
		what, method, path, body string
		want                     int
	}{
		{"a PATCH of name whose Hook sets the HookSet seal", "PATCH", "", `{"name":"seal"}`, 200},
		{"shut, whose Hook edits name (its own field stage unread)", "POST", "/shut", `{}`, 200},
		{"renote, which changes its own Input note alone", "POST", "/renote", `{"note":"x"}`, 200},
		{"rewrap, whose Hook sets renote's Input: the plain ask of note", "POST", "/rewrap", `{}`, 403},
		{"a PATCH of tag", "PATCH", "", `{"tag":"x"}`, 403},
		{"a PATCH of name whose Hook adds a key no field declares (item 8)", "PATCH", "", `{"name":"extra"}`, 0},
	} {
		c, b := asUser(a, "", "POST", "/quires", `{}`)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		id := idOf(t, b)
		hs := []string{"If-Match", `"1"`}
		if s.method == "PATCH" {
			hs = append(hs, "Content-Type", "application/merge-patch+json")
		}
		c, b = asUser(a, "", s.method, "/quires/"+id+s.path, s.body, hs...)
		switch {
		case s.want == 0 && c < 400: // refused, whatever refuses it (the engine's unknown_field, before any row), and nothing of it stored
			t.Errorf("%s: %d %s, want it refused", s.what, c, b)
		case s.want != 0 && c != s.want:
			t.Errorf("%s: %d %s, want %d", s.what, c, b, s.want)
		}
		if _, got := asUser(a, "", "GET", "/quires/"+id, ""); strings.Contains(got, "zzz") {
			t.Errorf("%s: the undeclared key was stored: %s", s.what, got)
		}
	}
}
