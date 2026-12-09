// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Meaningful declares each thing a document says about a field: Strict, the digits of a Decimal (a scale of 0 too), the Accept and MaxSize
// of a File, a Label and the one Title; and fields that declare none of them.
type Meaningful struct{ Schema }

func (Meaningful) Fields() []Field {
	return []Field{
		Enum("status").Values("new", "paid", "void").Default("new").Strict().Label("Trạng thái"),
		String("name").MaxLen(40).Title().Label("Tên phiếu"),
		Decimal("amount", 12, 2),
		Decimal("rate", 5, 0),
		File("scan").MaxSize(1<<20).Accept("application/pdf", "image/png"),
		String("note").Optional(),
		String("void_reason").Optional(),
	}
}

func (Meaningful) Actions() []Action {
	return []Action{
		Act("pay").Sets("status", "paid").From("new"),
		Act("void").Sets("status", "void").From("new", "paid").Input("void_reason", "amount"),
		Act("reopen").Sets("status"),
	}
}

func init() { rowsOf[reflect.TypeOf(Meaningful{})] = "[" + allowRow + "]" }

// meaningKeys are the members of a field's document that carry its meaning, beyond what it says of its type and limits.
var meaningKeys = []string{"strict", "precision", "scale", "accept", "maxSize", "label", "title"}

// wantMeaning is what each field of Meaningful declares, as JSON decodes it; a field with none has the empty map.
var wantMeaning = map[string]map[string]any{
	"status":      {"strict": true, "label": "Trạng thái"},
	"name":        {"title": true, "label": "Tên phiếu"},
	"amount":      {"precision": 12.0, "scale": 2.0},
	"rate":        {"precision": 5.0, "scale": 0.0},
	"scan":        {"accept": []any{"application/pdf", "image/png"}, "maxSize": 1048576.0},
	"note":        {},
	"void_reason": {},
}

// meaningOf is the meaning members of each entry of fields, by field name (an entry with none gives the empty map).
func meaningOf(t *testing.T, fields any) map[string]map[string]any {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(b, &entries); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, e := range entries {
		m := map[string]any{}
		for _, k := range meaningKeys {
			if v, ok := e[k]; ok {
				m[k] = v
			}
		}
		out[e["name"].(string)] = m
	}
	return out
}

func only(want map[string]map[string]any, names ...string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, n := range names {
		out[n] = want[n]
	}
	return out
}

// TestFieldsCarryTheirMeaning: the _fields of a record, of a collection and of a move's control, and the form of an Operation, hold each of
// strict, precision, scale, accept, maxSize, label and title exactly when the field declares it; a move's control and its Operation name the
// field the move changes; OpenAPI says the same of the schema.
func TestFieldsCarryTheirMeaning(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Meaningful{}})
		c, _, b := hdo(t, "POST", ts.URL+"/meaningfuls", `{"name":"PT-1","amount":"1.50","rate":"3"}`)
		var rec struct{ ID string }
		_ = json.Unmarshal([]byte(b), &rec)
		if c != 201 {
			t.Fatalf("create: %d %s", c, b)
		}
		hyper := "application/vnd.z0+json"
		var one struct {
			Fields   []map[string]any          `json:"_fields"`
			Controls map[string]map[string]any `json:"_controls"`
		}
		_, _, doc := hdo(t, "GET", ts.URL+"/meaningfuls/"+rec.ID, "", "Accept", hyper)
		if err := json.Unmarshal([]byte(doc), &one); err != nil {
			t.Fatal(err)
		}
		if got := meaningOf(t, one.Fields); !reflect.DeepEqual(got, wantMeaning) {
			t.Errorf("record _fields: %v, want %v", got, wantMeaning)
		}
		var list struct {
			Fields []map[string]any `json:"_fields"`
		}
		_, _, doc = hdo(t, "GET", ts.URL+"/meaningfuls", "", "Accept", hyper)
		if err := json.Unmarshal([]byte(doc), &list); err != nil {
			t.Fatal(err)
		}
		if got := meaningOf(t, list.Fields); !reflect.DeepEqual(got, wantMeaning) {
			t.Errorf("collection _fields: %v, want %v", got, wantMeaning)
		}
		// a move's form holds the entries of its Input fields, with their meaning; a MoveAny's holds the field it ends in
		forms := map[string][]string{"void": {"amount", "void_reason"}, "reopen": {"status"}}
		for name, names := range forms {
			var form []map[string]any
			b, _ := json.Marshal(one.Controls[name]["fields"])
			_ = json.Unmarshal(b, &form)
			if got, want := meaningOf(t, form), only(wantMeaning, names...); !reflect.DeepEqual(got, want) {
				t.Errorf("the form of %s: %v, want %v", name, got, want)
			}
		}
		// the control of a move names its field; no other control does
		for name, c := range one.Controls {
			want, isMove := "status", name == "pay" || name == "void" || name == "reopen"
			got, has := c["move_field"]
			if has != isMove || isMove && got != want {
				t.Errorf("control %s: move_field %v (present %v), a move's is %q", name, got, has, want)
			}
		}
		if _, ok := one.Controls["pay"]; !ok {
			t.Error("the record offers no pay control")
		}

		// the catalogue: the same entries as the form of an operation, and the field of a move
		ops := nodeOps(t, Meaningful{})
		for _, id := range []string{"create_meaningful", "update_meaningful", "patch_meaningful"} {
			if got := meaningOf(t, ops[id].Fields); !reflect.DeepEqual(got, wantMeaning) {
				t.Errorf("%s form: %v, want %v", id, got, wantMeaning)
			}
		}
		for id, names := range map[string][]string{"void_meaningful": forms["void"], "reopen_meaningful": forms["reopen"]} {
			if got, want := meaningOf(t, ops[id].Fields), only(wantMeaning, names...); !reflect.DeepEqual(got, want) {
				t.Errorf("%s form: %v, want %v", id, got, want)
			}
		}
		for id, o := range ops {
			if o.Resource != "meaningful" { // core's own resources have moves of their own
				continue
			}
			isMove := id == "pay_meaningful" || id == "void_meaningful" || id == "reopen_meaningful"
			if want := map[bool]string{true: "status"}[isMove]; o.Sets != want {
				t.Errorf("%s: MoveField %q, want %q", id, o.Sets, want)
			}
		}
		if f := ops["create_meaningful"].Fields[3]; f.Name != "rate" || f.Scale == nil || *f.Scale != 0 || f.Precision != 5 {
			t.Errorf("a scale of 0 is kept in a FormField: %+v", f)
		}

		// OpenAPI: the schema of the field says it too
		_, _, api := hdo(t, "GET", ts.URL+"/openapi.json", "")
		var spec struct {
			Components struct {
				Schemas map[string]struct {
					Properties map[string]map[string]any `json:"properties"`
				} `json:"schemas"`
			} `json:"components"`
		}
		if err := json.Unmarshal([]byte(api), &spec); err != nil {
			t.Fatal(err)
		}
		p := spec.Components.Schemas["meaningful"].Properties
		for name, want := range map[string]map[string]any{
			"status": {"title": "Trạng thái", "x-z0-strict": true},
			"name":   {"title": "Tên phiếu", "x-z0-title": true},
			"amount": {"x-z0-precision": 12.0, "x-z0-scale": 2.0},
			"rate":   {"x-z0-precision": 5.0, "x-z0-scale": 0.0},
			"scan":   {"x-z0-max-size": 1048576.0, "x-z0-accept": []any{"application/pdf", "image/png"}},
			"note":   {},
		} {
			got := map[string]any{}
			for _, k := range []string{"title", "x-z0-strict", "x-z0-title", "x-z0-precision", "x-z0-scale", "x-z0-max-size", "x-z0-accept"} {
				if v, ok := p[name][k]; ok {
					got[k] = v
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("OpenAPI %s: %v, want %v", name, got, want)
			}
		}
	})
}

// A resource that declares what a Title or a Label may not.
type (
	TwoTitles   struct{ Schema }
	SecretTitle struct{ Schema }
	JSONTitle   struct{ Schema }
	FileTitle   struct{ Schema }
	EmptyLabel  struct{ Schema }
	LongLabel   struct{ Schema }
	BidiLabel   struct{ Schema }
	LineLabel   struct{ Schema }
)

func (TwoTitles) Fields() []Field   { return []Field{String("a").Title(), String("b").Title()} }
func (SecretTitle) Fields() []Field { return []Field{String("a").Secret().Title()} }
func (JSONTitle) Fields() []Field   { return []Field{JSON("a").Title()} }
func (FileTitle) Fields() []Field {
	return []Field{File("a").MaxSize(10).Accept("image/png").Title()}
}
func (EmptyLabel) Fields() []Field { return []Field{String("a").Label("  ")} }
func (LongLabel) Fields() []Field  { return []Field{String("a").Label(strings.Repeat("x", 501))} }
func (BidiLabel) Fields() []Field {
	return []Field{String("a").Label("ab" + string(rune(0x202e)) + "cd")}
}
func (LineLabel) Fields() []Field { return []Field{String("a").Label("ab\ncd")} }

// TestATitleAndALabelAreChecked: two Title fields, a Title on a Secret, JSON or File field, and an empty, a too long (over the Comment's 500
// characters) or a Label with a control character or a bidirectional override are refused when the schemas are read, and the error names the field.
func TestATitleAndALabelAreChecked(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		s    Interface
		want string
	}{
		{TwoTitles{}, `field "b" is a second Title`},
		{SecretTitle{}, "Title field cannot be Secret, JSON or File"},
		{JSONTitle{}, "Title field cannot be Secret, JSON or File"},
		{FileTitle{}, "Title field cannot be Secret, JSON or File"},
		{EmptyLabel{}, "the Label is empty"},
		{LongLabel{}, "the Label has 501 characters, at most 500"},
		{BidiLabel{}, "the Label has U+202E (bidirectional control)"},
		{LineLabel{}, "the Label has U+000A (control character)"},
	} {
		if _, err := Operations([]Interface{c.s}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%T: %v, want %q", c.s, err, c.want)
		}
	}
	if _, err := Operations([]Interface{Meaningful{}}); err != nil {
		t.Errorf("a resource with one Title and a Label: %v", err)
	}
}
