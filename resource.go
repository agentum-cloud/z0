package z0

import (
	"fmt"
	"regexp"
)

type Type int

const (
	String Type = iota
	Int
	Bool
	Time
	Email
)

// typeSchemas is the one list of valid types and their JSON schema; Validate
// and OpenAPI both read it, so a new Type is added in one place.
var typeSchemas = map[Type]map[string]any{
	String: {"type": "string"},
	Int:    {"type": "integer", "format": "int64"},
	Bool:   {"type": "boolean"},
	Time:   {"type": "string", "format": "date-time"},
	Email:  {"type": "string", "format": "email"},
}

type Field struct {
	Name     string
	Type     Type
	Required bool
}

type Resource struct {
	Name   string // "order"
	Plural string // "orders", used for URL
	Fields []Field
}

// ident is the one rule for every name that reaches a URL or a spec.
var ident = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Validate returns the first problem found in r, or nil.
func (r Resource) Validate() error {
	if !ident.MatchString(r.Name) {
		return fmt.Errorf("resource name %q must match %s", r.Name, ident)
	}
	if !ident.MatchString(r.Plural) {
		return fmt.Errorf("resource %q: plural %q must match %s", r.Name, r.Plural, ident)
	}
	seen := map[string]bool{"id": true} // id is added by z0
	for _, f := range r.Fields {
		if !ident.MatchString(f.Name) {
			return fmt.Errorf("resource %q: field name %q must match %s", r.Name, f.Name, ident)
		}
		if seen[f.Name] {
			return fmt.Errorf("resource %q: field %q is duplicated or reserved", r.Name, f.Name)
		}
		seen[f.Name] = true
		if _, ok := typeSchemas[f.Type]; !ok {
			return fmt.Errorf("resource %q: field %q has unknown type %d", r.Name, f.Name, f.Type)
		}
	}
	return nil
}

// validateAll checks every resource and that names and plurals are unique.
func validateAll(rs []Resource) error {
	names, plurals := map[string]bool{}, map[string]bool{}
	for _, r := range rs {
		if err := r.Validate(); err != nil {
			return err
		}
		if names[r.Name] || plurals[r.Plural] {
			return fmt.Errorf("resource %q: name or plural %q already used", r.Name, r.Plural)
		}
		names[r.Name], plurals[r.Plural] = true, true
	}
	return nil
}
