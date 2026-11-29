// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// The cases of the switch in parseQuery are exactly the names of model.ListParams,
// so a parameter added to the handler alone (or to the table alone) fails here.
func TestParseQueryCasesAreTheListParams(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "handler_list.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	ast.Inspect(f, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		if id, _ := sw.Tag.(*ast.Ident); id == nil || id.Name != "name" { // the switch on the parameter name
			return true
		}
		for _, c := range sw.Body.List {
			for _, e := range c.(*ast.CaseClause).List {
				s, _ := strconv.Unquote(e.(*ast.BasicLit).Value)
				got = append(got, s)
			}
		}
		return false
	})
	var want []string
	for _, p := range model.ListParams {
		want = append(want, p.Name)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("parseQuery has the cases %v, model.ListParams has %v", got, want)
	}
}

// Every list parameter is in the OpenAPI document, and in the search control unless the client gets it from a link. The
// resource has an edge: a resource with none has no expand.
func TestListParamsAreInTheSpecAndTheSearchControl(t *testing.T) {
	in := func(docs []map[string]any, name string) bool {
		return slices.ContainsFunc(docs, func(d map[string]any) bool { return d["name"] == name })
	}
	var spec []map[string]any
	raw, _ := json.Marshal(listParams(purchase))
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	for _, p := range model.ListParams {
		if !in(spec, p.Name) {
			t.Errorf("OpenAPI lacks the list parameter %s", p.Name)
		}
		if !p.Link && !in(searchDocs(purchase), p.Name) {
			t.Errorf("the search control lacks the list parameter %s", p.Name)
		}
	}
}

// The Enum of a filtered field is one fact: the 400 on a value outside it, the options of the
// search control and the enum of the OpenAPI parameter all come from model.Param.
func TestEnumFilterHasOneHome(t *testing.T) {
	var enum []string
	for _, p := range listParams(ticket) {
		if p["name"] == "status" {
			enum = p["schema"].(obj)["enum"].([]string)
		}
	}
	if !slices.Equal(enum, []string{"open", "closed"}) {
		t.Errorf("OpenAPI enum of the status filter = %v", enum)
	}
	for _, d := range searchDocs(ticket) {
		if d["name"] == "status" && !slices.Equal(d["options"].([]string), enum) {
			t.Errorf("search options %v differ from the enum %v", d["options"], enum)
		}
	}
	if w := do(ticketServer(t), "GET", "/tickets?status=nope", ""); w.Code != 400 {
		t.Errorf("a value outside the Enum answers %d, want 400", w.Code)
	}
}

// A write operation of the table that the batch has no case for would be refused by name
// at parse time, or worse, run as nothing: runBatch must have a case for each row batchRows gives.
func TestBatchCoversWrites(t *testing.T) {
	for _, row := range batchRows(ticket) {
		op := batchOp{r: ticket, op: row.Name, id: "6f9619ff-8b86-4011-b42d-00c04fc964ff", ifMatch: 1, body: model.Record{"title": "abc"}, status: row.Success}
		err := memstore.New(ticket).Do(context.Background(), func(tx model.Tx) error {
			_, _, err := runBatch(t.Context(), tx, []batchOp{op}, model.Stamp{})
			return err
		})
		if errors.Is(err, errNoBatchCase) {
			t.Errorf("the write operation %q of the table has no case in runBatch", row.Name)
		}
	}
	if got := batchNames(ticket); !slices.Equal(got, []string{"create", "update", "patch", "delete", "restore"}) {
		t.Errorf("the batch holds %v", got)
	}
}

// Every answer with a body, an error as well as a record, is written by writeBody and so carries
// the same Cache-Control; and the not-found error of a Store is the one problemFor maps to 404.
func TestEveryAnswerWithABodyIsWrittenOnce(t *testing.T) {
	h := ticketServer(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/tickets/6f9619ff-8b86-4011-b42d-00c04fc964ff", ""}, // a problem
		{"POST", "/tickets", `{"title":"abc"}`},                      // a record
		{"GET", "/tickets", ""},                                      // a page
		{"GET", "/tickets?nope=1", ""},                               // a problem
	} {
		w := do(h, c.method, c.path, c.body)
		if got := w.Header().Get("Cache-Control"); got != "private, no-cache" || w.Header().Get("Content-Type") == "" {
			t.Errorf("%s %s answers %d with Cache-Control %q, Content-Type %q", c.method, c.path, w.Code, got, w.Header().Get("Content-Type"))
		}
	}
	if status, _, detail, ok := problemFor(model.ErrNotFound); !ok || status != http.StatusNotFound || detail != textNotFound {
		t.Errorf("model.ErrNotFound answers %d %q", status, detail)
	}
}

// The length of an Idempotency-Key is maxKey in the check, in the text of the 400 and in the OpenAPI
// document; and the Location of a created record starts with the collection URL.
func TestKeyLengthAndCollectionHaveOneHome(t *testing.T) {
	h := ticketServer(t)
	w := keyed(h, "POST", "/tickets", `{"title":"abc"}`, strings.Repeat("k", maxKey+1))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "1 to "+strconv.Itoa(maxKey)+" printable") {
		t.Errorf("a key of %d characters: %d %s", maxKey+1, w.Code, w.Body)
	}
	raw, err := OpenAPI([]model.Resource{ticket})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"maxLength": `+strconv.Itoa(maxKey)) || !strings.Contains(string(raw), "(1 to "+strconv.Itoa(maxKey)+" printable") {
		t.Error("the OpenAPI document does not say maxKey")
	}
	created := do(h, "POST", "/tickets", `{"title":"abc"}`)
	if loc := created.Header().Get("Location"); !strings.HasPrefix(loc, "/tickets/") {
		t.Errorf("Location %q", loc)
	}
}
