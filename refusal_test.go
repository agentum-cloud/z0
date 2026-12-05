// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// Reliquary refuses with z0.Refuse; the row follows the note the client sends, which no answer and no log line may repeat.
type Reliquary struct{ Schema }

func (Reliquary) Fields() []Field { return []Field{String("note").MaxLen(50).Optional()} }
func (Reliquary) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		note, _ := req.New["note"].(string)
		switch {
		case req.IncludeDeleted:
			return Refuse("reliquaries-access", "default", "forbidden", "v7"), nil
		case req.Op != OpCreate || req.New == nil:
			return Allow(), nil
		case strings.HasPrefix(note, "odd"):
			return Refuse("reliquaries-access", "needs-amount", "undetermined", "v7"), nil
		case strings.HasPrefix(note, "other"):
			return Refuse("reliquaries-access", "no-create", "teapot", "v7"), nil
		}
		return Refuse("reliquaries-access", "no-create", "forbidden", "v7"), nil
	}
}

// refusalBody checks that raw is the problem of a refusal with a reason: these members and no other.
func refusalBody(t *testing.T, raw []byte, code, row string, more ...string) {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	want := slices.Sorted(slices.Values(append([]string{"code", "decision", "detail", "row", "status", "title"}, more...)))
	if got := slices.Sorted(maps.Keys(p)); !slices.Equal(got, want) || p["code"] != code || p["decision"] != "reliquaries-access" || p["row"] != row {
		t.Errorf("want the members %v with code %s and row %s, got %s", want, code, row, raw)
	}
}

func TestRefusalShape(t *testing.T) {
	var logged bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	a, err := New([]Interface{Reliquary{}}, append(allowAllSeed([]Interface{Reliquary{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	post := func(path, body string) []byte {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://localhost"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		a.ServeHTTP(w, req)
		if w.Code != 403 || strings.Contains(w.Body.String(), "s3cr3t") {
			t.Errorf("%s %s: %d %s", path, body, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}

	for _, c := range []struct{ note, code, row string }{
		{"s3cr3t", "forbidden", "no-create"},
		{"odd s3cr3t", "undetermined", "needs-amount"},
		{"other s3cr3t", "forbidden", "no-create"}, // a code that is neither of the two
	} {
		logged.Reset()
		refusalBody(t, post("/reliquaries", `{"note":"`+c.note+`"}`), c.code, c.row)
		line := logged.String()
		if strings.Count(line, `"msg":"z0: refused"`) != 1 || !strings.Contains(line, `"decision":"reliquaries-access","row":"`+c.row+`"`) ||
			!strings.Contains(line, `"resource":"reliquary"`) || !strings.Contains(line, `"version_id":"v7"`) || !strings.Contains(line, `"request_id":"`) || strings.Contains(line, "s3cr3t") {
			t.Errorf("%s: the log: %s", c.note, line)
		}
	}
	refusalBody(t, post("/batch", `{"operations":[{"resource":"reliquaries","op":"create","body":{"note":"odd s3cr3t"}}]}`), "undetermined", "needs-amount", "errors")

	// MCP: a refused read and a refused write are error results whose document is the same problem
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	cs := mcpSession(t, ts.URL+"/mcp")
	document := func(name string, args map[string]any) []byte {
		text, isErr := tool(t, cs, name, args)
		var r struct {
			Status   int             `json:"status"`
			Document json.RawMessage `json:"document"`
		}
		if err := json.Unmarshal([]byte(text), &r); err != nil || !isErr || r.Status != 403 || strings.Contains(text, "s3cr3t") {
			t.Fatalf("%s: %v %v %s", name, err, isErr, text)
		}
		return r.Document
	}
	href := hrefOf(t, cs, "/reliquaries")
	refusalBody(t, document("run", map[string]any{"href": href, "control": "create", "input": map[string]any{"note": "s3cr3t"}}), "forbidden", "no-create")
	refusalBody(t, document("open", map[string]any{"href": href + "?include_deleted=true"}), "forbidden", "default")
}

type StaleSeal struct{ Schema }

func (StaleSeal) Fields() []Field { return []Field{Int("record_version")} }
func (StaleSeal) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}
func (StaleSeal) Hook() Hook {
	return func(context.Context, Request, map[string]any) error { return fmt.Errorf("read it again: %w", ErrStale) }
}

func TestAHookAnswersStaleRecord(t *testing.T) {
	a, err := New([]Interface{StaleSeal{}}, append(allowAllSeed([]Interface{StaleSeal{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	r := httptest.NewRequest("POST", "http://localhost/stale_seals", strings.NewReader(`{"record_version":1}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"stale_record"`) || !strings.Contains(w.Body.String(), "read it again") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

type StaleParcel struct{ Schema }

func (StaleParcel) Fields() []Field { return []Field{String("owner"), String("note").Optional()} }
func (StaleParcel) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		return Allow(Eq("owner", req.Actor)), nil
	}
}
func (StaleParcel) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			return nil
		}
		if rec["note"] == "plain" {
			return errors.New(strings.Repeat("s", 5000))
		}
		return fmt.Errorf("%s: %w", strings.Repeat("s", 5000), ErrStale)
	}
}

// A stale refusal is a refusal of the hook: on a record the actor cannot get it answers 404, and its text is cut.
func TestAStaleRecordIsHiddenAndCapped(t *testing.T) {
	actor := "ann"
	a, err := New([]Interface{StaleParcel{}}, append(allowAllSeed([]Interface{StaleParcel{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	serve := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("If-Match", `"1"`)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w
	}
	w := serve("POST", "/stale_parcels", `{"owner":"ann"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	path := "/stale_parcels/" + rec.ID
	if w := serve("PATCH", path, `{"note":"plain"}`); w.Code != 422 || w.Body.Len() > 2000 {
		t.Errorf("a plain refusal: %d, %d bytes", w.Code, w.Body.Len())
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		actor = "ann"
		if w := serve(method, path, `{"note":"x"}`); w.Code != 409 || w.Body.Len() > 2000 {
			t.Errorf("%s by the owner: %d, %d bytes", method, w.Code, w.Body.Len())
		}
		actor = "bob"
		if w := serve(method, path, `{"note":"x"}`); w.Code != 404 || strings.Contains(w.Body.String(), "sss") {
			t.Errorf("%s by another: %d %.200s", method, w.Code, w.Body)
		}
	}
}

type Hatbox struct{ Schema }

func (Hatbox) Fields() []Field { return []Field{String("owner"), String("note")} }
func (Hatbox) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		scope := Eq("note", "ok")
		switch req.Op {
		case OpGet, OpList:
			return Allow(Eq("owner", req.Actor)), nil
		case OpDelete:
			return Allow(), nil
		case OpRestore:
			scope = Eq("note", "never")
		}
		return Explain(Allow(scope), func(holds func(Filter) (bool, error)) (Decision, error) {
			row := "default"
			bad, err := holds(Eq("note", "bad"))
			if bad {
				row = "bad-note"
			}
			return Refuse("reliquaries-access", row, "forbidden", "v7"), err
		}), nil
	}
}

// What core refuses against a scope says why: a create, the new record of a write and a restore. A record the actor cannot get is 404.
func TestAScopeRefusalSaysWhy(t *testing.T) {
	actor := "ann"
	a, err := New([]Interface{Hatbox{}}, append(allowAllSeed([]Interface{Hatbox{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	serve := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("If-Match", `"1"`)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		return w
	}
	refused := func(method, path, body, row string) {
		t.Helper()
		w := serve(method, path, body)
		if w.Code != 403 {
			t.Errorf("%s %s %s: %d %s", method, path, body, w.Code, w.Body)
			return
		}
		refusalBody(t, w.Body.Bytes(), "forbidden", row)
	}
	refused("POST", "/hatboxes", `{"owner":"ann","note":"bad"}`, "bad-note")
	refused("POST", "/hatboxes", `{"owner":"ann","note":"other"}`, "default")
	w := serve("POST", "/hatboxes", `{"owner":"ann","note":"ok"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	path := "/hatboxes/" + rec.ID
	refused("PATCH", path, `{"note":"bad"}`, "bad-note")
	actor = "bob"
	if w := serve("PATCH", path, `{"note":"bad"}`); w.Code != 404 || strings.Contains(w.Body.String(), "bad-note") {
		t.Errorf("a patch of an unseen record: %d %s", w.Code, w.Body)
	}
	actor = "ann"
	if w := serve("DELETE", path, ""); w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r := path + "/restore"
	w = serve("POST", r, "")
	if w.Code != 403 {
		t.Fatalf("a restore: %d %s", w.Code, w.Body)
	}
	refusalBody(t, w.Body.Bytes(), "forbidden", "default")
	actor = "bob"
	if w := serve("POST", r, ""); w.Code != 404 {
		t.Errorf("a restore of an unseen record: %d %s", w.Code, w.Body)
	}
}
