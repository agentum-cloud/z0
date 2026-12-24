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

// TextFold is the text a search compares: the one function that is applied to the value of a field when it is written (the column
// <name>_fold) and to the text a client types, so both sides are the same text. It is a function of its argument alone: not of the
// caller, a locale, another field or the clock. A part of a text folds to a part of its fold (Contains.contains_part), or a record is not
// found by that part.
type TextFold func(string) string

// DefaultSearchFold is the fold of the Search fields of an app that gives none: DefaultFold without the composed form at its end. NFC joins
// a letter with what follows it ("하" and the jamo after it are the one letter "한"), so a part of a text would not be a part of its fold.
// ponytail: the decomposition also orders the marks that stay (U+302E, the iota of U+1F80), so a text of several of them on one letter may
// not be found by a part that cuts between them; no word of a living language is known to do it.
// Law: Contains.contains_part
func DefaultSearchFold(s string) string {
	t := transform.Chain(norm.NFKD, cases.Fold(), runes.Remove(runes.In(unicode.Mn)))
	out, _, err := transform.String(t, s)
	if err != nil { // the chain cannot fail on a string; keep a text the search can still use
		return strings.ToLower(s)
	}
	return out
}

// DefaultFold is the function `fold` of a rule and of a flow, and the fold of a GeneratedAs field, in an app that gives none. It is no
// language's: the compatibility decomposition of Unicode (NFKD), full case folding, the combining marks removed, and the composed form
// (NFC), so that "Nguyễn", "NGUYỄN" and "nguyen" are one text, and a literal of a rule is written as a person types it. A letter that is no
// base letter plus a mark (đ) stays as it is: an app that needs another rule gives its own Fold.
func DefaultFold(s string) string { return norm.NFC.String(DefaultSearchFold(s)) }

// MaxSearchBytes is the most bytes of the text of a search parameter; a longer one answers 400. The bound is on the text as typed, so
// what the Fold makes of it is bounded too.
const MaxSearchBytes = 256

// FoldOf is the TextFold of the rules of r and of its GeneratedAs folds: the one the app gave, else DefaultFold.
func (r Resource) FoldOf() TextFold {
	if r.Fold != nil {
		return r.Fold
	}
	return DefaultFold
}

// SearchFoldOf is the TextFold of the Search fields of r, for the column and for the typed text: the one the app gave, else
// DefaultSearchFold.
func (r Resource) SearchFoldOf() TextFold {
	if r.Fold != nil {
		return r.Fold
	}
	return DefaultSearchFold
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
