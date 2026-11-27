// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

func codeOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var p struct {
		Status int
		Title  string
		Code   string
		Detail string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("not a problem: %d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	if p.Status != w.Code || p.Title != http.StatusText(w.Code) || p.Code == "" || p.Detail == "" {
		t.Errorf("an incomplete problem: %+v for %d", p, w.Code)
	}
	return p.Code
}

// TestEveryFailureHasItsCode: each kind of refusal answers with the same code, and
// a different kind answers with another.
func TestEveryFailureHasItsCode(t *testing.T) {
	h := productServer(t)
	id := get(t, h, "limit=1").Items[0]["id"].(string)
	do(h, "POST", "/products", `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"S1"}`)

	cases := []struct {
		what   string
		w      *httptest.ResponseRecorder
		status int
		code   string
	}{
		{"an unknown path", do(h, "GET", "/nope", ""), 404, codeNoSuchPath},
		{"a method the path does not take", do(h, "PUT", "/products", `{}`), 405, codeMethodNotAllowed},
		{"an unknown query parameter", do(h, "GET", "/products?prise=1", ""), 400, codeInvalidQuery},
		{"a record that is not there", do(h, "GET", "/products/"+someID, ""), 404, codeNotFound},
		{"a write to a record that is not there", do(h, "PATCH", "/products/"+someID, `{"price":2}`), 404, codeNotFound},
		{"a body that is not JSON", withType(h, "POST", "/products", `{}`, "text/plain"), 415, codeUnsupportedMedia},
		{"a body that is not an object", do(h, "POST", "/products", `[1]`), 400, codeInvalidBody},
		{"data after the object", do(h, "POST", "/products", `{} {}`), 400, codeInvalidBody},
		{"a field that fails its check", do(h, "POST", "/products", `{"name":"x"}`), 400, codeInvalidRecord},
		{"a patch that fails its check", do(h, "PATCH", "/products/"+id, `{"name":null}`), 400, codeInvalidRecord},
		{"an If-Match that is no entity-tag", send(h, "PUT", "/products/"+id, `{}`, "If-Match", "abc"), 400, codeInvalidHeader},
		{"an Idempotency-Key that cannot be used", send(h, "POST", "/products", `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z"}`, "Idempotency-Key", "two words"), 400, codeInvalidHeader},
		{"a stale version", send(h, "PUT", "/products/"+id, `{"name":"y","price":1,"listed_at":"2026-11-01T08:00:00Z"}`, "If-Match", `"99"`), 412, codePreconditionFailed},
		{"a Unique value in use", do(h, "POST", "/products", `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"S1"}`), 409, codeUniqueConflict},
		{"a batch that is not a batch", withType(h, "POST", "/products/batch", `{}`, "application/json"), 400, codeInvalidBatch},
	}
	for _, c := range cases {
		if c.w.Code != c.status {
			t.Errorf("%s: status %d, want %d: %s", c.what, c.w.Code, c.status, c.w.Body)
			continue
		}
		if got := codeOf(t, c.w); got != c.code {
			t.Errorf("%s: code %q, want %q", c.what, got, c.code)
		}
	}

	// the key of another request, and an operation of a batch at fault
	keyed(h, "POST", "/products", `{"name":"k","price":1,"listed_at":"2026-11-01T08:00:00Z"}`, "k1")
	if w := keyed(h, "POST", "/products", `{"name":"other","price":1,"listed_at":"2026-11-01T08:00:00Z"}`, "k1"); w.Code != 422 || codeOf(t, w) != codeKeyReused {
		t.Errorf("a key used again: %d %s", w.Code, w.Body)
	}
	w := send(h, "POST", "/products/batch", `{"operations":[{"op":"create","id":"x","body":{}}]}`, "", "")
	var p struct {
		Code   string
		Errors []struct {
			Index int
			Code  string
		}
	}
	unmarshal(t, w.Body.Bytes(), &p)
	if w.Code != 400 || p.Code != codeInvalidBatch || len(p.Errors) != 1 || p.Errors[0].Code != codeInvalidOperation {
		t.Errorf("an operation of a batch at fault: %d %s", w.Code, w.Body)
	}
	// an operation that fails in the store names its failure too
	w = withType(h, "POST", "/products/batch", `{"operations":[{"op":"delete","id":"`+someID+`"}]}`, "application/json")
	unmarshal(t, w.Body.Bytes(), &p)
	if w.Code != 404 || p.Code != codeNotFound || len(p.Errors) != 1 || p.Errors[0].Code != codeNotFound {
		t.Errorf("a batch operation that finds nothing: %d %s", w.Code, w.Body)
	}
}

func TestServerFaultsAnswerWithTheirOwnCode(t *testing.T) {
	h, err := Handler([]model.Resource{order}, failing{memstore.New(order)})
	if err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/orders/"+someID, ""); w.Code != 500 || codeOf(t, w) != codeInternal {
		t.Errorf("a store that fails: %d %s", w.Code, w.Body)
	}
	if status, code, _, known := problemFor(errors.New("disk")); known || status != 0 || code != "" {
		t.Errorf("an error that is the server's own was given an answer: %d %q", status, code)
	}
}

// TestTheCodesAreOneList: the codes in the spec are those the code can answer with,
// and no code is used twice.
func TestTheCodesAreOneList(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range append(slices.Clone(problemCodes), model.FieldCodes...) {
		if seen[c] || c == "" || strings.ToLower(c) != c || strings.ContainsAny(c, " -") {
			t.Errorf("code %q is empty, repeated or not snake_case", c)
		}
		seen[c] = true
	}
	raw, _ := OpenAPI([]model.Resource{order})
	var spec struct {
		Components struct {
			Schemas struct {
				Problem struct {
					Required   []string
					Properties struct{ Code struct{ Enum []string } }
				}
			}
		}
	}
	unmarshal(t, raw, &spec)
	p := spec.Components.Schemas.Problem
	if strings.Join(p.Properties.Code.Enum, ",") != strings.Join(problemCodes, ",") {
		t.Errorf("the spec lists %v", p.Properties.Code.Enum)
	}
	if strings.Join(p.Required, ",") != "status,title,code" {
		t.Errorf("required: %v", p.Required)
	}
}
