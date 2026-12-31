// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// none is the lookup of an app with no decision table.
func none(string) (string, bool) { return "", false }

func testCatalogue() *catalogue {
	return newCatalogue([]model.Resource{
		{Name: "refund_request", Plural: "refund_requests", Fields: []model.Field{{Name: "amount", Type: model.Int}, {Name: "status", Type: model.String}, {Name: "pin", Type: model.String, Secret: true}}},
		{Name: "payout", Plural: "payouts", Fields: []model.Field{{Name: "amount", Type: model.Int}}},
		{Name: model.ResDecision, Plural: "decisions", Fields: []model.Field{{Name: "name", Type: model.String}}},
	}, nil)
}

// TestEvaluateInputsAreBoundAndChecked: the inputs a flow gives a value table are an object of values: a reference in it is checked when the
// version is saved (it must name what the step can read) and is read when the step runs, as a parameter's is.
func TestEvaluateInputsAreBoundAndChecked(t *testing.T) {
	t.Parallel()
	c := testCatalogue()
	found := func(string) (string, bool) { return "table-id", true }
	for name, c2 := range map[string]struct {
		inputs string
		fault  string // "" for a definition that is accepted
	}{
		"a reference":          {`{"amount":"$input.amount"}`, ""},
		"a literal":            {`{"amount":5}`, ""},
		"a field that is none": {`{"amount":"$input.nope"}`, "/requestBody/inputs/amount"},
		"a step that is none":  {`{"amount":"$steps.zz.q"}`, "/requestBody/inputs/amount"},
		"not an expression":    {`{"amount":"$input"}`, "/requestBody/inputs/amount"},
		"not an object":        {`5`, "/requestBody/inputs"},
		"a term":               {`{"amount":{"*":[{"ref":"$input.amount"},2]}}`, ""},
		"a literal object":     {`{"amount":{"literal":{"ref":"x"}}}`, ""},
		"a term of a read":     {`{"amount":{"count":{"resource":"payout"}}}`, "/requestBody/inputs/amount"},
		"a term of a bad ref":  {`{"amount":{"ref":"$input.nope"}}`, "/requestBody/inputs/amount"},
		"a literal and more":   {`{"amount":{"literal":1,"x":2}}`, "/requestBody/inputs/amount"},
	} {
		def := `{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"e","operationId":"evaluate_decision","parameters":{"id":"x"},"requestBody":{"inputs":` + c2.inputs + `}}]}`
		_, _, errs := validate([]byte(def), c, time.Now(), found)
		got := ""
		for _, e := range errs {
			got += e.Field + " "
		}
		if (c2.fault == "") != (len(errs) == 0) || c2.fault != "" && !strings.Contains(got, c2.fault) {
			t.Errorf("%s: faults %q, want %q", name, got, c2.fault)
		}
		if strings.HasPrefix(name, "a term of") && (len(errs) != 1 || errs[0].Field != base+"/steps/0"+c2.fault) { // a term's fault is at the value
			t.Errorf("%s: faults %+v, want one at the value", name, errs)
		}
	}
	// the inputs of an evaluate are the operation's
	// object of values; any other object is a term, and {"literal": x} is x
	env := condition.Env{At: time.Now(), Slots: map[string]condition.Slot{"input": {Rec: map[string]any{"amount": 7}}, "steps.a": {Rec: map[string]any{"k": "v"}},
		"steps.later": {Skipped: true}}}
	var o Ops
	got, ok := o.Values(EvaluateID, map[string]any{"inputs": map[string]any{"x": "$input.amount", "y": "$steps.a.k", "l": map[string]any{"literal": map[string]any{"ref": "x"}}}, "action": "pay"}, env)
	if want := map[string]any{"inputs": map[string]any{"x": 7, "y": "v", "l": map[string]any{"ref": "x"}}, "action": "pay"}; !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("the values of an evaluate: %v %v", got, ok)
	}
	if _, ok := o.Values(EvaluateID, map[string]any{"inputs": map[string]any{"x": "$steps.later.k"}}, env); ok {
		t.Error("inputs that read a step that did not run are a value")
	}
	// what a request sends goes as it is stored: a decimal as its text, which its field takes
	price := condition.Env{At: env.At, Slots: map[string]condition.Slot{"input": {Rec: map[string]any{"price": "10.50"}, Fields: []condition.Field{{Name: "price", Kind: "decimal"}}}}}
	got, ok = o.Values(EvaluateID, map[string]any{"new": map[string]any{"price": "$input.price", "note": "x"}, "inputs": map[string]any{"p": "$input.price"}}, price)
	if want := map[string]any{"new": map[string]any{"price": "10.50", "note": "x"}, "inputs": map[string]any{"p": json.Number("10.50")}}; !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("the new of an evaluate: %v %v, want %v", got, ok, want)
	}
	if _, ok := o.Values(EvaluateID, map[string]any{"new": map[string]any{"x": "$steps.later.k"}}, env); ok {
		t.Error("a new that reads a step that did not run is a value")
	}
	if _, ok := o.Values("create_payout", map[string]any{"inputs": map[string]any{"x": 1}}, env); ok {
		t.Error("an object of another operation's body is read as an object of values, not as a term")
	}
	// only the member inputs of an evaluate, and only an object, is the object of values: another member is a value, and inputs that are a
	// reference are read as one
	got, ok = o.Values(EvaluateID, map[string]any{"action": map[string]any{"literal": "pay"}, "inputs": "$input.amount"}, env)
	if want := map[string]any{"action": "pay", "inputs": 7}; !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("an evaluate's other members: %v %v", got, ok)
	}
}

// The record_id and the action of an evaluate are values checked at the save, as any value of a call is: record_id one of the kind of
// an id, action a text, each a literal, a reference or a term over what the step can read; a bad one is refused at its pointer, never met at run.
func TestAnEvaluatesRecordAndActionAreValues(t *testing.T) {
	t.Parallel()
	found := func(string) (string, bool) { return "table-id", true }
	for name, c := range map[string]struct{ body, fault string }{
		"a reference and a text":  {`{"record_id":"$input.id","action":"pay"}`, ""},
		"a term of an action":     {`{"record_id":"$input.id","action":{"concat":[{"ref":"$input.status"},"x"]}}`, ""},
		"a number for an id":      {`{"record_id":"$input.amount"}`, condition.FaultKindMismatch},
		"a number for an action":  {`{"action":5}`, condition.FaultKindMismatch},
		"a read for an id":        {`{"record_id":{"count":{"resource":"payout"}}}`, condition.FaultNotScalar},
		"a field that is none":    {`{"action":"$input.nope"}`, "unknown_path"},
		"not a reference":         {`{"action":"$input"}`, "bad_expression"},
		"a term of a bad kind":    {`{"action":{"*":[{"ref":"$input.amount"},2]}}`, condition.FaultKindMismatch},
		"a literal object to one": {`{"action":{"literal":{"a":1}}}`, faultWrongType},
	} {
		def := `{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"e","operationId":"evaluate_decision","parameters":{"id":"x"},"requestBody":` + c.body + `}]}`
		_, _, errs := validate([]byte(def), testCatalogue(), time.Now(), found)
		if c.fault == "" {
			if len(errs) > 0 {
				t.Errorf("%s: refused %v", name, errs)
			}
			continue
		}
		at := "/definition/steps/0/requestBody/" + strings.Split(strings.TrimPrefix(c.body, `{"`), `"`)[0]
		if len(errs) != 1 || errs[0].Code != c.fault || errs[0].Field != at {
			t.Errorf("%s: %+v, want %s at %s", name, errs, c.fault, at)
		}
	}
}

// The filters of an each, the path id of a call and the record a wait waits on are values checked at the save as the body's are (their
// kind fits the field), and a call that needs a path id and names none is refused; each fault at its pointer.
func TestAnEachsFiltersAndAPathIdAreValues(t *testing.T) {
	t.Parallel()
	c := newCatalogue([]model.Resource{
		{Name: "refund_request", Plural: "refund_requests", Fields: []model.Field{{Name: "amount", Type: model.Int}, {Name: "status", Type: model.String}}},
		{Name: "payout", Plural: "payouts", Fields: []model.Field{{Name: "amount", Type: model.Int, Filter: true}, {Name: "rank", Type: model.Int},
			{Name: "tag", Type: model.String, Filter: true}}},
	}, nil)
	eachOf := func(params string) string {
		return `{"stepId":"e","each":{"operationId":"list_payouts","parameters":` + params + `},"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.amount"}}]}`
	}
	each := func(filter string) string { return eachOf(`{"amount":` + filter + `}`) }
	wait := func(id string) string {
		return `{"stepId":"w","wait":{"record":{"resource":"refund_request","id":` + id + `},"until":{"field":"status","eq":"x"},"timeout":"1h"}}`
	}
	for name, x := range map[string]struct{ step, fault, at string }{
		"a filter of its kind": {each(`"$input.amount"`), "", ""},
		"a filter term":        {each(`{"*":[{"ref":"$input.amount"},2]}`), "", ""},
		"a filter of a text":   {each(`"$input.status"`), condition.FaultKindMismatch, "/each/parameters/amount"},
		// the list's range filters, on a Filter field of an ordered type alone
		"a range of its kind":       {eachOf(`{"amount_gte":1,"amount_lt":"$input.amount","amount_gt":0,"amount_lte":9}`), "", ""},
		"a range of a text value":   {eachOf(`{"amount_lt":"$input.status"}`), condition.FaultKindMismatch, "/each/parameters/amount_lt"},
		"a range of no Filter":      {eachOf(`{"rank_gt":1}`), "unknown_path", "/each/parameters/rank_gt"},
		"a range of a String":       {eachOf(`{"tag_gt":"a"}`), "unknown_path", "/each/parameters/tag_gt"},
		"a filter that is no range": {eachOf(`{"amount_ne":1}`), "unknown_path", "/each/parameters/amount_ne"},
		"an equality of no Filter":  {eachOf(`{"rank":1}`), "unindexed_read", "/each/parameters/rank"},
		"a path id of its kind":     {`{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$input.id"}}`, "", ""},
		"a path id of a number":     {`{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$input.amount"}}`, condition.FaultKindMismatch, "/parameters/id"},
		"no path id":                {`{"stepId":"g","operationId":"get_refund_request"}`, "missing_parameter", ""},
		"a parameter that is no":    {`{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$input.id","x":1}}`, "unknown_parameter", "/parameters/x"},
		"a wait on an id":           {wait(`"$input.id"`), "", ""},
		"a wait on a number":        {wait(`"$input.amount"`), condition.FaultKindMismatch, "/wait/record/id"},
	} {
		def := `{"trigger":{"type":"refund_request.create"},"steps":[` + x.step + `]}`
		_, _, errs := validate([]byte(def), c, time.Now(), none)
		if x.fault == "" {
			if len(errs) > 0 {
				t.Errorf("%s: refused %v", name, errs)
			}
			continue
		}
		if len(errs) != 1 || errs[0].Code != x.fault || errs[0].Field != base+"/steps/0"+x.at {
			t.Errorf("%s: %+v, want %s at %s", name, errs, x.fault, x.at)
		}
	}
}

// TestAValueTheEnumDoesNotHaveIsRefused: a save refuses it in the criteria, a when, an until, a filter and a value the flow gives, each at its pointer:
// the flow would wait for ever, never start or be refused at run.
func TestAValueTheEnumDoesNotHaveIsRefused(t *testing.T) {
	t.Parallel()
	status := []model.Field{{Name: "status", Type: model.String, Enum: []string{"new", "paid"}, Filter: true}}
	c := newCatalogue([]model.Resource{{Name: "order", Plural: "orders", Fields: status}, {Name: "bill", Plural: "bills", Fields: status}}, nil)
	const own = `{"stepId":"g","operationId":"get_order","parameters":{"id":"$input.id"}}`
	for name, x := range map[string]struct{ criteria, step, at string }{
		"the criteria": {`{"field":"$input.status","eq":"%s"}`, own, "/trigger/criteria/eq"},
		"a when":       {"", `{"stepId":"g","when":{"field":"$input.status","in":["new","%s"]},"operationId":"get_order","parameters":{"id":"$input.id"}}`, "/steps/0/when/in"},
		"an until":     {"", `{"stepId":"w","wait":{"record":{"resource":"order","id":"$input.id"},"until":{"field":"status","eq":"%s"},"timeout":"1h"}}`, "/steps/0/wait/until/eq"},
		"a value":      {"", `{"stepId":"p","operationId":"create_bill","requestBody":{"status":"%s"}}`, "/steps/0/requestBody/status"},
		"a filter": {"", `{"stepId":"e","each":{"operationId":"list_orders","parameters":{"status":"%s"}},"steps":[{"stepId":"g","operationId":"get_order","parameters":{"id":"$item.id"}}]}`,
			"/steps/0/each/parameters/status"},
	} {
		trigger := `"type":"order.create"`
		if x.criteria != "" {
			trigger += `,"criteria":` + x.criteria
		}
		def := `{"trigger":{` + trigger + `},"steps":[` + x.step + `]}`
		if _, _, errs := validate([]byte(strings.Replace(def, "%s", "paid", 1)), c, time.Now(), none); len(errs) > 0 {
			t.Errorf("%s: a value of the Enum: %v", name, errs)
		}
		_, _, errs := validate([]byte(strings.Replace(def, "%s", "payed", 1)), c, time.Now(), none)
		if len(errs) != 1 || errs[0].Code != condition.FaultBadValue || errs[0].Field != base+x.at {
			t.Errorf("%s: %+v, want %s at %s", name, errs, condition.FaultBadValue, base+x.at)
		}
	}
}

// TestOutputOfATable: a step that asks a table keeps one of the outputs it computed, `$response.body#/outputs/<name>`; a call of a record has no such
// path.
func TestOutputOfATable(t *testing.T) {
	t.Parallel()
	c := testCatalogue()
	found := func(string) (string, bool) { return "table-id", true }
	def := func(step string) []byte {
		return []byte(`{"trigger":{"type":"refund_request.create"},"steps":[` + step + `]}`)
	}
	evaluate := def(`{"stepId":"e","operationId":"evaluate_decision","parameters":{"id":"x"},"outputs":{"level":"$response.body#/outputs/level"}}`)
	if _, _, errs := validate(evaluate, c, time.Now(), found); len(errs) > 0 {
		t.Fatalf("an output of a table is refused: %v", errs)
	}
	var doc any
	if err := json.Unmarshal(evaluate, &doc); err != nil {
		t.Fatal(err)
	}
	steps, err := StepsOf(doc)
	if err != nil || len(steps) != 1 || steps[0].Outputs["level"] != "outputs/level" {
		t.Errorf("the steps %+v (%v)", steps, err)
	}
	get := def(`{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"level":"$response.body#/outputs/level"}}`)
	if _, _, errs := validate(get, c, time.Now(), found); len(errs) == 0 {
		t.Error("a record has an outputs/level in its answer")
	}
}

// TestStepWritesWhatTheRunRefuses: a step is refused when the version is saved for what the run refuses for every value: a
// Digest field or its hint in any step, a Generated or HookSet field in a create; the code is the one the run answers. What depends on the
// value stays with the run: an update or a patch may name a Generated, HookSet or Immutable field (a PUT must repeat a required Immutable one).
func TestStepWritesWhatTheRunRefuses(t *testing.T) {
	t.Parallel()
	c := newCatalogue([]model.Resource{{Name: "other", Plural: "others", Fields: []model.Field{{Name: "name", Type: model.String}}}, {Name: "item", Plural: "items", Fields: []model.Field{
		{Name: "name", Type: model.String},
		{Name: "code", Type: model.String, Immutable: true},
		{Name: "gen", Type: model.String, Optional: true, Generated: true},
		{Name: "hs", Type: model.String, Optional: true, HookSet: true},
		{Name: "hint", Type: model.String, Optional: true, Hint: "tok", MaxLength: 4},
		{Name: "tok", Type: model.String, Optional: true, Digest: true, MaxLength: 64},
	}}}, nil)
	for name, c2 := range map[string]struct{ op, body, code, field string }{
		"generated on create": {"create_item", `{"name":"a","code":"c","gen":"x"}`, "generated", "gen"},
		"hookset on create":   {"create_item", `{"name":"a","code":"c","hs":"x"}`, "generated", "hs"},
		"hint on create":      {"create_item", `{"name":"a","code":"c","hint":"x"}`, "generated", "hint"},
		"digest on patch":     {"patch_item", `{"tok":"x"}`, "generated", "tok"},
		"hint on update":      {"update_item", `{"name":"a","code":"c","hint":"x"}`, "generated", "hint"},
		"hookset on patch":    {"patch_item", `{"hs":"x"}`, "", ""},               // the run compares it with the stored value
		"immutable on patch":  {"patch_item", `{"code":"c"}`, "", ""},             // so does it for an Immutable field
		"immutable on update": {"update_item", `{"name":"a","code":"c"}`, "", ""}, // a PUT must repeat a required Immutable field
		"immutable on create": {"create_item", `{"name":"a","code":"c"}`, "", ""},
		"a plain patch":       {"patch_item", `{"name":"b"}`, "", ""},
	} {
		params := ""
		if c2.op != "create_item" {
			params = `"parameters":{"id":"$input.id"},`
		}
		def := `{"trigger":{"type":"item.delete"},"steps":[{"stepId":"s","operationId":"` + c2.op + `",` + params + `"requestBody":` + c2.body + `}]}` // $input.id is an item's: another's is wrong_target
		_, _, errs := validate([]byte(def), c, time.Now(), none)
		if c2.code == "" {
			if len(errs) > 0 {
				t.Errorf("%s: refused: %v", name, errs)
			}
			continue
		}
		if len(errs) != 1 || errs[0].Code != c2.code || !strings.HasSuffix(errs[0].Field, "/requestBody/"+c2.field) {
			t.Errorf("%s: faults %+v, want %s at /requestBody/%s", name, errs, c2.code, c2.field)
		}
	}
}

// TestTriggerFieldsOnlyOnAnUpdateOrAPatch: a trigger's `fields` is accepted on an update and a patch event, and refused at /trigger/fields
// on a create and on an action event (an action names its own field).
func TestTriggerFieldsOnlyOnAnUpdateOrAPatch(t *testing.T) {
	t.Parallel()
	c := newCatalogue([]model.Resource{{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String}, {Name: "status", Type: model.String, Optional: true}},
		Actions: []model.Action{{Name: "approve", Field: "status", From: []string{"new"}, To: "approved"}}}}, nil)
	for event, refused := range map[string]bool{"update": false, "patch": false, "create": true, "approve": true} {
		def := `{"trigger":{"type":"item.` + event + `","fields":["title"]},"steps":[{"stepId":"w","delay":"1h"}]}`
		_, _, errs := validate([]byte(def), c, time.Now(), none)
		if !refused && len(errs) > 0 {
			t.Errorf("fields on %s: refused %v", event, errs)
		}
		if refused && (len(errs) != 1 || errs[0].Field != base+"/trigger/fields") {
			t.Errorf("fields on %s: %+v, want one fault at /trigger/fields", event, errs)
		}
	}
}

// TestDuplicateNameAtTheTableReadersPointer: a member name twice, in an object inside an array inside an object, is a duplicate_key
// at the pointer of its second appearance, the same pointer the reader of conditions and tables gives (flow's is under /definition).
func TestDuplicateNameAtTheTableReadersPointer(t *testing.T) {
	t.Parallel()
	def := `{"steps":[{"stepId":"a","delay":"1h","stepId":"b"},{"x":[{"k":1,"k":2}]}],"~/":{"m":1,"m":2}}`
	_, fs, ok := condition.Read([]byte(def))
	if !ok || len(fs) != 3 {
		t.Fatalf("the reader of conditions: %+v %v", fs, ok)
	}
	_, _, errs := validate([]byte(def), testCatalogue(), time.Now(), none)
	var got []string
	for _, e := range errs {
		if e.Code == faultDuplicateKey {
			got = append(got, strings.TrimPrefix(e.Field, base))
		}
	}
	var want []string
	for _, f := range fs {
		want = append(want, f.Field)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("duplicate_key at %q, the reader of conditions says %q", got, want)
	}
}

// TestOpenBodyKeepsItsOwnBounds: the bounds of the reader of conditions (16 members to an object, 1,024 bytes to a string) are not the
// flow checker's: a requestBody is any JSON, and one that saves today still saves.
func TestOpenBodyKeepsItsOwnBounds(t *testing.T) {
	t.Parallel()
	inputs := map[string]any{"long": strings.Repeat("x", 2000)}
	for i := range 16 {
		inputs["m"+strconv.Itoa(i)] = i
	}
	body, _ := json.Marshal(inputs)
	def := `{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"e","operationId":"evaluate_decision","parameters":{"id":"x"},"requestBody":{"inputs":` + string(body) + `}}]}`
	found := func(string) (string, bool) { return "table-id", true }
	if _, _, errs := validate([]byte(def), testCatalogue(), time.Now(), found); len(errs) > 0 {
		t.Errorf("an object of 17 members and a string of 2,000 bytes is refused: %v", errs)
	}
}

// FuzzValidate: whatever the bytes, the check answers and never panics, and a definition it accepts is accepted again as it stands (the check of
// an activation reads what the save wrote), with every fault at a pointer that names a member of the document.
func FuzzValidate(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `[]`, `null`, `{"steps":[]}`, `{"steps":[{"stepId":"a","delay":"1h"}]}`,
		`{"steps":[{"stepId":"a","delay":"1h"},{"stepId":"a","delay":"1h"}]}`,
		`{"trigger":{"type":"refund_request.create","criteria":{"field":"$input.amount","gt":1}},"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$input.amount"}}]}`,
		`{"trigger":{"type":"payout.create"},"steps":[{"stepId":"p","operationId":"create_payout"}]}`,
		`{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}}]}`,
		`{"trigger":{"type":"refund_request.update","fields":["amount"]},"steps":[{"stepId":"w","delay":"1h","end":{"field":"$input.amount","gt":1}}]}`,
		`{"steps":[{"stepId":"a","delay":"1h","stepId":"b"}]}`,
		`{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"x"}}]}`,
	} {
		f.Add([]byte(s))
	}
	c := testCatalogue()
	f.Fuzz(func(t *testing.T, def []byte) {
		now := time.Now() // one instant for both checks: a literal deadline between two clock reads would be valid once and past the next time
		root, _, errs := validate(def, c, now, none)
		if len(errs) > 0 {
			for _, e := range errs {
				if e.Field == "" || e.Code == "" {
					t.Fatalf("a fault with no pointer or code: %+v", e)
				}
			}
			return
		}
		if _, _, again := validate(def, c, now, none); len(again) > 0 {
			t.Fatalf("a valid definition is refused when it is checked again: %v (%v)", again, root)
		}
	})
}

// TestAListStepsParametersAndOutputs: a list step's parameters are an object of filters and a sort, as an each's are filters (anything else
// is refused at the parameters); its outputs, at the save and at the run, are the ids, a set of ids of the listed resource, and the first, one id.
func TestAListStepsParametersAndOutputs(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{
		{Name: "refund_request", Plural: "refund_requests", Fields: []model.Field{{Name: "status", Type: model.String}}},
		{Name: "payout", Plural: "payouts", Fields: []model.Field{{Name: "tag", Type: model.String, Filter: true}}},
	}
	c := newCatalogue(rs, nil)
	for name, x := range map[string]struct{ step, at string }{
		"a list":                  {`{"stepId":"l","operationId":"list_payouts","parameters":{"tag":"$input.status","sort":"-created_at"}},{"stepId":"g","operationId":"get_payout","parameters":{"id":"$steps.l.first"}}`, ""},
		"a list, no object":       {`{"stepId":"l","operationId":"list_payouts","parameters":"tag"}`, "/steps/0/parameters"},
		"an each's, no object":    {`{"stepId":"e","each":{"operationId":"list_payouts","parameters":"tag"},"steps":[{"stepId":"g","operationId":"get_payout","parameters":{"id":"$item.id"}}]}`, "/steps/0/each/parameters"},
		"the ids as one id":       {`{"stepId":"l","operationId":"list_payouts"},{"stepId":"g","operationId":"get_payout","parameters":{"id":"$steps.l.ids"}}`, "/steps/1/parameters/id"},
		"the first of another":    {`{"stepId":"l","operationId":"list_payouts"},{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$steps.l.first"},"until":{"field":"status","eq":"x"},"timeout":"1h"}}`, "/steps/1/wait/record/id"},
		"a compensate that lists": {`{"stepId":"g","operationId":"get_payout","parameters":{"id":"x"},"compensate":{"operationId":"list_payouts"}}`, "/steps/0/compensate/operationId"},
	} {
		def := `{"trigger":{"type":"refund_request.create"},"steps":[` + x.step + `]}`
		_, _, errs := validate([]byte(def), c, time.Now(), none)
		if x.at == "" {
			if len(errs) > 0 {
				t.Errorf("%s: refused %v", name, errs)
			}
			continue
		}
		if !slices.ContainsFunc(errs, func(e model.FieldError) bool { return e.Field == base+x.at }) {
			t.Errorf("%s: %+v, want a fault at %s", name, errs, x.at)
		}
	}
	got := NewOps(rs).outputsOf(Step{Operation: "list_payouts"})
	if want := listFields("payout"); !reflect.DeepEqual(got, want) || want[0].Kind != "[]"+model.Types[model.Ref].Name || want[1].Target != "payout" {
		t.Errorf("the outputs of a list step: %+v, want %+v", got, want)
	}
	if got := NewOps(rs).outputsOf(Step{Operation: "get_payout"}); len(got) != 0 {
		t.Errorf("a get with no outputs declares %+v", got)
	}
}
