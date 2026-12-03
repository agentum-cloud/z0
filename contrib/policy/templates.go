// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The templates are data: JSON files embedded in the module (templates/*.json), each a set of tables or the meta rows, with parameters. A
// document keeps the tables a template made, and which template it was in "templates"; the tables stay the truth and the provenance only
// informs, so an edited row is a row of the document and a drift to report, never a refusal.
//
//go:embed templates/*.json templates/previous/*.json
var templateFS embed.FS

// The bounds of a template's parameters: the lists are sets.
const (
	maxTemplates         = 16
	maxTemplateResources = 32
	maxTemplateActions   = 16
)

// A Provenance says a document took the tables or the meta rows of a shipped template at a version, with these parameters. Expand fills the
// defaults in; a document that names a template or version this release does not ship, a parameter the template does not have, a missing
// required one or one of the wrong type, or two templates of meta rows, is refused when it is saved.
type Provenance struct {
	Name       string
	Version    int
	Parameters map[string]any
}

// A param is a parameter of a template: its type ("resources", "resource", "actions", "field" or "relation"), whether it is required, and
// the default when it is not.
type param struct {
	Type     string `json:"type"`
	Required bool   `json:"required"`
	Default  any    `json:"default"`
}

// A template is one file: tables whose values may be {"param": name}, and meta rows. A table whose "resource" is a parameter of type
// "resources" is copied once per resource; every table of such a parameter gets its key suffixed with the resource.
type template struct {
	Schema     int              `json:"schema"`
	Name       string           `json:"template"`
	Version    int              `json:"version"`
	Title      string           `json:"title"`
	Describes  string           `json:"description"`
	Parameters map[string]param `json:"parameters"`
	Tables     []map[string]any `json:"tables"`
	Meta       map[string]any   `json:"meta"`
	HighImpact []string         `json:"high_impact"` // the keys a person must confirm, written at seed; the union over the templates of a document
}

// shipped is the templates of this release by name. The files are embedded and a test checks them, so a malformed one is a build defect.
var shipped = sync.OnceValue(func() map[string]template {
	out := map[string]template{}
	files, err := templateFS.ReadDir("templates")
	if err != nil {
		panic("policy: templates: " + err.Error())
	}
	for _, e := range files {
		if e.IsDir() || e.Name() == "digests.json" {
			continue
		}
		b, _ := templateFS.ReadFile(path.Join("templates", e.Name()))
		t, err := readTemplate(b)
		if err == nil && "z0/"+strings.TrimSuffix(e.Name(), ".json") != t.Name {
			err = fmt.Errorf("the name %q is not the name of the file", t.Name)
		}
		if err != nil {
			panic(fmt.Sprintf("policy: template %s: %v", e.Name(), err))
		}
		out[t.Name] = t
	}
	return out
})

// superseded is every older version of a shipped template, by "name@version", from templates/previous/<name with / as ->@<version>.json. A
// stored document names a template at a version for as long as it lives, so a release keeps every version it ever shipped: a version is never
// deleted, a changed template gets a new version and the old file moves to templates/previous. A new document cannot name a superseded
// version (see [staleTemplates]); one already stored keeps resolving.
var superseded = sync.OnceValue(func() map[string]template {
	out := map[string]template{}
	files, err := templateFS.ReadDir("templates/previous")
	if err != nil {
		panic("policy: templates/previous: " + err.Error())
	}
	for _, e := range files {
		b, _ := templateFS.ReadFile(path.Join("templates/previous", e.Name()))
		t, err := readTemplate(b)
		want := fmt.Sprintf("%s@%d.json", strings.ReplaceAll(t.Name, "/", "-"), t.Version)
		if err == nil && e.Name() != want {
			err = fmt.Errorf("the file is named %q, its name and version say %q", e.Name(), want)
		}
		if err == nil && t.Version >= shipped()[t.Name].Version {
			err = errors.New("a superseded version is older than the shipped one")
		}
		if err != nil {
			panic(fmt.Sprintf("policy: template %s: %v", e.Name(), err))
		}
		out[fmt.Sprintf("%s@%d", t.Name, t.Version)] = t
	}
	return out
})

func readTemplate(b []byte) (t template, err error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err = dec.Decode(&t); err != nil {
		return t, err
	}
	if t.Schema != 1 || t.Version < 1 || !strings.HasPrefix(t.Name, "z0/") {
		return t, errors.New(`"schema" is 1, "version" at least 1 and the name starts with z0/`)
	}
	for n, p := range t.Parameters {
		if !slices.Contains(paramTypes, p.Type) {
			return t, fmt.Errorf("parameter %s: no type %q", n, p.Type)
		}
		if p.Required == (p.Default != nil) {
			return t, fmt.Errorf("parameter %s: it is required or has a default, one of the two", n)
		}
		if p.Default != nil {
			if _, msg := coerce(p.Type, p.Default); msg != "" {
				return t, fmt.Errorf("the default of %s %s", n, msg)
			}
		}
	}
	var bad error
	for _, v := range append([]any{t.Meta}, anySlice(t.Tables)...) {
		refs(v, func(n string) {
			if _, ok := t.Parameters[n]; !ok {
				bad = fmt.Errorf("a value names the parameter %q, which is not declared", n)
			}
		})
	}
	return t, bad
}

func anySlice(ts []map[string]any) []any {
	out := make([]any, len(ts))
	for i, t := range ts {
		out[i] = t
	}
	return out
}

// refs calls fn for each {"param": name} under v.
func refs(v any, fn func(name string)) {
	switch x := v.(type) {
	case map[string]any:
		if n, ok := x["param"].(string); ok && len(x) == 1 {
			fn(n)
			return
		}
		for _, e := range x {
			refs(e, fn)
		}
	case []any:
		for _, e := range x {
			refs(e, fn)
		}
	}
}

// lookup is the template at a version: the shipped one or a superseded one.
func lookup(name string, version int) (template, bool) {
	if t, ok := shipped()[name]; ok && t.Version == version {
		return t, true
	}
	t, ok := superseded()[fmt.Sprintf("%s@%d", name, version)]
	return t, ok
}

// staleTemplates refuses a document that names a superseded version: a document is written at the version this release ships, and one saved
// earlier keeps the version it names (it still parses, see [lookup]).
func staleTemplates(ps []Provenance) error {
	for i, p := range ps {
		if cur, ok := shipped()[p.Name]; ok && cur.Version != p.Version {
			return fmt.Errorf("/templates/%d: %s is at version %d in this release, not %d: write the document at version %d", i, p.Name, cur.Version, p.Version, cur.Version)
		}
	}
	return nil
}

var paramTypes = []string{"resources", "resource", "actions", "field", "relation", "actors", "bool"}

// maxTemplateActors bounds the list of actor ids of a template (the bound of "who"); actorRe is the form of one: the characters of an id a
// sign-in gives, never a space or a control character.
const maxTemplateActors = 1000

var actorRe = regexp.MustCompile(`^[A-Za-z0-9._:@|+-]{1,128}$`)

// coerce is the value of a parameter as its type keeps it (a string, or a sorted list for a set), or why it is not one. An unknown type
// answers a message too.
func coerce(typ string, v any) (any, string) {
	str := func(re interface{ MatchString(string) bool }, what string) (any, string) {
		if s, ok := v.(string); ok && re.MatchString(s) {
			return s, ""
		}
		return nil, "is " + what
	}
	list := func(limit, least int, re interface{ MatchString(string) bool }, form string) (any, string) {
		var in []string
		switch x := v.(type) {
		case []string:
			in = x
		case []any:
			for _, e := range x {
				s, ok := e.(string)
				if !ok {
					return nil, "is a list of names"
				}
				in = append(in, s)
			}
		default:
			return nil, "is a list of names"
		}
		if len(in) < least || len(in) > limit {
			return nil, fmt.Sprintf("holds %d to %d names, not %d", least, limit, len(in))
		}
		out := append([]string{}, in...)
		slices.Sort(out)
		for i, s := range out {
			if !re.MatchString(s) {
				return nil, fmt.Sprintf("names %q: %s", s, form)
			}
			if i > 0 && out[i-1] == s {
				return nil, fmt.Sprintf("names %q twice", s)
			}
		}
		return out, ""
	}
	switch typ {
	case "resource", "field":
		return str(fieldRe, "a name of lower-case letters, digits and _")
	case "relation":
		return str(relRe, "resource.field, in lower-case letters, digits and _")
	case "resources":
		return list(maxTemplateResources, 1, fieldRe, "lower-case letters, digits and _")
	case "actions":
		return list(maxTemplateActions, 1, fieldRe, "lower-case letters, digits and _")
	case "actors":
		return list(maxTemplateActors, 0, actorRe, "1 to 128 characters, letters, digits and . _ : @ | + - only")
	case "bool":
		if b, ok := v.(bool); ok {
			return b, ""
		}
		return nil, "is true or false"
	}
	return nil, "has a type this release does not know"
}

// A paramFault is a parameter that does not suit its template.
type paramFault struct{ name, code, msg string }

// bind is the parameters of a template as given, with the defaults in and each value in the form its type keeps.
func (t template) bind(given map[string]any) (map[string]any, []paramFault) {
	out := map[string]any{}
	var fs []paramFault
	for _, n := range slices.Sorted(maps.Keys(given)) {
		if _, ok := t.Parameters[n]; !ok {
			fs = append(fs, paramFault{n, FaultUnknown, fmt.Sprintf("%s has no parameter %q", t.Name, n)})
		}
	}
	for _, n := range slices.Sorted(maps.Keys(t.Parameters)) {
		p := t.Parameters[n]
		v, ok := given[n]
		if !ok {
			if p.Required {
				fs = append(fs, paramFault{n, FaultRequired, fmt.Sprintf("the parameter %q of %s is required", n, t.Name)})
				continue
			}
			v = p.Default
		}
		c, msg := coerce(p.Type, v)
		if msg != "" {
			fs = append(fs, paramFault{n, FaultBadValue, fmt.Sprintf("the parameter %q of %s %s", n, t.Name, msg)})
			continue
		}
		out[n] = c
	}
	if _, ok := t.Parameters["admins"]; ok && len(fs) == 0 { // the meta rows say who may change the policy: no one by default, never everyone unasked
		admins, _ := out["admins"].([]string)
		anyone, _ := out["anyone"].(bool)
		switch {
		case anyone && len(admins) > 0:
			fs = append(fs, paramFault{"anyone", FaultBadValue, fmt.Sprintf("the parameter %q of %s is true and admins names %d people: choose one", "anyone", t.Name, len(admins))})
		case !anyone && len(admins) == 0:
			fs = append(fs, paramFault{"admins", FaultRequired, fmt.Sprintf("the parameter %q of %s is required: name the people who may change the policy, or set \"anyone\" to true (every person who signs in may then rewrite it)", "admins", t.Name)})
		}
	}
	return out, fs
}

// subst copies v with each {"param": name} replaced by its value and each {"record_param": name} by the reference "$record.<value>" to that field.
func subst(v any, params map[string]any) any {
	switch x := v.(type) {
	case map[string]any:
		if n, ok := x["param"].(string); ok && len(x) == 1 {
			return params[n]
		}
		if n, ok := x["record_param"].(string); ok && len(x) == 1 {
			return fmt.Sprintf("$record.%v", params[n])
		}
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = subst(e, params)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = subst(e, params)
		}
		return out
	}
	return v
}

// keepRows drops the rows of a table whose "only_if" (a boolean parameter, by now substituted) is false, and the word from the others.
func keepRows(tb map[string]any) map[string]any {
	rows, _ := tb["rows"].([]any)
	kept := []any{}
	for _, r := range rows {
		row, _ := r.(map[string]any)
		on, has := row["only_if"].(bool)
		if has && !on {
			continue
		}
		delete(row, "only_if")
		kept = append(kept, row)
	}
	if rows != nil {
		tb["rows"] = kept
	}
	return tb
}

// readTemplates reads the "templates" member: the provenance of the tables, judged against the shipped set.
func readTemplates(f *faults, v jv, ptr string) (out []Provenance) {
	if v.k != kArr {
		f.add(ptr, FaultWrongType, "an array is expected, not %s", v.k)
		return nil
	}
	if len(v.arr) > maxTemplates {
		f.add(ptr, FaultTooMany, "at most %d templates are expected, not %d", maxTemplates, len(v.arr))
	}
	metas := 0
	for i, pv := range v.arr {
		pp := fmt.Sprintf("%s/%d", ptr, i)
		o := object(f, pv, pp)
		if o == nil {
			continue
		}
		var p Provenance
		p.Name = o.str("name", true, 1, 64)
		p.Version = o.integer("version", true, 1, 1<<16)
		if mv, mp, ok := o.get("parameters"); ok {
			if mv.k != kObj {
				f.add(mp, FaultWrongType, "an object is expected, not %s", mv.k)
			} else {
				p.Parameters = map[string]any{}
				for _, m := range mv.mem {
					p.Parameters[m.name] = m.v.any()
				}
			}
		}
		o.done()
		out = append(out, p)
		if p.Name == "" || p.Version == 0 {
			continue // already a fault
		}
		t, ok := lookup(p.Name, p.Version)
		if !ok {
			f.add(pp, FaultUnknownName, "this release ships no template %q at version %d", p.Name, p.Version)
			continue
		}
		_, pfs := t.bind(p.Parameters)
		for _, pf := range pfs {
			f.add(pp+"/parameters/"+esc(pf.name), pf.code, "%s", pf.msg)
		}
		if t.Meta != nil {
			if metas++; metas == 2 {
				f.add(pp, FaultBadValue, "a document takes the meta rows of one template, not two")
			}
		}
	}
	return out
}

// An expansion is what a list of provenances makes: the tables, the meta rows when one of them brings them, and the provenance with every
// default filled in.
type expansion struct {
	templates []Provenance
	tables    []map[string]any
	meta      map[string]any
	high      []string
}

func expandAll(ps []Provenance) (expansion, error) {
	e := expansion{tables: []map[string]any{}}
	bound := make([]Provenance, len(ps))
	for i, p := range ps {
		t, ok := lookup(p.Name, p.Version)
		if !ok {
			return e, fmt.Errorf("/templates/%d: this release ships no template %q at version %d", i, p.Name, p.Version)
		}
		params, fs := t.bind(p.Parameters)
		if len(fs) > 0 {
			return e, fmt.Errorf("/templates/%d/parameters/%s: %s", i, fs[0].name, fs[0].msg)
		}
		bound[i] = Provenance{Name: p.Name, Version: p.Version, Parameters: params}
	}
	// the canonical order: the order the caller wrote the list in changes no byte
	text := func(p Provenance) string { b, _ := json.Marshal(p.Parameters); return string(b) }
	slices.SortStableFunc(bound, func(a, b Provenance) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Version, b.Version), cmp.Compare(text(a), text(b)))
	})
	for _, p := range bound {
		t, _ := lookup(p.Name, p.Version)
		params := p.Parameters
		e.templates = append(e.templates, p)
		e.high = append(e.high, t.HighImpact...)
		if t.Meta != nil {
			if e.meta != nil {
				return e, errors.New("/templates: two templates bring meta rows")
			}
			e.meta = subst(t.Meta, params).(map[string]any)
			if anyone, _ := params["anyone"].(bool); anyone {
				delete(e.meta, "who") // a document with no "who" lets every person who may act decide
			}
		}
		for _, tb := range t.Tables {
			rp, _ := tb["resource"].(map[string]any)
			name, _ := rp["param"].(string)
			if name == "" {
				e.tables = append(e.tables, keepRows(subst(tb, params).(map[string]any)))
				continue
			}
			var names []string
			switch v := params[name].(type) {
			case string:
				names = []string{v}
			case []string:
				names = v
			}
			for _, r := range names {
				bound := maps.Clone(params)
				bound[name] = r
				x := keepRows(subst(tb, bound).(map[string]any))
				x["key"] = x["key"].(string) + "-" + r
				e.tables = append(e.tables, x)
			}
		}
	}
	return e, nil
}

// document is the canonical JSON of the expansion: the members sorted, the lists as sets sorted, so the same provenance is the same bytes.
func (e expansion) document() []byte {
	tpls := make([]map[string]any, len(e.templates))
	for i, p := range e.templates {
		tpls[i] = map[string]any{"name": p.Name, "version": p.Version, "parameters": p.Parameters}
	}
	doc := map[string]any{"schema": 1, "templates": tpls, "tables": e.tables}
	if e.meta != nil {
		doc["meta"] = e.meta
	}
	if len(e.high) > 0 {
		doc["high_impact"] = slices.Compact(slices.Sorted(slices.Values(e.high)))
	}
	b, _ := json.Marshal(doc)
	return b
}

// Expand is the document the templates make: pure, from the embedded set alone, the same bytes for the same provenance. It needs exactly one
// template of meta rows (z0/person-only, z0/four-eyes or z0/policy-admin), since a document without them could never be changed, and what it
// returns is a document [ParseDocument] reads.
func Expand(ps []Provenance) ([]byte, error) {
	if err := staleTemplates(ps); err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	e, err := expandAll(ps)
	if err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	if e.meta == nil {
		return nil, errors.New("policy: a document needs meta rows: add one of z0/person-only, z0/four-eyes or z0/policy-admin")
	}
	doc := e.document()
	if _, err := ParseDocument(doc); err != nil { // two provenances that make one key, a key too long: no document that cannot be saved
		return nil, fmt.Errorf("policy: the templates make a document that is refused: %w", err)
	}
	return doc, nil
}

// TemplateDrift lists where the document differs from what its templates make, sorted, as "/tables/<key>/rows/<row>: edited", "removed" or
// "added" (a row the template has that the document lacks is removed, and the reverse), "/tables/<key>: edited" for the columns or the
// table's own members, "/tables/<key>: removed" for a table the template makes that is gone and "/meta: edited". Words (titles, descriptions)
// are no drift, a table of the document's own is not either, and a document with no provenance has none. It informs: the tables stay the truth.
func TemplateDrift(d Document) []string {
	if len(d.Templates) == 0 {
		return nil
	}
	e, err := expandAll(d.Templates)
	if err != nil {
		return []string{err.Error()}
	}
	hasMeta := e.meta != nil
	if !hasMeta {
		e.meta = subst(shipped()["z0/person-only"].Meta, map[string]any{"admins": []string{}}).(map[string]any) // only so that the expansion parses
	}
	want, err := ParseDocument(e.document())
	if err != nil {
		return []string{"/templates: " + err.Error()}
	}
	have := map[string]Table{}
	for _, t := range d.Tables {
		have[t.Key] = t
	}
	var out []string
	for _, w := range want.Tables {
		h, ok := have[w.Key]
		if !ok {
			out = append(out, "/tables/"+w.Key+": removed")
			continue
		}
		if !reflect.DeepEqual(plainTable(w), plainTable(h)) {
			out = append(out, "/tables/"+w.Key+": edited")
		}
		wr, hr := rowsByKey(w), rowsByKey(h)
		for k, r := range wr {
			switch x, ok := hr[k]; {
			case !ok:
				out = append(out, "/tables/"+w.Key+"/rows/"+k+": removed")
			case !reflect.DeepEqual(r, x):
				out = append(out, "/tables/"+w.Key+"/rows/"+k+": edited")
			}
		}
		for k := range hr {
			if _, ok := wr[k]; !ok {
				out = append(out, "/tables/"+w.Key+"/rows/"+k+": added")
			}
		}
	}
	if hasMeta && !reflect.DeepEqual(want.Meta, d.Meta) {
		out = append(out, "/meta: edited")
	}
	slices.Sort(out)
	return out
}
