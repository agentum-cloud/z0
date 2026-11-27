package z0

import (
	"fmt"
	"regexp"
)

type Resource struct {
	Name   string // "order"
	Plural string // "orders", used for URL
	Fields []Field
}

// ident is the one rule for every name that reaches a URL, a spec or a SQL\n// identifier; 40 bytes leave room under PostgreSQL's 63 for the suffixes z0 adds.
var ident = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// Validate returns the first problem found in r, or nil.
func (r Resource) Validate() error {
	if !ident.MatchString(r.Name) {
		return fmt.Errorf("resource name %q must match %s", r.Name, ident)
	}
	if !ident.MatchString(r.Plural) {
		return fmt.Errorf("resource %q: plural %q must match %s", r.Name, r.Plural, ident)
	}
	seen := map[string]bool{}
	for _, sf := range systemFields { // added by z0
		seen[sf.name] = true
	}
	for _, f := range r.Fields {
		if !ident.MatchString(f.Name) {
			return fmt.Errorf("resource %q: field name %q must match %s", r.Name, f.Name, ident)
		}
		if seen[f.Name] {
			return fmt.Errorf("resource %q: field %q is duplicated or reserved", r.Name, f.Name)
		}
		seen[f.Name] = true
		if _, ok := types[f.Type]; !ok {
			return fmt.Errorf("resource %q: field %q has unknown type %d", r.Name, f.Name, f.Type)
		}
		if f.Sort && !(ordered(f.Type) && f.Required) {
			return fmt.Errorf("resource %q: field %q cannot be sorted: Sort needs a Required Int or Time field", r.Name, f.Name)
		}
		if f.Unique && len(types[f.Type].columns) != 1 {
			return fmt.Errorf("resource %q: field %q cannot be Unique: its type spans several columns", r.Name, f.Name)
		}
		if f.Filter && len(types[f.Type].columns) != 1 {
			return fmt.Errorf("resource %q: field %q cannot be filtered: its type spans several columns", r.Name, f.Name)
		}
	}
	params := map[string]bool{}
	for _, name := range reservedParams {
		params[name] = true
	}
	for _, p := range filterParams(r) {
		if params[p.Name] {
			return fmt.Errorf("resource %q: filter parameter %q is used twice or is reserved (rename a field)", r.Name, p.Name)
		}
		params[p.Name] = true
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
