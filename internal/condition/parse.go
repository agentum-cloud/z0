// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package condition is a condition written as data: a tree of z0's own filter nodes (Eq, In, Gt, Gte, Lt, Lte, Any, All) in
// JSON, whose values may be references to a run, offsets of an instant, arithmetic, and named inputs that read an aggregate of another resource. It parses and writes that JSON; a later step turns a
// condition into an ordinary filter, which the engine's one evaluator judges.
//
// A document is read in bounded steps: its size is checked before any decoding, its raw nesting and the members of an object are
// counted while tokens are read, and a path string is built only when a fault is recorded, so a hostile document is refused fast
// with bounded allocation.
package condition

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/agentum-cloud/z0/internal/model"
)

// The bounds of a document. A condition's tree is cut off at the depth and node counts of a scope (model.MaxScopeDepth,
// MaxScopeNodes; the aggregates are bounded when the scope is built, model.MaxScopeAggregates: a condition that passes them is one
// Resource.Scope accepts, which counts an aggregate or a list written several times once); a list holds at most MaxIn values, so a
// tree is bounded by cost (MaxScopeNodes is not a parameter count; the store counts the parameters of a statement before it sends it).
const (
	MaxBytes      = 256 << 10 // the most bytes of a document, checked before any decoding
	MaxRawDepth   = 40        // the most levels of arrays and objects of a document, the top one counted
	MaxMembers    = 16        // the most members of one object read: z0's grammar has at most four
	MaxArray      = 256       // the most elements of a list read: an in holds 200, a group 64; the rows of a table read by Read only by MaxBytes
	MaxStringLen  = 1024      // the most bytes of a string value or a name
	MaxNumberLen  = 1000      // the most bytes of a number as written (numeric holds 1,000 digits)
	MaxFaults     = 100       // faults one document reports
	maxPointerLen = 1024      // the most bytes of a pointer in a fault
	maxTokenLen   = 256       // the most bytes of one member name in a pointer
)

// Fault is one place of a document that fails: Field is a JSON Pointer (RFC 6901) to it ("" is the document), Code is stable and
// Detail is for a person. The JSON of a Fault is an item of the errors of a 400 invalid_record.
type Fault struct {
	Field  string `json:"field,omitempty"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// Error is every fault of a document, at most 100 of them, in document order.
type Error struct{ Faults []Fault }

func (e *Error) Error() string {
	if len(e.Faults) == 0 {
		return "condition: invalid"
	}
	f := e.Faults[0]
	s := fmt.Sprintf("condition: %s at %q: %s", f.Code, f.Field, f.Detail)
	if n := len(e.Faults) - 1; n > 0 {
		s += fmt.Sprintf(" (and %d more)", n)
	}
	return s
}

// MarshalJSON writes the faults as the errors of a problem body: {"errors":[{"field":...,"code":...,"detail":...}]}.
func (e *Error) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"errors":[`)
	for i, f := range e.Faults {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{`)
		if f.Field != "" {
			b.WriteString(`"field":` + quote(f.Field) + `,`)
		}
		b.WriteString(`"code":` + quote(f.Code) + `,"detail":` + quote(f.Detail) + `}`)
	}
	b.WriteString(`]}`)
	return b.Bytes(), nil
}

// The codes of a parse fault.
const (
	FaultInvalidJSON        = "invalid_json"        // not one JSON value, or not UTF-8, or data after it
	FaultTooLarge           = "too_large"           // more bytes than MaxBytes, a longer string or number than allowed
	FaultTooDeep            = "too_deep"            // nested deeper than a scope (groups) or than MaxRawDepth (raw JSON)
	FaultTooManyNodes       = "too_many_nodes"      // more conditions than a scope holds
	FaultTooManyMembers     = "too_many_members"    // an object of more than MaxMembers members
	FaultDuplicateKey       = "duplicate_key"       // one member name twice in one object
	FaultUnknownKey         = "unknown_key"         // a member the grammar does not have
	FaultTwoOperators       = "two_operators"       // a node with more than one operator or group
	FaultMissingOp          = "missing_operator"    // a node with none
	FaultMissingField       = "missing_field"       // an atom without its field, or an aggregate without its resource or field
	FaultEmptyGroup         = "empty_group"         // an all or an any with no member
	FaultEmptyList          = "empty_list"          // an in with no value
	FaultListTooLong        = "list_too_long"       // an in of more than MaxIn values
	FaultWrongType          = "wrong_type"          // a member of the wrong JSON type
	FaultNotScalar          = "value_not_scalar"    // a value that is an object (not a ref or a now), a list or null
	FaultBadReference       = "bad_reference"       // a reference that is not $slot.field or $steps.name.field
	FaultBadDuration        = "bad_duration"        // a now offset that is not a fixed duration of h, m and s
	FaultCalendarUnit       = "calendar_unit"       // a now offset with a day, a week, a month or a year
	FaultBadName            = "bad_name"            // a field, resource, slot or step name that is not an identifier
	FaultForbiddenCharacter = "forbidden_character" // a string with a NUL character
)

// seg is one step of a path: a member name or an array index.
type seg struct {
	name string
	idx  int
	key  bool
}

// faults collects the faults of one document; path is the position being read, kept as segments and written out only by add.
type faults struct {
	list  []Fault
	path  []seg
	table bool // read by Read: the top "rows" list is bounded by MaxBytes only
	saved bool // read by ReadSaved: MaxBytes was measured when the document was saved
}

func (f *faults) push(name string) { f.path = append(f.path, seg{name: name, key: true}) }
func (f *faults) pushIdx(i int)    { f.path = append(f.path, seg{idx: i}) }
func (f *faults) pop()             { f.path = f.path[:len(f.path)-1] }
func (f *faults) full() bool       { return len(f.list) >= MaxFaults }

// pointer writes the pointer of the path and extra (a member name below it, "" for none), cut to maxPointerLen at a character boundary.
func (f *faults) pointer(extra string, hasExtra bool) string {
	var b strings.Builder
	w := func(s seg) {
		b.WriteByte('/')
		if s.key {
			b.WriteString(model.PointerToken(cut(s.name, maxTokenLen)))
		} else {
			fmt.Fprint(&b, s.idx)
		}
	}
	for _, s := range f.path {
		if b.Len() > maxPointerLen {
			break
		}
		w(s)
	}
	if hasExtra && b.Len() <= maxPointerLen {
		w(seg{name: extra, key: true})
	}
	return cut(b.String(), maxPointerLen)
}

// add records a fault at the current path; at the cap it is dropped, and no string is built.
func (f *faults) add(code, format string, args ...any) {
	if f.full() {
		return
	}
	f.list = append(f.list, Fault{f.pointer("", false), code, cut(fmt.Sprintf(format, args...), 512)})
}

// addAt is add at the member name below the current path (a key that has no value read yet).
func (f *faults) addAt(name, code, format string, args ...any) {
	if f.full() {
		return
	}
	f.list = append(f.list, Fault{f.pointer(name, true), code, cut(fmt.Sprintf(format, args...), 512)})
}

func (f *faults) err() error {
	if len(f.list) == 0 {
		return nil
	}
	return &Error{Faults: f.list}
}

// cut is s cut to at most n bytes, not in the middle of a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func quote(s string) string {
	b, _ := marshalString(s)
	return string(b)
}

// JSONKind is the kind of a JSON value Read gives.
type JSONKind uint8

const (
	NullValue JSONKind = iota
	BoolValue
	NumberValue
	StringValue
	ObjectValue
	ArrayValue
)

// JSON is a JSON value as read: its members in document order.
type JSON struct {
	Kind    JSONKind
	Str     string // a string, or a number as written
	Bool    bool
	Members []Member
	Elems   []JSON
}

// Member is one member of an object, as written.
type Member struct {
	Name  string
	Value JSON
}

func (k JSONKind) String() string {
	return [...]string{"null", "a boolean", "a number", "a string", "an object", "a list"}[k]
}

// Read reads one JSON document of data under the bounds of a condition (MaxBytes, MaxRawDepth, MaxMembers, MaxArray, MaxStringLen,
// MaxNumberLen), the one reader of a document of z0 (a condition, a decision table): a tree with the members in document order. The
// "rows" of the top object are bounded by MaxBytes alone: a permission table has no row limit (a value table counts its own). A
// repeated member is a fault at the second, whose value is skipped, and the reading goes on; ok is false for a document that is not
// JSON or passes a bound, and then there is no tree.
func Read(data []byte) (v JSON, fs []Fault, ok bool) {
	f := faults{table: true}
	v, ok = readDoc(data, &f)
	return v, f.list, ok
}

// ReadSaved is Read of a stored document, which its save measured against MaxBytes: the bytes are not measured again, since the same
// document encoded again may be longer (Go's encoder writes <, >, &, U+2028 and U+2029 in six bytes, and PostgreSQL's jsonb writes 1e5 as
// 100000). Every other bound holds.
func ReadSaved(data []byte) (v JSON, fs []Fault, ok bool) {
	f := faults{table: true, saved: true}
	v, ok = readDoc(data, &f)
	return v, f.list, ok
}

// readDoc reads one JSON value of data into a tree. A repeated member name is a fault at the second (its value is skipped, the first
// stays); a document that is not JSON, or passes a bound, is one fault and no tree.
func readDoc(data []byte, f *faults) (JSON, bool) {
	if len(data) > MaxBytes && !f.saved {
		f.add(FaultTooLarge, "the condition is larger than %d bytes", MaxBytes)
		return JSON{}, false
	}
	d := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	v, ok := readValue(d, f, 1)
	if !ok {
		return JSON{}, false
	}
	if _, err := d.ReadToken(); !errors.Is(err, io.EOF) {
		f.add(FaultInvalidJSON, "the condition is not one JSON value")
		return JSON{}, false
	}
	return v, true
}

func readValue(d *jsontext.Decoder, f *faults, depth int) (JSON, bool) {
	tok, err := d.ReadToken()
	if err != nil {
		f.add(FaultInvalidJSON, "the condition is not valid JSON")
		return JSON{}, false
	}
	switch tok.Kind() {
	case 'n':
		return JSON{Kind: NullValue}, true
	case 't', 'f':
		return JSON{Kind: BoolValue, Bool: tok.Bool()}, true
	case '"':
		s := tok.String()
		if len(s) > MaxStringLen {
			f.add(FaultTooLarge, "a string is longer than %d bytes", MaxStringLen)
			return JSON{Kind: StringValue}, true
		}
		return JSON{Kind: StringValue, Str: s}, true
	case '0':
		s := tok.String()
		if len(s) > MaxNumberLen {
			f.add(FaultTooLarge, "a number is longer than %d bytes", MaxNumberLen)
			return JSON{Kind: NumberValue, Str: "0"}, true
		}
		return JSON{Kind: NumberValue, Str: s}, true
	case '{', '[':
		if depth >= MaxRawDepth {
			f.add(FaultTooDeep, "the condition nests deeper than %d levels", MaxRawDepth)
			return JSON{}, false
		}
		if tok.Kind() == '{' {
			return readObject(d, f, depth)
		}
		return readArray(d, f, depth)
	}
	f.add(FaultInvalidJSON, "the condition is not valid JSON")
	return JSON{}, false
}

func readObject(d *jsontext.Decoder, f *faults, depth int) (JSON, bool) {
	out := JSON{Kind: ObjectValue}
	over := false
	for d.PeekKind() != '}' {
		nt, err := d.ReadToken()
		if err != nil || nt.Kind() != '"' {
			f.add(FaultInvalidJSON, "the condition is not valid JSON")
			return JSON{}, false
		}
		name := nt.String()
		dup := false
		for _, m := range out.Members {
			if m.Name == name {
				dup = true
				break
			}
		}
		switch {
		case dup:
			f.addAt(name, FaultDuplicateKey, "the member %q is given twice", cut(name, maxTokenLen))
		case len(out.Members) >= MaxMembers:
			if !over {
				f.add(FaultTooManyMembers, "an object has more than %d members", MaxMembers)
				over = true
			}
		}
		if over || f.full() { // the document is refused: no more of it is read
			return JSON{}, false
		}
		if dup || len(out.Members) >= MaxMembers {
			if err := d.SkipValue(); err != nil {
				f.add(FaultInvalidJSON, "the condition is not valid JSON")
				return JSON{}, false
			}
			continue
		}
		f.push(name)
		v, ok := readValue(d, f, depth+1)
		f.pop()
		if !ok {
			return JSON{}, false
		}
		out.Members = append(out.Members, Member{name, v})
	}
	_, _ = d.ReadToken() // the }
	return out, true
}

func readArray(d *jsontext.Decoder, f *faults, depth int) (JSON, bool) {
	out := JSON{Kind: ArrayValue}
	rows := f.table && len(f.path) == 1 && f.path[0].key && f.path[0].name == "rows"
	for d.PeekKind() != ']' {
		if len(out.Elems) >= MaxArray && !rows {
			f.add(FaultListTooLong, "a list has more than %d members", MaxArray)
			return JSON{}, false // refused: no more of it is read
		}
		f.pushIdx(len(out.Elems))
		v, ok := readValue(d, f, depth+1)
		f.pop()
		if !ok {
			return JSON{}, false
		}
		out.Elems = append(out.Elems, v)
	}
	_, _ = d.ReadToken() // the ]
	return out, true
}
