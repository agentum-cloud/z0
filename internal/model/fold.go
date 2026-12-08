// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// TextFold is the text a prefix search compares: the one function that is applied to the value of a field when it is written (the column
// <name>_fold) and to the prefix a client types, so both sides are the same text. It is a function of its argument alone: not of the
// caller, a locale, another field or the clock.
type TextFold func(string) string

// DefaultFold is the Fold of an app that gives none, and it is no language's: the compatibility decomposition of Unicode (NFKD), full
// case folding, the combining marks removed, and the composed form (NFC), so that "Nguyễn", "NGUYỄN" and "nguyen" are one text. A letter
// that is no base letter plus a mark (đ) stays as it is: an app that needs another rule gives its own Fold.
func DefaultFold(s string) string {
	t := transform.Chain(norm.NFKD, cases.Fold(), runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	out, _, err := transform.String(t, s)
	if err != nil { // the chain cannot fail on a string; keep a text the search can still use
		return strings.ToLower(norm.NFC.String(s))
	}
	return out
}

// MaxPrefixBytes is the most bytes of the text of a prefix parameter; a longer one answers 400. The bound is on the text as typed, so
// what the Fold makes of it is bounded too.
const MaxPrefixBytes = 256

// FoldOf is the TextFold of r: the one the app gave, else DefaultFold.
func (r Resource) FoldOf() TextFold {
	if r.Fold != nil {
		return r.Fold
	}
	return DefaultFold
}

// FoldSuffix ends the name of the column that holds the folded text of a field that declares Search.
const FoldSuffix = "_fold"

// IsFoldColumn says the column of that name is the folded text of a field of r: a store writes it and never reads it into a record.
func (r Resource) IsFoldColumn(name string) bool {
	f, ok := r.Field(strings.TrimSuffix(name, FoldSuffix))
	return ok && f.Search && name == f.Name+FoldSuffix
}

// searchFields are the fields of r that declare Search, in the order of the declaration.
func (r Resource) searchFields() (out []Field) {
	for _, f := range r.Fields {
		if f.Search {
			out = append(out, f)
		}
	}
	return out
}
