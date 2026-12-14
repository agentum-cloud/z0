// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// These tests hold the code to docs/hypermedia.md, so that the text and what z0 sends are
// one thing: each list, table and example in the text is read and compared with the code
// or with a real answer. A member added to the code and not to the text fails here, and so
// does a code left in the text after it is gone.

func spec(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/hypermedia.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// section is the text under the heading that starts with prefix, up to the next heading of
// the same level or a higher one.
func section(t *testing.T, text, prefix string) string {
	t.Helper()
	lines := strings.Split(text, "\n")
	level := strings.IndexFunc(prefix, func(r rune) bool { return r != '#' })
	for i, l := range lines {
		if !strings.HasPrefix(l, prefix) {
			continue
		}
		var out []string
		for _, n := range lines[i+1:] {
			if strings.HasPrefix(n, "#") && strings.IndexFunc(n, func(r rune) bool { return r != '#' }) <= level {
				break
			}
			out = append(out, n)
		}
		return strings.Join(out, "\n")
	}
	t.Fatalf("no section %q", prefix)
	return ""
}

var tick = regexp.MustCompile("`([^`]+)`")

var fence = regexp.MustCompile("(?s)```.*?```")

// ticks are the words in backticks of the prose of s; a fenced block holds the examples, not words.
func ticks(s string) []string {
	var out []string
	for _, m := range tick.FindAllStringSubmatch(fence.ReplaceAllString(s, ""), -1) {
		out = append(out, m[1])
	}
	return out
}

// tableRows are the cells of each row of the markdown table in s, without the header.
func tableRows(s string) [][]string {
	var rows [][]string
	for l := range strings.SplitSeq(s, "\n") {
		if !strings.HasPrefix(l, "|") || strings.HasPrefix(l, "|---") {
			continue
		}
		var cells []string
		for c := range strings.SplitSeq(strings.Trim(l, "|"), "|") {
			cells = append(cells, strings.TrimSpace(c))
		}
		rows = append(rows, cells)
	}
	return rows[1:]
}

func firstJSON(t *testing.T, s string) []byte {
	t.Helper()
	m := regexp.MustCompile("(?s)```json\n(.*?)```").FindStringSubmatch(s)
	if m == nil {
		t.Fatal("no json block")
	}
	return []byte(m[1])
}

func sorted(s []string) []string { slices.Sort(s); return s }

func TestTheTextNamesTheFieldMembersAndTheTypes(t *testing.T) {
	t.Parallel()
	text := spec(t)
	var members []string
	for _, r := range tableRows(section(t, text, "## 5. Fields")[:strings.Index(section(t, text, "## 5. Fields"), "### 5.1")]) {
		members = append(members, ticks(r[0])...) // a row may name two: `minLength`, `maxLength`
	}
	emitted := map[string]bool{}
	meant := model.Resource{Name: "meant", Plural: "meants", Fields: []model.Field{ // the meaning members: strict, label, title, a decimal, a file
		{Name: "status", Type: model.String, Strict: true, Label: "Status"},
		{Name: "name", Type: model.String, Title: true},
		{Name: "amount", Type: model.Decimal, Precision: 12, Scale: 2},
		{Name: "scan", Type: model.File, Accept: []string{"image/png"}, MaxSize: 100},
	}}
	for _, r := range []model.Resource{ticket, noted, sealed, meant} { // noted has a Comment, sealed an Immutable field
		for _, f := range model.FieldDocs(r, nil, model.ReplaceSchema(r)) {
			for k := range f {
				emitted[k] = true
			}
		}
	}
	var got []string
	for k := range emitted {
		got = append(got, k)
	}
	if !reflect.DeepEqual(sorted(got), sorted(members)) {
		t.Errorf("the text names %v of a field, the documents have %v", sorted(members), sorted(got))
	}
	var types51 []string
	for _, r := range tableRows(section(t, text, "### 5.1")) {
		types51 = append(types51, strings.Trim(r[0], "`"))
	}
	var codeTypes []string
	for ty := range model.TypeCount {
		codeTypes = append(codeTypes, ty.String())
	}
	if !reflect.DeepEqual(sorted(types51), sorted(codeTypes)) {
		t.Errorf("the text has the types %v, the code %v", sorted(types51), sorted(codeTypes))
	}
}

func TestTheTextNamesTheControls(t *testing.T) {
	t.Parallel()
	text := spec(t)
	want := map[string][3]any{} // name: method, on, needs
	for _, r := range tableRows(section(t, text, "## 6. Controls")[:strings.Index(section(t, text, "## 6. Controls"), "### 6.1")]) {
		on, needs := model.OnCollection, model.StateAny
		switch r[2] {
		case "the entry": // not an operation of a resource: the entry document must hold it with the method of the text
			c, _ := doc(t, call(twoResources(t), "GET", "/", "", asHyper))["_controls"].(map[string]any)[strings.Trim(r[0], "`")].(map[string]any)
			if c == nil || c["method"] != r[1] {
				t.Errorf("the text puts %s on the entry with %s, the entry has %v", r[0], r[1], c)
			}
			continue
		case "live record":
			on, needs = model.OnRecord, model.StateLive
		case "deleted record":
			on, needs = model.OnRecord, model.StateDeleted
		case "collection":
		default:
			t.Fatalf("the text puts %s on %q", r[0], r[2])
		}
		want[strings.Trim(r[0], "`")] = [3]any{r[1], on, needs}
	}
	got := map[string][3]any{}
	for _, op := range operations(ticket) {
		if op.Writes && op.Body != model.BodyBatch || op.Name == "list" {
			got[controlName(op)] = [3]any{op.Method, op.On, op.Needs}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the text says %v, the operations table %v", want, got)
	}
}

// highTicketServer is the ticket with its delete declared high impact: its record's delete control carries `high_impact`.
func highTicketServer(t *testing.T) http.Handler {
	t.Helper()
	hi := ticket
	hi.HighImpact = []model.Op{model.OpDelete}
	h, err := Handler([]model.Resource{hi}, testdb.NewStore(t, hi))
	if err != nil {
		t.Fatal(err)
	}
	return versioned(h)
}

func TestEveryMemberTheDocumentsHaveIsInTheText(t *testing.T) {
	t.Parallel()
	text := spec(t)
	h := twoResources(t)
	id := createTicket(t, h, `{"title":"abc"}`)
	hi := highTicketServer(t)
	docs := []map[string]any{
		doc(t, call(hi, "GET", "/tickets/"+createTicket(t, hi, `{"title":"abc"}`), "", asHyper)),
		doc(t, call(h, "GET", "/", "", asHyper)),
		doc(t, call(h, "GET", "/tickets/"+id, "", asHyper)),
		doc(t, call(h, "GET", "/tickets?limit=1", "", asHyper)),
		doc(t, call(h, "DELETE", "/tickets/"+id, "", asHyper)),
	}
	docs = append(docs, doc(t, call(h, "GET", "/tickets?limit=1&include_deleted=true", "", asHyper)))
	reserved, rels, controlMembers := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var walk func(d map[string]any)
	walk = func(d map[string]any) {
		for k, v := range d {
			if strings.HasPrefix(k, "_") {
				reserved[k] = true
			}
			switch k {
			case "_links":
				for rel := range v.(map[string]any) {
					rels[rel] = true
				}
			case "_controls":
				for _, c := range v.(map[string]any) {
					for m := range c.(map[string]any) {
						controlMembers[m] = true
					}
				}
			case "_items":
				for _, it := range v.([]any) {
					walk(it.(map[string]any))
				}
			}
		}
	}
	for _, d := range docs {
		walk(d)
	}
	named := func(set map[string]bool, where string) {
		for k := range set {
			if !strings.Contains(where, "`"+k+"`") {
				t.Errorf("the documents have %q, the text does not name it", k)
			}
		}
	}
	named(reserved, text)
	named(rels, text)
	named(controlMembers, section(t, text, "## 6. Controls"))
}

func TestTheTextListsTheCodesAndTheSystemFields(t *testing.T) {
	t.Parallel()
	text := spec(t)
	errs := section(t, text, "## 7. Errors")
	known := map[string]bool{}
	for _, c := range append(slices.Clone(model.FieldCodes), problemCodes...) {
		known[c] = true
		if !strings.Contains(errs, "`"+c+"`") {
			t.Errorf("the code %s is not in the text", c)
		}
	}
	for _, tok := range ticks(errs) {
		if strings.Contains(tok, "_") && !strings.ContainsAny(tok, "/ .") && !known[tok] {
			t.Errorf("the text names a code %q that the code does not have", tok)
		}
	}
	para, _, _ := strings.Cut(strings.TrimSpace(section(t, text, "## 4. System fields")), "\n\n")
	var names []string
	for _, sf := range model.SystemFields {
		names = append(names, sf.Name)
	}
	var inText []string
	for _, tok := range ticks(para) {
		if !strings.HasPrefix(tok, "_") { // `_fields` is named in the same paragraph, not a system field
			inText = append(inText, tok)
		}
	}
	if !reflect.DeepEqual(sorted(inText), sorted(names)) {
		t.Errorf("the text has the system fields %v, the code %v", sorted(inText), sorted(names))
	}
}

// TestTheExamplesOfTheTextAreWhatZ0Sends: the entry, a record and a problem of the text are
// compared with real answers, with the id and the times of the example put in place.
func TestTheExamplesOfTheTextAreWhatZ0Sends(t *testing.T) {
	t.Parallel()
	text := spec(t)
	same := func(name string, got, want []byte) {
		t.Helper()
		var g, w any
		unmarshal(t, got, &g)
		unmarshal(t, want, &w)
		if !reflect.DeepEqual(g, w) {
			gj, _ := json.MarshalIndent(g, "", " ")
			wj, _ := json.MarshalIndent(w, "", " ")
			t.Errorf("%s: z0 sends\n%s\nthe text says\n%s", name, gj, wj)
		}
	}
	page := func(http.ResponseWriter, *http.Request) {}
	h := twoResources(t, WithPage("service-desc", "GET /openapi.json", page), WithPage("service-doc", "GET /_explorer", page))
	same("the entry", call(h, "GET", "/", "", asHyper).Body.Bytes(), firstJSON(t, section(t, text, "### 3.1")))

	example := firstJSON(t, section(t, text, "### 3.2"))
	var ex map[string]any
	unmarshal(t, example, &ex)
	id := createTicket(t, h, `{"title":"Printer jam","reporter":"ana@example.com"}`)
	body := call(h, "GET", "/tickets/"+id, "", asHyper).Body.String()
	var rec map[string]any
	unmarshal(t, []byte(body), &rec)
	body = strings.ReplaceAll(body, id, ex["id"].(string))
	body = strings.ReplaceAll(body, rec["created_at"].(string), ex["created_at"].(string))
	body = strings.ReplaceAll(body, rec["updated_at"].(string), ex["updated_at"].(string))
	same("a record", []byte(body), example)

	got := call(h, "POST", "/tickets", `{"title":"ab","priority":9}`, nil).Body.Bytes()
	same("a problem", got, firstJSON(t, section(t, text, "## 7. Errors")))
}

func TestTheTextStaysShort(t *testing.T) {
	t.Parallel()
	if n := len(strings.Fields(spec(t))); n > 3500 {
		t.Errorf("the specification has %d words; a document stays under 3,500", n)
	}
	text := spec(t)
	for _, want := range []string{mediaHyper, `rel="next"`} {
		if !strings.Contains(text, want) {
			t.Errorf("the text does not say %s", want)
		}
	}
}
