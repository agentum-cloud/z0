// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var indexToken = regexp.MustCompile(`^(0|[1-9][0-9]?)$`)

// FuzzPointerRoundTrip: the pointer pointerOf writes for a path names, for ResolvePointer, exactly the value at the end of that path, and
// no step deeper; the tokens are the fuzz input split at NUL (any bytes, "/" and "~" included), a decimal token is an array index.
func FuzzPointerRoundTrip(f *testing.F) {
	f.Fuzz(func(t *testing.T, in string) {
		toks := strings.Split(in, "\x00")
		if len(toks) > 16 {
			toks = toks[:16]
		}
		var path []segment
		var doc any = "leaf"
		for i := len(toks) - 1; i >= 0; i-- {
			tok := toks[i]
			if len(tok) > maxTokenBytes {
				return // a long name is cut in a fault: not a path that round-trips
			}
			if indexToken.MatchString(tok) {
				n, _ := strconv.Atoi(tok)
				a := make([]any, n+1)
				a[n] = doc
				doc = a
			} else {
				doc = map[string]any{tok: doc}
			}
		}
		for _, tok := range toks {
			path = append(path, segment{name: tok, key: true})
		}
		var want strings.Builder // RFC 6901, written here from the text of section 3
		for _, tok := range toks {
			want.WriteString("/" + strings.ReplaceAll(strings.ReplaceAll(tok, "~", "~0"), "/", "~1"))
		}
		if want.Len() > maxPointerBytes {
			return // a long pointer is cut in a fault
		}
		ptr := pointerOf(path)
		if ptr != want.String() {
			t.Fatalf("pointerOf wrote %q, RFC 6901 says %q", ptr, want.String())
		}
		if !ResolvePointer(doc, ptr) {
			t.Fatalf("%q does not resolve in %v", ptr, doc)
		}
		if ResolvePointer(doc, ptr+"/x") {
			t.Fatalf("%q/x resolves below a leaf", ptr)
		}
	})
}

// FuzzResolvePointer: whatever the pointer, it answers (no panic), the same twice, and true only for a pointer that starts with /.
func FuzzResolvePointer(f *testing.F) {
	doc := map[string]any{"a": []any{map[string]any{"b/c": 1, "d~e": nil}}, "": "empty"}
	f.Fuzz(func(t *testing.T, ptr string) {
		got := ResolvePointer(doc, ptr)
		if got != ResolvePointer(doc, ptr) {
			t.Fatalf("%q: not deterministic", ptr)
		}
		if got && !strings.HasPrefix(ptr, "/") {
			t.Fatalf("%q resolves without a leading /", ptr)
		}
	})
}
