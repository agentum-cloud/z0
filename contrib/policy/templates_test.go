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
	"flag"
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
	if slices.Contains([]string{"person-only", "four-eyes", "policy-admin"}, name) && params["admins"] == nil && params["anyone"] == nil {
		params = map[string]any{"anyone": true} // most tests do not look at who: no admins named, every person
	}
	return Provenance{Name: "z0/" + name, Version: shipped()["z0/"+name].Version, Parameters: params}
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

// A widening the check finds is activated only by naming its code, judged by the meta rows through policy.acknowledge: a shipped template of
// meta rows that did not list the move would make every widening impossible to activate.
func TestTemplateMetaRowsListTheAcknowledgeMoveInEveryClassAndKeepItToPersons(t *testing.T) {
	for _, name := range []string{"person-only", "four-eyes", "policy-admin"} {
		b, err := templateFS.ReadFile("templates/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var tp struct {
			Meta struct {
				Classes map[string]struct {
					Moves []string `json:"moves"`
				} `json:"classes"`
				PersonOnly []string `json:"person_only"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(b, &tp); err != nil {
			t.Fatal(err)
		}
		if len(tp.Meta.Classes) != 4 {
			t.Fatalf("%s: %d classes", name, len(tp.Meta.Classes))
		}
		for class, c := range tp.Meta.Classes {
			if !slices.Contains(c.Moves, "policy.acknowledge") {
				t.Errorf("%s: the class %s does not list policy.acknowledge", name, class)
			}
		}
		if !slices.Contains(tp.Meta.PersonOnly, "policy.acknowledge") {
			t.Errorf("%s: an agent, or a person through one, may acknowledge a finding", name)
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
	tm, _ := Expand([]Provenance{prov("team", map[string]any{"resource": "project", "members": "project_member"})})
	if tm != nil {
		t.Fatalf("no meta rows: no document")
	}
	tm, err = Expand([]Provenance{prov("team", map[string]any{"resource": "project", "members": "project_member"}), prov("person-only", nil)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tm), `"actions":["create","get","list","patch","update"]`) || !strings.Contains(string(tm), `"person_field":"person"`) {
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
		{"two templates of meta rows", "/templates/1", FaultBadValue, []map[string]any{{"name": meta.Name, "version": 2}, {"name": "z0/four-eyes", "version": 2}}},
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
		if name == "setting" {
			r.Scopes = []string{"settings:read", "settings:reveal", "settings:update"} // the module's scope, handed to the catalogue by WithScopes
		}
		if name == "api_key" {
			r.Scopes = []string{"identity:keys"}
		}
		return r
	}
	cat := Catalogue{
		"item":            res("item", nil),
		"note":            res("note", nil),
		"project":         res("project", nil, f("team_id", "string", false)),
		"project_member":  res("project_member", nil, f("person", "string", false), f("team_id", "string", false), f("active", "bool", false), f("role", "string", false)),
		"setting":         res("setting", []string{"confirm", "reject"}, f("redacted", "bool", false)),
		"api_key":         res("api_key", nil, f("name", "string", false), f("actor", "string", false), f("kind", "string", false)),
		"flow_version":    res("flow_version", []string{"publish", "activate", "retire", "discard", "renew", "adopt"}, f("high_impact", "bool", false)),
		"flow":            res("flow", nil),
		"flow_connection": res("flow_connection", nil),
		"flow_run":        res("flow_run", nil),
		"flow_step":       res("flow_step", nil),
		"flow_task":       res("flow_task", []string{"resolve"}),
		"flow_trigger":    res("flow_trigger", nil),
	}
	for _, n := range extra {
		cat[n] = res(n, nil)
	}
	return cat
}

var one = map[string]any{"resources": names("item")}

func TestTemplatesEachExpandToAValidDocument(t *testing.T) {
	member := map[string]any{"resource": "project", "members": "project_member"}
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
			// an app that names the keys its settings declare (WithSettingKeys) refuses a high_impact key that none declares: a shipped template names none
			declared := tplCatalogue()
			s := declared["setting"]
			s.Keys = []string{"shop.api.page"}
			declared["setting"] = s
			if err := d.Validate(declared); err != nil {
				t.Errorf("%s with %s, against a catalogue with the declared setting keys: %v", name, m, err)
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
	omni.Actions = slices.Concat(omni.Actions, []string{"confirm", "reject", "publish", "activate", "retire", "discard", "renew", "adopt"})
	omni.Fields = maps.Clone(cat["flow_version"].Fields)
	maps.Copy(omni.Fields, cat["api_key"].Fields)
	maps.Copy(omni.Fields, cat["setting"].Fields)
	omni.Fields["team_id"] = Field{Name: "team_id", Kind: "string"}
	omni.Scopes = cat["setting"].Scopes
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
	team := map[string]any{"resource": "omni", "members": "project_member", "managers": true, "actions": names(acts...), "manager_actions": names(acts...)}
	cat["project_member"] = tplCatalogue()["project_member"]
	// The worst case is run twice, once with each of z0/settings-approval and z0/flow-approval: a resource governed by BOTH of them, at the
	// largest parameters, is refused at save (69 > 64; the documented behaviour is to fail closed, asserted after the loop). Every other pair
	// of the shipped templates (closed, owner-only, public-read, team, keys, person-only, and settings-approval with its own reveal table, or
	// flow-approval) can share a resource and is in the same omni. The approval rows carry deny rows that no allow row of another table may
	// beat, and those rows count against the 64.
	for _, approval := range []string{"settings-approval", "flow-approval"} {
		d, b = expandDoc(t, prov("closed", map[string]any{"resources": names("omni")}), prov("owner-only", map[string]any{"resources": names("omni")}),
			prov("public-read", map[string]any{"resources": names("omni")}), prov("team", team), prov(approval, on), prov("keys", on), prov("person-only", nil))
		if len(b) >= MaxDocument {
			t.Fatalf("%d bytes", len(b))
		}
		if err := d.Validate(cat); err != nil {
			t.Fatalf("%s: %v", approval, err)
		}
		omniTables := slices.DeleteFunc(slices.Clone(d.Tables), func(tb Table) bool { return tb.Resource != "omni" }) // the limit is per resource
		if n, e, dp := scopeSize(omniTables); n > MaxConditions || e > MaxExistsPerResource || dp > MaxDepth {
			t.Fatalf("one resource of every template with %s compiles to %d conditions, %d exists, depth %d", approval, n, e, dp)
		}
	}
	_, both := expandDoc(t, prov("closed", map[string]any{"resources": names("omni")}), prov("owner-only", map[string]any{"resources": names("omni")}),
		prov("public-read", map[string]any{"resources": names("omni")}), prov("team", team), prov("settings-approval", on), prov("flow-approval", on),
		prov("keys", on), prov("person-only", nil))
	refused(t, string(both), cat, FaultTooMany, "")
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
		"team":              {{"resource": "project", "members": "project_member"}, {"resource": "x", "members": "y", "person_field": "who", "actions": names("list", "get", "patch")}},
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

// TestTemplateJudgeAPersonThroughAnAgentAsNotAPerson: the decision rows of a template want a person who acts for themselves. A token of kind
// person that acts through an agent, an agent, a service and a request with no actor are each refused.
func TestTemplateJudgeAPersonThroughAnAgentAsNotAPerson(t *testing.T) {
	flow, _ := expandDoc(t, prov("flow-approval", nil), prov("person-only", nil))
	set, _ := expandDoc(t, prov("settings-approval", nil), prov("person-only", nil))
	cat := tplCatalogue()
	eval := func(d Document, res, move string, req z0.Request, rec map[string]any) bool {
		req.Resource, req.Op, req.Move, req.At = res, z0.OpPatch, move, time.Now()
		a, err := d.Eval(cat, nil, req, rec)
		if err != nil || a.Closed != "" {
			t.Fatalf("%v %q", err, a.Closed)
		}
		return a.Allow
	}
	high, plain := map[string]any{"high_impact": true}, map[string]any{"redacted": false}
	for _, w := range []struct {
		who  string
		req  z0.Request
		want bool
	}{
		{"a person who acts for themselves", z0.Request{Actor: "ann", Kind: z0.KindPerson}, true},
		{"a person through an agent", z0.Request{Actor: "ann", Kind: z0.KindPerson, Via: "bot"}, false},
		{"an agent", z0.Request{Actor: "bot", Kind: z0.KindAgent}, false},
		{"a service", z0.Request{Actor: "svc", Kind: z0.KindService}, false},
		{"no actor", z0.Request{Kind: z0.KindPerson}, false},
		{"the anonymous visitor", z0.Request{Anonymous: true}, false},
	} {
		if got := eval(set, "setting", "confirm", w.req, plain); got != w.want {
			t.Errorf("%s confirms a setting: %v, want %v", w.who, got, w.want)
		}
		if got := eval(set, "setting", "reject", w.req, plain); got != w.want {
			t.Errorf("%s rejects a setting: %v, want %v", w.who, got, w.want)
		}
		if got := eval(flow, "flow_version", "activate", w.req, high); got != w.want {
			t.Errorf("%s activates a high-impact flow: %v, want %v", w.who, got, w.want)
		}
	}
	// a flow that is not high impact is still activated by an agent, and by a person through one: only the high-impact flow wants a person
	if !eval(flow, "flow_version", "activate", z0.Request{Actor: "ann", Kind: z0.KindPerson, Via: "bot"}, map[string]any{"high_impact": false}) {
		t.Error("a person through an agent does not activate an ordinary flow")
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

// evalTpl asks a document whether req (with the credential and the record) is allowed, the way the engine does.
func evalTpl(t *testing.T, d Document, cat Catalogue, req z0.Request, cr Credential, rec map[string]any) bool {
	t.Helper()
	req.At = time.Now()
	a, err := d.EvalWith(cat, nil, req, cr, rec)
	if err != nil || a.Closed != "" {
		t.Fatalf("eval: %v %q", err, a.Closed)
	}
	return a.Allow
}

// The trial row is the one door for a request with no sign-in, and only with dev_no_login: it reads and changes every record, as a Go rule
// of the owner with a trial switch did (no user allowed, the system refused), and it admits neither a present actor that is not the creator
// nor the anonymous visitor.
func TestTemplateTheTrialRowAdmitsOnlyARequestWithNoSignIn(t *testing.T) {
	cat := tplCatalogue()
	rec := map[string]any{"created_by": "ann"}
	for _, on := range []bool{false, true} {
		d, _ := expandDoc(t, prov("owner-only", map[string]any{"resources": names("item"), "dev_no_login": on}), prov("person-only", nil))
		for _, op := range []z0.Op{z0.OpGet, z0.OpList, z0.OpCreate, z0.OpPatch, z0.OpDelete} {
			for name, c := range map[string]struct {
				req  z0.Request
				cr   Credential
				want bool
			}{
				"the creator":            {z0.Request{Actor: "ann", Kind: z0.KindPerson}, Credential{Held: true, Kind: "access"}, true},
				"another person":         {z0.Request{Actor: "bob", Kind: z0.KindPerson}, Credential{Held: true, Kind: "access"}, false},
				"no sign-in":             {z0.Request{}, Credential{}, on},
				"the visitor":            {z0.Request{Anonymous: true}, Credential{}, false},
				"the system, no actor":   {z0.Request{Kind: z0.KindSystem}, Credential{}, false},
				"a service, no actor":    {z0.Request{Kind: z0.KindService}, Credential{}, on}, // not the system: the door is for no sign-in, whatever the kind says
				"another agent in":       {z0.Request{Actor: "bot", Kind: z0.KindAgent}, Credential{Held: true, Kind: "key"}, false},
				"a person with no token": {z0.Request{Actor: "bob", Kind: z0.KindPerson}, Credential{}, false},
			} {
				c.req.Resource, c.req.Op = "item", op
				if got := evalTpl(t, d, cat, c.req, c.cr, rec); got != c.want {
					t.Errorf("dev_no_login %v, %s, %s: %v, want %v", on, op, name, got, c.want)
				}
			}
		}
	}
}

// The reveal row hides a redacted setting from every token without the reveal scope and from a request with no token, on every action; a
// setting that is not redacted, and a token with the scope, are not touched by it.
func TestTemplateTheRevealRowNeedsTheScope(t *testing.T) {
	d, _ := expandDoc(t, prov("settings-approval", nil), prov("person-only", nil))
	cat := tplCatalogue()
	person := z0.Request{Resource: "setting", Op: z0.OpPatch, Move: "confirm", Actor: "ann", Kind: z0.KindPerson}
	redacted, plain := map[string]any{"redacted": true}, map[string]any{"redacted": false}
	for name, c := range map[string]struct {
		cr   Credential
		rec  map[string]any
		want bool
	}{
		"the scope, redacted":       {Credential{Held: true, Kind: "access", Scopes: []string{"settings:reveal"}}, redacted, true},
		"another scope, redacted":   {Credential{Held: true, Kind: "access", Scopes: []string{"items:read"}}, redacted, false},
		"no scopes, redacted":       {Credential{Held: true, Kind: "access"}, redacted, false},
		"no token, redacted":        {Credential{}, redacted, false},
		"no scopes, not redacted":   {Credential{Held: true, Kind: "access"}, plain, true},
		"no token, not redacted":    {Credential{}, plain, true},
		"the scope, not redacted":   {Credential{Held: true, Kind: "access", Scopes: []string{"settings:reveal"}}, plain, true},
		"two scopes with the right": {Credential{Held: true, Kind: "key", Scopes: []string{"a", "settings:reveal"}}, redacted, true},
	} {
		if got := evalTpl(t, d, cat, person, c.cr, c.rec); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	// a catalogue that does not declare the scope refuses the document: the row cannot be satisfied
	bare := tplCatalogue()
	r := bare["setting"]
	r.Scopes = nil
	bare["setting"] = r
	if err := d.Validate(bare); err == nil {
		t.Error("a catalogue with no settings:reveal scope accepted the reveal row")
	}
}

// The keys rows: a person's ACCESS token mints; an agent mints only with agents true; a session, a key, a service, the system and a
// request with no token mint nothing; a key declared person is minted by no one.
func TestTemplateTheKeysRowsMint(t *testing.T) {
	cat := tplCatalogue()
	access, session, key := Credential{Held: true, Kind: "access"}, Credential{Held: true, Kind: "session"}, Credential{Held: true, Kind: "key"}
	for _, agents := range []bool{false, true} {
		d, _ := expandDoc(t, prov("keys", map[string]any{"agents": agents}), prov("person-only", nil))
		for name, c := range map[string]struct {
			kind     z0.Kind
			cr       Credential
			declared string
			want     bool
		}{
			"a person, access, agent key":      {z0.KindPerson, access, "agent", true},
			"a person, access, service key":    {z0.KindPerson, access, "service", true},
			"a person, access, person key":     {z0.KindPerson, access, "person", false},
			"a person, session":                {z0.KindPerson, session, "agent", false},
			"a person, key":                    {z0.KindPerson, key, "agent", false},
			"a person, oauth":                  {z0.KindPerson, Credential{Held: true, Kind: "oauth"}, "agent", false},
			"a person, delegation":             {z0.KindPerson, Credential{Held: true, Kind: "delegation"}, "agent", false},
			"an agent":                         {z0.KindAgent, key, "agent", agents},
			"an agent, a person key":           {z0.KindAgent, key, "person", false},
			"a service":                        {z0.KindService, key, "agent", false},
			"the system":                       {z0.KindSystem, Credential{}, "agent", false},
			"no sign-in":                       {"", Credential{}, "agent", false},
			"a person, access, no declaration": {z0.KindPerson, access, "", true},
		} {
			req := z0.Request{Resource: "api_key", Op: z0.OpCreate, Actor: "ann", Kind: c.kind}
			if c.kind == "" {
				req.Actor = ""
			}
			if got := evalTpl(t, d, cat, req, c.cr, map[string]any{"kind": c.declared, "actor": "ann"}); got != c.want {
				t.Errorf("agents %v, %s: %v, want %v", agents, name, got, c.want)
			}
		}
	}
}

// The keys rows for the owner: get and list their own; rename (the name only) and delete only with the scope identity:keys; never another
// owner's key, never a changed scope, audience or kind, never a restore, never a request with no token, a visitor or a missing owner.
func TestTemplateTheKeysRowsServeTheOwner(t *testing.T) {
	cat := tplCatalogue()
	d, _ := expandDoc(t, prov("keys", nil), prov("person-only", nil))
	held := func(scopes ...string) Credential { return Credential{Held: true, Kind: "access", Scopes: scopes} }
	old := map[string]any{"name": "a", "scopes": "notes:read", "kind": "agent", "actor": "ann"}
	with := func(k string, v any) map[string]any { n := maps.Clone(old); n[k] = v; return n }
	for name, c := range map[string]struct {
		op      z0.Op
		actor   string
		cr      Credential
		rec, nw map[string]any
		want    bool
	}{
		"get own":                  {z0.OpGet, "ann", held(), old, nil, true},
		"list own":                 {z0.OpList, "ann", held(), old, nil, true},
		"get another's":            {z0.OpGet, "bob", held(), old, nil, false},
		"rename own":               {z0.OpPatch, "ann", held("identity:keys"), old, with("name", "b"), true},
		"update own, name only":    {z0.OpUpdate, "ann", held("identity:keys"), old, with("name", "b"), true},
		"rename, other scope only": {z0.OpPatch, "ann", held("notes:read"), old, with("name", "b"), false},
		"rename, no scopes":        {z0.OpPatch, "ann", held(), old, with("name", "b"), false},
		"rename, no token":         {z0.OpPatch, "ann", Credential{}, old, with("name", "b"), false},
		"rename another's":         {z0.OpPatch, "bob", held("identity:keys"), old, with("name", "b"), false},
		"widen the scopes":         {z0.OpPatch, "ann", held("identity:keys"), old, with("scopes", "notes:read notes:write"), false},
		"change the declared kind": {z0.OpPatch, "ann", held("identity:keys"), old, with("kind", "service"), false},
		"change the owner":         {z0.OpPatch, "ann", held("identity:keys"), old, with("actor", "bob"), false},
		"delete own":               {z0.OpDelete, "ann", held("identity:keys"), old, nil, true},
		"delete own, no scope":     {z0.OpDelete, "ann", held("notes:read"), old, nil, false},
		"delete another's":         {z0.OpDelete, "bob", held("identity:keys"), old, nil, false},
		"restore own":              {z0.OpRestore, "ann", held("identity:keys"), old, nil, false},
		"no owner on the record":   {z0.OpDelete, "ann", held("identity:keys"), with("actor", nil), nil, false},
		"no sign-in, delete":       {z0.OpDelete, "", held("identity:keys"), old, nil, false},
	} {
		req := z0.Request{Resource: "api_key", Op: c.op, Actor: c.actor, Kind: z0.KindPerson, Old: c.rec, New: c.nw}
		if c.actor == "" {
			req.Kind = ""
		}
		if got := evalTpl(t, d, cat, req, c.cr, c.rec); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// The kind review (unknown is a kind of its own: the visitor and the request with no sign-in alike): on the three templates that test the
// kind, no allow row names unknown, so neither the visitor nor a request with no sign-in does anything, whatever the action, the record or
// the token. The answers for a known kind are the ones the rows always gave.
func TestTemplateNoRowAdmitsAnUnknownKind(t *testing.T) {
	cat := tplCatalogue()
	flow, _ := expandDoc(t, prov("flow-approval", nil), prov("person-only", nil))
	set, _ := expandDoc(t, prov("settings-approval", nil), prov("person-only", nil))
	keys, _ := expandDoc(t, prov("keys", map[string]any{"agents": true}), prov("person-only", nil))
	records := []map[string]any{{"high_impact": true, "redacted": false, "kind": "agent", "actor": "ann"}, {"high_impact": false, "redacted": true, "kind": "person", "actor": ""}}
	for name, c := range map[string]struct {
		d   Document
		res string
	}{"flow-approval": {flow, "flow_version"}, "settings-approval": {set, "setting"}, "keys": {keys, "api_key"}} {
		for _, op := range []z0.Op{z0.OpGet, z0.OpList, z0.OpCreate, z0.OpPatch, z0.OpDelete} {
			for _, move := range []string{"", "publish", "activate", "confirm", "reject"} {
				for who, req := range map[string]z0.Request{"the visitor": {Anonymous: true}, "no sign-in": {}} {
					req.Resource, req.Op, req.Move = c.res, op, move
					for _, rec := range records {
						for _, cr := range []Credential{{}, {Held: true, Kind: "access", Scopes: []string{"settings:reveal"}}} {
							if evalTpl(t, c.d, cat, req, cr, rec) {
								t.Errorf("%s admits %s: %s %q", name, who, op, move)
							}
						}
					}
				}
			}
		}
	}
	// a known kind: the pinned answers
	confirm := z0.Request{Resource: "setting", Op: z0.OpPatch, Move: "confirm", Actor: "ann", Kind: z0.KindPerson}
	if !evalTpl(t, set, cat, confirm, Credential{Held: true, Kind: "access"}, map[string]any{"redacted": false}) {
		t.Error("a person does not confirm a setting")
	}
	confirm.Actor, confirm.Kind = "bot", z0.KindAgent
	if evalTpl(t, set, cat, confirm, Credential{Held: true, Kind: "key"}, map[string]any{"redacted": false}) {
		t.Error("an agent confirms a setting")
	}
}

// The meta templates name who may change the policy: no admins and no anyone is refused, both are refused, the admins are kept in a stable
// order, and anyone drops the list (every person).
func TestTemplateMetaNeedsAdminsOrAnyone(t *testing.T) {
	for _, m := range []string{"person-only", "four-eyes", "policy-admin"} {
		meta := func(params map[string]any) ([]byte, error) {
			return Expand([]Provenance{{Name: "z0/owner-only", Version: 1, Parameters: one}, {Name: "z0/" + m, Version: 2, Parameters: params}})
		}
		for name, params := range map[string]map[string]any{
			"nothing":      nil,
			"empty admins": {"admins": []any{}},
			"anyone false": {"anyone": false},
			"both":         {"admins": names("ann"), "anyone": true},
			"a bad id":     {"admins": names("ann smith")},
		} {
			if b, err := meta(params); err == nil {
				t.Errorf("%s with %s: accepted: %s", m, name, b)
			}
		}
		b, err := meta(map[string]any{"admins": names("bob", "ann")})
		if err != nil {
			t.Fatal(err)
		}
		d, err := ParseDocument(b)
		if err != nil || !slices.Equal(d.Meta.Who, []string{"ann", "bob"}) {
			t.Errorf("%s: who %v, %v", m, d.Meta.Who, err)
		}
		if drift := TemplateDrift(d); len(drift) > 0 {
			t.Errorf("%s: drift %v", m, drift)
		}
		b, err = meta(map[string]any{"anyone": true})
		if err != nil {
			t.Fatal(err)
		}
		if d, err = ParseDocument(b); err != nil || d.Meta.Who != nil {
			t.Errorf("%s: anyone left who = %v, %v", m, d.Meta.Who, err)
		}
	}
}

// kindGolden is the answer of every shipped row that tests the kind: for each template, a few of its requests, each over a person's access
// token, a key and no token, against two records (high impact and not redacted, redacted and not high impact), one letter a case (X admitted,
// - refused). The kinds are unknown, person, agent, service, system, and the anonymous visitor (no actor). It pins the kind review: a row that
// gives a different answer for any kind is a change to decide, not an accident. Print the table again with -print-golden.
var kindGolden = map[string]string{
	"flow-approval/":            "------ ------ ------ ------",
	"flow-approval/agent":       "-X-X-X XXXXXX XXXXXX XXXXXX",
	"flow-approval/person":      "XXXXXX XXXXXX XXXXXX XXXXXX",
	"flow-approval/service":     "------ ------ ------ ------",
	"flow-approval/system":      "------ ------ ------ ------",
	"flow-approval/visitor":     "------ ------ ------ ------",
	"keys/":                     "------ X-X-X- X-X-X- ------",
	"keys/agent":                "X-X-X- X-X-X- X-X-X- ------",
	"keys/person":               "--X--- X-X-X- X-X-X- ------",
	"keys/service":              "------ X-X-X- X-X-X- ------",
	"keys/system":               "------ X-X-X- X-X-X- ------",
	"keys/visitor":              "------ ------ ------ ------",
	"settings-approval/":        "------ ------ ------ ------",
	"settings-approval/agent":   "------ ------ ------ ------",
	"settings-approval/person":  "X-XXX- X-XXX- ------ ------",
	"settings-approval/service": "------ ------ ------ ------",
	"settings-approval/system":  "------ ------ ------ ------",
	"settings-approval/visitor": "------ ------ ------ ------",
}

var printGolden = flag.Bool("print-golden", false, "print the kind golden table")

func TestTemplateKindGolden(t *testing.T) {
	cat := tplCatalogue()
	flow, _ := expandDoc(t, prov("flow-approval", nil), prov("person-only", nil))
	set, _ := expandDoc(t, prov("settings-approval", nil), prov("person-only", nil))
	keys, _ := expandDoc(t, prov("keys", map[string]any{"agents": true}), prov("person-only", nil))
	records := []map[string]any{{"high_impact": true, "redacted": false, "kind": "agent", "actor": "ann"}, {"high_impact": false, "redacted": true, "kind": "person", "actor": ""}}
	creds := []Credential{{}, {Held: true, Kind: "access", Scopes: []string{"settings:reveal"}}, {Held: true, Kind: "key"}}
	type rq struct {
		op   z0.Op
		move string
	}
	got := map[string]string{}
	for name, c := range map[string]struct {
		d    Document
		res  string
		reqs []rq
	}{
		"flow-approval":     {flow, "flow_version", []rq{{z0.OpPatch, "activate"}, {z0.OpPatch, "publish"}, {z0.OpGet, ""}, {z0.OpCreate, ""}}},
		"settings-approval": {set, "setting", []rq{{z0.OpPatch, "confirm"}, {z0.OpPatch, "reject"}, {z0.OpGet, ""}, {z0.OpList, ""}}},
		"keys":              {keys, "api_key", []rq{{z0.OpCreate, ""}, {z0.OpGet, ""}, {z0.OpList, ""}, {z0.OpDelete, ""}}},
	} {
		for _, kind := range []z0.Kind{z0.KindUnknown, z0.KindPerson, z0.KindAgent, z0.KindService, z0.KindSystem, "visitor"} {
			var cells []string
			for _, r := range c.reqs {
				req := z0.Request{Resource: c.res, Op: r.op, Move: r.move, Actor: "ann", Kind: kind}
				if kind == "visitor" {
					req.Actor, req.Kind, req.Anonymous = "", z0.KindUnknown, true
				}
				cell := ""
				for _, cr := range creds {
					for _, rec := range records {
						if evalTpl(t, c.d, cat, req, cr, rec) {
							cell += "X"
						} else {
							cell += "-"
						}
					}
				}
				cells = append(cells, cell)
			}
			got[name+"/"+string(kind)] = strings.Join(cells, " ")
		}
	}
	if *printGolden {
		for _, k := range slices.Sorted(maps.Keys(got)) {
			fmt.Printf("\t%q: %q,\n", k, got[k])
		}
	}
	for k, want := range kindGolden {
		if got[k] != want {
			t.Errorf("%s: admits %q, want %q", k, got[k], want)
		}
	}
	if len(kindGolden) != len(got) {
		t.Errorf("the golden has %d rows, %d answers", len(kindGolden), len(got))
	}
}
