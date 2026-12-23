// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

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
		Act("pay").Sets("status", "paid").From("open").HighImpact(),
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
	_, ts := postgresApp(t, []Interface{Dossier{}, DossierOwner{}}, WithSeed([]byte(seed)))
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
	for _, want := range []string{"high_impact", "sets", "writable", "headers", "fields", "type"} {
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
