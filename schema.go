// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"unicode"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/go-openapi/inflect"
)

// Schema is embedded in the struct that declares one resource; the struct's name is the resource's name. It declares fields with a
// method Fields() []Field, and may name its plural with Plural() string.
//
//	type Order struct{ z0.Schema }
//
//	func (Order) Fields() []z0.Field {
//		return []z0.Field{z0.String("number").Unique(), z0.Int("total").Optional()}
//	}
type Schema struct{}

var schemaType = reflect.TypeFor[Schema]()

// where holds the places of a resource's declaration: its Fields method, and each field by name (the last, when a name is repeated).
type where struct {
	fields pos
	field  map[string]pos
}

// at is the error for text msg of the resource and field it is about, led by the place of the field, or of the Fields method.
func (w where) at(field, msg string) error {
	p, ok := w.field[field]
	if !ok {
		p = w.fields
	}
	if p.file == "" {
		return errors.New("z0: " + msg)
	}
	return errors.New(p.String() + ": " + msg)
}

// resources makes the resources of the declared schema types. It returns all the errors at once, one per problem, each led by the
// file and line where its field is declared.
func resources(schemas []any) ([]model.Resource, error) {
	if len(schemas) == 0 {
		return nil, errors.New("z0: no schema: pass the generated list, z0.Run(schema.All)")
	}
	var rs []model.Resource
	var own [][]error // the errors of each schema, so the output follows the order of the declarations
	wheres := map[string]where{}
	index := map[string]int{} // the schema of each resource name, the last when it is declared twice
	for i, s := range schemas {
		r, w, err := resourceOf(s)
		own = append(own, []error{err})
		if r.Name != "" {
			rs = append(rs, r)
			wheres[r.Name], index[r.Name] = w, i
		}
	}
	for _, p := range model.Problems(model.ValidateAll(rs)) {
		i := index[p.Resource]
		own[i] = append(own[i], wheres[p.Resource].at(p.Field, p.Msg))
	}
	var errs []error
	for _, e := range own {
		errs = append(errs, e...)
	}
	return rs, errors.Join(errs...)
}

// resourceOf makes the resource of one schema type; its errors are those of the type and of its builders, not yet those of validation.
// A resource with no name is one the type could not give.
func resourceOf(s any) (model.Resource, where, error) {
	t := reflect.TypeOf(s)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || t.Name() == "" {
		return model.Resource{}, where{}, fmt.Errorf("z0: schema %T: want a named struct type that embeds z0.Schema", s)
	}
	name := t.Name()
	embeds := false
	for f := range t.Fields() {
		embeds = embeds || f.Anonymous && f.Type == schemaType
	}
	if !embeds {
		return model.Resource{}, where{}, fmt.Errorf("z0: schema %s: it does not embed z0.Schema", name)
	}
	v := reflect.New(t).Interface() // the zero value, so a method of either receiver is found
	d, ok := v.(interface{ Fields() []Field })
	if !ok {
		return model.Resource{}, where{}, fmt.Errorf("z0: schema %s: it has no Fields() []z0.Field method", name)
	}
	r := model.Resource{Name: snake(name), Plural: rules.Pluralize(snake(name))}
	if p, ok := v.(interface{ Plural() string }); ok {
		r.Plural = p.Plural()
	}
	w := where{fields: fieldsPos(t), field: map[string]pos{}}
	var errs []error
	fields := d.Fields()
	if len(fields) == 0 {
		errs = append(errs, w.at("", fmt.Sprintf("resource %q: Fields() returned no field", r.Name)))
	}
	for i, f := range fields {
		if f == nil {
			errs = append(errs, w.at("", fmt.Sprintf("resource %q: field %d is nil", r.Name, i)))
			continue
		}
		mf, p, err := f.build()
		if p.file != "" {
			w.field[mf.Name] = p
		}
		if err != nil {
			errs = append(errs, w.at(mf.Name, fmt.Sprintf("resource %q: field %q: %v", r.Name, mf.Name, err)))
			continue
		}
		r.Fields = append(r.Fields, mf)
	}
	return r, w, errors.Join(errs...)
}

// fieldsPos is where the Fields method of t is declared.
func fieldsPos(t reflect.Type) pos {
	m, ok := t.MethodByName("Fields")
	if !ok {
		m, ok = reflect.PointerTo(t).MethodByName("Fields")
	}
	if !ok {
		return pos{}
	}
	pc := m.Func.Pointer()
	file, line := runtime.FuncForPC(pc).FileLine(pc)
	return pos{file, line}
}

// snake is ent's rule (entc/gen/func.go), copied so a name does not change with a library: APIKey is api_key, UserID is user_id.
func snake(s string) string {
	var (
		j int
		b strings.Builder
	)
	for i := 0; i < len(s); i++ {
		r := rune(s[i])
		// A '_' goes before an upper-case letter that is not at the start or the end when the one before it is lower-case
		// ("UserInfo"), or when the next is lower-case and the previous is a letter ("HTTPServer").
		if i > 0 && i < len(s)-1 && unicode.IsUpper(r) {
			if unicode.IsLower(rune(s[i-1])) ||
				j != i-1 && unicode.IsLower(rune(s[i+1])) && unicode.IsLetter(rune(s[i-1])) {
				j = i
				b.WriteString("_")
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// rules is ent's ruleset (person is people, child is children). Its rules match lower case only, so it pluralizes the snake name.
var rules = inflect.NewDefaultRuleset()
