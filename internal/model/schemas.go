// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/base64"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// The JSON Schemas of a body and the entries of _fields, written once: the OpenAPI description, the forms of the hypermedia documents
// and the catalogue all call them, so they cannot disagree on what a field is.

// Schema is the JSON Schema of a record as an answer has it: the fields, and the system fields, which z0 adds and are read-only. A read
// policy may hide any declared field (and created_by and updated_by) from the person who asks, and the document cannot know who asks:
// no declared field is required, only the system fields that are never null, which no mask can hide.
func Schema(r Resource) map[string]any {
	s := ReplaceSchema(r)
	var required []string
	for _, sf := range SystemFields {
		if !sf.null {
			required = append(required, sf.Name)
		}
	}
	s["required"] = required
	return s
}

// ReplaceSchema is the JSON Schema of the body that sets a whole record (a replace, and the base of a create): the fields as declared, the
// system fields read-only, and each field the server needs from the body required: not Optional, Secret (a replace that leaves it out keeps
// it), HookSet (the Hook gives it) or with a Default (the server fills it).
func ReplaceSchema(r Resource) map[string]any {
	props := map[string]any{}
	for _, sf := range SystemFields {
		c := map[string]any{"readOnly": true}
		maps.Copy(c, sf.Schema)
		props[sf.Name] = c
	}
	s := FieldsSchema(r.Fields, props, func(f Field) bool { return f.Secret || f.HookSet })
	if r.Comment != "" {
		s["description"] = r.Comment
	}
	return s
}

// FieldsSchema is the JSON Schema of an object body of fields: a member each (a Digest field and a previous digest are in none: z0 makes
// them and no answer holds them), no other member allowed, and each field required unless it is Optional, has a Default or says
// leftOut (nil for none). props holds the members already there (a record's system fields) and is filled in place. One function for the
// body of a record (ReplaceSchema) and the body of a route (the root package's Body), so the two cannot disagree on what a field is.
func FieldsSchema(fields []Field, props map[string]any, leftOut func(Field) bool) map[string]any {
	var required []string
	for _, f := range fields {
		if f.Digest || f.PreviousOf != "" { // z0 makes it and no answer holds it: it is in no schema (the 201 of a create adds it, see rest.send); nor the previous digest of one
			continue
		}
		props[f.Name] = JSONSchema(f, false)
		if !f.Optional && f.Default == nil && (leftOut == nil || !leftOut(f)) {
			required = append(required, f.Name)
		}
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if required != nil {
		s["required"] = required
	}
	return s
}

// Grammars are the entries of components/schemas that the fields of r refer to by their Grammar.
func Grammars(r Resource) map[string]any {
	out := map[string]any{}
	for _, f := range r.Fields {
		if f.Grammar != nil {
			maps.Copy(out, f.Grammar.Schemas)
		}
	}
	return out
}

// IssuedSchema is the record as the answer of a create or an activate of a resource with a Digest field has it: Schema and the value z0 made,
// read-only, which is in no other schema. It is not required: an answer to an agent, or a replay, holds none.
func IssuedSchema(r Resource) map[string]any {
	s := Schema(r)
	if d, ok := r.DigestField(); ok {
		s["properties"].(map[string]any)[d.Name] = map[string]any{"type": "string", "readOnly": true,
			"pattern":     "^" + d.DigestPrefix + "[A-Za-z0-9_-]{" + strconv.Itoa(base64.RawURLEncoding.EncodedLen(DigestBodyBytes)) + "}$",
			"description": "the value z0 made: shown once, in this answer only, to a person; an agent's answer, a replay of it and every read hold none. Only its digest is stored."}
	}
	return s
}

// CreateSchema is the body of a create: the record, whose id the client may choose.
func CreateSchema(r Resource) map[string]any {
	s := ReplaceSchema(r)
	delete(s, "description") // the record's, not the body's: as OpenAPI has always had it
	if !r.Actor {            // z0 draws the id of an actor's resource: a body that names one is 400
		s["properties"].(map[string]any)["id"] = map[string]any{"type": "string", "format": "uuid", "pattern": ClientIDPattern,
			"description": "optional: the id of the new record, a UUID version 4; a taken id (a deleted record keeps its id) answers 409"}
	}
	for _, f := range r.Fields {
		if f.Secret && !f.Optional && !f.HookSet { // a create must set it, unless the Hook gives it (a body that names it is refused)
			req, _ := s["required"].([]string)
			s["required"] = append(req, f.Name)
		}
	}
	return s
}

// PatchSchema is the merge-patch body of r: every field optional, and null allowed because null removes a field.
func PatchSchema(r Resource) map[string]any {
	props := map[string]any{}
	for _, f := range r.Fields {
		if f.Digest || f.PreviousOf != "" {
			continue
		}
		c := map[string]any(JSONSchema(f, true))
		AdmitNull(f, c)       // null removes the field, so it is a value of the patch
		delete(c, "required") // a patch may name part of an object
		props[f.Name] = c
	}
	return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
}

// AdmitNull makes c, the schema of f, accept null as well: the patch removes a field by it, and an Optional member sent as null is left out
// (Check reads null as absent). A JSON field has no type: any value, null included.
func AdmitNull(f Field, c map[string]any) {
	if t, ok := Types[f.Type].Schema["type"].(string); ok {
		c["type"] = []string{t, "null"}
	}
	if e, ok := c["enum"].([]string); ok {
		vals := make([]any, 0, len(e)+1)
		for _, v := range e {
			vals = append(vals, v)
		}
		c["enum"] = append(vals, nil)
	}
}

// BodySchema is the JSON Schema of the body of a route: an object with a member for each field, no other member allowed, and required for each that
// is not Optional and has no Default.
func BodySchema(fields []Field) map[string]any {
	s := FieldsSchema(fields, map[string]any{}, nil)
	props, _ := s["properties"].(map[string]any)
	for _, f := range fields { // an Optional member sent as null is left out, as a create of a resource reads it (Check)
		if c, ok := props[f.Name].(map[string]any); ok && f.Optional { //mutant:equivalent drop-cond only a Digest is in no schema, and no body holds one (the start refuses it)
			AdmitNull(f, c)
		}
	}
	return s
}

// ActionDocs is the _fields of the body of the action m of r: of its Input, or of the body of the route that serves it.
func ActionDocs(r Resource, plurals map[string]string, m Action) []map[string]any {
	in := ActionSchema(r, m)
	if m.Served != nil {
		r = Resource{Fields: m.Served.Body}
	}
	return FieldDocs(r, plurals, in)
}

// ActionSchema is the body of a move: the Input fields as a patch has them, and the field a MoveAny ends in, which it must have; or the body of the
// route that serves the action.
func ActionSchema(r Resource, m Action) map[string]any {
	if m.Served != nil {
		return BodySchema(m.Served.Body)
	}
	all := PatchSchema(r)["properties"].(map[string]any)
	props := map[string]any{}
	for _, f := range m.Input {
		props[f] = all[f]
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if m.Any {
		f, _ := r.Field(m.Field)
		props[m.Field] = JSONSchema(f, true)
		s["required"] = []string{m.Field}
	}
	return s
}

// FieldDocs is the _fields of an operation of a resource, in the order the fields were declared: the fields of in, the JSON Schema of the
// operation's body, and required exactly the names its "required" lists. The bounds, default and options are read from the schema of
// the field, so OpenAPI and this have one source; strict, precision and scale (a Decimal), accept and maxSize (a File), label and title are
// read from the Field here and in JSONSchema (two derivations, kept equal by TestFieldsCarryTheirMeaning), and each is there exactly when
// the field declares it. An edge's field says where its choices are: options {href, value}, the href from the root of the
// service; plurals gives the plural of each resource by name.
func FieldDocs(r Resource, plurals map[string]string, in map[string]any) []map[string]any {
	props, _ := in["properties"].(map[string]any)
	required, _ := in["required"].([]string)
	out := make([]map[string]any, 0, len(r.Fields))
	for _, f := range r.Fields {
		if _, ok := props[f.Name]; !ok { // not in the body of the operation (a Digest is in none)
			continue
		}
		s := JSONSchema(f, false)
		d := map[string]any{"name": f.Name, "type": f.Type.String()}
		if slices.Contains(required, f.Name) {
			d["required"] = true
		}
		for from, to := range map[string]string{"default": "default", "enum": "options", "minLength": "minLength",
			"maxLength": "maxLength", "minimum": "minimum", "maximum": "maximum", "writeOnly": "writeOnly", "readOnly": "readOnly"} {
			if v, ok := s[from]; ok {
				d[to] = v
			}
		}
		if f.Comment != "" { // not the schema's description: a type's own (an email, a decimal) stays in OpenAPI only, as before
			d["description"] = f.Comment
		}
		if f.Immutable {
			d["immutable"] = true
		}
		if f.Strict { // changed only by its actions: the edges of the moves that set it (Move.Field), else the action whose Input holds it (Resource.StrictIn)
			d["strict"] = true
		}
		if f.Type == Decimal {
			d["precision"], d["scale"] = f.Precision, f.Scale
		}
		if f.Type == File {
			d["accept"], d["maxSize"] = slices.Clone(f.Accept), f.MaxSize
		}
		if f.Label != "" {
			d["label"] = f.Label
		}
		if f.Title {
			d["title"] = true
		}
		if f.Type == Ref {
			d["options"] = map[string]any{"href": "/" + plurals[f.Target], "value": "id"}
		}
		out = append(out, d)
	}
	return out
}

// Inline replaces every {"$ref": "#/components/schemas/X"} in v by components[X], so a schema stands alone.
func Inline(v any, components map[string]any) any {
	switch t := v.(type) {
	case map[string]any:
		if ref, ok := t["$ref"].(string); ok && len(t) == 1 {
			if c, ok := components[strings.TrimPrefix(ref, "#/components/schemas/")]; ok {
				return Inline(c, components)
			}
		}
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = Inline(x, components)
		}
		return out
	case []map[string]any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = Inline(x, components)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = Inline(x, components)
		}
		return out
	}
	return v
}
