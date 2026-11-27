package z0

import (
	"errors"
	"fmt"
	"reflect"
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

// resources makes the resources of the declared schema types, all errors at once, each naming its type.
func resources(schemas []any) ([]model.Resource, error) {
	if len(schemas) == 0 {
		return nil, errors.New("z0: no schema: pass the generated list, z0.Run(schema.All)")
	}
	var rs []model.Resource
	var errs []error
	for _, s := range schemas {
		r, err := resourceOf(s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		rs = append(rs, r)
	}
	if len(errs) == 0 {
		if err := model.ValidateAll(rs); err != nil {
			errs = append(errs, fmt.Errorf("z0: %w", err))
		}
	}
	return rs, errors.Join(errs...)
}

func resourceOf(s any) (model.Resource, error) {
	t := reflect.TypeOf(s)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || t.Name() == "" {
		return model.Resource{}, fmt.Errorf("z0: schema %T: want a named struct type that embeds z0.Schema", s)
	}
	name := t.Name()
	embeds := false
	for f := range t.Fields() {
		embeds = embeds || f.Anonymous && f.Type == schemaType
	}
	if !embeds {
		return model.Resource{}, fmt.Errorf("z0: schema %s: it does not embed z0.Schema", name)
	}
	v := reflect.New(t).Interface() // the zero value, so a method of either receiver is found
	d, ok := v.(interface{ Fields() []Field })
	if !ok {
		return model.Resource{}, fmt.Errorf("z0: schema %s: it has no Fields() []z0.Field method", name)
	}
	r := model.Resource{Name: snake(name), Plural: rules.Pluralize(snake(name))}
	if p, ok := v.(interface{ Plural() string }); ok {
		r.Plural = p.Plural()
	}
	var errs []error
	fields := d.Fields()
	if len(fields) == 0 {
		errs = append(errs, fmt.Errorf("z0: schema %s: Fields() returned no field", name))
	}
	for i, f := range fields {
		if f == nil {
			errs = append(errs, fmt.Errorf("z0: schema %s: field %d is nil", name, i))
			continue
		}
		mf, err := f.build()
		if err != nil {
			errs = append(errs, fmt.Errorf("z0: schema %s: %w", name, err))
			continue
		}
		r.Fields = append(r.Fields, mf)
	}
	if len(errs) == 0 {
		if err := r.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("z0: schema %s: %w", name, err))
		}
	}
	return r, errors.Join(errs...)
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
