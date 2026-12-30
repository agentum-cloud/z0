// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The fault codes of a table besides those of core's reader (condition.FaultInvalidJSON, FaultDuplicateKey, FaultUnknownKey,
// FaultWrongType): every fault of a table is a condition.Fault, in a *condition.Error.
const (
	FaultRequired      = "required"
	FaultBadValue      = "bad_value"
	FaultTooLong       = "too_long"
	FaultTooMany       = "too_many"
	FaultUnknownName   = "unknown_name"
	FaultKindMismatch  = "kind_mismatch"
	FaultTooManyFaults = "too_many_faults"

	FaultFlowRefMisplaced = "flow_ref_misplaced" // {"flow": name} off the places a table may name a flow
	FaultUnknownFlow      = "unknown_flow"       // a flow no live flow the caller may read is named so
)

// faults are the faults of one table, each at its JSON Pointer: at most condition.MaxFaults, then one that says so, and nothing further.
type faults []condition.Fault

func (f *faults) add(ptr, code, format string, args ...any) {
	switch n := len(*f); {
	case n < condition.MaxFaults:
		*f = append(*f, condition.Fault{Field: ptr, Code: code, Detail: fmt.Sprintf(format, args...)})
	case n == condition.MaxFaults:
		*f = append(*f, condition.Fault{Code: FaultTooManyFaults, Detail: fmt.Sprintf("more than %d faults: the rest are not listed", condition.MaxFaults)})
	}
}

func (f faults) err() error {
	if len(f) == 0 {
		return nil
	}
	return &condition.Error{Faults: f}
}

// bytes is the JSON of a value.
func bytesOf(v condition.JSON) []byte {
	b, _ := json.Marshal(anyOf(v))
	return b
}

// anyOf is a value as Go values, the numbers as written.
func anyOf(v condition.JSON) any {
	switch v.Kind {
	case condition.ObjectValue:
		m := make(map[string]any, len(v.Members))
		for _, e := range v.Members {
			m[e.Name] = anyOf(e.Value)
		}
		return m
	case condition.ArrayValue:
		a := make([]any, len(v.Elems))
		for i, e := range v.Elems {
			a[i] = anyOf(e)
		}
		return a
	case condition.StringValue:
		return v.Str
	case condition.NumberValue:
		return json.Number(v.Str)
	case condition.BoolValue:
		return v.Bool
	}
	return nil
}

// obj reads the members of one object and reports, at done, any it was not asked for.
type obj struct {
	f    *faults
	ptr  string
	v    condition.JSON
	seen map[string]bool
}

func object(f *faults, v condition.JSON, ptr string) *obj {
	if v.Kind != condition.ObjectValue {
		f.add(ptr, condition.FaultWrongType, "an object is expected, not %s", v.Kind)
		return nil
	}
	return &obj{f: f, ptr: ptr, v: v, seen: map[string]bool{}}
}

func (o *obj) get(name string) (condition.JSON, string, bool) {
	o.seen[name] = true
	for _, m := range o.v.Members {
		if m.Name == name {
			return m.Value, o.ptr + "/" + model.PointerToken(name), true
		}
	}
	return condition.JSON{}, o.ptr + "/" + model.PointerToken(name), false
}

func (o *obj) done() {
	for _, m := range o.v.Members {
		if !o.seen[m.Name] {
			o.f.add(o.ptr+"/"+model.PointerToken(m.Name), condition.FaultUnknownKey, "the document has no member %q here", m.Name)
		}
	}
}

// str reads a required string of min..max characters; a missing member is a fault.
func (o *obj) str(name string, min, max int) string {
	v, p, ok := o.get(name)
	if !ok {
		o.f.add(p, FaultRequired, "%q is required", name)
		return ""
	}
	if v.Kind != condition.StringValue {
		o.f.add(p, condition.FaultWrongType, "a string is expected, not %s", v.Kind)
		return ""
	}
	if n := len([]rune(v.Str)); n < min || n > max {
		o.f.add(p, FaultTooLong, "%d to %d characters are expected, not %d", min, max, n)
	}
	return v.Str
}

// enum reads a required string that is one of values.
func (o *obj) enum(name string, values ...string) string {
	s := o.str(name, 0, 64)
	if s != "" && !slices.Contains(values, s) {
		_, p, _ := o.get(name)
		o.f.add(p, FaultBadValue, "%q is none of %s", s, strings.Join(values, ", "))
	}
	return s
}

// strs reads an array of strings: each of 1..max characters, at most limit of them, none twice.
func (o *obj) strs(name string, required bool, limit, max int) ([]string, bool) {
	v, p, ok := o.get(name)
	if !ok {
		if required {
			o.f.add(p, FaultRequired, "%q is required", name)
		}
		return nil, false
	}
	if v.Kind != condition.ArrayValue {
		o.f.add(p, condition.FaultWrongType, "an array is expected, not %s", v.Kind)
		return nil, true
	}
	if len(v.Elems) > limit {
		o.f.add(p, FaultTooMany, "at most %d items are expected, not %d", limit, len(v.Elems))
	}
	out := []string{}
	for i, e := range v.Elems {
		ep := fmt.Sprintf("%s/%d", p, i)
		switch {
		case e.Kind != condition.StringValue:
			o.f.add(ep, condition.FaultWrongType, "a string is expected, not %s", e.Kind)
		case e.Str == "" || len([]rune(e.Str)) > max:
			o.f.add(ep, FaultTooLong, "1 to %d characters are expected", max)
		case slices.Contains(out, e.Str):
			o.f.add(ep, condition.FaultDuplicateKey, "%q is listed twice: a list is a set", e.Str)
		default:
			out = append(out, e.Str)
		}
	}
	return out, true
}
