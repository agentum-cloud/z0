package z0

import (
	"bytes"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

var ticket = model.Resource{
	Name:   "ticket",
	Plural: "tickets",
	Fields: []model.Field{
		{Name: "title", Type: model.String, Required: true, MinLength: 3, MaxLength: 20},
		{Name: "status", Type: model.String, Enum: []string{"open", "closed"}, Default: "open", Filter: true},
		{Name: "priority", Type: model.Int, Min: new(int64(1)), Max: new(int64(5)), Default: 3},
		{Name: "reporter", Type: model.Email, MaxLength: 30},
		{Name: "done", Type: model.Bool, Default: false},
		{Name: "points", Type: model.Int, Min: new(int64(0))}, // a bound of zero is a bound
	},
}

func ticketServer(t *testing.T) http.Handler {
	t.Helper()
	h, err := Handler([]model.Resource{ticket}, NewMemoryStore(ticket))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestFieldRulesAreHeldToTheType(t *testing.T) {
	if err := ticket.Validate(); err != nil {
		t.Fatalf("the ticket is valid: %v", err)
	}
	with := func(f model.Field) model.Resource {
		f.Name = "a"
		return model.Resource{Name: "t", Plural: "ts", Fields: []model.Field{f}}
	}
	cases := map[string]model.Field{
		"Enum on an Int":                   {Type: model.Int, Enum: []string{"1"}},
		"Enum that is empty":               {Type: model.String, Enum: []string{}},
		"Enum with a value twice":          {Type: model.String, Enum: []string{"a", "a"}},
		"Enum value that is no email":      {Type: model.Email, Enum: []string{"nobody"}},
		"Enum value longer than MaxLength": {Type: model.String, Enum: []string{"abcd"}, MaxLength: 3},
		"MinLength on a Bool":              {Type: model.Bool, MinLength: 1},
		"MaxLength below zero":             {Type: model.String, MaxLength: -1},
		"MinLength above MaxLength":        {Type: model.String, MinLength: 5, MaxLength: 4},
		"Min on a String":                  {Type: model.String, Min: new(int64(1))},
		"Min above Max":                    {Type: model.Int, Min: new(int64(5)), Max: new(int64(4))},
		"Default of the wrong type":        {Type: model.Int, Default: "3"},
		"Default that is a float":          {Type: model.Int, Default: 1.5},
		"Default outside Enum":             {Type: model.String, Enum: []string{"a"}, Default: "b"},
		"Default below Min":                {Type: model.Int, Min: new(int64(1)), Default: 0},
		"Default too short":                {Type: model.String, MinLength: 3, Default: "ab"},
		"Default on a Unique field":        {Type: model.String, Unique: true, Default: "x"},
		"Default that is no email":         {Type: model.Email, Default: "nobody"},
	}
	for name, f := range cases {
		if err := with(f).Validate(); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	if err := with(model.Field{Type: model.Int, Min: new(int64(0)), Max: new(int64(0)), Default: 0}).Validate(); err != nil {
		t.Errorf("a range of one value, with its Default: %v", err)
	}
}

func TestDefaultsAndLimitsOfAWrite(t *testing.T) {
	h := ticketServer(t)
	w := do(h, "POST", "/tickets", `{"title":"abc"}`)
	for _, want := range []string{`"status":"open"`, `"priority":3`, `"done":false`} {
		if w.Code != 201 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("a create without the defaulted fields: %d %s lacks %s", w.Code, w.Body, want)
		}
	}
	if w := do(h, "POST", "/tickets", `{"title":"abc","status":null,"priority":null}`); w.Code != 201 || !strings.Contains(w.Body.String(), `"priority":3`) {
		t.Errorf("null takes the Default too: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/tickets", `{"title":"abc","status":"closed","priority":5,"done":true}`); w.Code != 201 ||
		!strings.Contains(w.Body.String(), `"status":"closed"`) || !strings.Contains(w.Body.String(), `"done":true`) {
		t.Errorf("a given value is kept over the Default: %d %s", w.Code, w.Body)
	}
	for body, why := range map[string]string{
		`{"title":"ab"}`: "have at least 3 characters",
		`{"title":"` + strings.Repeat("a", 21) + `"}`:                              "have at most 20 characters",
		`{"title":"abc","status":"paid"}`:                                          "be one of open, closed",
		`{"title":"abc","priority":0}`:                                             "be at least 1",
		`{"title":"abc","priority":6}`:                                             "be at most 5",
		`{"title":"abc","reporter":"` + strings.Repeat("a", 25) + `@example.com"}`: "have at most 30 characters",
	} {
		w := do(h, "POST", "/tickets", body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), why) || codeOf(t, w) != codeInvalidRecord {
			t.Errorf("%s: %d %s, want 400 saying %q", body, w.Code, w.Body, why)
		}
	}
	// a length is counted in characters, not bytes; the bounds themselves are in
	for _, title := range []string{"ééé", strings.Repeat("é", 20)} {
		if w := do(h, "POST", "/tickets", `{"title":"`+title+`"}`); w.Code != 201 {
			t.Errorf("%q: %d %s", title, w.Code, w.Body)
		}
	}
	if w := do(h, "POST", "/tickets", `{"title":"abc","points":-1}`); w.Code != 400 {
		t.Errorf("a Min of zero: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/tickets", `{"title":"abc","points":0}`); w.Code != 201 {
		t.Errorf("a value on a Min of zero: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/tickets", `{"title":"abc","priority":1}`); w.Code != 201 {
		t.Errorf("the lowest priority: %d %s", w.Code, w.Body)
	}
}

func TestDefaultsOnReplaceAndPatch(t *testing.T) {
	h := ticketServer(t)
	var rec model.Record
	unmarshal(t, do(h, "POST", "/tickets", `{"title":"abc","status":"closed","priority":5}`).Body.Bytes(), &rec)
	path := "/tickets/" + rec["id"].(string)
	// a patch keeps what it does not name, and checks the record it makes
	if w := do(h, "PATCH", path, `{"title":"abcd"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"closed"`) {
		t.Errorf("a patch keeps the other fields: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"priority":9}`); w.Code != 400 {
		t.Errorf("a patch is held to Max: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"status":"paid"}`); w.Code != 400 {
		t.Errorf("a patch is held to Enum: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"status":null}`); w.Code != 200 || strings.Contains(w.Body.String(), `"status"`) {
		t.Errorf("a patch does not use the Default: null removes the field: %d %s", w.Code, w.Body)
	}
	// a replace is a whole record, so what it leaves out gets its Default
	if w := do(h, "PUT", path, `{"title":"xyz"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"open"`) || !strings.Contains(w.Body.String(), `"priority":3`) {
		t.Errorf("a replace gives the Default: %d %s", w.Code, w.Body)
	}
	// a batch does the same as the single writes
	w := withType(h, "POST", "/tickets/batch", `{"operations":[{"op":"create","body":{"title":"bat"}},{"op":"create","body":{"title":"ab"}}]}`, "application/json")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "have at least 3 characters") {
		t.Errorf("a batch checks the limits: %d %s", w.Code, w.Body)
	}
	w = withType(h, "POST", "/tickets/batch", `{"operations":[{"op":"create","body":{"title":"bat"}}]}`, "application/json")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"open"`) {
		t.Errorf("a batch gives the Default: %d %s", w.Code, w.Body)
	}
}

func TestTheSpecSaysWhatTheFieldDeclares(t *testing.T) {
	raw, err := OpenAPI([]model.Resource{ticket})
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/ticket.openapi.json"
	if *update {
		if err := os.WriteFile(golden, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(raw, '\n'), want) {
		t.Fatalf("OpenAPI output differs from %s; rerun with -update and review the diff", golden)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any
			}
		}
	}
	unmarshal(t, raw, &spec)
	create, patch := spec.Components.Schemas["ticket"].Properties, spec.Components.Schemas["ticket_patch"].Properties
	if create["status"]["default"] != "open" || create["priority"]["default"] != float64(3) || create["done"]["default"] != false {
		t.Errorf("the create schema lacks a default: %v", create)
	}
	if create["title"]["minLength"] != float64(3) || create["title"]["maxLength"] != float64(20) ||
		create["priority"]["minimum"] != float64(1) || create["priority"]["maximum"] != float64(5) {
		t.Errorf("the create schema lacks a limit: %v", create)
	}
	if create["reporter"]["maxLength"] != float64(30) { // the stricter of the field and the type (254)
		t.Errorf("reporter maxLength: %v", create["reporter"]["maxLength"])
	}
	if _, has := patch["status"]["default"]; has {
		t.Error("a patch does not use a Default")
	}
	if e, _ := patch["status"]["enum"].([]any); len(e) != 3 || e[2] != nil {
		t.Errorf("a patch may send null for an Enum field: %v", patch["status"]["enum"])
	}
}
