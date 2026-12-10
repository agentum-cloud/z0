// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The JSON type holds any JSON value as jsonb. The Record holds it decoded (map[string]any, []any, string, json.Number, bool, nil
// inside a container), numbers as the text PostgreSQL's numeric prints, so a Store gives back what it was given. An answer writes
// the members of an object sorted by name (encoding/json does), which is what the Store and every surface share.
const (
	MaxJSONBytes  = 1 << 20 // the most bytes of an encoded value
	MaxJSONDepth  = 64      // the most levels of arrays and objects, the top one counted
	MaxJSONNumber = 1000    // the most digits of a number once written out (numeric holds 1,000 digits in z0's other types)
	maxJSONFaults = 100     // faults one value reports: a hostile value does not make a long list
)

// JSONFault is one position of a JSON value that fails its check. Pointer is an RFC 6901 JSON Pointer inside the value ("" is the
// value itself).
type JSONFault struct{ Pointer, Code, Detail string }

// The most bytes of a pointer in a fault, and of one member name in it: a fault never echoes a client's whole path.
const (
	maxPointerBytes = 1024
	maxTokenBytes   = 256
)

var (
	pointerEscape   = strings.NewReplacer("~", "~0", "/", "~1")
	pointerUnescape = strings.NewReplacer("~1", "/", "~0", "~")
)

// PointerToken is a member name as one token of a JSON Pointer (RFC 6901's escape).
func PointerToken(s string) string { return pointerEscape.Replace(s) }

// PointerUnescape is a token of a JSON Pointer as the member name it says.
func PointerUnescape(s string) string { return pointerUnescape.Replace(s) }

// segment is one step of a path: a member name or an array index.
type segment struct {
	name string
	idx  int
	key  bool
}

// pointerOf writes the JSON Pointer of a path, a member name cut at maxTokenBytes and the pointer at maxPointerBytes (at a character
// boundary). It is called only when a fault is recorded.
func pointerOf(path []segment) string {
	var b strings.Builder
	for _, sg := range path {
		b.WriteByte('/')
		if sg.key {
			b.WriteString(PointerToken(cutText(sg.name, maxTokenBytes)))
		} else {
			b.WriteString(strconv.Itoa(sg.idx))
		}
		if b.Len() > maxPointerBytes {
			break
		}
	}
	return cutText(b.String(), maxPointerBytes)
}

// The most bytes of the Code and of the Detail of a FieldError a Hook returns, as the client is answered: a Hook's text is not a bound
// the answer can trust, so each is cut, with an ellipsis, at a character boundary.
const (
	MaxFieldCode   = 64
	MaxFieldDetail = 512
)

// CapText is s, or s cut to at most n bytes at a character boundary and ended by an ellipsis when it is longer.
func CapText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return cutText(s, n-len("…")) + "…"
}

// cutText is s cut to at most n bytes, not in the middle of a character.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// JSONFaults lists every position of v that fails the check of the JSON type, each at its own pointer, in the order of a walk that
// visits object members sorted by name; v is nil for none, and at most maxJSONFaults are listed. A value that is too large is one
// fault at the value, found by a pass that builds no strings and stops once the cap is passed, so a hostile value costs no more than
// MaxJSONBytes of work before it is refused.
func JSONFaults(v any) []JSONFault {
	if !jsonFits(v, 1, new(int)) {
		return []JSONFault{{"", CodeTooLarge, fmt.Sprintf("the value is larger than %d bytes", MaxJSONBytes)}}
	}
	var out []JSONFault
	var path []segment
	add := func(code, format string, args ...any) {
		out = append(out, JSONFault{pointerOf(path), code, fmt.Sprintf(format, args...)})
	}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if len(out) >= maxJSONFaults {
			return
		}
		switch x := v.(type) {
		case nil, bool:
		case string:
			if strings.ContainsRune(x, 0) || !utf8.ValidString(x) {
				add(CodeForbidden, "text must be UTF-8 without a NUL character")
			}
		case json.Number:
			if _, ok := pgNumeric(string(x)); !ok {
				add(CodeWrongType, "a number must be valid JSON and at most %d digits once written out", MaxJSONNumber)
			}
		case map[string]any:
			if depth > MaxJSONDepth {
				add(CodeTooDeep, "nesting is deeper than %d levels", MaxJSONDepth)
				return
			}
			for _, k := range slices.Sorted(maps.Keys(x)) {
				path = append(path, segment{name: k, key: true})
				if strings.ContainsRune(k, 0) || !utf8.ValidString(k) {
					add(CodeForbidden, "a member name must be UTF-8 without a NUL character")
				}
				walk(x[k], depth+1)
				path = path[:len(path)-1]
			}
		case []any:
			if depth > MaxJSONDepth {
				add(CodeTooDeep, "nesting is deeper than %d levels", MaxJSONDepth)
				return
			}
			for i, e := range x {
				path = append(path, segment{idx: i})
				walk(e, depth+1)
				path = path[:len(path)-1]
			}
		default:
			add(CodeWrongType, "not a JSON value")
		}
	}
	walk(v, 1)
	return out
}

// jsonFits says v encodes in at most MaxJSONBytes (as encoding/json writes it, a boolean counted as false), counting in used and
// stopping at the first node that passes the cap. It descends MaxJSONDepth+1 levels at most (a deeper value is refused as too deep) and
// allocates nothing.
func jsonFits(v any, depth int, used *int) bool {
	switch x := v.(type) {
	case nil:
		*used += 4
	case bool:
		*used += 5
	case string:
		*used += quotedLen(x, MaxJSONBytes-*used)
	case json.Number:
		*used += len(x)
	case map[string]any:
		*used += 2
		if depth > MaxJSONDepth {
			return true
		}
		for k, e := range x {
			*used += quotedLen(k, MaxJSONBytes-*used) + 2
			if *used > MaxJSONBytes || !jsonFits(e, depth+1, used) {
				return false
			}
		}
	case []any:
		*used += 2
		if depth > MaxJSONDepth {
			return true
		}
		for _, e := range x {
			*used++
			if *used > MaxJSONBytes || !jsonFits(e, depth+1, used) {
				return false
			}
		}
	}
	return *used <= MaxJSONBytes
}

// quotedLen is the bytes of s as encoding/json writes it, quotes included (it escapes control characters, a quote, a backslash,
// < > & and U+2028, U+2029); it stops counting once the length passes limit and says limit+1.
func quotedLen(s string, limit int) int {
	if len(s) > limit {
		return limit + 1
	}
	n := 2
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\\' || c == '\n' || c == '\r' || c == '\t':
			n += 2
		case c < 0x20 || c == '<' || c == '>' || c == '&':
			n += 6
		case c == 0xe2 && i+2 < len(s) && s[i+1] == 0x80 && s[i+2]&^1 == 0xa8: // U+2028, U+2029
			n += 6
			i += 2
		default:
			n++
		}
		if n > limit {
			return limit + 1
		}
	}
	return n
}

// NormalizeJSON writes every number inside v in the form PostgreSQL's numeric prints (see pgNumeric), in place, and returns v. A
// number that cannot be written is left for JSONFaults to refuse, and so is a container deeper than MaxJSONDepth.
func NormalizeJSON(v any) any { return normalizeJSON(v, 1) }

func normalizeJSON(v any, depth int) any {
	switch x := v.(type) {
	case json.Number:
		if s, ok := pgNumeric(string(x)); ok {
			return json.Number(s)
		}
	case map[string]any:
		if depth > MaxJSONDepth {
			return v // refused by JSONFaults
		}
		for k, e := range x {
			x[k] = normalizeJSON(e, depth+1)
		}
	case []any:
		if depth > MaxJSONDepth {
			return v
		}
		for i, e := range x {
			x[i] = normalizeJSON(e, depth+1)
		}
	}
	return v
}

var jsonNumber = regexp.MustCompile(`^(-?)(0|[1-9][0-9]*)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?$`)

// pgNumeric writes a JSON number the way jsonb prints it: the exponent expanded, the scale the digits and the exponent give (trailing
// zeros kept: 12.50 stays, 1.50e1 is 15.0), no sign for a zero. ok is false for text that is no JSON number or that is more than
// MaxJSONNumber digits long once written out.
func pgNumeric(s string) (string, bool) {
	m := jsonNumber.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	neg, whole, frac := m[1] == "-", m[2], m[3]
	exp := 0
	if m[4] != "" {
		if len(strings.TrimLeft(strings.TrimLeft(m[4], "+-"), "0")) > 6 {
			return "", false
		}
		exp, _ = strconv.Atoi(m[4])
	}
	digits := whole + frac
	point := len(whole) + exp // where the point falls in digits
	scale := max(len(frac)-exp, 0)
	if max(point, 1)+scale > MaxJSONNumber {
		return "", false
	}
	var w, f string
	switch {
	case point <= 0:
		w, f = "0", strings.Repeat("0", -point)+digits
	case point >= len(digits):
		w = digits + strings.Repeat("0", point-len(digits))
	default:
		w, f = digits[:point], digits[point:]
	}
	if w = strings.TrimLeft(w, "0"); w == "" {
		w = "0"
	}
	out := w
	if scale > 0 {
		out += "." + f
	}
	if neg && strings.Trim(out, "0.") != "" {
		out = "-" + out
	}
	return out, true
}

// jsonSize is about what an encoded JSON value weighs: its text and a few bytes for every other node.
func jsonSize(v any) int {
	switch x := v.(type) {
	case string:
		return len(x) + 2
	case json.Number:
		return len(x)
	case map[string]any:
		n := 2
		for k, e := range x {
			n += len(k) + 4 + jsonSize(e)
		}
		return n
	case []any:
		n := 2
		for _, e := range x {
			n += 1 + jsonSize(e)
		}
		return n
	}
	return 5
}

// jsonCodec: the column is jsonb; the Record holds the decoded value. A Store reads the column as text (SELECT col::text), which keeps
// the digits of every number, and writes the encoded text.
var jsonCodec = codec{
	enc: func(v any) any { b, _ := json.Marshal(v); return string(b) },
	dec: func(v any) any {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		var out any
		if Unmarshal([]byte(s), &out) != nil {
			return nil
		}
		return out
	},
}

// FieldError is one fault of a record: Field is a JSON Pointer (RFC 6901) to the member at fault, Code says which fault, Detail is a
// sentence for a person. A Hook returns one (or several, joined) to say where its refusal is; see z0.FieldError.
type FieldError struct{ Field, Code, Detail string }

func (e FieldError) Error() string { return e.Field + ": " + e.Detail }

// FieldErrors lists the FieldErrors inside err, whether it is one, wraps one or joins several, in the order of the tree.
func FieldErrors(err error) []FieldError {
	switch e := err.(type) { //nolint:errorlint // the walk of the tree itself: each Unwrap below is followed by the recursion
	case nil:
		return nil
	case FieldError:
		return []FieldError{e}
	case *FieldError:
		return []FieldError{*e}
	case interface{ Unwrap() []error }:
		var out []FieldError
		for _, c := range e.Unwrap() {
			out = append(out, FieldErrors(c)...)
		}
		return out
	case interface{ Unwrap() error }:
		return FieldErrors(e.Unwrap())
	}
	return nil
}

// ResolvePointer says the JSON Pointer ptr (RFC 6901, not empty) names a member or an element inside v.
func ResolvePointer(v any, ptr string) bool {
	if !strings.HasPrefix(ptr, "/") {
		return false
	}
	for _, tok := range strings.Split(ptr[1:], "/") {
		tok = PointerUnescape(tok)
		switch x := v.(type) {
		case Record:
			v = map[string]any(x)
		}
		switch x := v.(type) {
		case map[string]any:
			e, ok := x[tok]
			if !ok {
				return false
			}
			v = e
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(x) || strconv.Itoa(i) != tok {
				return false
			}
			v = x[i]
		default:
			return false
		}
	}
	return true
}

// CloneValue is a deep copy of a decoded JSON value (maps and slices are copied, the rest is immutable).
func CloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = CloneValue(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = CloneValue(e)
		}
		return out
	}
	return v
}

// CloneRecord is rec with every nested value copied, so a caller that changes the copy cannot change rec.
func CloneRecord(rec Record) Record {
	if rec == nil {
		return nil
	}
	out := make(Record, len(rec))
	for k, v := range rec {
		out[k] = CloneValue(v)
	}
	return out
}
