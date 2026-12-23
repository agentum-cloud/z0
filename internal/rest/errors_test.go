// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

type problemDoc struct {
	Code   string
	Detail string
	Errors []struct {
		Field  string
		Code   string
		Detail string
		Index  *int
		Status int
	}
}

func parse(t *testing.T, body string) problemDoc {
	t.Helper()
	var p problemDoc
	unmarshal(t, []byte(body), &p)
	return p
}

func TestARecordNamesEveryFaultAtOnce(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	w := do(h, "POST", "/tickets", `{"title":"ab","status":"paid","priority":9,"done":"yes","zzz":1,"aaa":2}`)
	p := parse(t, w.Body.String())
	type fault struct{ field, code string }
	var got []fault
	for _, e := range p.Errors {
		got = append(got, fault{e.Field, e.Code})
		if e.Detail == "" || e.Index != nil || e.Status != 0 {
			t.Errorf("an item of a single record has a detail and no index or status: %+v", e)
		}
	}
	want := []fault{{"/title", model.CodeTooShort}, {"/status", model.CodeNotInEnum}, {"/priority", model.CodeTooLarge}, {"/done", model.CodeWrongType},
		{"/aaa", model.CodeUnknownField}, {"/zzz", model.CodeUnknownField}} // the declared fields in order, then the unknown ones sorted
	if w.Code != 400 || p.Code != model.CodeInvalidRecord || len(got) != len(want) || p.Detail != "6 fields are invalid; see errors" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("fault %d: %v, want %v", i, got[i], want[i])
		}
	}
	// a missing field, and a null that takes the place of a value
	p = parse(t, do(h, "POST", "/tickets", `{}`).Body.String())
	if len(p.Errors) != 1 || p.Errors[0].Field != "/title" || p.Errors[0].Code != model.CodeRequired || p.Detail != p.Errors[0].Detail {
		t.Errorf("one fault: its detail is the detail of the problem: %+v", p)
	}
}

func TestAPatchNamesItsFaultsToo(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	var rec model.Record
	unmarshal(t, do(h, "POST", "/tickets", `{"title":"abc"}`).Body.Bytes(), &rec)
	w := do(h, "PATCH", "/tickets/"+rec["id"].(string), `{"title":null,"priority":0}`)
	p := parse(t, w.Body.String())
	if w.Code != 400 || len(p.Errors) != 2 || p.Errors[0].Field != "/title" || p.Errors[0].Code != model.CodeRequired ||
		p.Errors[1].Field != "/priority" || p.Errors[1].Code != model.CodeTooSmall {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestAUniqueConflictNamesItsField(t *testing.T) {
	t.Parallel()
	h := productServer(t)
	body := `{"name":"u","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"U1"}`
	do(h, "POST", "/products", body)
	w := do(h, "POST", "/products", body)
	p := parse(t, w.Body.String())
	if w.Code != 409 || p.Code != model.CodeUniqueConflict || len(p.Errors) != 1 || p.Errors[0].Field != "/sku" || p.Errors[0].Code != model.CodeUniqueConflict {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestABatchNamesTheOperationAndTheField(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	w := withType(h, "POST", "/batch", `{"operations":[
		{"resource":"tickets","op":"create","body":{"title":"fine"}},
		{"resource":"tickets","op":"create","body":{"title":"x","priority":0}},
		{"resource":"tickets","op":"create","body":{"title":"also fine"}},
		{"resource":"tickets","op":"create","id":"no"}]}`, "application/json")
	p := parse(t, w.Body.String())
	if w.Code != 400 || p.Code != model.CodeInvalidBatch || !strings.Contains(p.Detail, "2 of the 4 operations are not valid") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	type item struct {
		index       int
		field, code string
	}
	var got []item
	for _, e := range p.Errors {
		if e.Index == nil || e.Status != 400 {
			t.Fatalf("an item of a batch has an index and a status: %+v", e)
		}
		got = append(got, item{*e.Index, e.Field, e.Code})
	}
	want := []item{{1, "/title", model.CodeTooShort}, {1, "/priority", model.CodeTooSmall}, {3, "", model.CodeInvalidOperation}}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("item %d: %v, want %v", i, got[i], want[i])
		}
	}
	// a fault found only in the store: the operation, the field and the code
	h = productServer(t)
	do(h, "POST", "/products", `{"name":"b","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"B1"}`)
	w = withType(h, "POST", "/batch", `{"operations":[{"resource":"products","op":"create","body":{"name":"c","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"B1"}}]}`, "application/json")
	p = parse(t, w.Body.String())
	if w.Code != 409 || len(p.Errors) != 1 || p.Errors[0].Index == nil || *p.Errors[0].Index != 0 || p.Errors[0].Field != "/sku" || p.Errors[0].Code != model.CodeUniqueConflict {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestABodyOverTheLimitAnswers413(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	big := `{"title":"` + strings.Repeat("x", maxBody) + `"}`
	if w := do(h, "POST", "/tickets", big); w.Code != 413 || codeOf(t, w) != model.CodeBodyTooLarge {
		t.Errorf("create: %d %.200s", w.Code, w.Body)
	}
	if w := withType(h, "POST", "/batch", `{"operations":[{"resource":"tickets","op":"create","body":`+big+`}]}`, "application/json"); w.Code != 413 || codeOf(t, w) != model.CodeBodyTooLarge {
		t.Errorf("batch: %d %.200s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/tickets", `{"title":"fine"}`); w.Code != 201 {
		t.Errorf("a small body: %d %s", w.Code, w.Body)
	}
}

// A body that is over the cap only by its trailing white space is 413 as well; one under the cap that is malformed is 400. Every refusal
// of a body (413, 415, 400) is Cache-Control no-store: it describes what the client sent.
func TestABodyRefusalIsNoStoreAndTheCapHoldsPastTheObject(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	for name, c := range map[string]struct {
		body, ctype string
		status      int
	}{
		"white space past the cap": {`{"title":"fine"}` + strings.Repeat(" ", maxBody), "application/json", 413},
		"truncated under the cap":  {`{"title":"fine"`, "application/json", 400},
		"text":                     {`{"title":"fine"}`, "text/plain", 415},
	} {
		w := withType(h, "POST", "/tickets", c.body, c.ctype)
		if w.Code != c.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d, Cache-Control %q, want %d and no-store: %.200s", name, w.Code, w.Header().Get("Cache-Control"), c.status, w.Body)
		}
	}
}

// A body of thousands of unknown members is answered with the first 20 faults and their count.
func TestErrorsAreCappedAt20(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`{"title":"fine"`)
	for i := range 60000 {
		fmt.Fprintf(&b, `,"k%05d":1`, i)
	}
	b.WriteString("}")
	w := do(ticketServer(t), "POST", "/tickets", b.String())
	p := parse(t, w.Body.String())
	if w.Code != 400 || len(p.Errors) != 20 || !strings.HasPrefix(p.Detail, "60000 fields are invalid") || w.Body.Len() > 8<<10 {
		t.Errorf("%d, %d errors, %q, %d bytes", w.Code, len(p.Errors), p.Detail, w.Body.Len())
	}
}

// unknownMembers is the body of a create with n unknown members.
func unknownMembers(n int) string {
	var b strings.Builder
	b.WriteString(`{"op":"create","body":{"title":"fine"`)
	for i := range n {
		fmt.Fprintf(&b, `,"k%05d":1`, i)
	}
	b.WriteString("}}")
	return b.String()
}

// A batch that cuts its faults says so, and an operation that is cut keeps its count.
func TestBatchSaysWhatItCut(t *testing.T) {
	t.Parallel()
	h := ticketServer(t)
	ops := strings.Join([]string{unknownMembers(10), unknownMembers(10), unknownMembers(10)}, ",")
	code, r, _ := batch(h, "tickets", ops)
	if code != 400 || len(r.Errors) != 20 || !strings.Contains(r.Detail, "3 of the 3 operations") || !strings.Contains(r.Detail, "the first 20 are in errors") {
		t.Errorf("30 faults: %d, %d errors, %q", code, len(r.Errors), r.Detail)
	}
	code, r, body := batch(h, "tickets", unknownMembers(100))
	if code != 400 || len(r.Errors) != 20 || !strings.Contains(r.Detail, "the first 20 are in errors") || !strings.Contains(r.Errors[0].Detail, "100 fields are invalid; the first 20 are in errors") {
		t.Errorf("100 faults: %d, %d errors, %q, %s", code, len(r.Errors), r.Detail, body)
	}
	code, r, _ = batch(h, "tickets", unknownMembers(2))
	if code != 400 || len(r.Errors) != 2 || strings.Contains(r.Detail, "the first") {
		t.Errorf("2 faults: %d, %d errors, %q", code, len(r.Errors), r.Detail)
	}
}
