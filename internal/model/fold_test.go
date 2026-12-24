// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// foldTexts are values in several scripts, with letters that the decomposition, the case folding or the marks change.
var foldTexts = []string{
	"Trần Thị Bích Phương", "NGUYỄN  Văn", "Đức", "Żółta Łódź", "ﬁle Straße", "ΟΔΥΣΣΕΑΣ ΟΔΟΣ", "İstanbul ırmak", "Йод Ёж", "采购订单 ①②", "ガギグ ﾊﾟﾋﾟ",
	"대한민국 서울", "가ㄳ ㅎㅏㄴ", "\u1112\u1161\u11ab\u1100\u116e\u11a8", "কোলকাতা", "தொலைபேசி", "हिन्दी", "ภาษาไทย น้ำ", "العربية ﷺ", "עִבְרִית", "a%b_c\\d", "e\u0301\u0323x",
}

// TestTheDefaultSearchFoldKeepsParts: every part of a text folds to a part of its fold, so a record is found by any part of its value; and
// the fold is its own fold.
func TestTheDefaultSearchFoldKeepsParts(t *testing.T) {
	t.Parallel()
	for _, s := range foldTexts {
		s = norm.NFC.String(s) // as a value is stored
		whole := DefaultSearchFold(s)
		if again := DefaultSearchFold(whole); again != whole {
			t.Errorf("the fold of the fold of %q is %q, not %q", s, again, whole)
		}
		rs := []rune(s)
		for i := range rs {
			for j := i + 1; j <= len(rs); j++ {
				if part := DefaultSearchFold(string(rs[i:j])); !strings.Contains(whole, part) {
					t.Errorf("the part %q of %q folds to %q, no part of %q", string(rs[i:j]), s, part, whole)
				}
			}
		}
	}
}

// TestASearchedFieldAndItsComparison: a Search field is a plain String that is Filter and no Secret; its index is of the live rows; and the
// comparison is TRUE where the fold of the value holds the text, unknown for a NULL, and never TRUE for an empty text or with no fold.
func TestASearchedFieldAndItsComparison(t *testing.T) {
	t.Parallel()
	title := Field{Name: "title", Type: String, MaxLength: 100, Filter: true, Search: true}
	book := func(f Field) Resource { return Resource{Name: "book", Plural: "books", Fields: []Field{f}} }
	if err := book(title).Validate(); err != nil {
		t.Fatal(err)
	}
	secret, plain := title, title
	secret.Secret, secret.Filter, plain.Filter = true, false, false
	for want, f := range map[string]Field{"a Secret field cannot be Search": secret, "a Search field is a plain String that is Filter": plain} {
		if err := book(f).Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	found := false
	for _, ix := range book(title).Table().Indexes {
		if ix.Name == "books_title_fold_trgm_idx" {
			found = ix.Live && ix.Ops == "gin_trgm_ops" && !ix.Unique
		}
	}
	if !found {
		t.Errorf("no index of the live rows for the search: %+v", book(title).Table().Indexes)
	}
	// the column of the search is written with the fold of the search, a GeneratedAs fold with that of the rules, and both with the app's own when it gives one
	r := book(title)
	r.Fields = append(r.Fields, Field{Name: "key", Type: String, Generated: true, Optional: true, FoldFrom: "title"})
	last := func(r Resource) []any { vs := r.Values(Record{"title": "한"}); return vs[max(0, len(vs)-2):] }
	if got := last(r); !slices.Equal(got, []any{"한", "\u1112\u1161\u11ab"}) {
		t.Errorf("key and title_fold are %+q", got)
	}
	r.Fold = func(string) string { return "own" }
	if got := last(r); !slices.Equal(got, []any{"own", "own"}) || r.SearchFoldOf()("x") != "own" {
		t.Errorf("with a fold of the app, key and title_fold are %+q", got)
	}
	if MaxSearchBytes != 256 {
		t.Errorf("the longest text is %d bytes, documented as 256", MaxSearchBytes)
	}
	for _, c := range []struct {
		value any
		text  string
		fold  TextFold
		want  Tri
	}{
		{"Ánh Dương", "duong", DefaultSearchFold, TriTrue}, {"Ánh Dương", "duong anh", DefaultSearchFold, TriFalse}, {nil, "duong", DefaultSearchFold, TriUnknown},
		{"Ánh Dương", "", DefaultSearchFold, TriFalse}, {"duong", "duong", nil, TriFalse},
	} {
		if got, err := Eval(nil, Where{Field: "title", Type: String, Cmp: Contains, Value: c.text, Fold: c.fold}, Record{"title": c.value}); err != nil || got != c.want {
			t.Errorf("%q in %v: %v %v, want %v", c.text, c.value, got, err, c.want)
		}
	}
}

// TestTheDefaultFoldOfARuleStays: the function `fold` of a rule and of a flow gives what it gave when it was one chain with NFC at its end,
// for every character and for whole texts: a literal of a rule goes on matching.
func TestTheDefaultFoldOfARuleStays(t *testing.T) {
	t.Parallel()
	chain := func(s string) string {
		out, _, err := transform.String(transform.Chain(norm.NFKD, cases.Fold(), runes.Remove(runes.In(unicode.Mn)), norm.NFC), s)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	texts := append([]string{strings.Repeat("Nguyễn 대한민국 ", 700)}, foldTexts...)
	for r := range rune(unicode.MaxRune) {
		if utf8.ValidRune(r) {
			texts = append(texts, string(r))
		}
	}
	for _, s := range texts {
		if got, want := DefaultFold(s), chain(s); got != want {
			t.Errorf("the fold of %+q is %+q, want %+q", s, got, want)
		}
	}
	if got := DefaultFold("한국"); got != "한국" {
		t.Errorf("a Korean text folds to %+q in a rule, not to what a person types", got)
	}
}
