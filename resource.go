package z0

import (
	"fmt"
	"regexp"
	"strings"
)

type Resource struct {
	Name   string // "order"
	Plural string // "orders", used for URL
	Fields []Field
}

// ident is the one rule for every name that reaches a URL, a spec or a SQL
// identifier; 40 bytes leave room under PostgreSQL's 63 for the suffixes z0 adds.
var ident = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// futureOps are the suffixes of filter operators z0 may add (in, not equal,
// is null, prefix, contains). A filtered field may not end in one, so adding the
// operator later cannot turn a field that exists into a clash.
var futureOps = []string{"_in", "_ne", "_null", "_prefix", "_contains"}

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
		if f.Filter {
			for _, suffix := range futureOps {
				if strings.HasSuffix(f.Name, suffix) {
					return fmt.Errorf("resource %q: field %q cannot be filtered: names ending in %s are kept for filter operators z0 may add", r.Name, f.Name, suffix)
				}
			}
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
		if strings.HasPrefix(r.Plural, "z0_") {
			return fmt.Errorf("resource %q: a plural may not start with z0_, which z0 keeps for its own tables", r.Name)
		}
		if names[r.Name] || plurals[r.Plural] {
			return fmt.Errorf("resource %q: name or plural %q already used", r.Name, r.Plural)
		}
		names[r.Name], plurals[r.Plural] = true, true
	}
	taken := map[string]bool{} // tables and indexes share one namespace in PostgreSQL
	for _, r := range rs {
		taken[r.Plural] = true
	}
	for _, r := range rs {
		for _, u := range r.UniqueIndexes() {
			if taken[u.Name] {
				return fmt.Errorf("resource %q: the unique index %q of field %q has the name of a table or another index", r.Name, u.Name, u.Field)
			}
			taken[u.Name] = true
		}
	}
	return nil
}
