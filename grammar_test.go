// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	dec "github.com/agentum-cloud/z0/internal/decision"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/google/jsonschema-go/jsonschema"
)

// The grammars of core's JSON fields (a flow definition, a decision table, a condition) are written by hand beside the code that reads
// the documents. These tests hold them to it: every document the code accepts validates, and what its shape refuses fails too.

// validator is the entry name of g as a validator reads it: the references of the entries are #/components/schemas/<name> (OpenAPI), so
// they are read as $defs, which is where the validator looks.
func validator(t *testing.T, g *model.Grammar, name string) *jsonschema.Resolved {
	t.Helper()
	b, err := json.Marshal(map[string]any{"$ref": "#/$defs/" + name, "$defs": g.Schemas})
	if err != nil {
		t.Fatal(err)
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(bytes.ReplaceAll(b, []byte("#/components/schemas/"), []byte("#/$defs/")), &s); err != nil {
		t.Fatal(err)
	}
	rs, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// shape is nil when the validator accepts the JSON document.
func shape(rs *jsonschema.Resolved, doc string) error {
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		return err
	}
	return rs.Validate(v)
}

type grammars struct{ cond, flow, table *jsonschema.Resolved }

func newGrammars(t *testing.T) grammars {
	t.Helper()
	return grammars{
		validator(t, model.NewGrammar("z0_condition", condition.Schema), "z0_condition"),
		validator(t, fl.DefinitionGrammar, "z0_flow_definition"),
		validator(t, dec.TableGrammar, "z0_decision_table"),
	}
}

const (
	permission = `{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],`
)

// check validates a document of a doc block, a seed or a file by what it is: a definition, a step, a table (the table of a seed, a file of
// tables), a row, an input or a condition. Anything else is a fault of the test: the corpus is read whole.
func (g grammars) check(t *testing.T, where, doc string) {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Errorf("%s: not JSON: %v", where, err)
		return
	}
	var err error
	switch x := v.(type) {
	case []any: // seeds [{name, resource, table}], or the inputs of a table
		for i, e := range x {
			m, _ := e.(map[string]any)
			if tbl, ok := m["table"]; ok {
				b, _ := json.Marshal(tbl)
				g.check(t, fmt.Sprintf("%s/%d", where, i), string(b))
			} else if _, ok := m["value"]; ok {
				b, _ := json.Marshal(e)
				g.check(t, where, string(b))
			} else {
				t.Errorf("%s: an array of what?", where)
			}
		}
		return
	case map[string]any:
		_, steps := x["steps"]
		_, stepID := x["stepId"]
		_, hit := x["hit"]
		_, then := x["then"]
		_, value := x["value"]
		_, tables := x["tables"]
		_, errs := x["errors"]
		switch {
		case errs: // the answer of a refused document, not a document
		case tables: // an exported file: each table, with its key and resource
			for _, e := range x["tables"].([]any) {
				m := e.(map[string]any)
				delete(m, "key")
				delete(m, "resource")
				b, _ := json.Marshal(m)
				g.check(t, where, string(b))
			}
		case steps:
			err = shape(g.flow, doc)
		case stepID:
			err = shape(g.flow, `{"steps":[`+doc+`]}`)
		case hit:
			err = shape(g.table, doc)
		case then:
			err = shape(g.table, permission+`"rows":[`+doc+`]}`)
		case value:
			err = shape(g.table, permission+`"inputs":[`+doc+`],"rows":[]}`)
		case x["field"] != nil || x["all"] != nil || x["any"] != nil:
			err = shape(g.cond, doc)
		default: // a fragment of a table (inputs and rows, no hit) is not a whole table: the rows are checked
			if rows, ok := x["rows"]; ok {
				b, _ := json.Marshal(map[string]any{"hit": "PRIORITY", "outputs": []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}}, "inputs": x["inputs"], "rows": rows})
				err = shape(g.table, string(b))
			} else { // a file of tables by name
				for name, e := range x {
					b, _ := json.Marshal(e)
					g.check(t, where+"/"+name, string(b))
				}
			}
		}
	}
	if err != nil {
		t.Errorf("%s: the grammar refuses what the code accepts: %v\n%.300s", where, err, doc)
	}
}

var jsonBlock = regexp.MustCompile("(?s)```json\n(.*?)```")

// TestTheGrammarsAcceptWhatTheCodeAccepts: the documents of the corpus (the tables and seeds of the decision tests, the examples, the JSON
// blocks of the two guides, a definition of each kind of step and trigger) all validate.
func TestTheGrammarsAcceptWhatTheCodeAccepts(t *testing.T) {
	t.Parallel()
	g := newGrammars(t)
	for _, op := range []string{"eq", "ne", "lt", "lte", "gt", "gte", "has", "lacks"} {
		for _, v := range []string{`1`, `"x"`, `true`, `{"ref":"$actor.id"}`, `{"ref":"$steps.hold.id"}`, `{"now":"-72h"}`, `{"+":[1,{"*":[2,{"ref":"$input.n"}]}]}`} {
			g.check(t, op, `{"field":"a","`+op+`":`+v+`}`)
		}
	}
	for _, c := range []string{
		`{"field":"a","eq":null}`, `{"field":"a","ne":null}`, `{"field":"$request.action","in":["get","list"]}`, `{"field":"id","not_in":{"ref":"$input.up"}}`,
		`{"field":"$request.writers","has":{"ref":"$actor.id"}}`, `{"not":{"field":"a","eq":1}}`, `{"all":[{"not":{"any":[{"field":"a","gt":1},{"not":{"field":"b","eq":null}}]}}]}`,
		`{"all":[{"any":[{"field":"a","gt":1},{"field":"b","lte":{"now":"1h30m"}}]},{"field":"c","eq":"x"}]}`,
		`{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"},"x"]}}`, `{"field":"created_via","subset":{"union":[{"set":[]},{"ref":"$actor.via"}]}}`,
		`{"field":"a","superset":{"intersection":[{"set":["a"]},{"difference":[{"ref":"$request.writers"},{"set":["b"]}]}]}}`, `{"field":"$request.n","gte":{"size":{"ref":"$actor.via"}}}`,
		`{"not":{"field":"$actor.via","eq":{"set":[]}}}`, `{"field":"$actor.via","ne":{"ref":"$request.writers"}}`,
	} {
		g.check(t, c, c)
	}
	for _, d := range []string{
		`{"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"trigger":{"type":"refund_request.patch","criteria":{"field":"$input.channel","in":["web"]},"fields":["amount"]},"steps":[{"stepId":"a","delay":"1h","when":{"field":"$input.amount","gt":1},"end":{"field":"$input.amount","gt":9}}]}`,
		`{"trigger":{"schedule":{"every":"24h"}},"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"trigger":{"schedule":{"cron":"0 9 * * 4","tz":"Europe/Paris"}},"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"trigger":{"at":{"resource":"invoice","field":"due_at","offset":"-72h"},"criteria":{"field":"$input.status","eq":"open"}},"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"held":"$response.body#/hold_id","x":"$response.body#/outputs/y"},"expect":["unique_conflict","precondition_failed"],"compensate":{"operationId":"approve_refund_request","parameters":{"id":"x"},"requestBody":{"amount":1,"ok":true}}}]}`,
		`{"steps":[{"stepId":"a","operationId":"list_refund_request","parameters":null,"requestBody":null,"compensate":{"operationId":"list_refund_request","parameters":null,"requestBody":null}}]}`, // the save reads a null as no member
		`{"steps":[{"stepId":"e","each":{"operationId":"list_refund_request","parameters":null},"steps":[{"stepId":"p","operationId":"list_refund_request","parameters":null,"requestBody":null}]}]}`,
		`{"steps":[{"stepId":"l","operationId":"list_refund_request","parameters":{"status":"approved","amount_gte":3,"sort":"-created_at"}},{"stepId":"e","each":{"operationId":"list_refund_request","parameters":null},"steps":[{"stepId":"p","operationId":"list_refund_request","parameters":{"status":"$item.status"}}]}]}`, // 19.10: a list step's filters and sort
		`{"steps":[{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"deadline":"2999-01-01T00:00:00Z"}}]}`,
		`{"steps":[{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}}]}`,
		`{"steps":[{"stepId":"w","expect":["wait_timeout"],"wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}}]}`,
		`{"steps":[{"stepId":"e","operationId":"evaluate_decision","parameters":{"id":"limits"},"requestBody":{"record_id":"$input.id","inputs":{"n":3,"who":"$input.who"}}}]}`,
		`{"steps":[{"stepId":"e","when":{"field":"$input.n","gt":0},"each":{"operationId":"list_refund_request","parameters":{"status":"approved","n":3,"live":true}},"steps":[{"stepId":"p","when":{"field":"$item.amount","gt":0},"operationId":"create_payout","requestBody":{"amount":"$item.amount"},"outputs":{"x":"$response.body#/amount"},"expect":["unique_conflict"],"compensate":{"operationId":"get_refund_request","parameters":{"id":"$item.id"}}}]},{"stepId":"a","delay":"1h","when":{"field":"$steps.e.failed","eq":0}}]}`,
	} {
		g.check(t, d, d)
	}
	for _, c := range []string{
		`{"hit":"FIRST","inputs":[{"name":"amount","type":"int"}],"outputs":[{"name":"tier","values":["a","b"]},{"name":"n","type":"int"}],"default":{"tier":"a","n":0},"rows":[{"key":"big","when":{"field":"amount","gt":100},"then":{"tier":"b","n":1}}]}`,
		`{"hit":"FIRST","outputs":[{"name":"effect","type":"string"},{"name":"fields","type":"string"}],"default":{"effect":"low","fields":"x"},"rows":[{"key":"k","then":{"effect":"high","fields":"y"}}]}`,
		permission + `"inputs":[{"name":"p","value":{"path":{"resource":"folder","key":"k","edge":"e","down":true,"from":{"ref":"$record.id"}}}},{"name":"s","value":{"sum":{"resource":"r","field":"f"}}},{"name":"t","value":{"+":[{"count":{"resource":"r"}},1]}}],"rows":[]}`,
		`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"rows":[{"key":"k","then":{"effect":"allow","fields":["a","b"]}}]}`,
		`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"rows":[{"key":"k","anonymous":true,"then":{"effect":"allow"}}]}`,
	} {
		g.check(t, c, c)
	}
	files, _ := filepath.Glob("internal/decision/apptest/testdata/*/*.json")
	files = append(files, "internal/decision/seeds/decisions.json")
	files = append(files, "docs/policy.md", "docs/policy-reference.md", "docs/flow.md")
	more, _ := filepath.Glob("examples/pos-mcp/inputs/*.json")
	files = append(files, more...)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(f, ".md") {
			g.check(t, f, string(b))
			continue
		}
		for _, m := range jsonBlock.FindAllStringSubmatch(string(b), -1) {
			d := json.NewDecoder(strings.NewReader(m[1])) // a block may hold several values in a row
			for {
				var raw json.RawMessage
				if err := d.Decode(&raw); err != nil {
					if err.Error() != "EOF" {
						t.Errorf("%s: a block is not JSON: %v\n%.200s", f, err, m[1])
					}
					break
				}
				g.check(t, f, string(raw))
			}
		}
	}
}

// TestTheGrammarsRefuseWhatTheCodeRefuses: what the save refuses by the shape of the document (a member that is not there, a list that is
// empty, two actions in one step) the grammar refuses too. The refusals that need the app (an operationId, a pointer to an earlier step,
// a duration within its bounds) are the save's alone, and are not asserted here.
func TestTheGrammarsRefuseWhatTheCodeRefuses(t *testing.T) {
	t.Parallel()
	g := newGrammars(t)
	for _, name := range []string{"an unknown member", "the option of a flow", "no step", "two actions", "expect, a 404", "expect, the old name",
		"expect, bare not_allowed", "expect, undetermined", "expect, insufficient_scope", "expect, read_refused", "expect, operation_gone", "expect, not_landed",
		"expect, the default row", "expect, a row not of a key form", "expect, a row and a member", "expect, a row on a wait",
		"an each of 17 steps", "a wait in an each", "a delay in an each", "an end in an each", "an each in an each", "steps without an each", "an each without steps", "an each and a call", "a list, no object"} {
		c, ok := saveRefusals[name]
		if !ok {
			t.Fatalf("no refusal %q in saveRefusals", name)
		}
		if shape(g.flow, c.def) == nil {
			t.Errorf("%s: the grammar accepts what the save refuses: %s", name, c.def)
		}
	}
	rec := `"record":{"resource":"r","id":"$input.id"}`
	for name, def := range map[string]string{
		"no until":            `{"steps":[{"stepId":"w","wait":{` + rec + `}}]}`,
		"a call and a member": `{"steps":[{"stepId":"w","outputs":{},"wait":{` + rec + `,"until":{"field":"s","eq":"x"}}}]}`,
		"both ends":           `{"steps":[{"stepId":"w","wait":{` + rec + `,"until":{"field":"s","eq":"x"},"timeout":"1h","deadline":"x"}}]}`,
		"a bad stepId":        `{"steps":[{"stepId":"A","delay":"1h"}]}`,
		"a wait, a call code": `{"steps":[{"stepId":"w","expect":["action_refused"],"wait":{` + rec + `,"until":{"field":"s","eq":"x"}}}]}`,
		"a call, wait code":   `{"steps":[{"stepId":"a","operationId":"get_x","expect":["wait_timeout"]}]}`,
		"two triggers":        `{"trigger":{"type":"a.create","schedule":{"every":"1h"}},"steps":[{"stepId":"a","delay":"1h"}]}`,
		"a not of a number":   `{"steps":[{"stepId":"a","delay":"1h","when":{"not":1}}]}`,
	} {
		if shape(g.flow, def) == nil {
			t.Errorf("%s: the grammar accepts what the save refuses: %s", name, def)
		}
	}
	for name, doc := range map[string]string{
		"a table with an unknown key": permission + `"rows":[],"extra":1}`,
		"a table without rows":        permission[:len(permission)-1] + `}`,
		"a row without a key":         permission + `"rows":[{"then":{"effect":"allow"}}]}`,
		"anonymous, not a boolean":    permission + `"rows":[{"key":"k","anonymous":"yes","then":{"effect":"allow"}}]}`, // a deny row and a value table row with it are the save's alone: the row's grammar is shared
	} {
		if shape(g.table, doc) == nil {
			t.Errorf("%s: the grammar accepts what the save refuses: %s", name, doc)
		}
	}
	for name, doc := range map[string]string{
		"two operators":     `{"field":"a","eq":1,"ne":2}`,
		"no operator":       `{"field":"a"}`,
		"a not of a number": `{"not":1}`,
		"a not of a list":   `{"not":[{"field":"a","eq":1}]}`,
		"a not and a field": `{"not":{"field":"a","eq":1},"field":"b"}`,
		"a not beside":      `{"field":"a","eq":1,"not":true}`,
		"a neq":             `{"field":"a","neq":1}`,
		"a null set":        `{"field":"a","intersects":null}`,
		"a union of one":    `{"field":"a","intersects":{"union":[{"set":[]}]}}`,
		"a set of a string": `{"field":"a","intersects":{"set":"x"}}`,
		"a size and a set":  `{"field":"a","gte":{"size":{"set":[]},"set":[]}}`,
		"two set operators": `{"field":"a","subset":{"set":[]},"superset":{"set":[]}}`,
		"an empty group":    `{"all":[]}`,
		"a group and field": `{"all":[{"field":"a","eq":1}],"field":"b"}`,
		"an empty in":       `{"field":"a","in":[]}`,
		"a null lt":         `{"field":"a","lt":null}`,
		"a bad now":         `{"field":"a","gte":{"now":"3d"}}`,
		"a bad reference":   `{"field":"a","eq":{"ref":"actor.id"}}`,
	} {
		if shape(g.cond, doc) == nil {
			t.Errorf("%s: the grammar accepts what the code refuses: %s", name, doc)
		}
	}
}

// refsOf lists the $ref of a decoded document.
func refsOf(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		if r, ok := x["$ref"].(string); ok {
			*out = append(*out, r)
		}
		for _, e := range x {
			refsOf(e, out)
		}
	case []any:
		for _, e := range x {
			refsOf(e, out)
		}
	}
}

// TestACoreJSONFieldCarriesItsGrammar: the create operation of a flow version has the grammar as the schema of its definition (a $ref to
// one entry of components/schemas), its _fields entry says where, a plain JSON field of an app keeps the generic description, and every
// $ref of the OpenAPI document resolves inside it (the rows of the catalogue stand alone: the next test).
func TestACoreJSONFieldCarriesItsGrammar(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Sheet{}})
	if err != nil {
		t.Fatal(err)
	}
	prop := func(op Operation, name string) map[string]any {
		var in struct{ Properties map[string]map[string]any }
		if err := json.Unmarshal(op.InputSchema, &in); err != nil {
			t.Fatal(err)
		}
		return in.Properties[name]
	}
	var seen int
	for _, op := range ops {
		switch op.ID {
		case "create_flow_version":
			d := prop(op, "definition")
			if d["$ref"] != "#/$defs/z0_flow_definition" || d["x-z0-kind"] != "json" {
				t.Errorf("the definition of a flow version: %v", d)
			}
			i := slices.IndexFunc(op.Fields, func(f FormField) bool { return f.Name == "definition" })
			if i < 0 || !strings.Contains(op.Fields[i].Description, "z0_flow_definition") {
				t.Errorf("the _fields entry of the definition does not say where its grammar is: %+v", op.Fields)
			}
			seen++
		case "create_sheet":
			d := prop(op, "data")
			if _, has := d["$ref"]; has || !strings.HasPrefix(d["description"].(string), "any JSON value") {
				t.Errorf("a plain JSON field: %v", d)
			}
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("found %d of the 2 operations", seen)
	}
	g := model.NewGrammar("z0_condition", condition.Schema)
	if p := model.JSONSchema(model.Field{Name: "x", Type: model.JSON, Grammar: g}, true); p["$ref"] != nil {
		t.Errorf("a patch of a JSON field with a grammar has the generic schema, got %v", p)
	}
	do := jsonApp(t)
	_, body := do("GET", "/openapi.json", "")
	var v struct {
		Components struct{ Schemas, Parameters map[string]any }
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"z0_flow_definition", "z0_decision_table", "z0_condition", "z0_value", "z0_input_value"} {
		if v.Components.Schemas[name] == nil {
			t.Errorf("/openapi.json has no entry %s", name)
		}
	}
	var all any
	_ = json.Unmarshal([]byte(body), &all)
	var refs []string
	refsOf(all, &refs)
	for _, r := range refs {
		name, ok := strings.CutPrefix(r, "#/components/schemas/")
		if p, isParam := strings.CutPrefix(r, "#/components/parameters/"); isParam {
			if v.Components.Parameters[p] == nil {
				t.Errorf("/openapi.json: the reference %s dangles", r)
			}
			continue
		}
		if !ok || v.Components.Schemas[name] == nil {
			t.Errorf("/openapi.json: the reference %s dangles", r)
		}
	}
	if _, body := do("GET", "/catalogue.json?view=compact", ""); strings.Contains(body, "$defs") || strings.Contains(body, "components") {
		t.Errorf("the compact view carries the grammars: %.200s", body)
	}
}

// TestARowThatCarriesAGrammarStandsAlone: every schema of every row, in Operations and in /catalogue.json, resolves with no document around
// it (no #/components/ reference is left); the rows that take or answer a definition or a table hold the grammar entries under their own
// $defs, and the schema of a definition refuses what the grammar refuses.
func TestARowThatCarriesAGrammarStandsAlone(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Sheet{}})
	if err != nil {
		t.Fatal(err)
	}
	do := jsonApp(t)
	_, body := do("GET", "/catalogue.json", "")
	var cat struct{ Operations []Operation }
	if err := json.Unmarshal([]byte(body), &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat.Operations) != len(ops) {
		t.Fatalf("the catalogue has %d rows, Operations %d", len(cat.Operations), len(ops))
	}
	withDefs := map[string]bool{}
	for _, op := range append(ops, cat.Operations...) {
		for _, s := range []json.RawMessage{op.InputSchema, op.OutputSchema} {
			if s == nil {
				continue
			}
			var sch jsonschema.Schema
			if err := json.Unmarshal(s, &sch); err != nil {
				t.Fatal(err)
			}
			if _, err := sch.Resolve(nil); err != nil || strings.Contains(string(s), "#/components/") {
				t.Errorf("%s: the schema does not stand alone: %v", op.ID, err)
			}
			if len(sch.Defs) > 0 {
				withDefs[op.ID] = true
			}
		}
	}
	for _, id := range []string{"create_flow_version", "create_decision_version", "batch"} {
		if !withDefs[id] {
			t.Errorf("%s: no grammar under $defs", id)
		}
	}
	if withDefs["create_sheet"] {
		t.Error("the row of a plain JSON field holds a grammar")
	}
	var create Operation
	for _, op := range ops {
		if op.ID == "create_flow_version" {
			create = op
		}
	}
	if validates(t, create.InputSchema, `{"flow_id":"6b3a55e0-3c4a-4c6e-9e0f-1d2c3b4a5f60","definition":{"steps":[{"stepId":"a","delay":"1h","extra":1}]}}`) ||
		!validates(t, create.InputSchema, `{"flow_id":"6b3a55e0-3c4a-4c6e-9e0f-1d2c3b4a5f60","definition":{"steps":[{"stepId":"a","delay":"1h"}]}}`) {
		t.Error("the row of a flow version does not judge the shape of a definition")
	}
}
