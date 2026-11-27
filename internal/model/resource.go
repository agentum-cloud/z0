// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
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

// Problem is one fault of a declaration. Resource and Field say where (Field is "" for a fault of the resource), and Error is
// the whole text, which names both.
type Problem struct {
	Resource, Field string
	Msg             string
}

func (p *Problem) Error() string { return p.Msg }

// Problems returns the faults inside err, which Validate and ValidateAll return as an errors.Join of them, in order.
func Problems(err error) (ps []*Problem) {
	switch e := err.(type) {
	case nil:
	case *Problem:
		ps = append(ps, e)
	case interface{ Unwrap() []error }:
		for _, x := range e.Unwrap() {
			ps = append(ps, Problems(x)...)
		}
	}
	return ps
}

func bad(resource, field, format string, args ...any) *Problem {
	return &Problem{Resource: resource, Field: field, Msg: fmt.Sprintf(format, args...)}
}

// Validate returns every problem found in r as an errors.Join of *Problem, or nil.
func (r Resource) Validate() error {
	ps := r.check()
	errs := make([]error, len(ps))
	for i, p := range ps {
		errs[i] = p
	}
	return errors.Join(errs...)
}

func (r Resource) check() (ps []*Problem) {
	if !ident.MatchString(r.Name) {
		ps = append(ps, bad(r.Name, "", "resource name %q must match %s", r.Name, ident))
	}
	if !ident.MatchString(r.Plural) {
		ps = append(ps, bad(r.Name, "", "resource %q: plural %q must match %s", r.Name, r.Plural, ident))
	}
	seen := map[string]bool{}
	for _, sf := range SystemFields { // added by z0
		seen[sf.Name] = true
	}
	var sound []Field // the fields with no problem
	for _, f := range r.Fields {
		n := len(ps)
		switch {
		case !ident.MatchString(f.Name):
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field name %q must match %s", r.Name, f.Name, ident))
		case seen[f.Name]:
			ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is duplicated or reserved", r.Name, f.Name))
		default:
			seen[f.Name] = true
			if _, ok := Types[f.Type]; !ok {
				ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q has unknown type %d", r.Name, f.Name, f.Type))
			} else if err := f.validateRules(); err != nil {
				ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q: %v", r.Name, f.Name, err))
			} else {
				if f.Sort && (!ordered(f.Type) || f.Optional) {
					ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q cannot be sorted: Sort needs an Int or Time field that is not Optional", r.Name, f.Name))
				}
				if f.indexedLong() {
					ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q is a String with Filter, Sort or Unique, so it needs MaxLen(%d) or less: an index entry holds 2,704 bytes and a character takes up to 4", r.Name, f.Name, MaxIndexed))
				}
				for _, suffix := range futureOps {
					if f.Filter && strings.HasSuffix(f.Name, suffix) {
						ps = append(ps, bad(r.Name, f.Name, "resource %q: field %q cannot be filtered: names ending in %s are kept for filter operators z0 may add", r.Name, f.Name, suffix))
						break
					}
				}
			}
		}
		if len(ps) == n {
			sound = append(sound, f)
		}
	}
	// the filter parameters are made from sound fields only
	params := map[string]bool{}
	for _, name := range reservedParams {
		params[name] = true
	}
	for _, p := range FilterParams(Resource{Fields: sound}) {
		if params[p.Name] {
			ps = append(ps, bad(r.Name, p.Field, "resource %q: filter parameter %q is used twice or is reserved (rename a field)", r.Name, p.Name))
		}
		params[p.Name] = true
	}
	return ps
}

// ValidateAll checks every resource and that names and plurals are unique. It returns every problem as an errors.Join of *Problem, in
// the order of the declarations: a problem of one resource does not hide another's.
func ValidateAll(rs []Resource) error {
	var ps []*Problem
	names, plurals := map[string]bool{}, map[string]bool{}
	ok := make([]bool, len(rs))
	for i, r := range rs {
		own := r.check()
		ps = append(ps, own...)
		ok[i] = len(own) == 0
		if strings.HasPrefix(r.Plural, "z0_") {
			ps = append(ps, bad(r.Name, "", "resource %q: a plural may not start with z0_, which z0 keeps for its own tables", r.Name))
			ok[i] = false
		}
		if names[r.Name] || plurals[r.Plural] {
			ps = append(ps, bad(r.Name, "", "resource %q: name or plural %q already used", r.Name, r.Plural))
			ok[i] = false
		}
		names[r.Name], plurals[r.Plural] = true, true
	}
	taken := map[string]bool{} // tables and indexes share one namespace in PostgreSQL
	for _, r := range rs {
		taken[r.Plural] = true
	}
	for i, r := range rs {
		if !ok[i] { // the indexes come from sound fields only
			continue
		}
		for _, ix := range r.Table().Indexes {
			if taken[ix.Name] {
				ps = append(ps, bad(r.Name, "", "resource %q: the index %q has the name of a table or another index (rename a field)", r.Name, ix.Name))
			}
			taken[ix.Name] = true
		}
	}
	errs := make([]error, len(ps))
	for i, p := range ps {
		errs[i] = p
	}
	return errors.Join(errs...)
}
