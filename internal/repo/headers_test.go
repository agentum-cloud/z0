// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The text of the copyright header is here and nowhere else: to change the holder, the year or the license, edit the
// constants below and run bin/headers, which rewrites every file (go test ./internal/repo -run '^TestHeaders$' -update).
//
// What it covers: *.go, the shell scripts of bin/ and *.html. It leaves alone the files that say they are generated,
// testdata/, examples/ (an example is what a person copies into their own project) and every other kind of file. A file
// keeps its header up to date by being rewritten whole, so the old text may be of any length: it is the block of
// comment lines at the top of the file whose first line says "Copyright".
const (
	holder  = "Agentum Cloud, LLC"
	year    = "2026"
	license = "Apache-2.0"
)

var update = flag.Bool("update", false, "rewrite the copyright header of every file that lacks it or has an older one")

// headerText is the header, one line each, without any comment mark.
var headerText = []string{
	"Copyright " + year + " " + holder,
	"SPDX-License-Identifier: " + license,
}

var skipDirs = map[string]bool{".git": true, "testdata": true, "examples": true, "node_modules": true} // node_modules: the packages of contrib/ui/web

// TestHeaders: every source file has the current header; with -update it writes the header instead.
func TestHeaders(t *testing.T) {
	root := "../.."
	var stale []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out, ok := transform(filepath.ToSlash(rel), string(src))
		if !ok || out == string(src) {
			return nil
		}
		stale = append(stale, rel)
		if !*update {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(path, []byte(out), info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case len(stale) == 0:
	case *update:
		t.Logf("%d file(s) written", len(stale))
	default:
		t.Errorf("%d file(s) lack the current header, run bin/headers:\n  %s", len(stale), strings.Join(stale, "\n  "))
	}
}

// transform returns src with the current header, and false when the file is not one this test handles.
func transform(rel, src string) (string, bool) {
	switch {
	case strings.HasSuffix(rel, ".go"):
		if generated(src) {
			return "", false
		}
		return withLineHeader("", "// ", src), true
	case strings.HasSuffix(rel, ".html"):
		return withHTMLHeader(src), true
	case strings.HasPrefix(rel, "bin/") && !strings.Contains(strings.TrimPrefix(rel, "bin/"), "/") && strings.HasPrefix(src, "#!"):
		first, rest, _ := strings.Cut(src, "\n")
		return withLineHeader(first+"\n", "# ", rest), true
	}
	return "", false
}

// generated says whether the file declares itself generated, in the comment lines before the package clause.
func generated(src string) bool {
	for l := range strings.SplitSeq(src, "\n") {
		if strings.HasPrefix(l, "package ") {
			return false
		}
		if strings.HasPrefix(l, "// Code generated") && strings.HasSuffix(l, "DO NOT EDIT.") {
			return true
		}
	}
	return false
}

// withLineHeader puts the header, in comment lines marked by mark, at the top of src after prefix (a shebang line, or empty),
// replacing the block of lines at the top that starts with a Copyright line. A blank line follows the header, so that
// it is never taken for the documentation of what comes next.
func withLineHeader(prefix, mark, src string) string {
	lines := strings.Split(src, "\n")
	if len(lines) > 0 && strings.HasPrefix(lines[0], strings.TrimRight(mark, " ")+" Copyright ") {
		n := 0
		for n < len(lines) && strings.HasPrefix(lines[n], strings.TrimRight(mark, " ")) {
			n++
		}
		lines = lines[n:]
		if len(lines) > 0 && lines[0] == "" {
			lines = lines[1:]
		}
	}
	var b strings.Builder
	b.WriteString(prefix)
	for _, t := range headerText {
		b.WriteString(mark + t + "\n")
	}
	b.WriteString("\n")
	b.WriteString(strings.Join(lines, "\n"))
	return b.String()
}

// withHTMLHeader puts the header as one comment after the doctype line (or at the top), replacing an earlier one.
func withHTMLHeader(src string) string {
	prefix := ""
	if len(src) >= 9 && strings.EqualFold(src[:9], "<!doctype") {
		first, rest, _ := strings.Cut(src, "\n")
		prefix, src = first+"\n", rest
	}
	if strings.HasPrefix(src, "<!-- Copyright ") {
		if _, rest, ok := strings.Cut(src, "-->\n"); ok {
			src = rest
		}
	}
	return prefix + "<!-- " + strings.Join(headerText, "\n     ") + " -->\n" + src
}

const head = "// Copyright 2026 Agentum Cloud, LLC\n// SPDX-License-Identifier: Apache-2.0\n\n"

func TestAGoFileGetsTheHeaderOnceAndKeepsItsDocumentation(t *testing.T) {
	src := "// Package p does a thing.\npackage p\n"
	got, ok := transform("p/p.go", src)
	if !ok || got != head+src {
		t.Fatalf("got %q", got)
	}
	again, _ := transform("p/p.go", got)
	if again != got {
		t.Errorf("a second run changed the file: %q", again)
	}
	if strings.Count(got, "Copyright") != 1 {
		t.Errorf("the header is there %d times", strings.Count(got, "Copyright"))
	}
}

func TestAnOlderHeaderOfAnyLengthIsReplaced(t *testing.T) {
	old := "// Copyright 2020 Somebody\n//\n// Licensed under the Apache License, Version 2.0 (the \"License\");\n// you may not use this file except in compliance with the License.\n\n"
	body := "//go:build linux\n\npackage p\n"
	got, _ := transform("p/p.go", old+body)
	if got != head+body {
		t.Errorf("got %q", got)
	}
}

func TestABuildConstraintAndAGeneratedFile(t *testing.T) {
	got, _ := transform("p/p.go", "//go:build linux\n\npackage p\n")
	if !strings.HasPrefix(got, head+"//go:build linux\n\npackage p") {
		t.Errorf("the constraint must stay a comment line before the package clause: %q", got)
	}
	if _, ok := transform("p/schemas_gen.go", "// Code generated by z0; DO NOT EDIT.\n\npackage p\n"); ok {
		t.Error("a generated file must be left alone")
	}
}

func TestAShellScriptKeepsItsShebangFirst(t *testing.T) {
	src := "#!/bin/sh\n# bin/x: does a thing.\nset -eu\n"
	got, ok := transform("bin/x", src)
	want := "#!/bin/sh\n# Copyright 2026 Agentum Cloud, LLC\n# SPDX-License-Identifier: Apache-2.0\n\n# bin/x: does a thing.\nset -eu\n"
	if !ok || got != want {
		t.Fatalf("got %q", got)
	}
	if again, _ := transform("bin/x", got); again != got {
		t.Errorf("a second run changed the script: %q", again)
	}
}

func TestAnHTMLFileGetsTheHeaderAfterTheDoctype(t *testing.T) {
	src := "<!doctype html>\n<html></html>\n"
	got, ok := transform("internal/explorer/explorer.html", src)
	want := "<!doctype html>\n<!-- Copyright 2026 Agentum Cloud, LLC\n     SPDX-License-Identifier: Apache-2.0 -->\n<html></html>\n"
	if !ok || got != want {
		t.Fatalf("got %q", got)
	}
	if again, _ := transform("internal/explorer/explorer.html", got); again != got {
		t.Errorf("a second run changed the page: %q", again)
	}
}

func TestOtherFilesAreNotTouched(t *testing.T) {
	for _, rel := range []string{"README.md", "go.mod", "LICENSE", "testdata/order.sql", "docs/schema.md"} {
		if _, ok := transform(rel, "x\n"); ok {
			t.Errorf("%s must be left alone", rel)
		}
	}
}
