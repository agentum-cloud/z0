// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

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
func (Mint) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}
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
func (Seal) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}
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
