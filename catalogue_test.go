// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/platform"

	"github.com/google/jsonschema-go/jsonschema"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// ---- catalogue_output ----

// TestAnOutputSchemaIsWhatTheRouteAnswers: for every row of two resources and the batch, a request
// with a body the input schema accepts answers 2xx, and its body validates against the output schema (an empty body when there is none).
func TestAnOutputSchemaIsWhatTheRouteAnswers(t *testing.T) {
	t.Parallel()
	// Purchase has a rule, which would close every other resource of the service: one service for each
	for _, c := range []struct {
		schema Interface
		batch  string
	}{
		{Purchase{}, `{"operations":[{"resource":"purchases","op":"create","body":{"status":"new","note":"b"}}]}`},
		{Docket{}, `{"operations":[{"resource":"dockets","op":"create","body":{"state":"open","title":"b"}}]}`},
	} {
		t.Run(c.batch[:30], func(t *testing.T) { answersItsOutputSchema(t, c.schema, c.batch) })
	}
}

func answersItsOutputSchema(t *testing.T, schema Interface, batch string) {
	schemas := []Interface{schema}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{
		"create_purchase": `{"status":"new","note":"n"}`, "update_purchase": `{"status":"new","note":"m"}`, "patch_purchase": `{"note":"p"}`,
		"cancel_purchase": `{"cancel_reason":"late"}`, "reopen_purchase": `{"status":"paid"}`,
		"create_docket": `{"state":"open","title":"t"}`, "update_docket": `{"state":"open","title":"u"}`, "patch_docket": `{"title":"p"}`,
		"requirements_flow_version": `{}`, "preview_flow_version": `{}`,
		"skips_flow_version": `{"record_id":"7c9e6679-7425-40de-944b-e07fc1f90ae7"}`,
		"patch_decision":     `{"title":"p"}`, "patch_flow": `{"title":"p"}`,
	}
	// the runs, steps, waits, scans and tasks are written by the flow engine alone: no client makes the record an operation starts from
	engineWritten := []string{"flow_run", "flow_step", "flow_wait", "flow_scan", "flow_task"}
	// core's table of the approval requests grants get, list, create and cancel only: the generic writes of a request answer 403, by design
	refusedByTheSeed := []string{"update_approval_request", "patch_approval_request", "delete_approval_request", "restore_approval_request",
		"erase_approval_request", "erase_approval", "erase_decision", "erase_decision_version"} // the seed rows of core never name erase: closed by default
	table := `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`
	open := owned                                                // core's decision rows are the owner's, who is the actor of every request (tableOwner, below); the schema's rows for the rest
	ann := WithMiddleware(func(next http.Handler) http.Handler { // the hooks of the decision rows ask the rule for an actor; a person (core's table refuses an approval of any other kind)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: tableOwner, Kind: KindPerson})))
		})
	})
	onPostgres(t, func(t *testing.T, mk appMaker) {
		{
			_, ts := mk(t, schemas, open, ann, withOpenFlowRules("flow", "flow_version"))
			base := ts.URL
			call := func(method, path, body string, h ...string) (int, http.Header, string) {
				t.Helper()
				return hdo(t, method, base+path, body, h...)
			}
			post := func(path, body string) string {
				t.Helper()
				code, _, rec := call("POST", path, body)
				var r struct{ ID string }
				if err := json.Unmarshal([]byte(rec), &r); code != 201 || err != nil {
					t.Fatalf("POST %s %s: %d %s", path, body, code, rec)
				}
				return r.ID
			}
			// creating is the body that creates a record of res; for core's, the records it names are made first
			made := 0
			var creating func(res string) string
			creating = func(res string) string {
				made++
				switch res {
				case "decision":
					return fmt.Sprintf(`{"name":"d%d"}`, made)
				case "decision_version":
					return `{"decision_id":"` + post("/decisions", creating("decision")) + `","table":` + table + `}`
				case "flow":
					return fmt.Sprintf(`{"name":"f%d"}`, made)
				case "flow_version":
					return `{"flow_id":"` + post("/flows", creating("flow")) + `","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`
				case "approval_request": // a request to patch a decision
					return `{"operation":"patch_decision","record_id":"` + post("/decisions", creating("decision")) + `","input":{"title":"p"},"expires_at":"2099-01-01T00:00:00Z"}`
				case "approval":
					return `{"approval_request_id":"` + post("/approval_requests", creating("approval_request")) + `","verdict":"approve"}`
				}
				return bodies["create_"+res]
			}
			// match is the If-Match of a record as it is now
			match := func(record string) []string {
				t.Helper()
				_, h, _ := call("GET", record, "")
				return []string{"If-Match", h.Get("ETag")}
			}
			for _, op := range ops {
				if slices.Contains(engineWritten, op.Resource) || slices.Contains(refusedByTheSeed, op.ID) {
					continue
				}
				// a fresh record of the resource, brought to the state the operation starts from
				id, path, setup := "", op.Path, ""
				var deletedMatch []string // the If-Match of a restore or an erase: the version a delete makes
				if op.Resource != "" {
					plural := strings.Split(op.Path, "/")[1]
					setup = creating(op.Resource)
					code, _, rec := call("POST", "/"+plural, setup)
					var r struct{ ID string }
					if err := json.Unmarshal([]byte(rec), &r); code != 201 || err != nil {
						t.Fatalf("%s: setting up: %d %s", op.ID, code, rec)
					}
					id = r.ID
					path = strings.ReplaceAll(op.Path, "{id}", id)
					if op.ID == "ship_purchase" {
						if c, _, b := call("POST", "/"+plural+"/"+id+"/pay", "", match("/"+plural+"/"+id)...); c != 200 {
							t.Fatalf("%s: preparing: %d %s", op.ID, c, b)
						}
					}
					if op.Name == "restore" || op.Name == "erase" {
						c, _, b := call("DELETE", "/"+plural+"/"+id, "", match("/"+plural+"/"+id)...)
						if c != 204 {
							t.Fatalf("%s: preparing: %d %s", op.ID, c, b)
						}
						deletedMatch = []string{"If-Match", `"2"`} // the delete made version 2
					}
				}
				body := bodies[op.ID]
				switch op.ID {
				case "batch":
					body = batch
				case "create_decision", "create_decision_version", "create_flow", "create_flow_version", "create_approval_request", "create_approval":
					body = creating(op.Resource)
				case "update_decision", "update_decision_version", "update_flow", "update_flow_version": // a PUT of what it was made with
					body = setup
				case "requirements_flow_version":
					body = "{}"
				case "evaluate_decision": // a version of the decision, on what the body gives
					body = `{"version_id":"` + post("/decision_versions", `{"decision_id":"`+id+`","table":`+table+`}`) + `"}`
				case "activate_decision": // the parent's action names a version of it
					body = `{"active_version_id":"` + post("/decision_versions", `{"decision_id":"`+id+`","table":`+table+`}`) + `"}`
				case "activate_flow":
					body = `{"active_version_id":"` + post("/flow_versions", `{"flow_id":"`+id+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`) + `"}`
				}
				if body != "" && !validates(t, op.InputSchema, body) {
					t.Errorf("%s: the input schema refuses the body %s", op.ID, body)
				}
				var hdr []string
				if op.IfMatch && id != "" {
					hdr = append(hdr, deletedMatch...)
					if deletedMatch == nil {
						hdr = append(hdr, match("/"+strings.Split(op.Path, "/")[1]+"/"+id)...)
					}
				}
				if body != "" && op.Method == "PATCH" {
					hdr = append(hdr, "Content-Type", "application/merge-patch+json")
				}
				code, _, answer := call(op.Method, path, body, hdr...)
				if code < 200 || code > 299 {
					t.Errorf("%s: %d %.200s", op.ID, code, answer)
					continue
				}
				switch {
				case op.OutputSchema == nil && answer != "":
					t.Errorf("%s: no output schema, but the answer is %.100s", op.ID, answer)
				case op.OutputSchema != nil && !validates(t, op.OutputSchema, answer):
					t.Errorf("%s: the answer does not validate against the output schema: %.300s", op.ID, answer)
				}
			}
		}
	})
}

// ---- catalogue_route ----

// catalogueDoc is the part of /catalogue.json the route tests read.
type catalogueDoc struct {
	Operations json.RawMessage `json:"operations"`
	Problems   []struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
		Retry  string `json:"retry"`
		Fix    string `json:"fix"`
	} `json:"problems"`
	Resources []struct {
		Name    string   `json:"name"`
		Actions []string `json:"actions"`
		Fields  []struct {
			Name string `json:"name"`
		} `json:"fields"`
	} `json:"resources"`
}

func readCatalogue(t *testing.T, body string) catalogueDoc {
	t.Helper()
	var d catalogueDoc
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("the catalogue is not JSON: %v: %.200s", err, body)
	}
	return d
}

// TestTheCatalogueRouteServesTheOperationsInOrder: the operations member is json.Marshal of z0.Operations of the same schemas, and the
// resource filter keeps one resource's rows, in the same order, with its vocabulary.
func TestTheCatalogueRouteServesTheOperationsInOrder(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Docket{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(ops)
	_, ts := postgresApp(t, schemas)
	code, hdr, body := hdo(t, "GET", ts.URL+"/catalogue.json", "")
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
		t.Fatalf("/catalogue.json: %d %v", code, hdr)
	}
	d := readCatalogue(t, body)
	if string(d.Operations) != string(want) {
		t.Errorf("operations differ from json.Marshal(Operations):\n%.300s\n%.300s", d.Operations, want)
	}
	if len(d.Resources) != 2+2+7+2 || len(d.Problems) == 0 { // with core's two decision resources, seven flow resources and two approval resources
		t.Errorf("resources %d, problems %d", len(d.Resources), len(d.Problems))
	}
	if strings.Contains(body, `"implies"`) { // a scope gives only its exact name
		t.Errorf("the catalogue lists implications: %.300s", body)
	}

	_, _, one := hdo(t, "GET", ts.URL+"/catalogue.json?resource=docket", "")
	d = readCatalogue(t, one)
	var rows []Operation
	if err := json.Unmarshal(d.Operations, &rows); err != nil {
		t.Fatal(err)
	}
	var wantRows []Operation
	for _, o := range ops {
		if o.Resource == "docket" {
			wantRows = append(wantRows, o)
		}
	}
	if len(rows) == 0 || len(rows) != len(wantRows) {
		t.Fatalf("filtered rows %d, want %d", len(rows), len(wantRows))
	}
	for i := range rows {
		if rows[i].ID != wantRows[i].ID {
			t.Errorf("row %d: %s, want %s", i, rows[i].ID, wantRows[i].ID)
		}
	}
	if len(d.Resources) != 1 || d.Resources[0].Name != "docket" || len(d.Resources[0].Fields) == 0 {
		t.Errorf("filtered resources: %+v", d.Resources)
	}
	for _, o := range rows {
		if o.Resource != "docket" {
			t.Errorf("the filter kept %s of %s", o.ID, o.Resource)
		}
	}
}

// TestTheCatalogueRouteRefusesWhatItDoesNotKnow: an unknown resource, another parameter and a repeated one are 400 invalid_query, not an
// empty list.
func TestTheCatalogueRouteRefusesWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Docket{}})
	for _, q := range []string{"?resource=nothing", "?resource=", "?other=1", "?resource=docket&other=1", "?resource=docket&resource=docket", "?resource=docket&resource=docket&other=1", "?resource=docket&resource=nothing"} {
		code, _, body := hdo(t, "GET", ts.URL+"/catalogue.json"+q, "")
		if code != 400 || !strings.Contains(body, `"invalid_query"`) {
			t.Errorf("%s: %d %.120s", q, code, body)
		}
	}
	if code, _, _ := hdo(t, "GET", ts.URL+"/catalogue.json?resource=docket", ""); code != 200 {
		t.Errorf("a known resource: %d", code)
	}
}

// TestTheMembersOfTheCatalogueAreSpelled: the names a program reads, in Go and in the JSON, each written out here, so a rename of one is seen
// by more than a file that is written anew. A member that is added is not in the list and passes.
func TestTheMembersOfTheCatalogueAreSpelled(t *testing.T) {
	t.Parallel()
	for typ, want := range map[reflect.Type]string{
		reflect.TypeFor[Operation](): "Resource resource Name name ID id Method method Path path Effect effect Op op Result result Scope scope From from To to Input input " +
			"Sets sets Idempotent idempotent IfMatch if_match Errors errors Label label Description description Fields fields Query query InputSchema input_schema OutputSchema output_schema",
		reflect.TypeFor[FormField](): "Name name Type type Required required Default default Options options List list MinItems minItems MaxItems maxItems MinLength minLength " +
			"MaxLength maxLength Minimum minimum Maximum maximum WriteOnly writeOnly ReadOnly readOnly Immutable immutable Description description Strict strict " +
			"Precision precision Scale scale Accept accept MaxSize maxSize Label label Title title",
	} {
		for pair := range slices.Chunk(strings.Fields(want), 2) {
			f, ok := typ.FieldByName(pair[0])
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); !ok || name != pair[1] {
				t.Errorf("%s.%s: there %v, in JSON %q, want %q", typ.Name(), pair[0], ok, name, pair[1])
			}
		}
	}
	if got := []Effect{EffectRead, EffectWrite, EffectHighImpact}; !slices.Equal(got, []Effect{"read", "write", "high_impact"}) {
		t.Errorf("the words of an effect: %q", got)
	}

	opts := append(allowTables(Docket{}), withHandler(th("mailer", func(context.Context, http.Handler, Event) error { return nil })))
	a, err := New([]Interface{Docket{}}, append(opts, pgStore(t, []Interface{Docket{}}, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	get := func(query string) (doc map[string][]map[string]any) {
		t.Helper()
		code, _, body := hdo(t, "GET", ts.URL+"/catalogue.json"+query, "")
		if err := json.Unmarshal([]byte(body), &doc); code != 200 || err != nil {
			t.Fatalf("%s: %d %v %.200s", query, code, err, body)
		}
		return doc
	}
	has := func(what string, m map[string]any, members string) {
		t.Helper()
		for _, name := range strings.Fields(members) {
			if _, ok := m[name]; !ok {
				t.Errorf("%s has no %q: %v", what, name, m)
			}
		}
	}
	doc := get("?resource=docket")
	if len(doc) != 3 || len(doc["operations"]) == 0 || len(doc["problems"]) != len(rest.ProblemTable()) || len(doc["resources"]) != 1 {
		t.Fatalf("the catalogue has %v", slices.Sorted(maps.Keys(doc)))
	}
	for _, p := range doc["problems"] {
		has("a problem", p, "code status retry fix")
	}
	r := doc["resources"][0]
	has("a resource", r, "name actions fields rule")
	if acts := fmt.Sprint(r["actions"]); !strings.Contains(acts, "close") || strings.Contains(acts, "read") || !strings.Contains(acts, "get") || !strings.Contains(acts, "list") {
		t.Errorf("the actions a row may name: %v", r["actions"])
	}
	fields := map[string]map[string]any{}
	for _, f := range r["fields"].([]any) {
		f := f.(map[string]any)
		fields[f["name"].(string)] = f
	}
	for name, want := range map[string]map[string]any{
		"state":      {"name": "state", "kind": "string", "enum": []any{"open", "closed"}, "cmps": []any{"eq", "in"}},
		"created_at": {"name": "created_at", "kind": "time", "cmps": []any{"eq", "gt", "gte", "lt", "lte"}, "query": true},
	} {
		if !reflect.DeepEqual(fields[name], want) {
			t.Errorf("the field %s: %v, want %v", name, fields[name], want)
		}
	}

	compact := get("?view=compact&resource=docket")
	if len(compact) != 2 {
		t.Errorf("the compact view has %v", slices.Sorted(maps.Keys(compact)))
	}
	rows := map[any]map[string]any{}
	for _, o := range compact["operations"] {
		rows[o["id"]] = o
	}
	has("the compact row of an action", rows["close_docket"], "id resource name method path effect from to")
	has("the compact row of a create", rows["create_docket"], "input")
	has("the compact row of a list", rows["list_dockets"], "query")
	has("a compact resource", compact["resources"][0], "name href rule")
	var view struct {
		Resource string
		Names    []map[string]any
	}
	_, _, body := hdo(t, "GET", ts.URL+"/catalogue.json?view=rule&resource=docket", "")
	if err := json.Unmarshal([]byte(body), &view); err != nil || view.Resource != "docket" {
		t.Fatalf("view=rule: %v %.200s", err, body)
	}
	names := map[any]map[string]any{}
	for _, n := range view.Names {
		names[n["name"]] = n
	}
	has("a field of a rule", names["state"], "name places kind enum empty cmps")
	has("what a request says", names["$request.action"], "name kind enum empty cmps")
	has("the modules of this app", names["$request.handler"], "enum")

	// what the app serves is there whole, core's outbox_message too, which Operations of the schemas leaves out
	if ops := get("?resource=outbox_message")["operations"]; len(ops) == 0 {
		t.Error("the catalogue lists no operation of outbox_message in an app with a handler")
	}
}

// compactCatalogue is ?view=compact, as the tests read it.
type compactCatalogue struct {
	Operations []struct {
		ID       string   `json:"id"`
		Resource string   `json:"resource"`
		Name     string   `json:"name"`
		Method   string   `json:"method"`
		Path     string   `json:"path"`
		Effect   string   `json:"effect"`
		Input    []string `json:"input"`
		Query    []string `json:"query"`
		From     []string `json:"from"`
		To       string   `json:"to"`
	} `json:"operations"`
	Resources []struct {
		Name string `json:"name"`
		Href string `json:"href"`
	} `json:"resources"`
}

func fieldNames(fs []FormField) (out []string) {
	for _, f := range fs {
		out = append(out, f.Name)
	}
	return out
}

// TestTheCompactCatalogueListsEveryOperationWithNoSchema: one row per operation in the order of the full page, its input names the names of
// the full row's fields, no schema and no problem table anywhere, and each resource's href opens the plain ?resource= page.
func TestTheCompactCatalogueListsEveryOperationWithNoSchema(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Docket{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	_, ts := postgresApp(t, schemas)
	code, _, body := hdo(t, "GET", ts.URL+"/catalogue.json?view=compact", "")
	if code != 200 {
		t.Fatalf("view=compact: %d %.200s", code, body)
	}
	var d compactCatalogue
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Operations) != len(ops) {
		t.Fatalf("%d rows, want %d", len(d.Operations), len(ops))
	}
	for i, o := range ops {
		r := d.Operations[i]
		if r.ID != o.ID || r.Resource != o.Resource || r.Name != o.Name || r.Method != o.Method || r.Path != o.Path || r.Effect != string(o.Effect) ||
			r.To != o.To || !slices.Equal(r.From, o.From) || !slices.Equal(r.Input, fieldNames(o.Fields)) || !slices.Equal(r.Query, fieldNames(o.Query)) {
			t.Errorf("row %d: %+v, want the row of %s", i, r, o.ID)
		}
	}
	for _, no := range []string{"input_schema", "output_schema", `"problems"`, `"fields"`, `"errors"`, `"input":null`, `"from":null`} { // an empty member is absent or [], never null
		if strings.Contains(body, no) {
			t.Errorf("the compact page has %s", no)
		}
	}
	if len(d.Resources) != 2+2+7+2 {
		t.Fatalf("resources: %+v", d.Resources)
	}
	for _, r := range d.Resources {
		if !strings.HasPrefix(r.Href, "/catalogue.json?resource="+r.Name) {
			t.Errorf("href of %s: %s", r.Name, r.Href)
		}
	}
	code, _, full := hdo(t, "GET", ts.URL+d.Resources[0].Href, "")
	_, _, plain := hdo(t, "GET", ts.URL+"/catalogue.json?resource="+d.Resources[0].Name, "")
	if code != 200 || full != plain || !strings.Contains(full, `"input_schema"`) {
		t.Errorf("the href of %s: %d, equal to the plain page %v", d.Resources[0].Name, code, full == plain)
	}
}

// TestTheCatalogueSaysWhatAFlowMayUse: what starts a flow and what a step calls, of a resource of the app and of one of the engine; a file and the batch are neither.
func TestTheCatalogueSaysWhatAFlowMayUse(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Docket{}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, o := range ops {
		got[o.ID] = strings.Join(o.Flow, " ")
		if short, _ := compactOperation(o)["flow"].([]string); !slices.Equal(short, o.Flow) {
			t.Errorf("%s: the compact row says %q, the full one %q", o.ID, short, o.Flow)
		}
	}
	for id, want := range map[string]string{"create_docket": "start step", "close_docket": "start step", "get_docket": "step", "list_dockets": "step", "create_flow_run": "", "pause_flow_run": "", "get_flow": "", "batch": "", "create_decision": "start"} {
		if is, there := got[id]; !there || is != want {
			t.Errorf("%s: %q (there %v), want %q", id, is, there, want)
		}
	}
}

// TestTheCompactCatalogueFiltersAndRefuses: the two parameters combine; an unknown view, a repeated view and a third parameter are 400
// invalid_query; the access rule is the OpenAPI document's.
func TestTheCompactCatalogueFiltersAndRefuses(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Docket{}, Purchase{}})
	_, _, body := hdo(t, "GET", ts.URL+"/catalogue.json?view=compact&resource=docket", "")
	var d compactCatalogue
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Operations) == 0 || len(d.Resources) != 1 || d.Resources[0].Name != "docket" {
		t.Fatalf("view=compact&resource=docket: %.300s", body)
	}
	for _, o := range d.Operations {
		if o.Resource != "docket" {
			t.Errorf("the filter kept %s of %s", o.ID, o.Resource)
		}
	}
	for _, q := range []string{"?view=other", "?view=rule", "?view=rule&resource=nothing", "?view=", "?view=compact&view=compact", "?view=compact&view=compact&other=1", "?view=compact&other=1", "?view=compact&resource=nothing", "?resource=docket&view=compact&view=other"} {
		code, _, b := hdo(t, "GET", ts.URL+"/catalogue.json"+q, "")
		if code != 400 || !strings.Contains(b, `"invalid_query"`) {
			t.Errorf("%s: %d %.120s", q, code, b)
		}
	}
	f := newAuth(t, nil, []Interface{Order{}})
	if c := f.do("GET", "/catalogue.json?view=compact", bearerOf("rest")...).Code; c != 200 {
		t.Errorf("with a token: %d", c)
	}
	if c := f.do("GET", "/catalogue.json?view=compact").Code; c != 401 {
		t.Errorf("with no token: %d", c)
	}
}

// TestTheEntryLinksTheCompactCatalogue: the entry has _links.catalogue, with the root the other pages have, under a base path and under
// http.StripPrefix; the full page stays the same, with no relation of its own.
func TestTheEntryLinksTheCompactCatalogue(t *testing.T) {
	t.Parallel()
	hyper := []string{"Accept", "application/vnd.z0+json"}
	_, ts := postgresApp(t, []Interface{Docket{}})
	_, _, root := hdo(t, "GET", ts.URL+"/", "", hyper...)
	if !strings.Contains(root, `"catalogue":{"href":"/catalogue.json?view=compact"}`) || strings.Contains(root, `"href":"/catalogue.json"`) {
		t.Errorf("the entry: %.400s", root)
	}

	h := handlerFor(t, []Interface{Docket{}}, WithBasePath("/api"))
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept", hyper[1])
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"catalogue":{"href":"/api/catalogue.json?view=compact"}`) {
		t.Errorf("under a base path: %.400s", w.Body)
	}
	r = httptest.NewRequest("GET", "/catalogue.json?view=compact", nil) // WithBasePath only prefixes the links; the routes are served at the root
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"href":"/api/catalogue.json?resource=docket"`) {
		t.Errorf("the resource href under a base path: %.300s", w.Body)
	}

	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", handlerFor(t, []Interface{Docket{}})))
	ps := httptest.NewServer(mux)
	after(t, ps.Close)
	_, _, root = hdo(t, "GET", ps.URL+"/api/", "", hyper...)
	if !strings.Contains(root, `"catalogue":{"href":"/api/catalogue.json?view=compact"}`) || !strings.Contains(root, `"service-desc":{"href":"/api/openapi.json"}`) {
		t.Errorf("under StripPrefix: %.400s", root)
	}
	_, _, page := hdo(t, "GET", ps.URL+"/api/catalogue.json?view=compact", "")
	if !strings.Contains(page, `"href":"/api/catalogue.json?resource=docket"`) {
		t.Errorf("the resource href under StripPrefix: %.300s", page)
	}
}

// Cabinet and Archive have 25 and 45 fields as an application has them: a set of words, an amount, an instant and a text, each a filter of the list.
type (
	Cabinet struct{ Schema }
	Archive struct{ Schema }
)

func (Cabinet) Fields() []Field { return manyFields(25) }
func (Archive) Fields() []Field { return manyFields(45) }

func manyFields(n int) (out []Field) {
	for i := range n {
		name := fmt.Sprintf("item_%d", i)
		out = append(out, []Field{Enum(name).Values("draft", "submitted", "approved", "rejected").Default("draft").Filter(), Decimal(name, 12, 2).Filter().Sort(),
			Time(name).Filter().Sort(), String(name).MaxLen(50).Optional().Filter()}[i%4])
	}
	return out
}

// TestTheCatalogueOverMCPFitsTheAnswerLimit: open with no href, the catalogue link, then a resource's href: both answers are returned; the
// whole page is still refused as too long; the instructions and the description of open name the link. What a rule may read has a page of its own, which both name.
func TestTheCatalogueOverMCPFitsTheAnswerLimit(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(handlerFor(t, []Interface{Order{}, Purchase{}, Docket{}}))
	after(t, ts.Close)
	cs := mcpSession(t, ts.URL+"/mcp")
	wide := httptest.NewServer(handlerFor(t, []Interface{Cabinet{}, Archive{}}))
	after(t, wide.Close)
	of := mcpSession(t, wide.URL+"/mcp")
	var page struct {
		Document struct {
			Operations []any
			Resources  []struct{ Name, Href, Rule string }
		}
	}
	text, isErr := tool(t, of, "open", map[string]any{"href": "/catalogue.json?resource=cabinet"})
	if err := json.Unmarshal([]byte(text), &page); isErr || err != nil || len(page.Document.Operations) == 0 || page.Document.Resources[0].Rule != "/catalogue.json?view=rule&resource=cabinet" {
		t.Errorf("the page of 25 fields: %d %v %.300s", len(text), err, text)
	}
	for _, name := range []string{"cabinet", "archive"} {
		var rule struct {
			Document struct {
				Resource string
				Names    []struct {
					Name string
					Cmps []string
				}
			}
		}
		text, isErr = tool(t, of, "open", map[string]any{"href": "/catalogue.json?view=rule&resource=" + name})
		if err := json.Unmarshal([]byte(text), &rule); isErr || err != nil || rule.Document.Resource != name || len(rule.Document.Names) < 25 || len(rule.Document.Names[0].Cmps) == 0 || !strings.Contains(text, `"$request.approval_request"`) {
			t.Errorf("what a rule of %s may read: %d %v %.300s", name, len(text), err, text)
		}
		t.Logf("%s: %d characters", name, len(text))
	}
	var entry struct {
		Document struct {
			Links struct {
				Catalogue struct{ Href string } `json:"catalogue"`
			} `json:"_links"`
		}
	}
	text, isErr = tool(t, cs, "open", nil)
	if err := json.Unmarshal([]byte(text), &entry); isErr || err != nil || entry.Document.Links.Catalogue.Href == "" {
		t.Fatalf("the entry: %v %v %.300s", isErr, err, text)
	}
	text, isErr = tool(t, cs, "open", map[string]any{"href": entry.Document.Links.Catalogue.Href})
	if isErr || len(text) > 30000 {
		t.Fatalf("the compact catalogue: %v, %d characters: %.200s", isErr, len(text), text)
	}
	if err := json.Unmarshal([]byte(text), &page); err != nil || len(page.Document.Resources) == 0 {
		t.Fatalf("the compact catalogue: %v %.300s", err, text)
	}
	for _, r := range page.Document.Resources {
		if r.Rule != "/catalogue.json?view=rule&resource="+r.Name {
			t.Errorf("the rule of %s: %s", r.Name, r.Rule)
		}
		if r.Name != "docket" {
			continue
		}
		if text, isErr = tool(t, cs, "open", map[string]any{"href": r.Href}); isErr || !strings.Contains(text, `"input_schema"`) {
			t.Errorf("the href of docket: %v %.200s", isErr, text)
		}
	}
	if text, isErr = tool(t, cs, "open", map[string]any{"href": "/catalogue.json"}); !isErr || !strings.Contains(text, "too long") {
		t.Errorf("the whole page: %v %.200s", isErr, text)
	}
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == "open" && !strings.Contains(tl.Description, "catalogue link") {
			t.Errorf("the description of open: %s", tl.Description)
		}
	}
}

// TestTheCatalogueRouteHasTheAccessRuleOfTheOpenAPIDocument: for each of the cases /openapi.json has, the two answer the same status.
func TestTheCatalogueRouteHasTheAccessRuleOfTheOpenAPIDocument(t *testing.T) {
	t.Parallel()
	both := func(name string, do func(path string) int, want int) {
		t.Helper()
		o, c := do("/openapi.json"), do("/catalogue.json")
		if o != want || c != o {
			t.Errorf("%s: openapi %d, catalogue %d, want %d", name, o, c, want)
		}
	}
	f := newAuth(t, nil, []Interface{Order{}})
	both("token", func(p string) int { return f.do("GET", p, bearerOf("rest")...).Code }, 200)
	both("no token", func(p string) int { return f.do("GET", p).Code }, 401)
	both("bad token", func(p string) int { return f.do("GET", p, bearerOf("nope")...).Code }, 401)

	_, ts := postgresApp(t, []Interface{Order{}})
	both("no WithAuth", func(p string) int { c, _, _ := hdo(t, "GET", ts.URL+p, ""); return c }, 200)

	v := anonBlog(t)
	both("visitor", func(p string) int { return v.do("GET", p).Code }, 401)
	both("visitor with a token", func(p string) int { return v.do("GET", p, bearerOf("rest")...).Code }, 200)
}

// ---- catalogue_scopes ----

// TestCatalogueIsTheOneSourceOfScopes is the gate of Scopes.one_op_one_scope: the Scope column of the catalogue is the one list of scope
// names, and everything that names scopes reads it. The app is the core one (decisions, flows, approvals) with a move, a Digest that rotates,
// a File and an Immutable resource.
func TestCatalogueIsTheOneSourceOfScopes(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Rot{}, Claim{}, Chronicle{}}
	rs, err := newConfig(nil).resources(schemas) // as Scopes has them: core's resources are there, outbox_message too
	if err != nil {
		t.Fatal(err)
	}
	rs = new(config).judged(rs) // include all the read operations the app serves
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

// ---- catalogue_upload ----

// TestTheRowOfAnUploadIsWhatTheRouteAnswers: the answer of an upload is valid against the OutputSchema of its row, it has no JSON input,
// and each code the route answers is among the Errors of the row and in the table of the problems.
func TestTheRowOfAnUploadIsWhatTheRouteAnswers(t *testing.T) {
	t.Parallel()
	op := nodeOps(t, Claim{})["upload_claim_receipt"]
	if op.ID == "" || op.InputSchema != nil || len(op.Fields) != 0 {
		t.Fatalf("the row of the upload: %+v", op)
	}
	v := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "ann", Audience: restAud}, nil
	}
	ts := httptest.NewServer(newAuth(t, v, []Interface{Claim{}}).app)
	after(t, ts.Close)
	png := "\x89PNG\r\n\x1a\n"
	table := map[string]bool{}
	for _, p := range rest.ProblemTable() {
		table[p.Code] = true
	}
	for _, c := range []struct {
		name, ctype, body string
		status            int
		code              string
	}{
		{"stored", "image/png", png, 201, ""},
		{"wrong type", "text/plain", "x", 415, "unsupported_media"},
		{"too large", "image/png", png + strings.Repeat("x", 2<<10), 413, "body_too_large"},
	} {
		status, _, body := hdo(t, "POST", ts.URL+"/claims/receipt/upload", c.body, "Content-Type", c.ctype, "Authorization", "Bearer t")
		if status != c.status {
			t.Fatalf("%s: %d %s", c.name, status, body)
		}
		if c.code == "" {
			if !validates(t, op.OutputSchema, body) {
				t.Errorf("the answer %s is not valid against the output schema", body)
			}
			continue
		}
		var p struct{ Code string }
		if err := json.Unmarshal([]byte(body), &p); err != nil || p.Code != c.code {
			t.Fatalf("%s: code %q (%v) in %s", c.name, p.Code, err, body)
		}
		if !slices.Contains(op.Errors, c.code) || !table[c.code] {
			t.Errorf("%s: %s is in the Errors of the row %t and in the table %t", c.name, c.code, slices.Contains(op.Errors, c.code), table[c.code])
		}
	}
}

// ---- openapi_body ----

// bodyChecker returns a func that says whether a JSON body satisfies the component of the OpenAPI document.
func bodyChecker(t *testing.T, doc []byte) func(component, body string) error {
	t.Helper()
	var d struct {
		Components struct{ Schemas map[string]json.RawMessage }
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		t.Fatalf("%v: %s", err, doc)
	}
	return func(component, body string) error {
		raw, ok := d.Components.Schemas[component]
		if !ok {
			t.Fatalf("no schema %s", component)
		}
		var s jsonschema.Schema
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("%s: %v", component, err)
		}
		rs, err := s.Resolve(nil)
		if err != nil {
			t.Fatalf("%s: %v", component, err)
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		return rs.Validate(v)
	}
}

// A body is valid against its schema exactly when the server takes it: a field with a Default is filled by the server, so a create and a
// replace that leave it out are valid, and a field with none that a body leaves out is still invalid.
func TestTheBodySchemasRequireWhatTheServerRequires(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, `{"key":"person-writes","when":{"all":[{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`)
	w := f.do("GET", "/openapi.json", bearerOf("person")...)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	valid := bodyChecker(t, w.Body.Bytes())
	if c := f.send(t, "/notices", `{"title":"no-note"}`, bearerOf("person")...); c.Code != 201 { // the server fills the note
		t.Fatalf("a create without the Default field: %d %s", c.Code, c.Body)
	}
	if err := valid("notice_create", `{"title":"no-note"}`); err != nil {
		t.Errorf("the create body the server takes is invalid: %v", err)
	}
	id := f.newNotice(t, "closed")
	req := httptest.NewRequest("PUT", "/notices/"+id, strings.NewReader(`{"title":"x"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("Authorization", "Bearer person")
	u := httptest.NewRecorder()
	f.app.ServeHTTP(u, req)
	if u.Code != 200 {
		t.Fatalf("a replace without the Default field: %d %s", u.Code, u.Body)
	}
	if err := valid("notice_replace", `{"title":"x"}`); err != nil {
		t.Errorf("the replace body the server takes is invalid: %v", err)
	}
	for _, c := range []string{"notice_create", "notice_replace"} {
		if err := valid(c, `{"note":"n"}`); err == nil { // the title has no Default
			t.Errorf("%s accepts a body with no title", c)
		}
	}
	if c := f.send(t, "/notices", `{"note":"n"}`, bearerOf("person")...); c.Code != 400 {
		t.Errorf("a create with no title: %d %s", c.Code, c.Body)
	}
}

// A Generated field is given by the database and a body that names it with another value is a 400, so a typed client must be able to
// create and replace without it: neither body schema requires it, and both list it readOnly (as the system fields are).
func TestTheBodySchemasDoNotRequireAGeneratedField(t *testing.T) {
	t.Parallel()
	url := saleServer(t, true)
	c, _, doc := saleCall(t, "GET", url+"/openapi.json", "", "")
	if c != 200 {
		t.Fatalf("%d %s", c, doc)
	}
	valid := bodyChecker(t, []byte(doc))
	body := `{"customer":"Ann","qty":3}`
	c, etag, b := saleCall(t, "POST", url+"/sales", "", body)
	if c != 201 {
		t.Fatalf("a create that names no Generated field: %d %s", c, b)
	}
	if c, _, b := saleCall(t, "PUT", url+"/sales/"+idOf(t, b), etag, body); c != 200 {
		t.Fatalf("a replace that names no Generated field: %d %s", c, b)
	}
	for _, s := range []string{"sale_create", "sale_replace"} {
		if err := valid(s, body); err != nil {
			t.Errorf("%s refuses the body the server takes: %v", s, err)
		}
		if err := valid(s, `{"customer":"Ann"}`); err == nil {
			t.Errorf("%s accepts a body with no qty", s)
		}
	}
	var d struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any
			}
		}
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"sale_create", "sale_replace"} {
		for _, f := range []string{"number", "total", "region"} {
			if d.Components.Schemas[s].Properties[f]["readOnly"] != true {
				t.Errorf("%s.%s: %v, want a readOnly property", s, f, d.Components.Schemas[s].Properties[f])
			}
		}
	}
}

// Sealer has a Secret the Hook gives on a create, as the keys of contrib/identity have.
type Sealer struct{ Schema }

func (Sealer) Fields() []Field {
	return []Field{String("name"), String("sealed").Secret().HookSet()}
}
func (Sealer) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			rec["sealed"] = "S-1"
		}
		return nil
	}
}

// A HookSet field is given by the module: a create that names it is refused and a replace that leaves it out keeps it, so no body schema
// requires it, a Secret one included (a create without it is 201).
func TestTheBodySchemasDoNotRequireAHookSetField(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Stamped{}, Sealer{}}, allowAllSeed([]Interface{Stamped{}, Sealer{}})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	c, doc := asUser(a, "", "GET", "/openapi.json", "")
	if c != 200 {
		t.Fatalf("%d %s", c, doc)
	}
	valid := bodyChecker(t, []byte(doc))
	for _, s := range []string{"stamped_create", "stamped_replace", "sealer_create", "sealer_replace"} {
		if err := valid(s, `{"name":"x"}`); err != nil {
			t.Errorf("%s refuses the body the server takes: %v", s, err)
		}
		if err := valid(s, `{}`); err == nil {
			t.Errorf("%s accepts a body with no name", s)
		}
	}
	if c, b := asUser(a, "", "POST", "/sealers", `{"name":"x"}`); c != 201 {
		t.Errorf("a create that names no Secret the Hook gives: %d %s, want 201", c, b)
	}
}

// ---- openapi_masked ----

// A read rule may leave a declared field out of an answer, and the document is made before anyone asks: the schema of an answer must
// not promise the field (a typed client would), while the body of a create and of a replace still requires it. Here the only read row
// lists note, so a notice shows no title, a field a notice must have when it is written.
func TestTheOpenAPINeverRequiresAFieldTheReadMasks(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["note"]}}`)
	id := f.newNotice(t, "closed")
	got := f.do("GET", "/notices/"+id, bearerOf("person")...)
	if shown := fieldsOf(t, got.Body.Bytes(), "title", "note"); got.Code != 200 || shown["title"] || !shown["note"] {
		t.Fatalf("the get shows %v: %d %s", shown, got.Code, got.Body)
	}
	w := f.do("GET", "/openapi.json", bearerOf("person")...)
	var doc struct {
		Components struct {
			Schemas map[string]struct{ Required []string }
		}
		Paths map[string]struct {
			Put struct {
				RequestBody struct {
					Content map[string]struct {
						Schema struct {
							Ref string `json:"$ref"`
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); w.Code != 200 || err != nil {
		t.Fatalf("%d %v %s", w.Code, err, w.Body)
	}
	s := doc.Components.Schemas
	if slices.Contains(s["notice"].Required, "title") || !slices.Contains(s["notice"].Required, "id") {
		t.Errorf("the answer requires %v: not the title a read may hide, and the id", s["notice"].Required)
	}
	for _, name := range []string{"notice_replace", "notice_create"} {
		if !slices.Contains(s[name].Required, "title") {
			t.Errorf("%s requires %v, want the title", name, s[name].Required)
		}
	}
	if ref := doc.Paths["/notices/{id}"].Put.RequestBody.Content["application/json"].Schema.Ref; ref != "#/components/schemas/notice_replace" {
		t.Errorf("a replace takes %q", ref)
	}
}

// ---- operations ----

func TestOperationsListsTheCatalogueOfPurchase(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Purchase{}})
	if err != nil {
		t.Fatal(err)
	}
	batch := mustOp(t, ops, "batch")
	if len(ops) != 12+13+53+12+12 || batch.Scope != "" || batch.Effect != EffectWrite || !batch.Idempotent { // with core's 13 of the decisions, 53 of the flows and 12 of the approvals, and an erase of each of the twelve resources
		t.Fatalf("want batch among 12+13+53+12+12 operations, got %d: %+v", len(ops), batch)
	}
	if !slices.IsSortedFunc(ops, func(a, b Operation) int { return strings.Compare(a.Path+" "+a.Method, b.Path+" "+b.Method) }) {
		t.Errorf("the operations are not in the order of the OpenAPI paths")
	}
	want := map[string]struct {
		effect   Effect
		scope    string
		from     []string
		to       string
		input    []string
		ifMatch  bool
		idem     bool
		errorHas string
	}{
		"list_purchases":   {effect: EffectRead, scope: "purchases:list", errorHas: "invalid_query"},
		"get_purchase":     {effect: EffectRead, scope: "purchases:read", errorHas: "not_found"},
		"create_purchase":  {effect: EffectWrite, scope: "purchases:create", idem: true, errorHas: "invalid_record"},
		"update_purchase":  {effect: EffectWrite, scope: "purchases:update", ifMatch: true, idem: true, errorHas: "precondition_failed"},
		"patch_purchase":   {effect: EffectWrite, scope: "purchases:patch", ifMatch: true, idem: true, errorHas: "contention"},
		"delete_purchase":  {effect: EffectWrite, scope: "purchases:delete", ifMatch: true, idem: true, errorHas: "not_found"},
		"restore_purchase": {effect: EffectWrite, scope: "purchases:restore", ifMatch: true, idem: true, errorHas: "precondition_required"},
		"erase_purchase":   {effect: EffectWrite, scope: "purchases:erase", ifMatch: true, idem: true, errorHas: "in_use"},
		"pay_purchase":     {effect: EffectWrite, scope: "purchases:pay", from: []string{"new"}, to: "paid", ifMatch: true, idem: true, errorHas: "invalid_header"},
		"ship_purchase":    {effect: EffectWrite, scope: "purchases:ship", from: []string{"paid"}, to: "shipped", ifMatch: true, idem: true, errorHas: "invalid_header"},
		"cancel_purchase":  {effect: EffectHighImpact, scope: "purchases:cancel", from: []string{"new", "paid"}, to: "cancelled", input: []string{"cancel_reason"}, ifMatch: true, idem: true, errorHas: "invalid_header"},
		"reopen_purchase":  {effect: EffectWrite, scope: "purchases:reopen", ifMatch: true, idem: true, errorHas: "invalid_header"},
	}
	for _, o := range ops {
		if o.ID == "batch" || coreResource(o.Resource) { // TestTheRowSaysItsOpAndResult lists them
			continue
		}
		w, ok := want[o.ID]
		if !ok {
			t.Errorf("unexpected operation %s", o.ID)
			continue
		}
		if o.Resource != "purchase" || o.Effect != w.effect || o.Scope != w.scope || !slices.Equal(o.From, w.from) || o.To != w.to ||
			!slices.Equal(o.Input, w.input) || o.IfMatch != w.ifMatch || o.Idempotent != w.idem || !slices.Contains(o.Errors, w.errorHas) || !slices.IsSorted(o.Errors) {
			t.Errorf("%s: got %+v, want %+v", o.ID, o, w)
		}
	}
	for _, c := range []string{"invalid_body", "unsupported_media", "contention", "outcome_unknown", "database_refused", "key_reused"} {
		if !slices.Contains(mustOp(t, ops, "patch_purchase").Errors, c) || slices.Contains(mustOp(t, ops, "get_purchase").Errors, c) {
			t.Errorf("%s: a write that takes a body and may be retried has it, a get has not", c)
		}
	}
	for _, o := range ops {
		if slices.Contains(o.Errors, "action_refused") || slices.Contains(o.Errors, "invalid_header") != (o.IfMatch || o.Idempotent) {
			t.Errorf("%s: %v (action_refused is a field code, invalid_header follows If-Match and Idempotency-Key)", o.ID, o.Errors)
		}
	}
	for _, id := range []string{"delete_purchase", "restore_purchase", "patch_purchase"} { // no Unique field, and no resource names a purchase
		if e := mustOp(t, ops, id).Errors; slices.Contains(e, "unique_conflict") || slices.Contains(e, "referenced") {
			t.Errorf("%s: %v lists a code that does not hold for a purchase", id, e)
		}
	}
	for _, o := range ops { // a purchase has no Hook; core's decision resources have the judge's, so their rows and the batch list it, and so does evaluate, which checks a table that is not saved as a save does
		if slices.Contains(o.Errors, "hook_refused") != (o.ID == "batch" || o.ID == "evaluate_decision" || coreResource(o.Resource) && o.Effect != EffectRead && o.Name != "erase") { // an erase runs no Hook
			t.Errorf("%s: %v, and only core's decision resources declare a Hook", o.ID, o.Errors)
		}
	}
}

// coreResource says whether name is one of core's seven resources, the decision tables and the flows, which every app has.
func coreResource(name string) bool {
	return slices.Contains([]string{"decision", "decision_version", "flow", "flow_version", "flow_run", "flow_step", "flow_wait", "flow_scan", "flow_task", "approval_request", "approval"}, name)
}

func mustOp(t *testing.T, ops []Operation, id string) Operation {
	t.Helper()
	i := slices.IndexFunc(ops, func(o Operation) bool { return o.ID == id })
	if i < 0 {
		t.Fatalf("no operation %s", id)
	}
	return ops[i]
}

func TestOperationsRefusesWhatNewRefuses(t *testing.T) {
	t.Parallel()
	bad := []Interface{Purchase{}, Purchase{}}
	_, want := New(bad, allowAllSeed(bad)...)
	_, got := Operations(bad)
	if want == nil || got == nil || got.Error() != want.Error() {
		t.Errorf("Operations: %v, New: %v", got, want)
	}
}

// TestTheBatchListsTheCodesOfAnEdgeOnlyInAnAppThatHasOne: Operations passes the app's resources to the batch row.
func TestTheBatchListsTheCodesOfAnEdgeOnlyInAnAppThatHasOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		schemas []Interface
		edge    bool
	}{{[]Interface{Customer{}}, true}, {[]Interface{Customer{}, Invoice{}}, true}} { // every app has core's decision_version edges
		ops, err := Operations(c.schemas)
		if err != nil {
			t.Fatal(err)
		}
		got := mustOp(t, ops, "batch").Errors
		for _, code := range []string{"referenced", "unknown_reference"} {
			if slices.Contains(got, code) != c.edge {
				t.Errorf("batch of %d schemas lists %v, %s should be listed: %v", len(c.schemas), got, code, c.edge)
			}
		}
	}
}

// TestTheRowSaysItsOpAndResult: a module reads from a row what it is to the rule and what it answers, never from its name; the
// scopes are those of the rows before Op was one of their members.
func TestTheRowSaysItsOpAndResult(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Purchase{}, Claim{}})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		op     Op
		result Result
		scope  string
	}
	want := map[string]row{
		"batch":       {"", ResultBatch, ""},
		"list_claims": {OpList, ResultPage, "claims:list"}, "get_claim": {OpGet, ResultRecord, "claims:read"},
		"create_claim": {OpCreate, ResultRecord, "claims:create"}, "update_claim": {OpUpdate, ResultRecord, "claims:update"},
		"patch_claim": {OpPatch, ResultRecord, "claims:patch"}, "delete_claim": {OpDelete, ResultNone, "claims:delete"},
		"restore_claim":          {OpRestore, ResultRecord, "claims:restore"},
		"upload_claim_receipt":   {"", ResultNone, "claims:upload_receipt"},
		"download_claim_receipt": {OpGet, ResultFile, "claims:download_receipt"}, "open_claim_receipt": {OpGet, ResultFile, "claims:open_receipt"},
		"list_purchases": {OpList, ResultPage, "purchases:list"}, "get_purchase": {OpGet, ResultRecord, "purchases:read"},
		"create_purchase": {OpCreate, ResultRecord, "purchases:create"}, "update_purchase": {OpUpdate, ResultRecord, "purchases:update"},
		"patch_purchase": {OpPatch, ResultRecord, "purchases:patch"}, "delete_purchase": {OpDelete, ResultNone, "purchases:delete"},
		"restore_purchase": {OpRestore, ResultRecord, "purchases:restore"},
		"pay_purchase":     {OpPatch, ResultRecord, "purchases:pay"}, "ship_purchase": {OpPatch, ResultRecord, "purchases:ship"},
		"cancel_purchase": {OpPatch, ResultRecord, "purchases:cancel"}, "reopen_purchase": {OpPatch, ResultRecord, "purchases:reopen"},
		// core's two decision resources, in every app
		"list_decisions": {OpList, ResultPage, "decisions:list"}, "get_decision": {OpGet, ResultRecord, "decisions:read"},
		"create_decision": {OpCreate, ResultRecord, "decisions:create"}, "update_decision": {OpUpdate, ResultRecord, "decisions:update"},
		"patch_decision": {OpPatch, ResultRecord, "decisions:patch"}, "delete_decision": {OpDelete, ResultNone, "decisions:delete"},
		"restore_decision": {OpRestore, ResultRecord, "decisions:restore"}, "evaluate_decision": {OpPatch, ResultRecord, "decisions:evaluate"},
		"list_decision_versions": {OpList, ResultPage, "decision_versions:list"}, "get_decision_version": {OpGet, ResultRecord, "decision_versions:read"},
		"create_decision_version": {OpCreate, ResultRecord, "decision_versions:create"}, "delete_decision_version": {OpDelete, ResultNone, "decision_versions:delete"},
		"activate_decision": {OpPatch, ResultRecord, "decisions:activate"}, // the pointer moves by the parent's action; a version is immutable, so it has no update, patch, restore or move
	}
	// core's five flow resources, in every app: the seven rows of a resource, and the moves of a version and of a run
	for _, r := range []struct {
		name, plural string
		moves        []string
	}{
		{"flow", "flows", []string{"activate"}}, {"flow_version", "flow_versions", []string{"requirements", "preview", "skips"}},
		{"flow_run", "flow_runs", []string{"retry", "pause", "resume", "compensate", "terminate", "settle"}}, {"flow_step", "flow_steps", nil}, {"flow_wait", "flow_waits", nil},
		{"flow_scan", "flow_scans", nil}, {"flow_task", "flow_tasks", nil},
	} {
		want["list_"+r.plural], want["get_"+r.name] = row{OpList, ResultPage, r.plural + ":list"}, row{OpGet, ResultRecord, r.plural + ":read"}
		want["create_"+r.name], want["delete_"+r.name] = row{OpCreate, ResultRecord, r.plural + ":create"}, row{OpDelete, ResultNone, r.plural + ":delete"}
		if r.name != "flow_version" && r.name != "flow_task" { // a version and a task are immutable: no update, no patch, no restore
			want["update_"+r.name], want["patch_"+r.name] = row{OpUpdate, ResultRecord, r.plural + ":update"}, row{OpPatch, ResultRecord, r.plural + ":patch"}
			want["restore_"+r.name] = row{OpRestore, ResultRecord, r.plural + ":restore"}
		}
		for _, m := range r.moves {
			want[m+"_"+r.name] = row{OpPatch, ResultRecord, r.plural + ":" + m}
		}
	}
	// core's two approval resources: an approval is Immutable (no update, patch or restore); a request has the seven rows and its cancel
	for _, r := range []struct{ name, plural string }{{"approval_request", "approval_requests"}, {"approval", "approvals"}} {
		want["list_"+r.plural], want["get_"+r.name] = row{OpList, ResultPage, r.plural + ":list"}, row{OpGet, ResultRecord, r.plural + ":read"}
		want["create_"+r.name], want["delete_"+r.name] = row{OpCreate, ResultRecord, r.plural + ":create"}, row{OpDelete, ResultNone, r.plural + ":delete"}
		if r.name == "approval_request" {
			want["update_"+r.name], want["patch_"+r.name] = row{OpUpdate, ResultRecord, r.plural + ":update"}, row{OpPatch, ResultRecord, r.plural + ":patch"}
			want["restore_"+r.name], want["cancel_"+r.name] = row{OpRestore, ResultRecord, r.plural + ":restore"}, row{OpPatch, ResultRecord, r.plural + ":cancel"}
		}
	}
	// an erase row on every stored resource, an Immutable one too (the plurals of all thirteen, by their names)
	for name, plural := range map[string]string{"claim": "claims", "purchase": "purchases", "decision": "decisions", "decision_version": "decision_versions",
		"flow": "flows", "flow_version": "flow_versions", "flow_run": "flow_runs", "flow_step": "flow_steps", "flow_wait": "flow_waits", "flow_scan": "flow_scans", "flow_task": "flow_tasks",
		"approval_request": "approval_requests", "approval": "approvals"} {
		want["erase_"+name] = row{OpErase, ResultNone, plural + ":erase"}
	}
	if len(ops) != len(want) {
		t.Errorf("%d rows, want %d", len(ops), len(want))
	}
	for _, o := range ops {
		if got := (row{o.Op, o.Result, o.Scope}); got != want[o.ID] {
			t.Errorf("%s: got %+v, want %+v", o.ID, got, want[o.ID])
		}
	}
	b, err := json.Marshal([]Operation{mustOp(t, ops, "get_claim"), mustOp(t, ops, "batch")})
	if err != nil {
		t.Fatal(err)
	}
	var members []map[string]any
	if err := json.Unmarshal(b, &members); err != nil {
		t.Fatal(err)
	}
	if _, has := members[1]["op"]; has || members[0]["op"] != "get" || members[0]["result"] != "record" || members[1]["result"] != "batch" {
		t.Errorf("the members op and result: %s", b)
	}
	// the words themselves, which a reader of the catalogue compares with
	if got := []Result{ResultNone, ResultRecord, ResultPage, ResultFile, ResultBatch}; !slices.Equal(got, []Result{"none", "record", "page", "file", "batch"}) {
		t.Errorf("the words of a result: %q", got)
	}
}

// TestResourceNameIsTheCatalogueName: ResourceName is the name the rows of the schema carry.
func TestResourceNameIsTheCatalogueName(t *testing.T) {
	t.Parallel()
	if got := ResourceName(APIKey{}); got != "api_key" || ResourceName(&APIKey{}) != got {
		t.Errorf("ResourceName(APIKey{}) = %q, want api_key, of a pointer too", got)
	}
	for _, s := range []Interface{APIKey{}, Purchase{}, Claim{}, Customer{}} {
		ops, err := Operations([]Interface{s})
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range ops {
			if o.ID != "batch" && !coreResource(o.Resource) && o.Resource != ResourceName(s) {
				t.Errorf("%T: the row %s names %q, ResourceName %q", s, o.ID, o.Resource, ResourceName(s))
			}
		}
	}
}

type (
	HighShelf    struct{ Schema }
	HiddenDrawer struct{ Schema }
)

func (HiddenDrawer) Fields() []Field            { return []Field{String("label")} }
func (*HiddenDrawer) Private() platform.Private { return true }

func (HighShelf) Fields() []Field { return []Field{String("label")} }
func (HighShelf) Edges() []Edge   { return []Edge{To("customer", Customer{})} }
func (HighShelf) Plural() string  { return "high_boards" }

// TestTableNameNeedsNoOtherResource: TableName is the table that the DDL of the schema makes, also of one with an edge to a resource it is not given; a
// resource with no table has none, and a Private one tells of none, by value and by pointer.
func TestTableNameNeedsNoOtherResource(t *testing.T) {
	t.Parallel()
	for want, s := range map[string]Interface{"api_keys": APIKey{}, "high_boards": &HighShelf{}, "": Till{}} {
		if got := TableName(s); got != want {
			t.Errorf("TableName(%T) = %q, want %q", s, got, want)
		}
	}
	if got := TableName(struct{ Shelf }{}); got != "" {
		t.Errorf("TableName of a type with no name: %q, want none", got)
	}
	if v, p := TableName(HiddenDrawer{}), TableName(&HiddenDrawer{}); v != "" || p != "" {
		t.Errorf("TableName of a Private resource: %q and %q, want none", v, p)
	}
	rs, err := resources([]Interface{HighShelf{}, Customer{}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(model.Tables(rs), func(tb model.Table) bool { return tb.Name == TableName(HighShelf{}) }) {
		t.Errorf("no table of the DDL is called %q", TableName(HighShelf{}))
	}
}

type Shelf struct{ Schema }

func (Shelf) Fields() []Field {
	return []Field{Enum("state").Values("open", "full"), Enum("unit").Values("piece"), Decimal("price", 10, 2), String("pin").Secret(), JSON("extra").Optional()}
}
func (Shelf) Edges() []Edge { return []Edge{To("owner", Customer{})} }

// TestColumnsListsTheColumnsOfASchema: the system columns, the declared fields and the edges, and last a Secret marked as one.
func TestColumnsListsTheColumnsOfASchema(t *testing.T) {
	t.Parallel()
	got, err := Columns(Shelf{})
	if err != nil {
		t.Fatal(err)
	}
	want := []FieldInfo{
		{Name: "id", Kind: "ref"}, {Name: "version", Kind: "int"}, {Name: "created_at", Kind: "time"}, {Name: "updated_at", Kind: "time"},
		{Name: "created_by", Kind: "string"}, {Name: "updated_by", Kind: "string"},
		{Name: "created_kind", Kind: "string"}, {Name: "created_via", Kind: "string"},
		{Name: "state", Kind: "string", Enum: true}, {Name: "unit", Kind: "string", Enum: true}, {Name: "price", Kind: "decimal", Scale: 2}, {Name: "extra", Kind: "json"},
		{Name: "owner_id", Kind: "ref", Target: "customer"}, {Name: "pin", Kind: "string", Secret: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if _, err := Columns(nil); err == nil {
		t.Error("no schema was accepted")
	}
}

// ---- operations_consistency ----

// TestTheCatalogueIsWhatTheSurfacesServe: the operationIds of the OpenAPI document are the IDs of z0.Operations and the reverse (the batch
// included), the MCP server has the two tools that run any control (no tool per operation to drift), and every control of a record and of
// a collection names an operation of the catalogue.
func TestTheCatalogueIsWhatTheSurfacesServe(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	_, ts := postgresApp(t, schemas)

	var ids, names []string
	for _, o := range ops {
		ids = append(ids, o.ID)
		names = append(names, o.Name)
	}
	_, _, doc := hdo(t, "GET", ts.URL+"/openapi.json", "")
	var api struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(doc), &api); err != nil {
		t.Fatal(err)
	}
	var got []string
	for path, byMethod := range api.Paths {
		for method, raw := range byMethod {
			var op struct {
				OperationID string `json:"operationId"`
			}
			if json.Unmarshal(raw, &op) != nil || op.OperationID == "" { // `parameters` of a path is a list, not an operation
				continue
			}
			if op.OperationID == "entry" { // GET / is the API's entry document, not an operation on a resource
				continue
			}
			got = append(got, op.OperationID)
			i := slices.IndexFunc(ops, func(o Operation) bool { return o.ID == op.OperationID })
			if i >= 0 && (ops[i].Path != path || !strings.EqualFold(ops[i].Method, method)) {
				t.Errorf("%s is %s %s in OpenAPI and %s %s in the catalogue", op.OperationID, method, path, ops[i].Method, ops[i].Path)
			}
		}
	}
	slices.Sort(got)
	slices.Sort(ids)
	if !slices.Equal(got, ids) {
		t.Errorf("OpenAPI operationIds %v, catalogue %v", got, ids)
	}

	cs := mcpSession(t, ts.URL+"/mcp")
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var tn []string
	for _, tl := range tools.Tools {
		tn = append(tn, tl.Name)
	}
	slices.Sort(tn)
	if !slices.Equal(tn, []string{"open", "run"}) {
		t.Errorf("MCP tools %v: a tool per operation would be a second list", tn)
	}

	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	for _, url := range []string{ts.URL + "/purchases/" + o.ID, ts.URL + "/purchases"} {
		_, _, d := hdo(t, "GET", url, "", "Accept", "application/vnd.z0+json")
		var h struct {
			Controls map[string]struct{ Method, Href string } `json:"_controls"`
		}
		if err := json.Unmarshal([]byte(d), &h); err != nil || len(h.Controls) == 0 {
			t.Fatalf("%s: %v %s", url, err, d)
		}
		for name := range h.Controls {
			if name == "search" { // the control of the list is called a search
				name = "list"
			}
			if !slices.Contains(names, name) {
				t.Errorf("%s: the control %q names no operation of %v", url, name, names)
			}
		}
	}
}

// ---- operations_node ----

// Docket is a resource that describes itself and its move.
type Docket struct{ Schema }

func (Docket) Comment() string { return "a case file" }
func (Docket) Fields() []Field {
	return []Field{Enum("state").Values("open", "closed").Default("open"), String("title").MaxLen(20)}
}
func (Docket) Actions() []Action {
	return []Action{Act("close").Sets("state", "closed").From("open").Comment("close the case file")}
}

// DocketPage is a part of a docket, and was written after another one, of which it is no part.
type DocketPage struct{ Schema }

func (DocketPage) Fields() []Field { return []Field{String("text").MaxLen(20)} }
func (DocketPage) Edges() []Edge {
	return []Edge{To("docket", Docket{}).Part(), To("after", Docket{}).Ref("later_pages").Optional()}
}

// TestTheCatalogueSaysWhichEdgeIsAPart: a client that writes a rule for the parts of a record asks which edge leads to the whole, for a yes to the whole is worth
// nothing where its parts may be changed after it. The edge that is a part names its whole, and no other field says anything.
func TestTheCatalogueSaysWhichEdgeIsAPart(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Docket{}, DocketPage{}}
	opts := allowTables(schemas...)
	a, err := New(schemas, append(opts, pgStore(t, schemas, opts...))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	code, _, body := hdo(t, "GET", ts.URL+"/catalogue.json", "")
	var doc struct {
		Resources []struct {
			Name   string
			Fields []map[string]any
		}
	}
	if err := json.Unmarshal([]byte(body), &doc); code != 200 || err != nil {
		t.Fatalf("%d %v %.200s", code, err, body)
	}
	parts := map[string]any{}
	for _, r := range doc.Resources {
		for _, f := range r.Fields {
			if whole, is := f["part"]; is {
				parts[r.Name+"."+fmt.Sprint(f["name"])] = whole
			}
		}
	}
	if want := map[string]any{"docket_page.docket_id": "docket"}; !reflect.DeepEqual(parts, want) {
		t.Errorf("the edges that are parts: %v, want %v", parts, want)
	}
}

func nodeOps(t *testing.T, schemas ...Interface) map[string]Operation {
	t.Helper()
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Operation{}
	for _, o := range ops {
		out[o.ID] = o
	}
	return out
}

func validates(t *testing.T, schema json.RawMessage, body string) bool {
	t.Helper()
	var s jsonschema.Schema
	if err := json.Unmarshal(schema, &s); err != nil {
		t.Fatal(err)
	}
	rs, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	return rs.Validate(v) == nil
}

// TestANodeIsDrawnFromTheCatalogueRow: the label is the OpenAPI summary, the ports are ok and error, the group the resource, and the
// description a move's or a resource's Comment.
func TestANodeIsDrawnFromTheCatalogueRow(t *testing.T) {
	t.Parallel()
	ops := nodeOps(t, Purchase{}, Docket{})
	_, ts := postgresApp(t, []Interface{Purchase{}, Docket{}})
	_, _, doc := hdo(t, "GET", ts.URL+"/openapi.json", "")
	var api struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(doc), &api); err != nil {
		t.Fatal(err)
	}
	summaries := map[string]string{}
	for _, byMethod := range api.Paths {
		for _, raw := range byMethod {
			var o struct{ OperationID, Summary, Description string }
			if json.Unmarshal(raw, &o) != nil {
				continue // the parameters of the path
			}
			summaries[o.OperationID] = o.Summary
			if o.OperationID == "close_docket" && o.Description != "close the case file" {
				t.Errorf("the OpenAPI description of the move: %q", o.Description)
			}
		}
	}
	var comps struct {
		Components struct {
			Schemas map[string]struct{ Description string }
		}
	}
	if err := json.Unmarshal([]byte(doc), &comps); err != nil || comps.Components.Schemas["docket"].Description != "a case file" {
		t.Errorf("the OpenAPI description of the record: %q %v", comps.Components.Schemas["docket"].Description, err)
	}
	_, _, made := hdo(t, "POST", ts.URL+"/dockets", `{"title":"x"}`)
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(made), &rec)
	var record struct {
		Controls map[string]struct{ Description string } `json:"_controls"`
	}
	if _, _, b := hdo(t, "GET", ts.URL+"/dockets/"+rec.ID, "", "Accept", "application/vnd.z0+json"); json.Unmarshal([]byte(b), &record) != nil || record.Controls["close"].Description != "close the case file" {
		t.Errorf("the description of the control: %s", b)
	}
	for id, o := range ops {
		if o.Label != summaries[id] {
			t.Errorf("%s: label %q, OpenAPI summary %q", id, o.Label, summaries[id])
		}
		if !reflect.DeepEqual(o.Outputs, []string{"ok", "error"}) {
			t.Errorf("%s: ports %v", id, o.Outputs)
		}
		if (o.Group == "") != (id == "batch") || o.Group != o.Resource {
			t.Errorf("%s: group %q", id, o.Group)
		}
	}
	for id, want := range map[string]string{"close_docket": "close the case file", "get_docket": "a case file", "pay_purchase": "", "batch": ""} {
		if got := ops[id].Description; got != want {
			t.Errorf("%s: description %q, want %q", id, got, want)
		}
	}
}

// TestAnInputSchemaIsWhatTheRouteAccepts: the schema of a body accepts a body the route answers 2xx to and refuses one it answers 400 to.
func TestAnInputSchemaIsWhatTheRouteAccepts(t *testing.T) {
	t.Parallel()
	ops := nodeOps(t, Purchase{}, Docket{})
	_, ts := postgresApp(t, []Interface{Docket{}})
	good, bad := `{"state":"open","title":"x"}`, `{"state":"open","title":"x","extra":1}`
	if s, _, b := hdo(t, "POST", ts.URL+"/dockets", good); s != 201 || !validates(t, ops["create_docket"].InputSchema, good) {
		t.Errorf("good create: %d %s", s, b)
	}
	if s, _, _ := hdo(t, "POST", ts.URL+"/dockets", bad); s != 400 || validates(t, ops["create_docket"].InputSchema, bad) {
		t.Errorf("bad create: %d", s)
	}
	if !validates(t, ops["patch_purchase"].InputSchema, `{"cancel_reason":null}`) || validates(t, ops["patch_purchase"].InputSchema, `{"status":"lost"}`) {
		t.Error("the patch takes null and an Enum value only")
	}
	if validates(t, ops["cancel_purchase"].InputSchema, `{"note":"x"}`) || !validates(t, ops["cancel_purchase"].InputSchema, `{"cancel_reason":"late"}`) {
		t.Error("a move's body holds its Input fields only")
	}
	if validates(t, ops["reopen_purchase"].InputSchema, `{}`) || !validates(t, ops["reopen_purchase"].InputSchema, `{"status":"new"}`) {
		t.Error("a MoveAny's body has the field it ends in")
	}
	if ops["get_purchase"].InputSchema != nil || ops["pay_purchase"].InputSchema != nil || ops["list_purchases"].OutputSchema == nil {
		t.Error("a read and a move with no input take no body; a list answers a page")
	}
	if strings.Contains(string(ops["list_purchases"].OutputSchema), "$ref") || strings.Contains(string(ops["batch"].InputSchema), "#/components/") {
		t.Error("a $ref is left in a schema") // a grammar's entries are the row's own $defs (TestACoreJSONFieldCarriesItsGrammar)
	}
}

// TestAFormAsksForWhatTheInputSchemaTakes: for every operation the names of its Fields are those of the properties of its InputSchema, the system
// members taken away, and it is required where the schema requires it. The batch, evaluate, and the preview and the skips of a version have a schema and no form. The href of a choice is
// from the root of the service, whatever prefix the documents have.
func TestAFormAsksForWhatTheInputSchemaTakes(t *testing.T) {
	t.Parallel()
	system := strings.Fields("id version created_at updated_at created_by updated_by created_kind created_via deleted_at deleted_by")
	forms := 0
	schemas := []Interface{Purchase{}, Docket{}, Dossier{}, DossierOwner{}, Claim{}}
	for id, o := range nodeOps(t, schemas...) {
		var schema struct {
			Properties map[string]json.RawMessage
			Required   []string
		}
		if o.InputSchema != nil {
			if err := json.Unmarshal(o.InputSchema, &schema); err != nil {
				t.Fatal(err)
			}
		}
		if slices.Contains([]string{"batch", "evaluate_decision", "preview_flow_version", "skips_flow_version"}, id) {
			if o.InputSchema == nil || len(o.Fields) != 0 {
				t.Errorf("%s: a schema %v and the form %v, want a schema and no form", id, o.InputSchema != nil, fieldNames(o.Fields))
			}
			continue
		}
		var asks, must []string
		for _, f := range o.Fields {
			asks = append(asks, f.Name)
			if f.Required {
				must = append(must, f.Name)
			}
		}
		own := func(name string) bool { return !slices.Contains(system, name) }
		want := slices.DeleteFunc(slices.Sorted(maps.Keys(schema.Properties)), func(n string) bool { return !own(n) })
		slices.Sort(asks)
		slices.Sort(must)
		slices.Sort(schema.Required)
		if !slices.Equal(asks, want) || !slices.Equal(must, schema.Required) {
			t.Errorf("%s: the form asks for %v and requires %v, the schema takes %v and requires %v", id, asks, must, want, schema.Required)
		}
		if len(asks) > 0 {
			forms++
		}
	}
	if forms < 20 {
		t.Errorf("%d operations have a form: the test reads too few", forms)
	}

	h := handlerFor(t, []Interface{Dossier{}, DossierOwner{}}, WithBasePath("/api"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/catalogue.json?resource=dossier", nil))
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, `"options":{"href":"/dossier_owners"`) || strings.Contains(b, `"href":"/api/`) || !strings.Contains(b, `"rule":"/api/catalogue.json?view=rule`) {
		t.Errorf("the href of a choice under a base path: %d %.300s", w.Code, b)
	}
}

// TestTheFormIsTheFieldsOfTheHypermedia: Fields of a write is the _fields of the document, and of a move the _fields of its control.
func TestTheFormIsTheFieldsOfTheHypermedia(t *testing.T) {
	t.Parallel()
	ops := nodeOps(t, Purchase{})
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	_, _, doc := hdo(t, "GET", ts.URL+"/purchases/"+o.ID, "", "Accept", "application/vnd.z0+json")
	var d struct {
		Fields   []json.RawMessage                             `json:"_fields"`
		Controls map[string]struct{ Fields []json.RawMessage } `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	same := func(id string, want []json.RawMessage) {
		t.Helper()
		got := ops[id].Fields
		if len(got) != len(want) {
			t.Fatalf("%s: %d fields, the document has %d", id, len(got), len(want))
		}
		for i, f := range got {
			g, _ := json.Marshal(f)
			var a, w any
			_ = json.Unmarshal(g, &a)
			_ = json.Unmarshal(want[i], &w)
			if !reflect.DeepEqual(a, w) {
				t.Errorf("%s field %d: %s, the document has %s", id, i, g, want[i])
			}
		}
	}
	for _, id := range []string{"create_purchase", "update_purchase", "patch_purchase"} {
		same(id, d.Fields)
	}
	same("cancel_purchase", d.Controls["cancel"].Fields)
	same("reopen_purchase", d.Controls["reopen"].Fields)
	if len(ops["pay_purchase"].Fields) != 0 || len(ops["get_purchase"].Fields) != 0 {
		t.Error("an operation with no body has no form")
	}

	// a resource whose fields carry every member there is: none is lost on the way to a FormField
	ops = nodeOps(t, Dossier{}, DossierOwner{})
	_, ts = postgresApp(t, []Interface{Dossier{}, DossierOwner{}}, allowTables(Dossier{}, DossierOwner{})...)
	if code, _, b := hdo(t, "POST", ts.URL+"/dossiers", `{"name":"A","code":"c1","price":"12.50"}`); code != 201 || json.Unmarshal([]byte(b), &o) != nil {
		t.Fatalf("a dossier: %d %s", code, b)
	}
	d.Fields, d.Controls = nil, nil
	if _, _, doc = hdo(t, "GET", ts.URL+"/dossiers/"+o.ID, "", "Accept", "application/vnd.z0+json"); json.Unmarshal([]byte(doc), &d) != nil {
		t.Fatalf("the dossier: %s", doc)
	}
	same("update_dossier", d.Fields)
	for i, f := range ops["patch_dossier"].Fields { // a patch names what it changes: the same fields, and none is required
		all := ops["update_dossier"].Fields[i]
		if all.Required = false; !reflect.DeepEqual(f, all) {
			t.Errorf("the patch has %+v, want %+v", f, all)
		}
	}
	same("void_dossier", d.Controls["void"].Fields)
	for _, member := range []string{"strict", "precision", "scale", "accept", "maxSize", "label", "title", "minLength", "maxLength", "minimum", "maximum", "writeOnly", "readOnly", "immutable", "description", "default", "options"} {
		if !strings.Contains(doc, `"`+member+`":`) {
			t.Errorf("no field of the dossier has %q: the comparison says nothing of it", member)
		}
	}
}

// EmptyNote has a Comment of white space alone.
type EmptyNote struct{ Schema }

func (EmptyNote) Fields() []Field { return []Field{String("a")} }
func (EmptyNote) Comment() string { return " " }

type LongMove struct{ Schema }

func (LongMove) Fields() []Field { return []Field{Enum("s").Values("a", "b")} }
func (LongMove) Actions() []Action {
	return []Action{Act("finish").Sets("s", "b").From("a").Comment(strings.Repeat("x", 501))}
}

// Noted has the Comment that is tested, on itself and on its action.
type Noted struct {
	Schema
	self, act string
}

func (Noted) Fields() []Field   { return []Field{Enum("s").Values("a", "b")} }
func (n Noted) Comment() string { return n.self }
func (n Noted) Actions() []Action {
	return []Action{Act("finish").Sets("s", "b").From("a").Comment(n.act)}
}

// TestACommentOnAMoveOrASchemaHasBounds: an empty one, and one over 500 characters, are refused when the schemas are read; 500 characters are
// taken, whatever their bytes.
func TestACommentOnAMoveOrASchemaHasBounds(t *testing.T) {
	t.Parallel()
	for _, s := range []Interface{EmptyNote{}, LongMove{}, Noted{self: "x"}, Noted{self: "x", act: " \n"}, Noted{act: "x"}, Noted{self: strings.Repeat("é", 501), act: "x"}} {
		if _, err := Operations([]Interface{s}); err == nil || !strings.Contains(err.Error(), "Comment") {
			t.Errorf("%T: %v", s, err)
		}
	}
	if _, err := Operations([]Interface{Noted{self: strings.Repeat("é", 500), act: strings.Repeat("é", 500)}}); err != nil {
		t.Errorf("a Comment of 500 characters: %v", err)
	}
}

// ---- ui_members ----

// Dossier declares every member a field and a control of the hypermedia documents can carry: a label, a title, a comment, bounds, a
// Strict lifecycle whose moves are high impact or take an input, a decimal, a file, an Immutable field, a Generated one and a Secret.
type Dossier struct{ Schema }

func (Dossier) Fields() []Field {
	return []Field{
		Enum("status").Values("open", "paid", "void").Default("open").Strict().Filter().Label("Status"),
		String("name").Title().Label("Name").Comment("What the dossier is called").MinLen(1).MaxLen(40),
		String("code").MaxLen(8).Immutable(),
		Int("qty").Min(0).Max(100).Default(1),
		Decimal("price", 10, 2),
		File("scan").Accept("application/pdf").MaxSize(1 << 20),
		Int("seq").Generated(),
		String("token").MaxLen(40).Secret().Optional(),
		String("note").MaxLen(50).Optional(),
		Bool("urgent").Optional(),
		Time("due_at").Optional(),
	}
}

// Edges gives the dossier a Ref field (`owner_id`, whose `options` are a list and the member that is the value).
func (Dossier) Edges() []Edge { return []Edge{To("owner", DossierOwner{}).Optional()} }

// DossierOwner is what a dossier names.
type DossierOwner struct{ Schema }

func (DossierOwner) Fields() []Field { return []Field{String("name").Title()} }

func (Dossier) Actions() []Action {
	return []Action{
		Act("pay").Sets("status", "paid").From("open").HighImpact().Comment("The dossier is paid, and nobody can take that back."),
		Act("void").Sets("status", "void").From("open", "paid").Input("note"),
	}
}

// membersFixture is the file the TypeScript client keeps its member lists against: what the server writes into a field and into a
// control, and the two documents (ids and times masked) it wrote them in.
const membersFixture = "contrib/ui/web/packages/sdk/src/__fixtures__/members.json"

type memberFile struct {
	FieldMembers   []string `json:"fieldMembers"`
	ControlMembers []string `json:"controlMembers"`
	Record         any      `json:"record"`
	Collection     any      `json:"collection"`
}

var (
	idPattern   = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	timePattern = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`)
)

// maskedDoc parses a document with its ids and times replaced.
func maskedDoc(t *testing.T, body string) map[string]any {
	t.Helper()
	body = timePattern.ReplaceAllString(idPattern.ReplaceAllString(body, "<id>"), "<time>")
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("not a document: %v: %s", err, body)
	}
	return doc
}

// keyPaths is every path of keys in v, a list's items as one path.
func keyPaths(v any, prefix string, into map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			into[prefix+"."+k] = true
			keyPaths(y, prefix+"."+k, into)
		}
	case []any:
		for _, y := range x {
			keyPaths(y, prefix+"[]", into)
		}
	}
}

// memberNames adds the keys of every object in list to into.
func memberNames(list any, into map[string]bool) {
	items, _ := list.([]any)
	for _, it := range items {
		for k := range it.(map[string]any) {
			into[k] = true
		}
	}
}

// TestTheMembersOfFieldsAndControlsArePinned: the members a field and a control of a rich resource carry, read from the documents the
// server answers, are the ones the file of the TypeScript client holds. Z0_UI_FIXTURES=1 writes the file; otherwise a member the server
// adds or drops, or a key anywhere in the two documents, fails here, and the client's own list of members is compared with the file there.
func TestTheMembersOfFieldsAndControlsArePinned(t *testing.T) {
	t.Parallel()
	seed := wTable
	seed = strings.NewReplacer(`"wslips"`, `"dossiers"`, `"wslip"`, `"dossier"`).Replace(seed) + strings.Join([]string{
		wRow("read", "allow", readA, ""),
		wRow("edit", "allow", patchA, `["qty","price","note"]`),
		wRow("rest", "allow", `["update","delete","restore","pay","void"]`, ""),
	}, ",") + `]}}]`
	_, ts := postgresApp(t, []Interface{Dossier{}, DossierOwner{}}, FixtureTables([]byte(seed)))
	code, _, out := hdo(t, "POST", ts.URL+"/dossiers", `{"name":"A","code":"c1","price":"12.50"}`)
	if code != 201 {
		t.Fatalf("create: %d %s", code, out)
	}
	var made struct{ ID string }
	if err := json.Unmarshal([]byte(out), &made); err != nil || made.ID == "" {
		t.Fatalf("create: %v %s", err, out)
	}
	hyper := []string{"Accept", "application/vnd.z0+json"}
	code, _, one := hdo(t, "GET", ts.URL+"/dossiers/"+made.ID, "", hyper...)
	if code != 200 {
		t.Fatalf("get: %d %s", code, one)
	}
	code, _, page := hdo(t, "GET", ts.URL+"/dossiers", "", hyper...)
	if code != 200 {
		t.Fatalf("list: %d %s", code, page)
	}
	record, collection := maskedDoc(t, one), maskedDoc(t, page)

	fields, controls := map[string]bool{}, map[string]bool{}
	for _, doc := range []map[string]any{record, collection} {
		memberNames(doc["_fields"], fields)
		cs, _ := doc["_controls"].(map[string]any)
		for _, c := range cs {
			c := c.(map[string]any)
			for k := range c {
				controls[k] = true
			}
			memberNames(c["fields"], fields)
		}
	}
	got := memberFile{FieldMembers: slices.Sorted(maps.Keys(fields)), ControlMembers: slices.Sorted(maps.Keys(controls)), Record: record, Collection: collection}
	for _, want := range []string{"label", "title", "strict", "scale", "readOnly", "writeOnly", "list", "maxItems"} {
		if !fields[want] {
			t.Errorf("no field of the two documents carries %q: the test resource lost the declaration that gives it", want)
		}
	}
	for _, want := range []string{"description", "high_impact", "idempotent", "sets", "writable", "headers", "fields", "type"} {
		if !controls[want] {
			t.Errorf("no control of the two documents carries %q: the test resource lost the declaration that gives it", want)
		}
	}

	if os.Getenv("Z0_UI_FIXTURES") != "" {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(got); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(membersFixture), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(membersFixture, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(membersFixture)
	if err != nil {
		t.Fatalf("%v: run Z0_UI_FIXTURES=1 go test -run TestTheMembersOfFieldsAndControlsArePinned . here", err)
	}
	var want memberFile
	if err := json.Unmarshal(bytes.TrimSpace(raw), &want); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.FieldMembers, want.FieldMembers) {
		t.Errorf("the members of a field are %q, the file holds %q", got.FieldMembers, want.FieldMembers)
	}
	if !slices.Equal(got.ControlMembers, want.ControlMembers) {
		t.Errorf("the members of a control are %q, the file holds %q", got.ControlMembers, want.ControlMembers)
	}
	// The two documents are compared whole, values included: a member the server writes with another value than the file holds (a flag, a
	// type, a media type) leaves the file stale, and the tests of the client would still pass on it.
	for name, pair := range map[string][2]any{"record": {got.Record, want.Record}, "collection": {got.Collection, want.Collection}} {
		now, was := indented(t, pair[0]), indented(t, pair[1])
		if now == was {
			continue
		}
		a, b := map[string]bool{}, map[string]bool{}
		keyPaths(pair[0], "", a)
		keyPaths(pair[1], "", b)
		t.Errorf("the %s document differs from the file (%s); keys now only %q, file only %q: run Z0_UI_FIXTURES=1 go test -run TestTheMembersOfFieldsAndControlsArePinned . here, then the web tests",
			name, firstDifference(now, was), onlyIn(a, b), onlyIn(b, a))
	}
}

// indented is v as JSON, one member to a line, the keys of every object in order.
func indented(t *testing.T, v any) string {
	t.Helper()
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// firstDifference names the first line of two texts that differ.
func firstDifference(now, was string) string {
	a, b := strings.Split(now, "\n"), strings.Split(was, "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return fmt.Sprintf("line %d: now %s, file %s", i+1, strings.TrimSpace(a[i]), strings.TrimSpace(b[i]))
		}
	}
	return "one is longer than the other"
}

// onlyIn lists the paths of a that b lacks.
func onlyIn(a, b map[string]bool) []string {
	var out []string
	for k := range a {
		if !b[k] {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// ---- vary ----

// The answers that depend on Accept say so with Vary: Accept: the record and the problems of the router (rest), and /mcp, which the
// SDK refuses with 400 unless Accept lists both application/json and text/event-stream. The answers that do not look at Accept
// (the refusals of the Host and Origin check and of the authentication pipeline, the metadata documents) are the same for every
// Accept and carry no Vary: this test pins both, so a Vary on one is a decision and not a slip.
func TestVaryAcceptIsOnTheAnswersThatDependOnAccept(t *testing.T) {
	t.Parallel()
	f := newAuth(t, nil, []Interface{Memo{}})
	do := func(method, path, host string, hdr ...string) (vary []string, code int) {
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.Host = host
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Add(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, r)
		return w.Header().Values("Vary"), w.Code
	}
	json := []string{"Content-Type", "application/json", "Authorization", "Bearer both"}
	for _, c := range []struct {
		what         string
		method, path string
		host         string
		hdr          []string
		code         int
		vary         bool
	}{
		{"the list", "GET", "/memos", "localhost", bearerOf("rest"), 200, true},
		{"the router's 404", "GET", "/nothing", "localhost", bearerOf("rest"), 404, true},
		{"/mcp without the Accept it needs", "POST", "/mcp", "localhost", json, 400, true},
		{"/mcp with it", "POST", "/mcp", "localhost", append([]string{"Accept", "application/json, text/event-stream"}, json...), 400, true}, // 400: no JSON-RPC body
		{"invalid_host", "GET", "/memos", "evil.example", nil, 403, false},
		{"invalid_origin", "POST", "/memos", "localhost", []string{"Origin", "https://evil.example"}, 403, false},
		{"401", "GET", "/memos", "localhost", nil, 401, false},
		{"400 of the Authorization header", "GET", "/memos", "localhost", []string{"Authorization", "Bearer a b"}, 400, false},
		{"503 of the verifier", "GET", "/memos", "localhost", bearerOf("down"), 503, false},
		{"500 of the verifier", "GET", "/memos", "localhost", bearerOf("panic"), 500, false},
		{"the metadata", "GET", "/.well-known/oauth-protected-resource", "localhost", nil, 200, false},
		{"the metadata of /mcp", "GET", "/.well-known/oauth-protected-resource/mcp", "localhost", nil, 200, false},
	} {
		vary, code := do(c.method, c.path, c.host, c.hdr...)
		if code != c.code || slices.Contains(vary, "Accept") != c.vary {
			t.Errorf("%s: %d (want %d), Vary %q (want Accept: %v)", c.what, code, c.code, vary, c.vary)
		}
	}
}

// TestWhatIsTooLongForMCPNamesWhatFits: what open does not return for its length says what to open in its place, and that fits: of the catalogue, whole or compact, of
// the OpenAPI document and of the full rows of one resource.
func TestWhatIsTooLongForMCPNamesWhatFits(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Order{}, Purchase{}, Docket{}}
	ts := httptest.NewServer(handlerFor(t, schemas))
	after(t, ts.Close)
	cs := mcpSession(t, ts.URL+"/mcp")
	open := func(href string) (string, bool) {
		t.Helper()
		return tool(t, cs, "open", map[string]any{"href": href})
	}
	for _, long := range []string{"/openapi.json", "/catalogue.json"} {
		text, isErr := open(long)
		if !isErr || !strings.Contains(text, "too long") || !strings.Contains(text, "/catalogue.json?resource=<name>") || strings.Contains(text, "limit") {
			t.Errorf("%s: %v %.300s", long, isErr, text)
		}
		if text, isErr = open("/catalogue.json?resource=docket"); isErr || !strings.Contains(text, `"input_schema"`) {
			t.Errorf("what the refusal of %s names: %v %.300s", long, isErr, text)
		}
	}
	// the catalogue has the names at hand, so its refusal gives each href
	var refused struct{ Resources []string }
	text, _ := open("/catalogue.json")
	if err := json.Unmarshal([]byte(text), &refused); err != nil || !slices.Contains(refused.Resources, "/catalogue.json?resource=docket") {
		t.Errorf("the hrefs of the resources: %v %.300s", err, text)
	}
	// how a rule and a flow are written is read there whole, whatever else had to be left out
	for resource, grammar := range map[string]string{"decision_version": `"z0_decision_table"`, "flow_version": `"z0_flow_definition"`} {
		if text, isErr := open("/catalogue.json?resource=" + resource); isErr || !strings.Contains(text, grammar) || !strings.Contains(text, `"cut":["operations[].output_schema","problems"]`) {
			t.Errorf("the grammar of %s: %v %.300s", resource, isErr, text)
		}
	}
	for _, href := range refused.Resources {
		text, isErr := open(href)
		if !isErr {
			continue
		}
		short := strings.Replace(href, "?", "?view=compact&", 1)
		if !strings.Contains(text, short) {
			t.Errorf("%s: %.300s, want it to name %s", href, text, short)
		}
		if text, isErr = open(short); isErr {
			t.Errorf("%s: %.300s", short, text)
		}
	}
}

// TestTheWordsOfARuleSayHowDeepItNests: whoever writes a rule or a flow from the catalogue reads how deep a condition may nest before the save refuses it.
func TestTheWordsOfARuleSayHowDeepItNests(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(handlerFor(t, []Interface{Order{}}))
	after(t, ts.Close)
	for _, resource := range []string{"decision_version", "flow_version"} {
		_, _, page := hdo(t, "GET", ts.URL+"/catalogue.json?resource="+resource, "")
		for _, want := range []string{fmt.Sprintf("nest at most %d deep in a flow", model.MaxScopeDepth), "at most 2 in the when of a row", "at most 3 in the where of an input"} {
			if !strings.Contains(page, want) {
				t.Errorf("the page of %s does not say %q", resource, want)
			}
		}
	}
}
