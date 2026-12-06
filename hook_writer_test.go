// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A Voucher is submitted by a move whose hook writes two ledger lines through the Writer.
type Voucher struct{ Schema }

func (Voucher) Fields() []Field {
	return []Field{Enum("status").Values("draft", "submitted").Default("draft"), String("memo").MaxLen(20).Default("")}
}
func (Voucher) Moves() []Move { return []Move{MoveTo("submit", "status", "submitted").From("draft")} }
func (Voucher) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Move != "submit" {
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
		note(func() { noted.moves = append(noted.moves, req.Move) })
		if rec["memo"] == "bad" {
			return errors.New("a bad line")
		}
		return nil
	}
}

// writerServer serves the schemas on the memory store or on PostgreSQL.
func writerServer(t *testing.T, pg bool, schemas ...Interface) string {
	t.Helper()
	var h http.Handler
	if pg {
		rs, err := resources(schemas)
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
		if h, err = newHandler(rs, store, newConfig(nil)); err != nil {
			t.Fatal(err)
		}
	} else {
		a, err := New(schemas, append(allowAllSeed(schemas), InMemory())...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		h = a
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL
}

// A submit writes its two ledger lines in the transaction of the submit: both are there after it, and the answer is the invoice as a
// GET shows it. A line the hook of the ledger refuses fails the submit with that text: the invoice stays a draft and no line is kept.
func TestAHookWritesThroughTheWriterAtomically(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			url := writerServer(t, pg, Voucher{}, VoucherLine{})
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
		})
	}
}

// An agent runs the submit by its control: the lines of the hook are written in the same call, and a line the ledger refuses is the
// 422 of the run, with no line kept.
func TestAnAgentSubmitsThroughMCPAndTheHookWritesItsLines(t *testing.T) {
	url := writerServer(t, false, Voucher{}, VoucherLine{})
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

// A Driver is a record whose hook does the write its mode names through the Writer: the cases found by the review of the Writer.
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
func (Berth) Moves() []Move { return []Move{MoveTo("finish", "state", "done").From("new")} }

// A Gauge notes what its Hook is told of the write that asked for it.
type Gauge struct{ Schema }

func (Gauge) Fields() []Field {
	return []Field{String("a").MaxLen(10).Default(""), String("b").MaxLen(10).Default("")}
}
func (Gauge) Hook() Hook {
	return func(_ context.Context, req Request, _ map[string]any) error {
		if o := req.Outer; o != nil && req.Op == OpCreate {
			note(func() {
				noted.seen = append(noted.seen, fmt.Sprintf("move=%s old=%v new=%v", o.Move, o.Old["status"], o.New["status"]))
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
func (Chit) Moves() []Move { return []Move{MoveTo("close", "status", "done").From("draft")} }
func (Chit) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Move != "close" {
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
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) { f(t, writerServer(t, pg, fixSchemas...)) })
	}
}

// A raw PATCH that makes the edge is the move for the Hook as it is for the Rule: the submit writes its two lines.
func TestARawPatchOfAnEdgeRunsTheHookOfTheMove(t *testing.T) {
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
		if req.Op == OpDelete || req.Op == OpRestore { // a delete and a restore write nothing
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

// The Writer answers ErrNoWriter in a delete hook, a restore hook and after the hook returned, in a Rule and in a plain context.
func TestTheWriterOfAnythingButAWritingHookAnswersErrNoWriter(t *testing.T) {
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		note(func() { noted.errs = nil })
		id := partID(t, as(t, u, "ann", "POST", "/probes", `{"mode":"keep"}`, 201))
		as(t, u, "ann", "DELETE", "/probes/"+id, "", 204, "If-Match", `"1"`)
		as(t, u, "ann", "POST", "/probes/"+id+"/restore", "", 200, "If-Match", `"2"`)
		note(func() {
			if len(noted.errs) != 2 || !errors.Is(noted.errs[0], ErrNoWriter) || !errors.Is(noted.errs[1], ErrNoWriter) {
				t.Errorf("delete and restore hooks: %v, want two ErrNoWriter", noted.errs)
			}
			if _, err := noted.kept.Create("tick", map[string]any{}); !errors.Is(err, ErrNoWriter) {
				t.Errorf("a Writer kept after the call: %v", err)
			}
		})
		if _, err := WriterFrom(context.Background()).Create("tick", nil); !errors.Is(err, ErrNoWriter) {
			t.Errorf("a plain context: %v", err)
		}
		if got := ticks(t, u); got != 0 {
			t.Errorf("%d ticks written", got)
		}
	})
}

// Update, Patch, Delete and Restore of a hook reach the record through the operations of a client; an absent record is a 404 for the whole write.
func TestAHookUpdatesPatchesDeletesAndRestoresThroughTheWriter(t *testing.T) {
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
func (Slip) Moves() []Move { return []Move{MoveTo("submit", "status", "submitted").From("draft")} }
func (Slip) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Move != "submit" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("slip_line", map[string]any{"slip_id": rec["id"]})
		return err
	}
}

type SlipLine struct{ Schema }

func (SlipLine) Fields() []Field { return []Field{String("memo").MaxLen(10).Default("")} }
func (SlipLine) Edges() []Edge   { return []Edge{To("slip", Slip{})} }

// onSlipRule serves Slip by a rule that allows all, and SlipLine by one that allows a write only through a submit: Request.Outer, which
// no row field says, so the test goes with S32 and the Go Rule API.
var onSlipRule = WithRules(func(resource string) Rule {
	if resource == "slip" {
		return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
	}
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op == OpGet || req.Op == OpList {
			return Allow(), nil
		}
		if req.Outer != nil && req.Outer.Resource == "slip" && req.Outer.Move == "submit" {
			return Allow(), nil
		}
		return Deny(), nil
	}
})

// A ledger Rule that allows a line only through a submit refuses a direct POST and accepts the submit; the Rule sees the outer write.
func TestARuleCanAllowALineOnlyThroughASubmit(t *testing.T) {
	onEachStoreRuled(t, []Interface{Slip{}, SlipLine{}}, onSlipRule, func(t *testing.T, u string, _ model.Store, _ string) {
		id := partID(t, as(t, u, "ann", "POST", "/slips", `{}`, 201))
		as(t, u, "ann", "POST", "/slip_lines", `{"slip_id":"`+id+`"}`, 403)
		as(t, u, "ann", "POST", "/slips/"+id+"/submit", "", 200, "If-Match", `"1"`)
		list := as(t, u, "ann", "GET", "/slip_lines", "", 200)
		if got := strings.Count(list, `"memo"`); got != 1 {
			t.Errorf("%d lines after the submit, want 1", got)
		}
		_, rest, _ := strings.Cut(list, `"id":"`)
		line, _, _ := strings.Cut(rest, `"`)
		// the example as the docs show it: a line is not written directly, whatever the verb
		as(t, u, "ann", "PATCH", "/slip_lines/"+line, `{"memo":"x"}`, 403, "If-Match", `"1"`)
		as(t, u, "ann", "PUT", "/slip_lines/"+line, `{"slip_id":"`+id+`","memo":"x"}`, 403, "If-Match", `"1"`)
		as(t, u, "ann", "DELETE", "/slip_lines/"+line, "", 403, "If-Match", `"1"`)
	})
}

// The token of a clerk holds the scope of the slip and not that of its line: the submit is refused with the scope it lacks, as the
// line alone would be, and nothing is written.
func TestAnInnerWriteNeedsTheScopeOfItsOwnResource(t *testing.T) {
	v := func(_ context.Context, tok string) (Principal, error) {
		scopes := []string{"slips:create", "slips:read", "slips:submit"}
		if tok == "full" {
			scopes = append(scopes, "slip_lines:create")
		}
		return Principal{Actor: tok, Scopes: scopes, Audience: bothAud, CheckScopes: true}, nil
	}
	f := newAuth(t, v, []Interface{Slip{}, SlipLine{}}, allowTables(Slip{}, SlipLine{})...)
	do := func(tok, method, path, body string, h ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "localhost"
		req.Header.Set("Authorization", "Bearer "+tok)
		for i := 0; i+1 < len(h); i += 2 {
			req.Header.Set(h[i], h[i+1])
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, req)
		return w
	}
	w := do("clerk", "POST", "/slips", `{}`, "Content-Type", "application/json")
	id := partID(t, w.Body.String())
	w = do("clerk", "POST", "/slips/"+id+"/submit", "", "If-Match", `"1"`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"insufficient_scope"`) || !strings.Contains(w.Body.String(), "slip_lines:create") {
		t.Fatalf("submit without the line's scope: %d %s", w.Code, w.Body)
	}
	if b := do("full", "GET", "/slips/"+id, "").Body.String(); !strings.Contains(b, `"draft"`) {
		t.Errorf("the slip after the refusal: %s", b)
	}
	if w = do("full", "POST", "/slips/"+id+"/submit", "", "If-Match", `"1"`); w.Code != 200 {
		t.Errorf("submit with both scopes: %d %s", w.Code, w.Body)
	}
}

// Carton is sealed by a move whose hook writes an item, a part of the carton: the item's write bumps the carton.
type Carton struct{ Schema }

func (Carton) Fields() []Field {
	return []Field{Enum("state").Values("open", "sealed").Default("open")}
}
func (Carton) Moves() []Move { return []Move{MoveTo("seal", "state", "sealed").From("open")} }
func (Carton) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Move != "seal" {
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
	onEachStoreAs(t, []Interface{Carton{}, CartonItem{}}, func(t *testing.T, u string, _ model.Store, _ string) {
		id := partID(t, as(t, u, "ann", "POST", "/cartons", `{}`, 201))
		_, tag, body := saleCall(t, "POST", u+"/cartons/"+id+"/seal", `"1"`, "")
		if _, got, _ := saleCall(t, "GET", u+"/cartons/"+id, "", ""); got != tag || versionOf(t, body) != 3 || tag != `"3"` {
			t.Errorf("answer %s tag %s, a GET has %s: want version 3 and equal tags", body, tag, got)
		}
	})
}

// The inner write is not the move of the outer: its hook sees no move, and its event names none.
func TestTheInnerWriteDoesNotInheritTheMoveOfTheOuter(t *testing.T) {
	note(func() { noted.moves = nil })
	s := &sink{}
	_, ts := memoryApp(t, []Interface{Voucher{}, VoucherLine{}}, WithHandler(th("h1", s.handle)), quick)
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
	es := s.ops(t, "create", "patch", "create", "create")
	if es[1].Move != "submit" || es[2].Move != "" || es[3].Move != "" {
		t.Errorf("actions %q %q %q", es[1].Move, es[2].Move, es[3].Move)
	}
}

// Each inner write has its event, in the commit of the outer and with its request id; a refused submit leaves none.
func TestEveryInnerWriteHasItsEventWithTheRequestOfTheOuter(t *testing.T) {
	s := &sink{}
	_, ts := memoryApp(t, []Interface{Voucher{}, VoucherLine{}}, WithHandler(th("h2", s.handle)), quick)
	_, tag, b := saleCall(t, "POST", ts.URL+"/vouchers", "", `{}`)
	saleCall(t, "POST", ts.URL+"/vouchers/"+idOf(t, b)+"/submit", tag, "")
	_, tag, b = saleCall(t, "POST", ts.URL+"/vouchers", "", `{"memo":"bad"}`)
	if c, _, _ := saleCall(t, "POST", ts.URL+"/vouchers/"+idOf(t, b)+"/submit", tag, ""); c != 422 {
		t.Fatalf("a refused submit: %d", c)
	}
	es := s.ops(t, "create", "patch", "create", "create", "create")
	if es[1].RequestID == "" || es[2].RequestID != es[1].RequestID || es[3].RequestID != es[1].RequestID || es[4].RequestID == es[1].RequestID {
		t.Errorf("request ids %q %q %q %q", es[1].RequestID, es[2].RequestID, es[3].RequestID, es[4].RequestID)
	}
	if es[2].Resource != "voucher_line" || es[3].Resource != "voucher_line" {
		t.Errorf("resources %q %q", es[2].Resource, es[3].Resource)
	}
}

// A tick written at one level and again below it, 600 and 600 ticks at two levels, and one id in two spellings are refused on the
// chain of the client's write, not on the chain of each level.
func TestTheChainAndTheCountAreOneForAllTheLevelsAndSpellings(t *testing.T) {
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
func (Latch) Moves() []Move { return []Move{MoveTo("open", "state", "open").From("shut")} }
func (Latch) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Move != "open" {
			return nil
		}
		return WriterFrom(ctx).Patch("tick", rec["target"].(string), map[string]any{"note": "p"})
	}
}

// The move the route asks for is the outer's: an inner patch of another record is judged as a patch, not as that move.
func TestTheInnerPatchIsNotJudgedAsTheMoveOfTheOuter(t *testing.T) {
	onEachStoreAs(t, []Interface{Latch{}, Tick{}}, func(t *testing.T, u string, _ model.Store, _ string) {
		tick := partID(t, as(t, u, "ann", "POST", "/ticks", `{"note":"o"}`, 201))
		id := partID(t, as(t, u, "ann", "POST", "/latches", `{"target":"`+tick+`"}`, 201))
		as(t, u, "ann", "POST", "/latches/"+id+"/open", "", 200, "If-Match", `"1"`)
		if b := as(t, u, "ann", "GET", "/ticks/"+tick, "", 200); !strings.Contains(b, `"p"`) {
			t.Errorf("tick %s: not patched", b)
		}
	})
}

// Rim: a patch with the mode a creates a rim of the mode b, which creates two entries.
type Rim struct{ Schema }

func (Rim) Fields() []Field {
	return []Field{String("mode").MaxLen(10).Default(""), String("tag").MaxLen(10).Default("")}
}
func (Rim) Writers() bool { return true }
func (Rim) Hook() Hook {
	return func(ctx context.Context, _ Request, rec map[string]any) error {
		w := WriterFrom(ctx)
		switch rec["mode"] {
		case "a":
			_, err := w.Create("rim", map[string]any{"mode": "b", "tag": "t2"})
			return err
		case "b":
			for range 2 {
				if _, err := w.Create("rim_entry", map[string]any{}); err != nil {
					return err
				}
			}
		}
		return nil
	}
}

// RimEntry: its Rule notes the two writes above it as it sees them, then changes them (Request.Outer and Writers: the Go Rule API,
// which S32 deletes with this test). Rim's rule allows all.
type RimEntry struct{ Schema }

func (RimEntry) Fields() []Field { return []Field{String("x").MaxLen(10).Default("")} }

var onRimRule = WithRules(func(resource string) Rule {
	if resource == "rim" {
		return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
	}
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Op != OpCreate || req.Outer == nil || req.Outer.Outer == nil {
			return Allow(), nil
		}
		o, oo := req.Outer, req.Outer.Outer
		_, hasW := oo.Old[model.WritersField]
		note(func() {
			noted.seen = append(noted.seen, fmt.Sprintf("%v/%v/%d/%v", o.New["tag"], oo.New["tag"], len(oo.Writers), hasW))
		})
		o.New["tag"], oo.New["tag"] = "X", "Y"
		return Allow(), nil
	}
})

// A Rule sees the writes above it as their own Rules saw them (the writers set apart, in Writers), and what it changes in them is
// not seen by the next Rule.
func TestARuleSeesTheOuterWritesAsTheirRulesDidAndCannotChangeThem(t *testing.T) {
	onEachStoreRuled(t, []Interface{Rim{}, RimEntry{}}, onRimRule, func(t *testing.T, u string, _ model.Store, _ string) {
		note(func() { noted.seen = nil })
		id := partID(t, as(t, u, "ann", "POST", "/rims", `{}`, 201))
		as(t, u, "ann", "PATCH", "/rims/"+id, `{"mode":"a","tag":"t1"}`, 200, "If-Match", `"1"`)
		note(func() {
			if want := []string{"t2/t1/1/false", "t2/t1/1/false"}; len(noted.seen) != 2 || noted.seen[0] != want[0] || noted.seen[1] != want[1] {
				t.Errorf("the Rules saw %q, want %q", noted.seen, want)
			}
		})
	})
}

// The id Create answers is the id of the record it stores: a leaf that hangs from it is accepted.
func TestTheIdCreateAnswersIsTheIdOfTheStoredRecord(t *testing.T) {
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		as(t, u, "ann", "POST", "/probes", `{"mode":"ret"}`, 201)
		if got := strings.Count(as(t, u, "ann", "GET", "/leafs", "", 200), `"tick_id"`); got != 1 {
			t.Errorf("%d leaves, want 1", got)
		}
	})
}

// An inner restore runs the queue of the write that asked for it, not its own: the write after it in that queue is made once.
func TestAnInnerRestoreLeavesTheRestOfTheQueueToItsOwn(t *testing.T) {
	onEachStoreAs(t, probeSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		target := partID(t, as(t, u, "ann", "POST", "/ticks", `{"note":"o"}`, 201))
		as(t, u, "ann", "DELETE", "/ticks/"+target, "", 204, "If-Match", `"1"`)
		as(t, u, "ann", "POST", "/probes", `{"mode":"restore2","target":"`+target+`"}`, 201)
		if got := ticks(t, u); got != 2 {
			t.Errorf("%d ticks, want 2", got)
		}
	})
}
