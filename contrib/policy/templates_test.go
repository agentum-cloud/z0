// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy/internal/fixture"
	"github.com/agentum-cloud/z0/lifecycle"
)

func prov(name string, params map[string]any) Provenance {
	return Provenance{Name: "z0/" + name, Version: 1, Parameters: params}
}

func names(ns ...string) []any {
	out := make([]any, len(ns))
	for i, n := range ns {
		out[i] = n
	}
	return out
}

// expandDoc expands, parses and returns the document and its bytes.
func expandDoc(t *testing.T, ps ...Provenance) (Document, []byte) {
	t.Helper()
	b, err := Expand(ps)
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDocument(b)
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return d, b
}

// edit changes the JSON of a document and parses it again.
func edit(t *testing.T, b []byte, fn func(m map[string]any)) Document {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	out, _ := json.Marshal(m)
	d, err := ParseDocument(out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return d
}

func TestTemplateDigestsAreTrue(t *testing.T) {
	raw, err := templateFS.ReadFile("templates/digests.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) != len(shipped()) {
		t.Fatalf("digests.json has %d entries, the release ships %d templates", len(want), len(shipped()))
	}
	for name, tp := range shipped() {
		b, _ := templateFS.ReadFile("templates/" + strings.TrimPrefix(name, "z0/") + ".json")
		sum := sha256.Sum256(b)
		key := fmt.Sprintf("%s@%d", name, tp.Version)
		if got := hex.EncodeToString(sum[:]); want[key] != got {
			t.Errorf("%s: digests.json says %q, the file is %s: a changed template is a new version, and the digest follows", key, want[key], got)
		}
	}
}

func TestTemplateExpandIsPureAndCanonical(t *testing.T) {
	a, err := Expand([]Provenance{prov("owner-only", map[string]any{"resources": names("note", "item")}), prov("person-only", nil)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Expand([]Provenance{prov("owner-only", map[string]any{"resources": []string{"item", "note"}}), prov("person-only", nil)})
	if !bytes.Equal(a, b) {
		t.Fatalf("the order of a set changed the bytes:\n%s\n%s", a, b)
	}
	flip, _ := Expand([]Provenance{prov("person-only", nil), prov("owner-only", map[string]any{"resources": names("item", "note")})})
	if !bytes.Equal(a, flip) {
		t.Fatalf("the order of the list changed the bytes:\n%s\n%s", a, flip)
	}
	d0, err := ParseDocument(a)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Expand(d0.Templates); err != nil || !bytes.Equal(a, again) {
		t.Fatalf("Expand of the provenance a document keeps is not the document: %v\n%s\n%s", err, a, again)
	}
	two, _ := Expand([]Provenance{prov("settings-approval", map[string]any{"resource": "b"}), prov("settings-approval", map[string]any{"resource": "a"}), prov("person-only", nil)})
	two2, _ := Expand([]Provenance{prov("person-only", nil), prov("settings-approval", map[string]any{"resource": "a"}), prov("settings-approval", map[string]any{"resource": "b"})})
	if two == nil || !bytes.Equal(two, two2) {
		t.Fatalf("two provenances of one template: the order changed the bytes:\n%s\n%s", two, two2)
	}
	d, err := ParseDocument(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Tables) != 2 || d.Tables[0].Key != "owner-only-item" || d.Tables[1].Key != "owner-only-note" || d.Tables[1].Resource != "note" {
		t.Fatalf("one table per resource, the key and the resource in it: %+v", d.Tables)
	}
	if len(d.Templates) != 2 || fmt.Sprint(d.Templates[0].Parameters["resources"]) != "[item note]" {
		t.Fatalf("the provenance is kept, sorted: %+v", d.Templates)
	}
	tm, _ := Expand([]Provenance{prov("team", map[string]any{"resource": "project", "members": "project_member.project"})})
	if tm != nil {
		t.Fatalf("no meta rows: no document")
	}
	tm, err = Expand([]Provenance{prov("team", map[string]any{"resource": "project", "members": "project_member.project"}), prov("person-only", nil)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tm), `"actions":["get","list"]`) || !strings.Contains(string(tm), `"person_field":"person"`) {
		t.Fatalf("the defaults are filled in: %s", tm)
	}
}

func TestTemplateProvenanceIsRefusedWhenSaved(t *testing.T) {
	_, base := expandDoc(t, prov("person-only", nil))
	meta := prov("person-only", nil)
	big := make([]any, 33)
	for i := range big {
		big[i] = fmt.Sprintf("r%02d", i)
	}
	cases := []struct {
		what, pointer, code string
		ps                  []map[string]any
	}{
		{"an unknown template", "/templates/0", FaultUnknownName, []map[string]any{{"name": "z0/nope", "version": 1}}},
		{"an unknown version", "/templates/0", FaultUnknownName, []map[string]any{{"name": "z0/closed", "version": 2, "parameters": map[string]any{"resources": names("a")}}}},
		{"an unknown parameter", "/templates/0/parameters/bogus", FaultUnknown, []map[string]any{{"name": "z0/closed", "version": 1, "parameters": map[string]any{"resources": names("a"), "bogus": 1}}}},
		{"a missing parameter", "/templates/0/parameters/resources", FaultRequired, []map[string]any{{"name": "z0/closed", "version": 1}}},
		{"a parameter of the wrong type", "/templates/0/parameters/resources", FaultBadValue, []map[string]any{{"name": "z0/closed", "version": 1, "parameters": map[string]any{"resources": "item"}}}},
		{"a name that is not one", "/templates/0/parameters/resources", FaultBadValue, []map[string]any{{"name": "z0/closed", "version": 1, "parameters": map[string]any{"resources": names("It em")}}}},
		{"a set twice", "/templates/0/parameters/resources", FaultBadValue, []map[string]any{{"name": "z0/closed", "version": 1, "parameters": map[string]any{"resources": names("a", "a")}}}},
		{"too many resources", "/templates/0/parameters/resources", FaultBadValue, []map[string]any{{"name": "z0/closed", "version": 1, "parameters": map[string]any{"resources": big}}}},
		{"two templates of meta rows", "/templates/1", FaultBadValue, []map[string]any{{"name": meta.Name, "version": 1}, {"name": "z0/four-eyes", "version": 1}}},
	}
	for _, c := range cases {
		doc := edit2(t, base, c.ps)
		var e *Error
		if _, err := ParseDocument(doc); !errors.As(err, &e) || !slices.ContainsFunc(e.Faults, func(f Fault) bool { return f.Pointer == c.pointer && f.Code == c.code }) {
			t.Errorf("%s: want %s at %s, got %v", c.what, c.code, c.pointer, err)
		}
	}
}

// edit2 puts these provenances in the document, unparsed.
func edit2(t *testing.T, b []byte, ps []map[string]any) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["templates"] = ps
	out, _ := json.Marshal(m)
	return out
}

// tplCatalogue is a catalogue the templates are checked against: hand built, with the resources of each template's own words.
func tplCatalogue(extra ...string) Catalogue {
	std := []string{"read", "get", "list", "create", "update", "patch", "delete", "restore"}
	f := func(name, kind string, sys bool) Field { return Field{Name: name, Kind: kind, System: sys} }
	res := func(name string, actions []string, fields ...Field) Resource {
		r := Resource{Name: name, Actions: slices.Concat(std, actions), Fields: map[string]Field{"created_by": f("created_by", "string", true), "id": f("id", "ref", true)}}
		for _, fl := range fields {
			r.Fields[fl.Name] = fl
		}
		return r
	}
	cat := Catalogue{
		"item":           res("item", nil),
		"note":           res("note", nil),
		"project":        res("project", nil),
		"project_member": res("project_member", nil, f("person", "string", false), f("project", "ref", false)),
		"setting":        res("setting", []string{"confirm", "reject"}),
		"api_key":        res("api_key", nil, f("actor", "string", false)),
		"flow":           res("flow", []string{"publish", "activate"}, f("high_impact", "bool", false)),
	}
	for _, n := range extra {
		cat[n] = res(n, nil)
	}
	return cat
}

var one = map[string]any{"resources": names("item")}

func TestTemplatesEachExpandToAValidDocument(t *testing.T) {
	member := map[string]any{"resource": "project", "members": "project_member.project"}
	for name, ps := range map[string][]Provenance{
		"closed":            {prov("closed", one)},
		"owner-only":        {prov("owner-only", one)},
		"public-read":       {prov("public-read", one)},
		"team":              {prov("team", member)},
		"settings-approval": {prov("settings-approval", nil)},
		"keys":              {prov("keys", nil)},
		"flow-approval":     {prov("flow-approval", nil)},
	} {
		for _, m := range []string{"person-only", "four-eyes", "policy-admin"} {
			d, _ := expandDoc(t, append(ps, prov(m, nil))...)
			if err := d.Validate(tplCatalogue()); err != nil {
				t.Errorf("%s with %s: %v", name, m, err)
			}
			if drift := TemplateDrift(d); len(drift) > 0 {
				t.Errorf("%s with %s: a fresh expansion drifts: %v", name, m, drift)
			}
		}
	}
}

func TestTemplateMetaRowsPassTheLockOut(t *testing.T) {
	persons := func(n int) []lifecycle.Principal {
		var out []lifecycle.Principal
		for i := range n {
			out = append(out, lifecycle.Principal{Actor: fmt.Sprintf("p%d", i), Kind: z0.KindPerson})
		}
		return out
	}
	agent := lifecycle.Principal{Actor: "bot", Kind: z0.KindAgent}
	lock := func(name string, present ...lifecycle.Principal) error {
		d, _ := expandDoc(t, prov(name, nil))
		return lifecycle.LockOut(toMeta(d.Meta), "policy", present)
	}
	for _, c := range []struct {
		name    string
		present []lifecycle.Principal
		ok      bool
	}{
		{"person-only", persons(1), true},
		{"person-only", []lifecycle.Principal{agent}, false}, // an agent never approves
		{"four-eyes", persons(3), true},                      // two confirm and a third is the writer
		{"four-eyes", persons(2), false},
		{"policy-admin", persons(1), true},
		{"policy-admin", []lifecycle.Principal{agent}, false}, // an agent drafts and activates, a person approves
		{"policy-admin", append(persons(1), agent), true},
	} {
		if err := lock(c.name, c.present...); (err == nil) != c.ok {
			t.Errorf("%s with %d present: %v", c.name, len(c.present), err)
		}
	}
	d, _ := expandDoc(t, prov("policy-admin", nil))
	m := toMeta(d.Meta)
	agentOnly := lifecycle.Principal{Actor: "bot", Kind: z0.KindAgent}
	if lifecycle.Judge(m, lifecycle.ClassOrdinary, "policy.activate", "policy", agentOnly, nil) != nil {
		t.Error("policy-admin: an agent may activate")
	}
	if lifecycle.Judge(m, lifecycle.ClassOrdinary, "policy.approve", "policy", agentOnly, nil) == nil {
		t.Error("policy-admin: an agent may not approve")
	}
}

func TestTemplatesAtTheirLargestFitTheLimits(t *testing.T) {
	var rs []string
	cat := tplCatalogue()
	for i := 1; i <= maxTemplateResources; i++ {
		n := fmt.Sprintf("r%02d", i)
		rs = append(rs, n)
		cat[n] = cat["item"]
	}
	var acts []string
	omni := cat["project"]
	omni.Name = "omni"
	omni.Actions = slices.Concat(omni.Actions, []string{"confirm", "reject", "publish", "activate"})
	omni.Fields = maps.Clone(cat["flow"].Fields)
	maps.Copy(omni.Fields, cat["api_key"].Fields)
	for i := 1; i <= maxTemplateActions; i++ {
		a := fmt.Sprintf("a%02d", i)
		acts = append(acts, a)
		omni.Actions = append(omni.Actions, a)
	}
	cat["omni"] = omni
	all := map[string]any{"resources": names(rs...)}
	d, b := expandDoc(t, prov("closed", all), prov("owner-only", all), prov("public-read", all), prov("person-only", nil))
	if len(b) >= MaxDocument || len(d.Tables) != 3*maxTemplateResources {
		t.Fatalf("%d bytes of %d, %d tables", len(b), MaxDocument, len(d.Tables))
	}
	if err := d.Validate(cat); err != nil {
		t.Fatal(err)
	}
	on := map[string]any{"resource": "omni"}
	team := map[string]any{"resource": "omni", "members": "project_member.project", "actions": names(acts...)}
	cat["project_member"] = tplCatalogue()["project_member"]
	d, b = expandDoc(t, prov("closed", map[string]any{"resources": names("omni")}), prov("owner-only", map[string]any{"resources": names("omni")}),
		prov("public-read", map[string]any{"resources": names("omni")}), prov("team", team), prov("settings-approval", on), prov("keys", on), prov("flow-approval", on), prov("person-only", nil))
	if len(b) >= MaxDocument {
		t.Fatalf("%d bytes", len(b))
	}
	if err := d.Validate(cat); err != nil {
		t.Fatal(err)
	}
	if n, e, dp := scopeSize(d.Tables); n > MaxConditions || e > MaxExistsPerResource || dp > MaxDepth {
		t.Fatalf("one resource of every template compiles to %d conditions, %d exists, depth %d", n, e, dp)
	}
}

func TestTemplateDriftSaysWhereTheTablesWentFromTheTemplate(t *testing.T) {
	ps := []Provenance{prov("owner-only", map[string]any{"resources": names("item", "note")}), prov("person-only", nil)}
	d, b := expandDoc(t, ps...)
	if got := TemplateDrift(d); len(got) != 0 {
		t.Fatalf("an expansion drifts: %v", got)
	}
	if got := TemplateDrift(Document{Tables: d.Tables}); got != nil {
		t.Fatalf("no provenance, no drift: %v", got)
	}
	table := func(m map[string]any, i int) map[string]any { return m["tables"].([]any)[i].(map[string]any) }
	row := func(m map[string]any) map[string]any { return table(m, 0)["rows"].([]any)[0].(map[string]any) }
	for _, c := range []struct {
		what string
		fn   func(m map[string]any)
		want []string
	}{
		{"a title", func(m map[string]any) { row(m)["title"] = "Mine"; table(m, 0)["title"] = "T" }, nil},
		{"a table of its own", func(m map[string]any) {
			m["tables"] = append(m["tables"].([]any), map[string]any{"key": "mine", "title": "t", "resource": "item", "columns": []any{}, "rows": []any{}})
		}, nil},
		{"an edited row", func(m map[string]any) { row(m)["when"] = map[string]any{"creator": map[string]any{"eq": "ann"}} }, []string{"/tables/owner-only-item/rows/own: edited"}},
		{"a removed row", func(m map[string]any) { table(m, 0)["rows"] = []any{} }, []string{"/tables/owner-only-item/rows/own: removed"}},
		{"an added row", func(m map[string]any) {
			table(m, 1)["rows"] = append(table(m, 1)["rows"].([]any), map[string]any{"key": "extra", "title": "x", "effect": "allow", "when": map[string]any{}})
		}, []string{"/tables/owner-only-note/rows/extra: added"}},
		{"a removed table", func(m map[string]any) { m["tables"] = m["tables"].([]any)[:1] }, []string{"/tables/owner-only-note: removed"}},
		{"an edited column", func(m map[string]any) { table(m, 1)["columns"].([]any)[0].(map[string]any)["field"] = "updated_by" }, []string{"/tables/owner-only-note: edited"}},
		{"the meta rows", func(m map[string]any) {
			m["meta"].(map[string]any)["classes"].(map[string]any)["widens"].(map[string]any)["need"] = 5
		}, []string{"/meta: edited"}},
	} {
		got := TemplateDrift(edit(t, b, c.fn))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.what, got, c.want)
		}
	}
	_, tb := expandDoc(t, prov("closed", map[string]any{"resources": names("item")}), prov("person-only", nil))
	own := edit(t, tb, func(m map[string]any) { m["templates"] = m["templates"].([]any)[:1] }) // no meta template: the meta rows are the document's
	own.Meta.Classes["widens"] = ClassRule{Need: 9, Moves: []string{"policy.approve"}}
	if got := TemplateDrift(own); len(got) != 0 {
		t.Fatalf("without a meta template the meta rows are no drift: %v", got)
	}
}

// ownedByGo is the Rule of the Owned type z0 init writes, with devNoLogin false.
func ownedByGo(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
	if req.Actor == "" {
		return z0.Deny(), nil
	}
	return z0.Allow(z0.Eq("created_by", req.Actor)), nil
}

// ownerTranscript runs every caller over every operation against the rule and writes down each status and each visible set.
func ownerTranscript(t *testing.T, store string, rule z0.Rule) []string {
	t.Helper()
	w := newWorld(t, store)
	w.seed([]string{"ann", "bob"}, []string{`{"label":"a"}`, `{"label":"b"}`})
	fixture.Set(rule)
	var out []string
	vers := map[string]string{}
	for _, rec := range w.recs {
		vers[rec["id"].(string)] = rec["version"].(json.Number).String()
	}
	toks := []string{"ann", "bob", "bot", "svc", ""}
	for _, tok := range toks {
		out = append(out, fmt.Sprintf("%q list %v", tok, w.visible(tok)))
		code, _ := w.call(tok, "POST", "/items", `{"label":"n"}`)
		out = append(out, fmt.Sprintf("%q create %d", tok, code))
		for _, rec := range w.recs {
			id := rec["id"].(string)
			code, _ := w.call(tok, "GET", "/items/"+id, "")
			out = append(out, fmt.Sprintf("%q get %s %d", tok, rec["label"], code))
			code, body := w.call(tok, "PATCH", "/items/"+id, `{"label":"p"}`, "If-Match", `"`+vers[id]+`"`, "Content-Type", "application/merge-patch+json")
			out = append(out, fmt.Sprintf("%q patch %s %d", tok, rec["label"], code))
			if code == 200 {
				var r struct{ Version json.Number }
				_ = json.Unmarshal(body, &r)
				vers[id] = r.Version.String()
			}
		}
	}
	for _, tok := range toks {
		for _, rec := range w.recs {
			id := rec["id"].(string)
			code, _ := w.call(tok, "DELETE", "/items/"+id, "", "If-Match", `"`+vers[id]+`"`)
			out = append(out, fmt.Sprintf("%q delete %s %d", tok, rec["label"], code))
		}
	}
	return out
}

func TestTemplateOwnerOnlyAnswersAsTheGoOwned(t *testing.T) {
	d, _ := expandDoc(t, prov("owner-only", one), prov("person-only", nil))
	for _, store := range []string{"memory", "postgres"} {
		t.Run(store, func(t *testing.T) {
			want := ownerTranscript(t, store, ownedByGo)
			got := ownerTranscript(t, store, Compile(d, itemCatalogue(t), "").Rules["item"])
			if !slices.Equal(got, want) {
				t.Fatalf("the template answers differently from the Go rule:\nGo:\n%s\ntemplate:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
			}
			if !slices.ContainsFunc(want, func(s string) bool { return strings.HasSuffix(s, "patch a 200") }) {
				t.Fatalf("the matrix never allowed a patch: it proves nothing\n%s", strings.Join(want, "\n"))
			}
		})
	}
}

func TestTemplateExpandAlwaysMakesADocumentThatParses(t *testing.T) {
	sets := map[string][]map[string]any{
		"closed":            {{"resources": names("item")}, {"resources": names("a", "b", "c")}},
		"owner-only":        {{"resources": names("item")}, {"resources": names("z", "a")}},
		"public-read":       {{"resources": names("item", "note")}},
		"team":              {{"resource": "project", "members": "project_member.project"}, {"resource": "x", "members": "y.z", "person_field": "who", "actions": names("list", "get", "patch")}},
		"settings-approval": {nil, {"resource": "cfg"}},
		"keys":              {nil, {"resource": "k"}},
		"flow-approval":     {nil, {"resource": "wf"}},
	}
	for name, ps := range sets {
		for _, p := range ps {
			for _, m := range []string{"person-only", "four-eyes", "policy-admin"} {
				b, err := Expand([]Provenance{prov(name, p), prov(m, nil)})
				if err == nil {
					_, err = ParseDocument(b)
				}
				if err != nil {
					t.Errorf("%s %v with %s: %v", name, p, m, err)
				}
			}
		}
	}
	// two provenances that make one key are refused by Expand, as they are when saved
	if b, err := Expand([]Provenance{prov("owner-only", one), prov("owner-only", one), prov("person-only", nil)}); err == nil {
		t.Fatalf("a document with a key twice: %s", b)
	}
	// the same template for another resource is fine
	if _, err := Expand([]Provenance{prov("settings-approval", nil), prov("settings-approval", map[string]any{"resource": "cfg"}), prov("person-only", nil)}); err != nil {
		t.Fatal(err)
	}
}

// TestTemplateJudgeAPersonThroughAnAgentAsAPerson pins a known gap: no row can see Via yet, so a token of kind person that acts through an agent is
// judged as a person. When the source $actor.via exists the rows gain a cell, and this test must change.
func TestTemplateJudgeAPersonThroughAnAgentAsAPerson(t *testing.T) {
	flow, _ := expandDoc(t, prov("flow-approval", nil), prov("person-only", nil))
	set, _ := expandDoc(t, prov("settings-approval", nil), prov("person-only", nil))
	cat := tplCatalogue()
	eval := func(d Document, res, move string, kind z0.Kind, via string, rec map[string]any) bool {
		a, err := d.Eval(cat, nil, z0.Request{Resource: res, Op: z0.OpPatch, Move: move, Actor: "ann", Kind: kind, Via: via, At: time.Now()}, rec)
		if err != nil || a.Closed != "" {
			t.Fatalf("%v %q", err, a.Closed)
		}
		return a.Allow
	}
	high := map[string]any{"high_impact": true}
	for _, c := range []struct {
		what string
		got  bool
		want bool
	}{
		{"a person activates a high-impact flow", eval(flow, "flow", "activate", z0.KindPerson, "", high), true},
		{"an agent does not", eval(flow, "flow", "activate", z0.KindAgent, "", high), false},
		{"a person through an agent does (the gap)", eval(flow, "flow", "activate", z0.KindPerson, "bot", high), true},
		{"a person confirms a setting", eval(set, "setting", "confirm", z0.KindPerson, "", nil), true},
		{"an agent does not", eval(set, "setting", "confirm", z0.KindAgent, "", nil), false},
		{"a person through an agent does (the gap)", eval(set, "setting", "confirm", z0.KindPerson, "bot", nil), true},
	} {
		if c.got != c.want {
			t.Errorf("%s: allowed %v, pinned %v", c.what, c.got, c.want)
		}
	}
}

func TestTemplatePublicReadAndOwnerOnlyCombine(t *testing.T) {
	d, _ := expandDoc(t, prov("public-read", one), prov("owner-only", one), prov("person-only", nil))
	w := newWorld(t, "memory")
	w.seed([]string{"ann", "bob"}, []string{`{"label":"a"}`, `{"label":"b"}`})
	fixture.Set(Compile(d, w.cat, "").Rules["item"])
	for _, tok := range []string{"", "ann", "bob", "bot", "svc"} {
		same(t, "list as "+tok, w.visible(tok), "a", "b")
	}
	a := w.recs[slices.IndexFunc(w.recs, func(r map[string]any) bool { return r["label"] == "a" })]
	patch := func(tok string, r map[string]any) int {
		code, _ := w.call(tok, "PATCH", "/items/"+r["id"].(string), `{"label":"p"}`, "If-Match", `"`+r["version"].(json.Number).String()+`"`, "Content-Type", "application/merge-patch+json")
		return code
	}
	if code := patch("bob", a); code/100 == 2 {
		t.Fatalf("bob changed the record of ann: %d", code)
	}
	if code := patch("", a); code/100 == 2 {
		t.Fatalf("a visitor changed a record: %d", code)
	}
	if code := patch("ann", a); code != 200 {
		t.Fatalf("ann changes her own: %d", code)
	}
}
