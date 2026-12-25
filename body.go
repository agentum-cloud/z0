// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// Body is the fields of the JSON object a route reads or answers (Experimental), declared with the builders of a schema ([String], [Int],
// [Enum] ...). One declaration gives the check of a request ([Body.Read], [Body.Check]), the size bound of its read and the schema of the
// OpenAPI document ([Body.Schema]), so the three cannot disagree. A Route's Body and Answer are Bodies. A field that a schema would refuse
// (a name twice, a JSON, File or Ref field, a modifier a type does not take) is refused by the start, with the text of a schema's.
type Body []Field

// fields are the model's fields of b; an error names every one that cannot be built.
func (b Body) fields() ([]model.Field, error) {
	var fs []model.Field
	var errs []error
	for i, f := range b {
		if f == nil {
			errs = append(errs, fmt.Errorf("field %d is nil", i+1))
			continue
		}
		mf, _, err := f.build()
		if err != nil {
			errs = append(errs, fmt.Errorf("field %q: %w", mf.Name, err))
			continue
		}
		fs = append(fs, mf)
	}
	return fs, errors.Join(errs...)
}

// faults is what a schema's start would refuse in b: a field that cannot be built, or that a resource with these fields could not have,
// and the types a route body cannot bound (JSON, File, Ref).
func (b Body) faults() []string {
	fs, err := b.fields()
	var out []string
	if err != nil {
		for _, e := range flat(err) {
			out = append(out, e.Error())
		}
		return out
	}
	for _, f := range fs {
		if f.Type == model.JSON || f.Type == model.File || f.Type == model.Ref {
			out = append(out, fmt.Sprintf("field %q is %s: a body field is a value of a bounded type", f.Name, f.Type))
		}
		if f.Given() { // a Digest, its Hint, a previous digest, a window end, a Generated field: z0 or the database makes it, no body holds it
			out = append(out, fmt.Sprintf("field %q is made by z0 or the database: no body field is", f.Name))
		}
	}
	for _, p := range model.Problems(model.ValidateAll([]model.Resource{{Name: "body", Plural: "bodies", Unstored: true, Fields: fs}})) {
		out = append(out, p.Msg)
	}
	return out
}

// Check holds rec to the fields: no member that is not declared, every required one present, each of its type and within its limits. The
// error lists every fault, in the order of the fields.
func (b Body) Check(rec map[string]any) error {
	fs, err := b.fields()
	if err != nil {
		return err
	}
	return checkFields(fs, rec)
}

// checkFields is [Body.Check] for fields built already.
func checkFields(fs []model.Field, rec map[string]any) error {
	seen := maps.Clone(rec) // a field left out with a Default is the Default: checked as such, and rec stays as sent
	if seen == nil {
		seen = map[string]any{}
	}
	for _, f := range fs {
		if _, sent := seen[f.Name]; !sent && f.Default != nil {
			seen[f.Name] = model.DefaultValue(f)
		}
	}
	return engine.Check(model.Resource{Fields: fs}, model.Record(seen))
}

// Pick is the members of rec that b declares, for a reader that ignores the others (a form of RFC 6749 §3.2, 7009 §2.1 and 7662 §2.1 says
// the server ignores a parameter it does not know, which Check refuses). rec is not changed. Experimental.
func (b Body) Pick(rec map[string]any) map[string]any {
	fs, _ := b.fields()
	out := make(map[string]any, len(fs))
	for _, f := range fs {
		if v, ok := rec[f.Name]; ok {
			out[f.Name] = v
		}
	}
	return out
}

// listFaults is what a request body may not hold: a list of strings has no size bound or check of its members (it is for an Answer).
func (b Body) listFaults() (out []string) {
	fs, _ := b.fields()
	for _, f := range fs {
		if f.Type == model.Strings {
			out = append(out, fmt.Sprintf("field %q is %s: a request list has no size bound, so a list of strings is for an Answer only", f.Name, f.Type))
		}
	}
	return out
}

// formFaults is what a body may not hold in a Form route: a form member is text, so a number or a flag has no form to be sent in.
func (b Body) formFaults() (out []string) {
	fs, _ := b.fields()
	for _, f := range fs {
		if f.Type == model.Int || f.Type == model.Bool {
			out = append(out, fmt.Sprintf("field %q is %s: a form member is text", f.Name, f.Type))
		}
	}
	return out
}

// Read reads the request body as one JSON object and checks it; in a Form route (a [Route] with Form) as one application/x-www-form-urlencoded
// form, each member once, and checks that the same way. It answers 415 when the Content-Type is not the one the route takes, 413 above
// the size the fields bound (twelve bytes for each character of a text field's longest value: a character may be a JSON escape pair),
// and 400 for anything else wrong, none of it echoing a value, and reports false then: the handler returns. Values are as sent.
func (b Body) Read(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	fs, err := b.fields()
	if err != nil {
		http.Error(w, "the body of this route is declared wrongly", http.StatusInternalServerError)
		return nil, false
	}
	rec, ok := rest.ReadBody(w, r, bodyLimit(fs), func(rec model.Record) error { return checkFields(fs, rec) })
	return rec, ok
}

// Schema is the JSON Schema of the body: an object with a member for each field, no other member allowed, and required for each that is
// not Optional and has no Default; the same function that makes the schema of a record.
func (b Body) Schema() map[string]any {
	fs, _ := b.fields()
	s := model.FieldsSchema(fs, map[string]any{}, nil)
	props, _ := s["properties"].(map[string]any)
	for _, f := range fs { // an Optional member sent as null is left out, as a create of a resource reads it (Check)
		if c, ok := props[f.Name].(map[string]any); ok && f.Optional {
			model.AdmitNull(f, c)
		}
	}
	return s
}

// bodyLimit is the most bytes a body of fs may have: room for each field's name and punctuation and its longest value at twelve bytes a
// character, and 4 KiB beside.
func bodyLimit(fs []model.Field) int64 {
	n := int64(4 << 10)
	for _, f := range fs {
		n += int64(len(f.Name)) + 16 + 12*valueBound(f)
	}
	return n
}

// valueBound is the most characters a value of f may have.
func valueBound(f model.Field) int64 {
	chars := int64(f.MaxLength)
	for _, v := range f.Enum {
		chars = max(chars, int64(utf8.RuneCountInString(v)))
	}
	if chars > 0 && f.Enum != nil || f.MaxLength > 0 {
		return chars
	}
	switch c := int64(model.Types[f.Type].Cap); {
	case c > 0:
		return c
	case f.Type == model.Email:
		return model.MaxEmail
	case f.Type == model.URL:
		return model.MaxURL
	case f.Type == model.Domain:
		return model.MaxDomain
	}
	return 64 // a number, a flag, a date, an address, a time
}
