// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A Quote is sent and paid by moves; sending it writes a line through the Writer. Its pin is a Secret.
type Quote struct{ Schema }

func (Quote) Fields() []Field {
	return []Field{Enum("status").Values("draft", "sent", "paid").Default("draft"), String("pin").Secret().Optional()}
}
func (Quote) Writers() bool { return true }
func (Quote) Actions() []Action {
	return []Action{Act("send").Sets("status", "sent").From("draft"), Act("pay").Sets("status", "paid").From("sent")}
}
func (Quote) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Action != "send" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("quote_line", map[string]any{"memo": "sent", "quote_id": rec["id"]})
		return err
	}
}

type QuoteLine struct{ Schema }

func (QuoteLine) Fields() []Field { return []Field{String("memo").MaxLen(20)} }
func (QuoteLine) Edges() []Edge   { return []Edge{To("quote", Quote{})} }
func (QuoteLine) Hook() Hook {
	return func(_ context.Context, _ Request, rec map[string]any) error {
		lineHooked = rec
		return nil
	}
}

// lineHooked is the record the last hook of a line was given. A test reads it after the answer of its write.
var lineHooked map[string]any

// matchSeen keeps the requests a Match was given, as copies it may not change.
type matchSeen struct {
	mu   sync.Mutex
	reqs []Request
}

func (s *matchSeen) add(r Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r)
}

func (s *matchSeen) all() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reqs)
}

// A Match is given the write's own request: the Move of a move, the Old and New records without their Secret, and for a write a hook
// made through the Writer the request of the outer write, copied for each call so that a Match that changes it changes nothing for
// the next. Event.Tags reaches the handler's Func, and the Func's own copy is not the stored row.
//
//testhygiene:serial writes lineHooked, package state other tests share
func TestAMatchSeesTheMoveTheOuterWriteAndNoSecret(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var quotes, lines, after matchSeen
		qs, ls := &sink{}, &sink{}
		tagOf := func(r Request) []string {
			if r.Action == "" {
				return nil // a create: no row
			}
			return []string{"move:" + r.Action}
		}
		verify := func(context.Context, string) (Principal, error) { // an actor, so Quote keeps writers
			return Principal{Actor: "alice", Audience: []string{"http://127.0.0.1"}}, nil
		}
		_, ts := mk(t, []Interface{Quote{}, QuoteLine{}},
			WithAuth("http://127.0.0.1", verify, "https://idp.example.com"),
			withHandler(Handler{Name: "q", Func: qs.handle, Resources: []string{"quote"}, Match: func(_ context.Context, r Request) []string { quotes.add(r); return tagOf(r) }}),
			withHandler(Handler{Name: "lines", Func: ls.handle, Resources: []string{"quote_line"}, Match: func(_ context.Context, r Request) []string {
				lines.add(r)
				if r.Outer != nil {
					r.Outer.Old["status"], r.Outer.Action = "mangled", "mangled"
				}
				r.New["memo"] = "mangled"
				return []string{"line"}
			}}),

			withHandler(Handler{Name: "after", Func: ls.handle, Resources: []string{"quote_line"}, Match: func(_ context.Context, r Request) []string {
				after.add(r)
				return []string{"x"}
			}}),

			quick)
		send := func(method, path, body string, h ...string) (int, http.Header, string) {
			return hdo(t, method, ts.URL+path, body, append(h, "Authorization", "Bearer t")...)
		}
		c, _, b := send("POST", "/quotes", `{"pin":"hunter2"}`)
		var o struct{ ID string }
		if _ = json.Unmarshal([]byte(b), &o); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		for _, mv := range []string{"send", "pay"} {
			if c, _, b := send("POST", "/quotes/"+o.ID+"/"+mv, "", "If-Match", map[string]string{"send": `"1"`, "pay": `"2"`}[mv]); c != 200 {
				t.Fatalf("%s: %d %s", mv, c, b)
			}
		}
		qr := quotes.all()
		if len(qr) != 3 || qr[0].Action != "" || qr[1].Action != "send" || qr[2].Action != "pay" || qr[0].Old != nil || qr[1].Old["status"] != "draft" || qr[1].New["status"] != "sent" {
			t.Fatalf("the quote's Match saw %+v", qr)
		}
		for i, r := range qr {
			if _, has := r.Old["pin"]; has || r.Resource != "quote" || r.Outer != nil || r.New["status"] == nil {
				t.Errorf("call %d: Old %v or the request %+v holds the Secret, an outer write, or lacks the record", i, r.Old, r)
			}
			if _, has := r.New["pin"]; has {
				t.Errorf("call %d: New %v holds the Secret", i, r.New)
			}
		}
		lr, ar := lines.all(), after.all()
		if len(lr) != 1 || len(ar) != 1 || lr[0].Op != OpCreate || lr[0].Action != "" || lr[0].Outer == nil || lr[0].Outer.Resource != "quote" || ar[0].Outer == nil {
			t.Fatalf("the line's Matches saw %+v and %+v", lr, ar)
		}
		if ar[0].Outer.Action != "send" || ar[0].Outer.Old["status"] != "draft" {
			t.Errorf("the Outer of the next Match is %+v: the change of the one before reached it", ar[0].Outer)
		}
		if _, has := ar[0].Outer.Old["pin"]; has {
			t.Errorf("the Outer holds the Secret: %v", ar[0].Outer.Old)
		}
		if _, has := ar[0].Outer.New["pin"]; has || ar[0].Outer.New["status"] != "sent" {
			t.Errorf("the Outer's New is %v: it holds the Secret or is not the record", ar[0].Outer.New)
		}
		if ar[0].New["memo"] != "sent" {
			t.Errorf("the next Match got %v: the change of the one before reached it", ar[0].New)
		}
		if qr[0].Writers != nil || len(qr[1].Writers) != 1 || qr[1].Writers[0].Actor != qr[1].Actor {
			t.Errorf("Writers of the create and the send: %v and %v, want none and the creator", qr[0].Writers, qr[1].Writers)
		}
		for i, r := range qr {
			if _, has := r.Old[model.WritersField]; has || r.New[model.WritersField] != nil {
				t.Errorf("call %d: the writers are in the records: %v %v", i, r.Old, r.New)
			}
		}
		es := qs.ops(t, "patch", "patch")
		if !slices.Equal(es[0].Tags, []string{"move:send"}) || !slices.Equal(es[1].Tags, []string{"move:pay"}) {
			t.Errorf("the tags that reached the handler: %v and %v", es[0].Tags, es[1].Tags)
		}
		ls.ops(t, "create", "create") // the line's row of "lines" and of "after", one each
		if c, _, b := send("POST", "/quote_lines", `{"memo":"direct","quote_id":"`+o.ID+`"}`); c != 201 || !strings.Contains(b, `"direct"`) || strings.Contains(b, "mangled") {
			t.Errorf("the answer to a write whose Match changed its record: %d %s", c, b)
		}
		if lineHooked["memo"] != "direct" {
			t.Errorf("the record the hook was given is %v: a Match changed it", lineHooked)
		}
		// a restore gives the Match the restored record, without the Secret
		_, _, b = send("POST", "/quotes", `{"pin":"p2"}`)
		var gone struct{ ID string }
		_ = json.Unmarshal([]byte(b), &gone)
		if c, _, b := send("DELETE", "/quotes/"+gone.ID, "", "If-Match", `"1"`); c/100 != 2 {
			t.Fatalf("delete: %d %s", c, b)
		}
		if c, _, b := send("POST", "/quotes/"+gone.ID+"/restore", "", "If-Match", `"2"`); c != 200 {
			t.Fatalf("restore: %d %s", c, b)
		}
		last := quotes.all()[len(quotes.all())-1]
		if _, has := last.New["pin"]; has || last.Op != OpRestore || last.New["status"] != "draft" || last.New["deleted_at"] != nil {
			t.Errorf("the Match of a restore got %+v, want the restored record without the Secret", last)
		}
	})
}

// A handler without a Match and one with it, on one resource: a write the Match selects leaves a row of each and one it does not
// select a row of the first only; each row is delivered once, with its tags or none.
//
//testhygiene:serial writes lineHooked, package state other tests share
func TestAHandlerWithAMatchAndOneWithoutAreEachDeliveredOnce(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		all, sent := &sink{}, &sink{}
		_, ts := mk(t, []Interface{Quote{}, QuoteLine{}},
			withHandler(Handler{Name: "all", Func: all.handle, Resources: []string{"quote"}}),
			withHandler(Handler{Name: "sent", Func: sent.handle, Resources: []string{"quote"}, Match: func(_ context.Context, r Request) []string {
				if r.New["status"] == "sent" {
					return []string{"sent"}
				}
				return nil
			}}),

			quick)
		c, _, b := hdo(t, "POST", ts.URL+"/quotes", `{}`)
		var o struct{ ID string }
		if _ = json.Unmarshal([]byte(b), &o); c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		for _, st := range []struct{ mv, version string }{{"send", `"1"`}, {"pay", `"2"`}} {
			if c, _, b := hdo(t, "POST", ts.URL+"/quotes/"+o.ID+"/"+st.mv, "", "If-Match", st.version); c != 200 {
				t.Fatalf("%s: %d %s", st.mv, c, b)
			}
		}
		a := all.ops(t, "create", "patch", "patch") // three writes: three rows
		s := sent.ops(t, "patch")                   // one of them is selected
		time.Sleep(150 * time.Millisecond)          // a delivery that repeats would show by now
		all.ops(t, "create", "patch", "patch")
		sent.ops(t, "patch")
		if a[0].Tags != nil || a[1].Tags != nil || !slices.Equal(s[0].Tags, []string{"sent"}) || s[0].Action != "send" {
			t.Errorf("the tags of the handler without a Match: %v %v, of the one with it: %v (move %q)", a[0].Tags, a[1].Tags, s[0].Tags, s[0].Action)
		}
	})
}
