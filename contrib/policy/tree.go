// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Fault is one thing wrong with a document: where (a JSON Pointer), a stable code and a detail.
type Fault struct {
	Pointer string `json:"pointer"`
	Code    string `json:"code"`
	Detail  string `json:"detail"`
}

// Error is every fault of a document, in the order they were found. A document with a fault is refused whole.
type Error struct{ Faults []Fault }

func (e *Error) Error() string {
	parts := make([]string, len(e.Faults))
	for i, f := range e.Faults {
		parts[i] = fmt.Sprintf("%s: %s (%s)", f.Pointer, f.Detail, f.Code)
	}
	return "policy document: " + strings.Join(parts, "; ")
}

// The fault codes of a document.
const (
	FaultSyntax        = "syntax"
	FaultWrongType     = "wrong_type"
	FaultRequired      = "required"
	FaultUnknown       = "unknown_member"
	FaultDuplicate     = "duplicate_member"
	FaultDuplicateKey  = "duplicate_key"
	FaultBadValue      = "bad_value"
	FaultTooLong       = "too_long"
	FaultTooMany       = "too_many"
	FaultUnknownName   = "unknown_name"
	FaultKind          = "kind_mismatch"
	FaultTooManyFaults = "too_many_faults"
)

type faults []Fault

// MaxFaults is how many faults an *[Error] lists: a document with more has the last one say so, and nothing further is kept.
const MaxFaults = 100

func (f *faults) add(ptr, code, format string, args ...any) {
	switch n := len(*f); {
	case n < MaxFaults:
		*f = append(*f, Fault{Pointer: ptr, Code: code, Detail: fmt.Sprintf(format, args...)})
	case n == MaxFaults:
		*f = append(*f, Fault{Pointer: "", Code: FaultTooManyFaults, Detail: fmt.Sprintf("more than %d faults: the rest are not listed", MaxFaults)})
	}
}

func (f faults) err() error {
	if len(f) == 0 {
		return nil
	}
	return &Error{Faults: f}
}

// esc is a member name as a JSON Pointer token.
func esc(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1") }

type jk byte

const (
	kObj jk = iota
	kArr
	kStr
	kNum
	kBool
	kNull
)

func (k jk) String() string {
	return [...]string{"an object", "an array", "a string", "a number", "a boolean", "null"}[k]
}

type member struct {
	name string
	v    jv
}

// jv is one JSON value read with its member order and no duplicate name: the tree the decoder walks, so that every fault has a pointer.
type jv struct {
	k   jk
	mem []member
	arr []jv
	s   string
	n   json.Number
	b   bool
}

const maxDepth = 32 // ponytail: a document deeper than this is not one: nothing legal nests past 7

var errDepth = errors.New("nested too deep")

func readTree(data []byte) (jv, *Fault) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var dup *Fault
	v, err := readValue(dec, 0, "", &dup)
	if err == nil {
		if _, e := dec.Token(); !errors.Is(e, io.EOF) {
			err = errors.New("data after the document")
		}
	}
	if dup != nil {
		return jv{}, dup
	}
	if err != nil {
		return jv{}, &Fault{Pointer: "", Code: FaultSyntax, Detail: err.Error()}
	}
	return v, nil
}

func readValue(dec *json.Decoder, depth int, ptr string, dup **Fault) (jv, error) {
	if depth > maxDepth {
		return jv{}, errDepth
	}
	t, err := dec.Token()
	if err != nil {
		return jv{}, err
	}
	switch t := t.(type) {
	case json.Delim:
		if t == '{' {
			v := jv{k: kObj}
			seen := map[string]bool{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return jv{}, err
				}
				name, _ := kt.(string)
				if seen[name] && *dup == nil {
					*dup = &Fault{Pointer: ptr + "/" + esc(name), Code: FaultDuplicate, Detail: "the member name is repeated"}
				}
				seen[name] = true
				m, err := readValue(dec, depth+1, ptr+"/"+esc(name), dup)
				if err != nil {
					return jv{}, err
				}
				v.mem = append(v.mem, member{name, m})
			}
			_, err := dec.Token()
			return v, err
		}
		v := jv{k: kArr}
		for dec.More() {
			m, err := readValue(dec, depth+1, fmt.Sprintf("%s/%d", ptr, len(v.arr)), dup)
			if err != nil {
				return jv{}, err
			}
			v.arr = append(v.arr, m)
		}
		_, err := dec.Token()
		return v, err
	case string:
		return jv{k: kStr, s: t}, nil
	case json.Number:
		return jv{k: kNum, n: t}, nil
	case bool:
		return jv{k: kBool, b: t}, nil
	}
	return jv{k: kNull}, nil
}

// obj reads the members of one object and reports, at done, any it was not asked for.
type obj struct {
	f    *faults
	ptr  string
	v    jv
	seen map[string]bool
}

func object(f *faults, v jv, ptr string) *obj {
	if v.k != kObj {
		f.add(ptr, FaultWrongType, "an object is expected, not %s", v.k)
		return nil
	}
	return &obj{f: f, ptr: ptr, v: v, seen: map[string]bool{}}
}

func (o *obj) get(name string) (jv, string, bool) {
	o.seen[name] = true
	for _, m := range o.v.mem {
		if m.name == name {
			return m.v, o.ptr + "/" + name, true
		}
	}
	return jv{}, o.ptr + "/" + name, false
}

func (o *obj) done() {
	for _, m := range o.v.mem {
		if !o.seen[m.name] {
			o.f.add(o.ptr+"/"+esc(m.name), FaultUnknown, "the document has no member %q here", m.name)
		}
	}
}

// str reads a string of min..max characters; a missing required member is a fault.
func (o *obj) str(name string, required bool, min, max int) string {
	v, p, ok := o.get(name)
	if !ok {
		if required {
			o.f.add(p, FaultRequired, "%q is required", name)
		}
		return ""
	}
	if v.k != kStr {
		o.f.add(p, FaultWrongType, "a string is expected, not %s", v.k)
		return ""
	}
	if n := len([]rune(v.s)); n < min || n > max {
		o.f.add(p, FaultTooLong, "%d to %d characters are expected, not %d", min, max, n)
	}
	return v.s
}

func (o *obj) boolean(name string) bool {
	v, p, ok := o.get(name)
	if !ok {
		return false
	}
	if v.k != kBool {
		o.f.add(p, FaultWrongType, "a boolean is expected, not %s", v.k)
	}
	return v.b
}

// enum reads a string that is one of values ("" when absent).
func (o *obj) enum(name string, required bool, values ...string) string {
	s := o.str(name, required, 0, 64)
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
	if v.k != kArr {
		o.f.add(p, FaultWrongType, "an array is expected, not %s", v.k)
		return nil, true
	}
	if len(v.arr) > limit {
		o.f.add(p, FaultTooMany, "at most %d items are expected, not %d", limit, len(v.arr))
	}
	out := []string{}
	for i, e := range v.arr {
		ep := fmt.Sprintf("%s/%d", p, i)
		switch {
		case e.k != kStr:
			o.f.add(ep, FaultWrongType, "a string is expected, not %s", e.k)
		case e.s == "" || len([]rune(e.s)) > max:
			o.f.add(ep, FaultTooLong, "1 to %d characters are expected", max)
		case slices.Contains(out, e.s):
			o.f.add(ep, FaultDuplicateKey, "%q is listed twice: a list is a set", e.s)
		default:
			out = append(out, e.s)
		}
	}
	return out, true
}

func (o *obj) integer(name string, required bool, min, max int) int {
	v, p, ok := o.get(name)
	if !ok {
		if required {
			o.f.add(p, FaultRequired, "%q is required", name)
		}
		return 0
	}
	if v.k != kNum {
		o.f.add(p, FaultWrongType, "a number is expected, not %s", v.k)
		return 0
	}
	n, err := v.n.Int64()
	if err != nil || n < int64(min) || n > int64(max) {
		o.f.add(p, FaultBadValue, "a whole number from %d to %d is expected", min, max)
		return 0
	}
	return int(n)
}
