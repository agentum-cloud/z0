// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

// the start refuses a File with no MaxSize or Accept, a MaxSize out of range, a wildcard or a parameter in Accept, and Filter, Sort,
// Unique, Secret or a Default on it; a MaxSize on another field is refused too
func TestFileFieldChecks(t *testing.T) {
	t.Parallel()
	ok := Field{Name: "receipt", Type: File, Optional: true, Generated: true, MaxSize: 10 << 20, Accept: []string{"image/jpeg", "application/pdf"}}
	if err := ok.validateRules(); err != nil {
		t.Fatalf("a good File: %v", err)
	}
	for name, mut := range map[string]func(*Field){
		"no MaxSize":   func(f *Field) { f.MaxSize = 0 },
		"MaxSize over": func(f *Field) { f.MaxSize = MaxFileSize + 1 },
		"no Accept":    func(f *Field) { f.Accept = nil },
		"wildcard":     func(f *Field) { f.Accept = []string{"image/*"} },
		"star":         func(f *Field) { f.Accept = []string{"*/*"} },
		"parameter":    func(f *Field) { f.Accept = []string{"text/plain; charset=utf-8"} },
		"upper case":   func(f *Field) { f.Accept = []string{"Image/PNG"} },
		"not a type":   func(f *Field) { f.Accept = []string{"png"} },
		"Filter":       func(f *Field) { f.Filter = true },
		"Unique":       func(f *Field) { f.Unique = true },
		"Sort":         func(f *Field) { f.Sort = true },
		"Default":      func(f *Field) { f.Default = "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c" },
	} {
		f := ok
		mut(&f)
		if err := f.validateRules(); err == nil {
			t.Errorf("%s: a File was accepted", name)
		}
	}
	f := ok
	f.Secret = true
	if err := f.validateRules(); err == nil {
		t.Error("a Secret File was accepted")
	}
	s := Field{Name: "title", Type: String, MaxSize: 5}
	if err := s.validateRules(); err == nil || !strings.Contains(err.Error(), "File") {
		t.Errorf("a MaxSize on a String: %v", err)
	}
}

// the table of a resource with a File field has the key to z0_files, and the file tables are asked for only by a File field
func TestFileForeignKeyAndHasFile(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "claim", Plural: "claims", Fields: []Field{{Name: "receipt", Type: File, Optional: true, Generated: true, MaxSize: 1, Accept: []string{"image/png"}}}}
	if !HasFile([]Resource{r}) || HasFile([]Resource{{Name: "x", Plural: "xs"}}) {
		t.Error("HasFile")
	}
	fks := Tables([]Resource{r})[0].ForeignKeys
	if len(fks) != 1 || fks[0].RefTable != "z0_files" || fks[0].Column != "receipt" {
		t.Errorf("foreign keys: %v", fks)
	}
}

// a move named upload, download or open is refused in a resource with a File field, and only there
func TestFileWordsAreKeptFromMovesOnlyWithAFileField(t *testing.T) {
	t.Parallel()
	status := Field{Name: "status", Type: String, Enum: []string{"new", "done"}, Default: "new"}
	file := Field{Name: "receipt", Type: File, Optional: true, Generated: true, MaxSize: 1, Accept: []string{"image/png"}}
	for _, word := range []string{"upload", "download", "open"} {
		move := Action{Name: word, Field: "status", To: "done", From: []string{"new"}}
		with := Resource{Name: "claim", Plural: "claims", Fields: []Field{status, file}, Actions: []Action{move}}
		if ps := with.checkActions(); len(ps) != 1 || !strings.Contains(ps[0].Msg, "File field") {
			t.Errorf("%s with a File field: %v", word, ps)
		}
		without := Resource{Name: "claim", Plural: "claims", Fields: []Field{status}, Actions: []Action{move}}
		if ps := without.checkActions(); len(ps) != 0 {
			t.Errorf("%s without a File field: %v", word, ps)
		}
	}
}
