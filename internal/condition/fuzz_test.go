// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// checkFaults: an error of a parse is an *Error with one to maxFaults faults, each with a code and a detail, and a pointer that is "" or
// starts with / and is at most maxPointerLen bytes.
func checkFaults(t *testing.T, data []byte, err error) {
	t.Helper()
	e, ok := err.(*Error)
	if !ok || len(e.Faults) == 0 || len(e.Faults) > maxFaults {
		t.Fatalf("%q: error %#v", data, err)
	}
	for _, f := range e.Faults {
		if f.Code == "" || f.Detail == "" || len(f.Field) > maxPointerLen || (f.Field != "" && !strings.HasPrefix(f.Field, "/")) {
			t.Fatalf("%q: fault %+v", data, f)
		}
	}
}

// FuzzParseNode: a document that parses writes JSON that parses again to the same condition and the same JSON (the writer keeps the meaning); one
// that does not gives a well-formed fault list; the answer is the same twice.
func FuzzParseNode(f *testing.F) {
	f.Add([]byte(`{"field":"a","in":{"ref":"$input.x"}}`)) // the right side is a list input
	f.Fuzz(func(t *testing.T, data []byte) {
		n, err := ParseNode(data)
		if _, err2 := ParseNode(data); (err == nil) != (err2 == nil) || (err != nil && err.Error() != err2.Error()) {
			t.Fatalf("%q: not deterministic", data)
		}
		if err != nil {
			checkFaults(t, data, err)
			return
		}
		out, merr := n.MarshalJSON()
		if merr != nil {
			t.Fatalf("%q parsed, but does not marshal: %v", data, merr)
		}
		n2, err := ParseNode(out)
		if err != nil {
			t.Fatalf("%q wrote %s, which does not parse: %v", data, out, err)
		}
		if out2, _ := n2.MarshalJSON(); !bytes.Equal(out, out2) {
			t.Fatalf("%q wrote %s, then %s", data, out, out2)
		}
		if !reflect.DeepEqual(n, n2) {
			t.Fatalf("%q wrote %s, which parses to another condition: %+v then %+v", data, out, n, n2)
		}
	})
}

// FuzzParseAtom: the same fixed point for an atom alone.
func FuzzParseAtom(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := ParseAtom(data)
		if err != nil {
			checkFaults(t, data, err)
			return
		}
		out, merr := a.MarshalJSON()
		if merr != nil {
			t.Fatalf("%q parsed, but does not marshal: %v", data, merr)
		}
		a2, err := ParseAtom(out)
		if err != nil {
			t.Fatalf("%q wrote %s, which does not parse: %v", data, out, err)
		}
		if out2, _ := a2.MarshalJSON(); !bytes.Equal(out, out2) {
			t.Fatalf("%q wrote %s, then %s", data, out, out2)
		}
		if !reflect.DeepEqual(a, a2) {
			t.Fatalf("%q wrote %s, which parses to another atom: %+v then %+v", data, out, a, a2)
		}
	})
}

// FuzzParseDuration: a duration that parses formats to text that parses to the same duration; a refusal has a code and a detail.
func FuzzParseDuration(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		d, code, detail := ParseDuration(s)
		if code != "" {
			if detail == "" {
				t.Fatalf("%q: code %q with no detail", s, code)
			}
			return
		}
		if d2, c2, _ := ParseDuration(FormatDuration(d)); c2 != "" || d2 != d {
			t.Fatalf("%q = %v, written %q, read back %v (%q)", s, d, FormatDuration(d), d2, c2)
		}
	})
}
