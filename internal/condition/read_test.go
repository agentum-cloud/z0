// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// codesOf are the pointers and codes of faults.
func codesOf(fs []Fault) []pc {
	var out []pc
	for _, f := range fs {
		out = append(out, pc{f.Field, f.Code})
	}
	return out
}

// rowsDoc is a table document of n rows of one string member of width bytes: over MaxArray rows when n is.
func rowsDoc(n, width int) []byte {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"key":"r%d","s":"%s"}`, i, strings.Repeat("x", width))
	}
	return []byte(`{"rows":[` + strings.Join(rows, ",") + `]}`)
}

// P29 Go-must 5, N1: ReadSaved reads a stored table without measuring its bytes again, and holds every other bound: Read refuses a document
// over MaxBytes, ReadSaved reads it; both read more than MaxArray rows, and both refuse any other list past MaxArray, a long string, a long
// number and a deep nesting.
func TestReadSavedSkipsOnlyTheMeasureOfTheBytes(t *testing.T) {
	t.Parallel()
	big := rowsDoc(300, 1000) // 300 rows of about 1 KiB: over MaxBytes and over MaxArray
	if len(big) <= MaxBytes {
		t.Fatalf("the document has %d bytes, want more than %d", len(big), MaxBytes)
	}
	if _, fs, ok := Read(big); ok || !slices.Equal(codesOf(fs), []pc{{"", FaultTooLarge}}) {
		t.Errorf("Read of %d bytes: %v %v, want too_large", len(big), ok, fs)
	}
	v, fs, ok := ReadSaved(big)
	if !ok || len(fs) > 0 || v.Kind != ObjectValue || len(v.Members) != 1 || len(v.Members[0].Value.Elems) != 300 {
		t.Fatalf("ReadSaved of %d bytes: %v %v, want the 300 rows", len(big), ok, fs)
	}
	if _, fs, ok := Read(rowsDoc(300, 1)); !ok || len(fs) > 0 {
		t.Errorf("Read of 300 small rows: %v %v, want them read", ok, fs)
	}
	for name, c := range map[string]struct{ doc, code string }{
		"a list that is not the rows": {`{"in":[` + strings.Repeat(`1,`, MaxArray) + `1]}`, FaultListTooLong},
		"rows below the top":          {`{"a":{"rows":[` + strings.Repeat(`1,`, MaxArray) + `1]}}`, FaultListTooLong},
		"a long string":               {`{"s":"` + strings.Repeat("x", MaxStringLen+1) + `"}`, FaultTooLarge},
		"a long number":               {`{"n":` + strings.Repeat("9", MaxNumberLen+1) + `}`, FaultTooLarge},
		"a deep nesting":              {strings.Repeat("[", MaxRawDepth+1) + strings.Repeat("]", MaxRawDepth+1), FaultTooDeep},
		"two members of one name":     {`{"a":1,"a":2}`, FaultDuplicateKey},
	} {
		for reader, read := range map[string]func([]byte) (JSON, []Fault, bool){"Read": Read, "ReadSaved": ReadSaved} {
			if _, fs, _ := read([]byte(c.doc)); len(fs) != 1 || fs[0].Code != c.code {
				t.Errorf("%s, %s: %v, want one %s", name, reader, codesOf(fs), c.code)
			}
		}
	}
}
