// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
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
	t.Parallel()
	h := productServer(t)
	id := get(t, h, "limit=1").Items[0]["id"].(string)
	do(h, "POST", "/products", `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"S1"}`)

	cases := []struct {
		what   string
		w      *httptest.ResponseRecorder
		status int
		code   string
	}{
		{"an unknown path", do(h, "GET", "/nope", ""), 404, model.CodeNoSuchPath},
		{"a method the path does not take", do(h, "PUT", "/products", `{}`), 405, model.CodeMethodNotAllowed},
		{"an unknown query parameter", do(h, "GET", "/products?prise=1", ""), 400, model.CodeInvalidQuery},
		{"a record that is not there", do(h, "GET", "/products/"+someID, ""), 404, model.CodeNotFound},
		{"a write to a record that is not there", do(h, "PATCH", "/products/"+someID, `{"price":2}`), 404, model.CodeNotFound},
		{"a body that is not JSON", withType(h, "POST", "/products", `{}`, "text/plain"), 415, model.CodeUnsupportedMedia},
		{"a body that is not an object", do(h, "POST", "/products", `[1]`), 400, model.CodeInvalidBody},
		{"data after the object", do(h, "POST", "/products", `{} {}`), 400, model.CodeInvalidBody},
		{"a field that fails its check", do(h, "POST", "/products", `{"name":"x"}`), 400, model.CodeInvalidRecord},
		{"a patch that fails its check", do(h, "PATCH", "/products/"+id, `{"name":null}`), 400, model.CodeInvalidRecord},
		{"an If-Match that is no entity-tag", send(h, "PUT", "/products/"+id, `{}`, "If-Match", "abc"), 400, model.CodeInvalidHeader},
		{"an Idempotency-Key that cannot be used", send(h, "POST", "/products", `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z"}`, "Idempotency-Key", "two words"), 400, model.CodeInvalidHeader},
		{"a stale version", send(h, "PUT", "/products/"+id, `{"name":"y","price":1,"listed_at":"2026-11-01T08:00:00Z"}`, "If-Match", `"99"`), 412, model.CodePreconditionFailed},
		{"a Unique value in use", do(h, "POST", "/products", `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"S1"}`), 409, model.CodeUniqueConflict},
		{"a batch that is not a batch", withType(h, "POST", "/batch", `{}`, "application/json"), 400, model.CodeInvalidBatch},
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
	if w := keyed(h, "POST", "/products", `{"name":"other","price":1,"listed_at":"2026-11-01T08:00:00Z"}`, "k1"); w.Code != 422 || codeOf(t, w) != model.CodeKeyReused {
		t.Errorf("a key used again: %d %s", w.Code, w.Body)
	}
	w := send(h, "POST", "/batch", `{"operations":[{"resource":"products","op":"create","id":"x","body":{}}]}`, "", "")
	var p struct {
		Code   string
		Errors []struct {
			Index int
			Code  string
		}
	}
	unmarshal(t, w.Body.Bytes(), &p)
	if w.Code != 400 || p.Code != model.CodeInvalidBatch || len(p.Errors) != 1 || p.Errors[0].Code != model.CodeInvalidOperation {
		t.Errorf("an operation of a batch at fault: %d %s", w.Code, w.Body)
	}
	// an operation that fails in the store names its failure too
	w = withType(h, "POST", "/batch", `{"operations":[{"resource":"products","op":"delete","id":"`+someID+`"}]}`, "application/json")
	unmarshal(t, w.Body.Bytes(), &p)
	if w.Code != 404 || p.Code != model.CodeNotFound || len(p.Errors) != 1 || p.Errors[0].Code != model.CodeNotFound {
		t.Errorf("a batch operation that finds nothing: %d %s", w.Code, w.Body)
	}
}

func TestServerFaultsAnswerWithTheirOwnCode(t *testing.T) {
	t.Parallel()
	h, err := Handler([]model.Resource{order}, failing{testdb.NewStore(t, order)})
	if err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/orders/"+someID, ""); w.Code != 500 || codeOf(t, w) != model.CodeInternal {
		t.Errorf("a store that fails: %d %s", w.Code, w.Body)
	}
	if status, code, _, known := problemFor(errors.New("disk")); known || status != 0 || code != "" {
		t.Errorf("an error that is the server's own was given an answer: %d %q", status, code)
	}
}

// TestTheCodesAreOneList: the codes in the spec are those the code can answer with,
// and no code is used twice. Every code constant of the program (go/ast, not a list)
// is in its list and is sent somewhere besides.
func TestTheCodesAreOneList(t *testing.T) {
	t.Parallel()
	codesOfTheProgram(t)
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
					Required []string
				}
			}
		}
	}
	unmarshal(t, raw, &spec)
	p := spec.Components.Schemas.Problem
	if strings.Join(p.Required, ",") != "status,title,code" {
		t.Errorf("required: %v", p.Required)
	}
}

// codesOfTheProgram reads the non-test source of internal/ and of the root: a constant named code or Code followed by a
// capital must be an element of problemCodes or model.FieldCodes, which hold nothing else, and must be used once more.
func codesOfTheProgram(t *testing.T) {
	t.Helper()
	declared, listed, top, sent := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	uses := map[string]int{}
	fset := token.NewFileSet()
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "examples" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, id := range n.Names {
					if isCode(id.Name) {
						declared[id.Name] = true
					}
					if (id.Name == "problemTable" || id.Name == "FieldCodes") && i < len(n.Values) {
						for _, e := range n.Values[i].(*ast.CompositeLit).Elts {
							if row, ok := e.(*ast.CompositeLit); ok { // a row of problemTable: its code is the first element
								e = row.Elts[0]
							}
							c := strings.TrimPrefix(types.ExprString(e), "model.")
							listed[c], top[c] = true, top[c] || id.Name == "problemTable"
						}
					}
				}
			case *ast.AssignStmt: // inv.Code = c
				if sel, ok := n.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "Code" && strings.Contains(path, "engine") {
					sent[strings.TrimPrefix(types.ExprString(n.Rhs[0]), "model.")] = true
				}
			case *ast.CompositeLit: // &Invalid{Code: c}
				if id, ok := n.Type.(*ast.Ident); ok && id.Name == "Invalid" {
					for _, e := range n.Elts {
						if kv, ok := e.(*ast.KeyValueExpr); ok && types.ExprString(kv.Key) == "Code" {
							sent[strings.TrimPrefix(types.ExprString(kv.Value), "model.")] = true
						}
					}
				}
			case *ast.Ident:
				uses[n.Name]++
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(declared) < 20 {
		t.Fatalf("found %d code constants, the walk misses files", len(declared))
	}
	for c := range declared {
		if !listed[c] {
			t.Errorf("%s is a code constant that no list of codes names", c)
		}
		if uses[c] < 3 { // its declaration, its place in the list, and a place that sends it
			t.Errorf("%s is declared but never sent (its declaration and its list are two of the three uses)", c)
		}
	}
	if len(sent) == 0 {
		t.Fatal("found no Invalid.Code in the engine, the walk misses it")
	}
	for c := range sent { // an Invalid.Code is the code of the top-level problem
		if !top[c] {
			t.Errorf("the engine sends %s as the code of a problem and problemCodes does not list it", c)
		}
	}
	for c := range listed {
		if !declared[c] {
			t.Errorf("%s is in a list of codes and is no code constant", c)
		}
	}
}

func isCode(name string) bool {
	rest, ok := strings.CutPrefix(name, "code")
	if !ok {
		rest, ok = strings.CutPrefix(name, "Code")
	}
	return ok && rest != "" && rest[0] >= 'A' && rest[0] <= 'Z'
}
