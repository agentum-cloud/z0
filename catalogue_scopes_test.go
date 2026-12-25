// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// TestCatalogueIsTheOneSourceOfScopes is the gate of G2 (Scopes.one_op_one_scope): the Scope column of the catalogue is the one list of scope
// names, and everything that names scopes reads it. The app is the core one (decisions, flows, approvals) with a move, a Digest that rotates,
// a File and an Immutable resource.
func TestCatalogueIsTheOneSourceOfScopes(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Rot{}, Claim{}, Chronicle{}}
	rs, err := newConfig(nil).resources(schemas) // as Scopes has them: core's resources are there, outbox_message too
	if err != nil {
		t.Fatal(err)
	}
	rs = dec.New(rs, nil, dec.Options{}).Hooks(rs) // with core's Reads, as Scopes and the app have them
	var union, stored []string
	for _, r := range rs {
		var column []string // the Scope column, then what the schema declares
		for _, o := range model.Catalogue(r) {
			if !slices.Contains(column, o.Scope) {
				column = append(column, o.Scope)
			}
		}
		column = append(column, r.Scopes...)
		union = append(union, column...)
		if !r.Unstored {
			stored = append(stored, column...)
		}
	}
	// z0.Scopes is that union
	listed, err := Scopes(schemas)
	if err != nil || !slices.Equal(listed, union) {
		t.Errorf("z0.Scopes: %v, %v; the union of the columns is %v", listed, err, union)
	}
	sorted := func(s []string) []string { return slices.Compact(slices.Sorted(slices.Values(s))) }
	// the names that turn on the automatic check are those
	if got := dec.AppOf(rs).ScopeNames(); !slices.Equal(got, sorted(union)) {
		t.Errorf("the names that turn the check on: %v, want %v", got, sorted(union))
	}
	// the OpenAPI description of the bearer scheme lists those of the stored resources
	doc, err := rest.OpenAPI(rs, rest.WithBearer())
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Components struct {
			SecuritySchemes struct{ Bearer struct{ Description string } }
		}
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(d.Components.SecuritySchemes.Bearer.Description, "none implies another): ")
	if got := slices.Sorted(slices.Values(strings.Fields(list))); !slices.Equal(got, slices.Sorted(slices.Values(stored))) {
		t.Errorf("the OpenAPI list: %v, want %v", got, slices.Sorted(slices.Values(stored)))
	}
}

// rowBodies are, for each resource of TestEveryRowIsCheckedThroughItsRoute, the body of a valid create, update and patch.
var rowBodies = map[string][3]string{
	"purchases":  {`{}`, `{"status":"new","note":"n"}`, `{"note":"n"}`},
	"rots":       {`{"name":"a"}`, `{"name":"b"}`, `{"name":"b"}`},
	"claims":     {`{"title":"t"}`, `{"title":"u"}`, `{"title":"u"}`},
	"chronicles": {`{"text":"t"}`, "", ""},
}

// rowRequest makes the record the operation o needs, as ann with no token to check, and answers the request that is o on it: a valid one in the
// state it needs, so that nothing but the scope of the token can refuse it. A restore's and an erase's record is deleted, and its If-Match is the
// stale one of the live record (the version is tested after the scope).
func (w *flowWorld) rowRequest(o Operation) (method, path, body string, h []string) {
	const png = "\x89PNG\r\n\x1a\n"
	plural := strings.Split(o.Path, "/")[1]
	root, b := "/"+plural, rowBodies[plural]
	switch {
	case o.Name == "list":
		return "GET", root, "", nil
	case o.Name == "create":
		return "POST", root, b[0], nil
	case strings.HasPrefix(o.Name, "upload_"):
		return "POST", root + "/receipt/upload", png, []string{"Content-Type", "image/png"}
	}
	create, kind := b[0], []string(nil)
	if strings.HasPrefix(o.Name, "download_") || strings.HasPrefix(o.Name, "open_") {
		_, up := w.scoped("", "POST", root+"/receipt/upload", png, "Content-Type", "image/png")
		create = `{"title":"t","receipt":"` + idOf(w.t, up) + `"}`
	}
	if o.Name == "activate" || o.Name == "regenerate" {
		kind = []string{"X-Kind", "agent"} // an agent's create is pending: a person activates it
	}
	rec := w.made(root, create, kind...)
	step := func(verb, to, action string) {
		w.t.Helper()
		if code, b := w.scoped("", verb, to, "", "If-Match", w.etag(rec)); code >= 300 {
			w.t.Fatalf("%s of the record of %s: %d %s", action, o.ID, code, b)
		}
	}
	switch o.Name {
	case "ship", "reopen":
		step("POST", rec+"/pay", "the pay")
	case "regenerate":
		step("POST", rec+"/activate", "the activate")
	}
	if o.IfMatch {
		h = []string{"If-Match", w.etag(rec)}
	}
	if o.Name == "restore" || o.Name == "erase" { // both act on a deleted record
		step("DELETE", rec, "the delete")
	}
	switch o.Name {
	case "update":
		body = b[1]
	case "patch":
		body, h = b[2], append(h, "Content-Type", "application/merge-patch+json")
	case "cancel":
		body = `{"cancel_reason":"x"}`
	case "reopen":
		body = `{"status":"new"}` // from paid: no other action makes that edge
	}
	return o.Method, rec + strings.TrimPrefix(strings.TrimPrefix(o.Path, root), "/{id}"), body, h
}

// TestEveryRowIsCheckedThroughItsRoute: for every row of Operations of the resources the app gives a table (core's own stay closed in this app, so a
// rule refuses them before the scope), a token that holds ONLY the row's Scope passes the scope layer through the real route (the request commits),
// and a token that holds every OTHER name of its resource is refused with 403 insufficient_scope naming that Scope alone.
func TestEveryRowIsCheckedThroughItsRoute(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Rot{}, Claim{}, Chronicle{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string][]string{} // each resource's names: its rows' Scope, then what its schema declares
	var tables []table
	for _, s := range schemas {
		r, _, err := resourceOf(s)
		if err != nil {
			t.Fatal(err)
		}
		names[r.Name] = slices.Clone(r.Scopes)
		tables = append(tables, table{s, "[" + allowRow + "]"})
	}
	for _, o := range ops {
		if _, own := names[o.Resource]; own {
			names[o.Resource] = append(names[o.Resource], o.Scope)
		}
	}
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, schemas, append([]Option{owned, kindedToken}, seedTables(tables...)...)...)
		rows := 0
		for _, o := range ops {
			if _, own := names[o.Resource]; !own {
				continue
			}
			rows++
			others := slices.DeleteFunc(slices.Clone(names[o.Resource]), func(n string) bool { return n == o.Scope })
			if len(others) == 0 {
				t.Fatalf("%s: the resource has no other name", o.ID)
			}
			method, path, body, h := w.rowRequest(o)
			code, b := w.scoped(o.Scope, method, path, body, h...)
			if got, _ := problemOf(b); got == "insufficient_scope" || code >= 300 && o.Name != "restore" && o.Name != "erase" {
				t.Errorf("%s: a token that holds only %q: %d %s", o.ID, o.Scope, code, b)
			}
			method, path, body, h = w.rowRequest(o)
			code, b = w.scoped(strings.Join(others, " "), method, path, body, h...)
			refusedFor(t, o.ID+" with every other name", code, b, o.Scope)
		}
		if rows < 25 {
			t.Errorf("only %d rows were run", rows)
		}
	})
}
