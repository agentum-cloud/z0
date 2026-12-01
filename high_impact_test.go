// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Deed declares its delete high impact: a posted entry is not something an agent deletes without asking. Its move is plain.
type Deed struct{ Schema }

func (Deed) Fields() []Field {
	return []Field{Enum("state").Values("draft", "filed").Default("draft"), String("note").Optional()}
}
func (Deed) Moves() []Move    { return []Move{MoveTo("file", "state", "filed").From("draft")} }
func (Deed) HighImpact() []Op { return []Op{OpDelete} }

func (Deed) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

// Jotting declares nothing high impact.
type Jotting struct{ Schema }

func (Jotting) Fields() []Field { return []Field{String("note").Optional()} }

func (Jotting) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

type patchHigh struct{ Schema }

func (patchHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (patchHigh) HighImpact() []Op { return []Op{OpDelete, OpPatch} }

type noneHigh struct{ Schema }

func (noneHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (noneHigh) HighImpact() []Op { return nil }

type payHigh struct{ Schema }

func (payHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (payHigh) HighImpact() []Op { return []Op{"pay"} }

type restoreHigh struct{ Schema }

func (restoreHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (restoreHigh) HighImpact() []Op { return []Op{OpRestore} }

type boolHigh struct{ Schema }

func (boolHigh) Fields() []Field  { return []Field{String("note").Optional()} }
func (boolHigh) HighImpact() bool { return true }

// highControls reads the _controls of a hypermedia document as members, so a missing member and a false one differ.
func highControls(t *testing.T, doc string) map[string]map[string]any {
	t.Helper()
	var d struct {
		Controls map[string]map[string]any `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatalf("%v: %s", err, doc)
	}
	return d.Controls
}

// markedControls lists the controls that carry high_impact, and fails on a member that is not true.
func markedControls(t *testing.T, doc string) (marked []string) {
	t.Helper()
	for name, c := range highControls(t, doc) {
		if v, ok := c["high_impact"]; ok {
			if v != true {
				t.Errorf("control %s: high_impact is %v, it is written only when true", name, v)
			}
			marked = append(marked, name)
		}
	}
	return marked
}

func highID(t *testing.T, body string) string {
	t.Helper()
	var o struct{ ID string }
	if err := json.Unmarshal([]byte(body), &o); err != nil || o.ID == "" {
		t.Fatalf("%v: %s", err, body)
	}
	return o.ID
}

// TestAHighImpactRowIsMarkedOnEverySurface: a move declared HighImpact() and a delete the schema lists in HighImpact() are
// high_impact in the catalogue, in the OpenAPI document, in the controls of the record and in what MCP opens; a plain move and a
// plain delete carry no member at all, and the collection and the batch (which are never high impact) carry none. In the request
// body of /batch the variant of such an operation is marked, and no other.
func TestAHighImpactRowIsMarkedOnEverySurface(t *testing.T) {
	ops, err := Operations([]Interface{Purchase{}, Deed{}})
	if err != nil {
		t.Fatal(err)
	}
	effects := map[string]Effect{}
	for _, o := range ops {
		effects[o.Resource+"."+o.Name] = o.Effect
	}
	for key, want := range map[string]Effect{"deed.delete": EffectHighImpact, "deed.patch": EffectWrite, "purchase.delete": EffectWrite,
		"purchase.cancel": EffectHighImpact, "purchase.pay": EffectWrite, "deed.restore": EffectWrite, "deed.file": EffectWrite, ".batch": EffectWrite} {
		if effects[key] != want {
			t.Errorf("%s: effect %q, want %q", key, effects[key], want)
		}
	}
	onBothStores(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Purchase{}, Deed{}})
		hyper := []string{"Accept", "application/vnd.z0+json"}
		pid := highID(t, func() string { _, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`); return b }())
		iid := highID(t, func() string { _, _, b := hdo(t, "POST", ts.URL+"/deeds", `{}`); return b }())

		_, _, rec := hdo(t, "GET", ts.URL+"/purchases/"+pid, "", hyper...)
		if m := markedControls(t, rec); len(m) != 1 || m[0] != "cancel" {
			t.Errorf("the purchase marks %v, want only cancel (the delete of Purchase is plain)", m)
		}
		if _, ok := highControls(t, rec)["delete"]; !ok {
			t.Errorf("the purchase offers no delete control: %s", rec)
		}
		_, _, rec = hdo(t, "GET", ts.URL+"/deeds/"+iid, "", hyper...)
		if m := markedControls(t, rec); len(m) != 1 || m[0] != "delete" {
			t.Errorf("the deed marks %v, want only delete", m)
		}
		if _, ok := highControls(t, rec)["file"]; !ok {
			t.Errorf("the deed offers no file control: %s", rec)
		}
		for _, url := range []string{"/deeds", "/purchases", "/"} { // the collections and the entry (the batch): no row of them is high impact
			if _, _, doc := hdo(t, "GET", ts.URL+url, "", hyper...); len(markedControls(t, doc)) != 0 {
				t.Errorf("GET %s marks a control: %s", url, doc)
			}
		}
		_, _, page := hdo(t, "GET", ts.URL+"/deeds", "", hyper...)
		var p struct {
			Items []json.RawMessage `json:"_items"`
		}
		if err := json.Unmarshal([]byte(page), &p); err != nil || len(p.Items) != 1 {
			t.Fatalf("%v: %s", err, page)
		}
		if m := markedControls(t, string(p.Items[0])); len(m) != 1 || m[0] != "delete" {
			t.Errorf("the deed in a page marks %v, want only delete", m)
		}

		_, _, spec := hdo(t, "GET", ts.URL+"/openapi.json", "")
		var oa struct {
			Paths map[string]map[string]json.RawMessage
		}
		if err := json.Unmarshal([]byte(spec), &oa); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			path, method string
			high         bool
		}{{"/deeds/{id}", "delete", true}, {"/deeds/{id}", "get", false}, {"/deeds/{id}", "put", false}, {"/deeds/{id}/restore", "post", false}, {"/deeds/{id}/file", "post", false},
			{"/purchases/{id}", "delete", false}, {"/purchases/{id}/cancel", "post", true}, {"/purchases/{id}/pay", "post", false}, {"/batch", "post", false}} {
			var op map[string]any
			if err := json.Unmarshal(oa.Paths[c.path][c.method], &op); err != nil {
				t.Fatalf("%s %s: %v", c.method, c.path, err)
			}
			v, ok := op["x-z0-high-impact"]
			if ok != c.high || ok && v != true {
				t.Errorf("OpenAPI %s %s: x-z0-high-impact %v (present %v), want present %v and true", c.method, c.path, v, ok, c.high)
			}
		}
		var variants []map[string]any
		var batch struct {
			RequestBody struct {
				Content map[string]struct {
					Schema struct {
						Properties struct {
							Operations struct {
								Items struct {
									OneOf []map[string]any `json:"oneOf"`
								}
							}
						}
					}
				}
			} `json:"requestBody"`
		}
		if err := json.Unmarshal(oa.Paths["/batch"]["post"], &batch); err != nil {
			t.Fatal(err)
		}
		variants = batch.RequestBody.Content["application/json"].Schema.Properties.Operations.Items.OneOf
		var markedVariants []string
		for _, v := range variants {
			if m, ok := v["x-z0-high-impact"]; ok {
				props := v["properties"].(map[string]any)
				name := func(k string) any { return props[k].(map[string]any)["const"] }
				markedVariants = append(markedVariants, fmt.Sprintf("%v %v %#v", name("resource"), name("op"), m))
			}
		}
		slices.Sort(markedVariants)
		if want := []string{"deeds delete true", "purchases cancel true"}; len(variants) <= len(want) || !slices.Equal(markedVariants, want) {
			t.Errorf("of %d /batch variants these are marked: %q, want %q", len(variants), markedVariants, want)
		}
		if strings.Contains(spec, `"x-z0-high-impact":false`) || strings.Contains(spec, `"high_impact":false`) {
			t.Errorf("a false member is written")
		}

		cs := mcpSession(t, ts.URL+"/mcp")
		text, isErr := tool(t, cs, "open", map[string]any{"href": "/purchases/" + pid})
		if isErr || strings.Count(text, `"high_impact":true`) != 1 {
			t.Errorf("MCP open of the purchase: %v %s", isErr, text)
		}
	})
}

// TestAnAppWithNoHighImpactRowWritesNoMember: no OpenAPI extension and no control member, so its documents are what they were.
func TestAnAppWithNoHighImpactRowWritesNoMember(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Jotting{}})
		id := highID(t, func() string { _, _, b := hdo(t, "POST", ts.URL+"/jottings", `{}`); return b }())
		for _, url := range []string{"/jottings/" + id, "/jottings", "/", "/openapi.json"} {
			_, _, doc := hdo(t, "GET", ts.URL+url, "", "Accept", "application/vnd.z0+json")
			if strings.Contains(doc, "high_impact") || strings.Contains(doc, "high-impact") {
				t.Errorf("GET %s: %s", url, doc)
			}
		}
	})
}

// TestHighImpactNamesOnlyTheDelete: any other operation, an empty list and a method of another signature refuse the start with a
// line that says what to name.
func TestHighImpactNamesOnlyTheDelete(t *testing.T) {
	_, err := Operations([]Interface{patchHigh{}})
	if err == nil || !strings.Contains(err.Error(), `HighImpact() names patch: only OpDelete may be declared high impact`) {
		t.Errorf("OpPatch: %v", err)
	}
	if _, err = Operations([]Interface{noneHigh{}}); err == nil || !strings.Contains(err.Error(), "HighImpact() names no operation") {
		t.Errorf("no operation: %v", err)
	}
	for _, c := range []struct {
		schema Interface
		want   string
	}{
		{payHigh{}, "HighImpact() names pay: only OpDelete may be declared high impact"},
		{restoreHigh{}, "HighImpact() names restore: only OpDelete may be declared high impact"},
		{boolHigh{}, "HighImpact() []z0.Op"},
	} {
		if _, err = Operations([]Interface{c.schema}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%T: %v, want %q", c.schema, err, c.want)
		}
	}
}

// TestAControlIsMarkedExactlyWhenItsCatalogueRowIsHighImpact: the one source. Over every record and collection of the schemas below,
// a control carries high_impact if and only if the catalogue row of the same resource and name has the effect high_impact.
func TestAControlIsMarkedExactlyWhenItsCatalogueRowIsHighImpact(t *testing.T) {
	schemas := []Interface{Purchase{}, Deed{}, Jotting{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	effects := map[string]Effect{}
	for _, o := range ops {
		effects[o.Resource+"."+o.Name] = o.Effect
	}
	onBothStores(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, schemas)
		hyper := []string{"Accept", "application/vnd.z0+json"}
		seen := 0
		for _, res := range []string{"purchases", "deeds", "jottings"} {
			_, _, made := hdo(t, "POST", ts.URL+"/"+res, `{}`)
			id := highID(t, made)
			for _, url := range []string{"/" + res + "/" + id, "/" + res} {
				_, _, doc := hdo(t, "GET", ts.URL+url, "", hyper...)
				for name, c := range highControls(t, doc) {
					row := effects[strings.TrimSuffix(res, "s")+"."+name]
					if marked := c["high_impact"] == true; marked != (row == EffectHighImpact) {
						t.Errorf("GET %s, control %s: marked %v, the catalogue effect is %q", url, name, marked, row)
					}
					if row == EffectHighImpact {
						seen++
					}
				}
			}
		}
		if seen < 2 { // the guard of the test itself: cancel and the deed's delete were compared
			t.Errorf("%d high-impact controls compared, want at least 2", seen)
		}
	})
}
