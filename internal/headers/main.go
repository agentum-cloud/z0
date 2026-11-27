// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command headers puts the copyright header on every source file of the repository, and rewrites it when the text below changes.
//
//	bin/headers          write the header on every file that lacks it or has an older one
//	bin/headers -check   change nothing; exit 1 and name the files whose header is missing or old (bin/check runs it)
//
// The text of the header is in this file and nowhere else: to change the holder, the year or the license, edit the
// constants below and run bin/headers. A file keeps its header up to date by being rewritten whole, so the old text
// may be of any length: it is the block of comment lines at the top of the file whose first line says "Copyright".
//
// What it touches: *.go, the shell scripts of bin/ and *.html. It leaves alone the files that say they are generated,
// testdata/, examples/ (an example is what a person copies into their own project) and every other kind of file.
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	holder  = "Agentum Cloud, LLC"
	year    = "2026"
	license = "Apache-2.0"
)

// text is the header, one line each, without any comment mark.
var text = []string{
	"Copyright " + year + " " + holder,
	"SPDX-License-Identifier: " + license,
}

var skipDirs = map[string]bool{".git": true, "testdata": true, "examples": true}

func main() {
	check := flag.Bool("check", false, "change nothing; exit 1 when a file would change")
	flag.Parse()
	root := "."
	if flag.NArg() > 0 {
		root = flag.Arg(0)
	}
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
		if *check {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(path, []byte(out), info.Mode().Perm())
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "headers:", err)
		os.Exit(2)
	}
	switch {
	case len(stale) == 0:
		fmt.Println("headers ok")
	case *check:
		fmt.Printf("headers: %d file(s) lack the current header, run bin/headers:\n  %s\n", len(stale), strings.Join(stale, "\n  "))
		os.Exit(1)
	default:
		fmt.Printf("headers: %d file(s) written\n", len(stale))
	}
}

// transform returns src with the current header, and false when the file is not one this tool handles.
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
	for _, l := range strings.Split(src, "\n") {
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
	for _, t := range text {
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
	return prefix + "<!-- " + strings.Join(text, "\n     ") + " -->\n" + src
}
