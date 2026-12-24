// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
)

// ---- errors ----

// lines are where each declaration below put its builder: a Fields method records the line after its own Caller call. The tests
// run in parallel, so the map is read and written under its lock.
var (
	linesMu sync.Mutex
	lines   = map[string]int{}
)

func mark(name string) {
	_, _, l, _ := runtime.Caller(1)
	linesMu.Lock()
	defer linesMu.Unlock()
	lines[name] = l + 1
}

func line(name string) int {
	linesMu.Lock()
	defer linesMu.Unlock()
	return lines[name]
}

type typoA struct{ Schema }
type typoB struct{ Schema }
type typoC struct{ Schema }
type typoD struct{ Schema }

func (typoA) Fields() []Field {
	mark("a")
	return []Field{String("a").Min(1)}
}

func (typoB) Fields() []Field {
	mark("b")
	return []Field{Int("b").Sort().Optional()}
}

func (typoC) Fields() []Field {
	mark("c")
	return []Field{String("c").Values("x")}
}

func (typoD) Fields() []Field {
	mark("d")
	return []Field{Enum("d")}
}

// Four typos in four types give four lines in one run, each at the line of its own builder.
func TestEveryTypoIsReportedAtItsLine(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{typoA{}, typoB{}, typoC{}, typoD{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	for i, name := range []string{"a", "b", "c", "d"} {
		want := fmt.Sprintf("errors_test.go:%d: resource \"typo%s\": field \"%s\"", line(name), name, name)
		if len(got) != 4 || !strings.HasPrefix(got[i], want) {
			t.Fatalf("line %d: want prefix %q in\n%s", i, want, err)
		}
	}
}

type manyFaults struct{ Schema }

func (manyFaults) Fields() []Field {
	mark("m1")
	return []Field{
		String("x"),
		String("x"),
		String("id"),
		Enum("e").Values("p", "q").Default("z"),
	}
}

// A duplicate, a reserved name and an Enum default outside its list come in the same run.
func TestDuplicateReservedAndEnumDefaultTogether(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{manyFaults{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	l := line("m1")
	for i, want := range []string{
		fmt.Sprintf("errors_test.go:%d: resource \"many_faults\": field \"x\" is duplicated", l+2),
		fmt.Sprintf("errors_test.go:%d: resource \"many_faults\": field \"id\" is duplicated or reserved", l+3),
		fmt.Sprintf("errors_test.go:%d: resource \"many_faults\": field \"e\": the Default \"z\"", l+4),
	} {
		if len(got) != 3 || !strings.HasPrefix(got[i], want) {
			t.Fatalf("line %d: want prefix %q in\n%s", i, want, err)
		}
	}
}

type oddPlural struct{ Schema }

func (oddPlural) Plural() string { return "Odd Plural" }
func (oddPlural) Fields() []Field {
	mark("op")
	return []Field{String("a")}
}

// A fault of the resource itself is at its Fields method, and a fault found across resources is at the later one; the
// faults come in the order of their lines, whichever resource they belong to.
func TestAResourceFaultIsAtItsFieldsMethod(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{oddPlural{}, typoA{}, typoA{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	first := fmt.Sprintf("errors_test.go:%d: resource \"typoa\": name or plural", line("a")-2)
	if len(got) != 4 || !strings.HasPrefix(got[0], first) || !strings.HasPrefix(got[3], fmt.Sprintf("errors_test.go:%d: resource \"odd_plural\": plural", line("op")-2)) {
		t.Fatalf("\n%s", err)
	}
}

// The place of a builder is where the user called it, whichever builder it is.
func TestABuilderKnowsItsPlace(t *testing.T) {
	t.Parallel()
	_, file, line, _ := runtime.Caller(0)
	for i, b := range []*FieldBuilder{
		String("a"),
		Int("a"),
		Bool("a"),
		Time("a"),
		Email("a"),
		Phone("a"),
		URL("a"),
		Domain("a"),
		Enum("a"),
	} {
		if b.pos != (pos{file, line + 2 + i}) {
			t.Errorf("builder %d: %v, want %s:%d", i, b.pos, file, line+2+i)
		}
	}
}

func TestPosAsGoReportsIt(t *testing.T) {
	t.Parallel()
	_, file, _, _ := runtime.Caller(0)
	if s := (pos{file, 7}).String(); s != "errors_test.go:7" {
		t.Errorf("below the working directory: %q", s)
	}
	if s := (pos{"/elsewhere/x/order.go", 9}).String(); s != "order.go:9" {
		t.Errorf("outside it: %q", s)
	}
	if s := (pos{}).String(); s != "" {
		t.Errorf("no place: %q", s)
	}
}

// Run prints each problem on a line of its own and exits 1.
func TestRunPrintsEveryProblemOnItsOwnLine(t *testing.T) {
	t.Parallel()
	var out, errb bytes.Buffer
	if c := run(context.Background(), nil, pgEnv(t, []Interface{typoA{}, typoB{}, nilField{}}), nil, &out, &errb, []Interface{typoA{}, typoB{}, nilField{}}, allowAllSeed([]Interface{typoA{}, typoB{}, nilField{}})...); c != 1 {
		t.Errorf("exit %d", c)
	}
	if n := strings.Count(errb.String(), "\n"); n != 3 {
		t.Errorf("%d lines:\n%s", n, errb.String())
	}
}

type seven struct{ Schema }

// Fields lines up seven mistakes, one builder to a line; the test reads the line numbers from this slice.
func (seven) Fields() []Field {
	mark("seven")
	return []Field{
		String("a").Min(1),
		Int("b").Sort().Optional(),
		String("c").Values("x"),
		Enum("d"),
		String("e").Filter(),
		String("f").Unique().MaxLen(900),
		Int("g").Default("no"),
	}
}

// A file with seven mistakes reports seven, once each, in the order of its lines.
func TestSevenMistakesAreSevenLines(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{seven{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	if len(got) != 7 {
		t.Fatalf("%d lines, want 7:\n%s", len(got), err)
	}
	for i, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		want := fmt.Sprintf("errors_test.go:%d: resource \"seven\": field \"%s\"", line("seven")+1+i, name)
		if !strings.HasPrefix(got[i], want) {
			t.Errorf("line %d: want prefix %q in %q", i, want, got[i])
		}
	}
}

type wrongPlural struct{ Schema }

func (wrongPlural) Plural() []string { return nil }
func (wrongPlural) Fields() []Field  { return []Field{String("a")} }

type wrongEdges struct{ Schema }

func (wrongEdges) Edges() []*EdgeBuilder { return nil }
func (wrongEdges) Fields() []Field       { return []Field{String("a")} }

type sigIndexes struct{ Schema }

func (sigIndexes) Indexes() []string { return nil }
func (sigIndexes) Fields() []Field   { return []Field{String("a")} }

type sigWriters struct{ Schema }

func (sigWriters) Writers() int    { return 0 }
func (sigWriters) Fields() []Field { return []Field{String("a")} }

type sigMoves struct{ Schema }

func (sigMoves) Actions() []string { return nil }
func (sigMoves) Fields() []Field   { return []Field{String("a")} }

type twoFaults struct{ Schema }

func (twoFaults) HighImpact() []Op { return nil }
func (twoFaults) Writers() int     { return 0 }
func (twoFaults) Fields() []Field  { return []Field{String("a")} }

// Two faults of one resource are at one line, so they come in the order of the code: a method of the wrong signature
// (the table optionalMethods) before a fault of the value a right method returns. The texts do not change with the order.
func TestTwoFaultsOfOneResourceComeInTheOrderOfTheCode(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{twoFaults{}})
	if err == nil {
		t.Fatal("no error")
	}
	got := strings.Split(err.Error(), "\n")
	if len(got) != 2 || !strings.Contains(got[0], "Writers is func") || !strings.Contains(got[1], "HighImpact() names no operation") {
		t.Fatalf("\n%s", err)
	}
}

// Plural or Edges with another signature than the documented one is a fault, not a method that is silently left out.
func TestAMethodWithTheWrongSignatureIsAFault(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s    Interface
		want string
	}{
		{wrongPlural{}, `resource "wrong_plural": Plural is func(*z0.wrongPlural) []string (receiver first), want func (wrongPlural) Plural() string`},
		{wrongEdges{}, `resource "wrong_edges": Edges is func(*z0.wrongEdges) []*z0.EdgeBuilder (receiver first), want func (wrongEdges) Edges() []z0.Edge`},
		{sigIndexes{}, `resource "sig_indexes": Indexes is func(*z0.sigIndexes) []string (receiver first), want func (sigIndexes) Indexes() []z0.Index`},
		{sigWriters{}, `resource "sig_writers": Writers is func(*z0.sigWriters) int (receiver first), want func (sigWriters) Writers() bool`},
		{sigMoves{}, `resource "sig_moves": Actions is func(*z0.sigMoves) []string (receiver first), want func (sigMoves) Actions() []z0.Action`},
	} {
		_, err := resources([]Interface{tc.s})
		if err == nil || !strings.HasSuffix(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "errors_test.go:") {
			t.Errorf("%T: %v", tc.s, err)
		}
	}
}

// ---- code ----

// Code reads the code of a refusal of a Tx's write: unknown_reference for an edge that names a record that is not there, "" for the usual invalid
// body (it has no code of its own), and "" for any other error, nil included.
func TestCodeIsTheCodeOfAnInvalidBody(t *testing.T) {
	t.Parallel()
	ctx := referencedApp(t, []Interface{NamedNode{}})
	write := func(rec map[string]any) error {
		return Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Create("named_node", rec); return err })
	}
	err := write(map[string]any{"parent_id": model.NewID()})
	if !errors.Is(err, ErrInvalid) || Code(err) != "unknown_reference" {
		t.Errorf("a reference to no record: %v, code %q, want ErrInvalid and unknown_reference", err, Code(err))
	}
	err = write(map[string]any{"nope": 1})
	if !errors.Is(err, ErrInvalid) || Code(err) != "" {
		t.Errorf("an unknown member: %v, code %q, want ErrInvalid and no code", err, Code(err))
	}
	if c := Code(ErrNotFound); c != "" {
		t.Errorf("Code(ErrNotFound) = %q, want empty", c)
	}
	if c := Code(nil); c != "" {
		t.Errorf("Code(nil) = %q, want empty", c)
	}
}

// ---- database_refused ----

// An Posting is a line of a ledger; its rules are in the database (docs/schema.md, "Rules in the database").
type Posting struct{ Schema }

func (Posting) Fields() []Field {
	return []Field{Int("account"), Int("period"), Int("amount"), String("pin").Secret()}
}

// refusalServer serves Posting over PostgreSQL with the SQL block of the doc, plus rules that only the test has: a CHECK on the table itself
// (its Detail is the row, the Secret too), a trigger that puts the Secret in the DETAIL and HINT of its RAISE, and one that raises another class.
func refusalServer(t *testing.T) (url string, logs *logBuffer) {
	t.Helper()
	doc, err := os.ReadFile("docs/schema.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```sql\n(CREATE SCHEMA ledger;.*?)```").FindSubmatch(doc)
	if m == nil {
		t.Fatal("docs/schema.md has no sql block starting CREATE SCHEMA ledger;")
	}
	rs, err := resources([]Interface{Posting{}})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), fromDDL(t, ddl, string(m[1]), `
ALTER TABLE postings ADD CONSTRAINT amount_small CHECK (amount < 1000000);
CREATE FUNCTION postings_extra() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF NEW.amount = 777 THEN RAISE EXCEPTION 'seven is refused' USING DETAIL = NEW.pin, HINT = NEW.pin; END IF;
  IF NEW.amount = 666 THEN RAISE EXCEPTION 'broken' USING ERRCODE = 'XX000', DETAIL = NEW.pin; END IF;
  IF NEW.amount = 888 THEN PERFORM ('9999999999999999999' || NEW.account)::bigint; END IF;
  RETURN NEW; END $$;
CREATE TRIGGER postings_extra BEFORE INSERT OR UPDATE ON postings FOR EACH ROW EXECUTE FUNCTION postings_extra();
CREATE FUNCTION postings_balanced() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF NEW.amount = 555 THEN RAISE EXCEPTION 'the ledger does not balance' USING DETAIL = NEW.pin; END IF;
  RETURN NEW; END $$;
CREATE CONSTRAINT TRIGGER postings_balanced AFTER INSERT ON postings DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION postings_balanced();`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store, err := postgres.New(t.Context(), pool, rs)
	if err != nil {
		t.Fatal(err)
	}
	store.Keys = testKeys // the pin is sealed: a DETAIL that quotes NEW.pin quotes its seal
	h, err := newHandler(rs, store, newConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	logs = &logBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return ts.URL, logs
}

func rawSend(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if method == "PATCH" {
		req.Header.Set("Content-Type", "application/merge-patch+json")
		req.Header.Set("If-Match", `"1"`)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func posting(account, period, amount int) string {
	return fmt.Sprintf(`{"account":%d,"period":%d,"amount":%d,"pin":%q}`, account, period, amount, pin)
}

// A rule of the database that refuses a write (a RAISE EXCEPTION of a trigger, a CHECK) is a 422 database_refused whose detail is the
// author's message or the constraint's name, in REST, in /batch and in MCP; neither the answer nor the log holds the row (a Secret of
// it), and any other class of error is a 500 with its text in the log only.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestADatabaseRefusalIsA422(t *testing.T) {
	url, logs := refusalServer(t)
	refused := func(what string, code int, body, detail string) {
		t.Helper()
		var p struct{ Code, Detail string }
		if err := json.Unmarshal([]byte(body), &p); err != nil || code != 422 || p.Code != "database_refused" || p.Detail != detail {
			t.Errorf("%s: %d %s, want 422 database_refused %q", what, code, body, detail)
		}
	}
	c, b := rawSend(t, "POST", url+"/postings", posting(1, 202512, 5))
	refused("a closed period", c, b, "the period is closed")
	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, -5))
	refused("a balance below 0", c, b, "balance_not_negative")
	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, 2000000))
	refused("a CHECK on the table, its Detail is the row", c, b, "amount_small")
	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, 777))
	refused("a message with a Detail and a Hint", c, b, "seven is refused")
	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, 888)) // PostgreSQL's words quote the text: '99999999999999999991'
	if refused("a cast of a text out of range", c, b, "a number is out of range of its column"); strings.Contains(b, "9999") {
		t.Errorf("the answer to a cast out of range echoes the text: %s", b)
	}

	c, b = rawSend(t, "POST", url+"/postings", posting(1, 202601, 555))
	refused("a deferred constraint trigger, at COMMIT", c, b, "the ledger does not balance")
	c, b = rawSend(t, "POST", url+"/postings", posting(2, 202601, 10))
	if c != 201 {
		t.Fatalf("a good entry: %d %s", c, b)
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(b), &rec)
	c, b = rawSend(t, "PATCH", url+"/postings/"+rec.ID, `{"amount":777}`)
	refused("a patch", c, b, "seven is refused")
	c, b = rawSend(t, "PATCH", url+"/postings/"+rec.ID, `{"amount":2000000}`)
	refused("a patch against the CHECK", c, b, "amount_small")

	// another class: 500, the text in the log only
	c, b = rawSend(t, "POST", url+"/postings", posting(3, 202601, 666))
	if c != 500 || !strings.Contains(b, `"internal_error"`) || strings.Contains(b, "broken") {
		t.Errorf("another class: %d %s, want 500 internal_error without the message", c, b)
	}
	if !strings.Contains(logs.String(), "broken") {
		t.Errorf("the message of a 500 is not in the log: %s", logs)
	}

	// /batch: the failing operation fails the batch, with its index, and the first one is not written
	c, b = rawSend(t, "POST", url+"/batch", `{"operations":[{"resource":"postings","op":"create","body":`+posting(4, 202601, 10)+`},{"resource":"postings","op":"create","body":`+posting(4, 202512, 10)+`}]}`)
	var bp struct {
		Code, Detail string
		Errors       []struct {
			Code, Detail string
			Index        int
		}
	}
	if err := json.Unmarshal([]byte(b), &bp); err != nil || c != 422 || bp.Code != "database_refused" || bp.Detail != "the period is closed" ||
		len(bp.Errors) != 1 || bp.Errors[0].Index != 1 || bp.Errors[0].Code != "database_refused" {
		t.Errorf("batch: %d %s, want 422 database_refused at index 1", c, b)
	}

	// a refusal at COMMIT names no operation: the same 422, with no index
	c, b = rawSend(t, "POST", url+"/batch", `{"operations":[{"resource":"postings","op":"create","body":`+posting(6, 202601, 555)+`}]}`)
	if refused("batch at commit", c, b, "the ledger does not balance"); strings.Contains(b, `"index"`) {
		t.Errorf("a refusal at COMMIT names an operation: %s", b)
	}

	// MCP
	cs := mcpSession(t, url+"/mcp")
	text, _ := tool(t, cs, "run", map[string]any{"href": hrefOf(t, cs, "/postings"), "control": "create",
		"input": map[string]any{"account": 5, "period": 202512, "amount": 1, "pin": pin}})
	if !strings.Contains(text, `"status":422`) || !strings.Contains(text, "database_refused") || !strings.Contains(text, "the period is closed") {
		t.Errorf("mcp: %s, want 422 database_refused", text)
	}

	if out := logs.String(); strings.Contains(out, pin) || strings.Contains(out, "Failing row") {
		t.Errorf("the log holds the row: %s", out)
	}
	if strings.Contains(b, pin) || strings.Contains(text, pin) {
		t.Error("an answer holds the Secret")
	}
	if c, b := rawSend(t, "GET", url+"/postings", ""); c != 200 || strings.Count(b, `"account"`) != 1 {
		t.Errorf("the postings after the refusals: %d %s, want the one good entry", c, b)
	}
}

// ---- panic_value ----

// The value a handler or a verifier panics with may hold what the app holds (a token, a record): it reaches an error, a row and a log by its
// type only. (The analyzer panicvalue of internal/z0vet keeps every recover of the module so.)
const panicSecret = "tok-SECRET-4711"

// A handler that panics: the error of the call, which the runner logs and stores, names the handler and the type of the value, never the value.
func TestAHandlerPanicNamesTheTypeNotTheValue(t *testing.T) {
	t.Parallel()
	err := callHandler(context.Background(), Handler{Name: "charge", Func: func(context.Context, http.Handler, Event) error { panic(panicSecret) }}, nil, Event{})
	if err == nil || !strings.Contains(err.Error(), "handler charge:") || !strings.Contains(err.Error(), "panicked") || !strings.Contains(err.Error(), "string") {
		t.Fatalf("the error of a panicking handler: %v", err)
	}
	if strings.Contains(err.Error(), panicSecret) {
		t.Errorf("the error holds the value of the panic: %v", err)
	}
}

// The same panic, with PostgreSQL: the row of the outbox a handler fails on holds the type of the value in last_error, never the value.
//
//testhygiene:serial writes doSeen, package state other tests share
func TestAHandlerPanicIsStoredAsItsTypeInLastError(t *testing.T) {
	boom := Handler{Name: "boom", Attempts: 1, Resources: []string{"do_note"}, Func: func(context.Context, http.Handler, Event) error { panic(panicSecret) }}
	a, pool := doApp(t, withHandler(boom))
	if err := Do(a.carry(t.Context()), As(ann), func(tx Tx) error {
		_, err := tx.Create("do_note", map[string]any{"body": "a"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var status, last string
	until(t, "the row is dead", func() bool {
		var lerr *string
		if err := pool.QueryRow(t.Context(), `SELECT status, last_error FROM z0_outbox WHERE handler = 'boom'`).Scan(&status, &lerr); err != nil || lerr == nil {
			return false
		}
		last = *lerr
		return status == model.MsgDead
	})
	if strings.Contains(last, panicSecret) || !strings.Contains(last, "string") || !strings.Contains(last, "handler boom:") {
		t.Errorf("last_error is %q: want the handler and the type of the value, never the value", last)
	}
}

// A verifier that panics with the token in its value: the error of the call, which reaches a log, no longer holds it.
func TestAVerifierPanicNamesTheTypeNotTheToken(t *testing.T) {
	t.Parallel()
	a := authConfig{verify: func(_ context.Context, token string) (Principal, error) { panic("bad token " + token) }}
	_, err := a.call(t.Context(), panicSecret)
	if err == nil || !strings.Contains(err.Error(), errPanic.Error()) || !strings.Contains(err.Error(), "string") {
		t.Fatalf("the error of a panicking verifier: %v", err)
	}
	if strings.Contains(err.Error(), panicSecret) {
		t.Errorf("the error holds the token: %v", err)
	}
}

// ---- problem_host ----

// The Host and Origin check answers before the router, so the table of problem codes is compared with it here: the code and the status
// the server answers are the row's.
func TestTheProblemTableHasTheHostAndOriginRows(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Memo{}})
	table := map[string]rest.Problem{}
	for _, p := range rest.ProblemTable() {
		table[p.Code] = p
	}
	for _, c := range []struct{ code, host, origin string }{
		{"invalid_host", "evil.example", ""},
		{"invalid_origin", "localhost", "https://evil.example"},
	} {
		r := httptest.NewRequest("POST", "/memos", strings.NewReader("{}"))
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		var p struct{ Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &p)
		if row, ok := table[c.code]; !ok || p.Code != c.code || w.Code != row.Status {
			t.Errorf("%s: the server answered %d %q, the row is %+v", c.code, w.Code, p.Code, row)
		}
	}
}
