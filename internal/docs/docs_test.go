// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package docs checks that the Go in the README and in docs/schema.md is the code of examples/orders.
package docs

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

var examples = []string{
	"examples/orders/z0/schema/order.go",
	"examples/orders/z0/schema/z0_gen.go",
	"examples/orders/main.go",
}

const directive = "//go:generate go run github.com/agentum-cloud/z0/cmd/z0 generate ."

var goBlock = regexp.MustCompile("(?s)```go\n(.*?)```")

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Every example file is in the README and in schema.md byte for byte, and every Go block of both is an example file
// (which go build compiles) or the generate directive.
func TestGoBlocksAreTheExamples(t *testing.T) {
	var files []string
	for _, e := range examples {
		files = append(files, read(t, e))
	}
	if g := read(t, "examples/orders/z0/schema/generate.go"); !strings.Contains(g, directive) {
		t.Fatalf("generate.go no longer holds the directive of the documents")
	}
	for _, doc := range []string{"README.md", "docs/schema.md"} {
		text := read(t, doc)
		blocks := goBlock.FindAllStringSubmatch(text, -1)
		for i, f := range files {
			found := false
			for _, b := range blocks {
				found = found || b[1] == f
			}
			if !found {
				t.Errorf("%s: no Go block is the bytes of %s", doc, examples[i])
			}
		}
		for _, b := range blocks {
			ok := strings.TrimSpace(b[1]) == directive
			for _, f := range files {
				ok = ok || b[1] == f
			}
			if !ok {
				t.Errorf("%s: a Go block is neither an example file nor the directive:\n%s", doc, b[1])
			}
		}
	}
}

// LICENSE is the unmodified standard text of Apache-2.0: its heading, and 201 lines.
func TestLicenseIsApache(t *testing.T) {
	text := read(t, "LICENSE")
	if got := strings.Count(text, "\n"); got != 201 {
		t.Errorf("LICENSE has %d lines, want 201", got)
	}
	if first, _, _ := strings.Cut(strings.TrimSpace(text), "\n"); strings.TrimSpace(first) != "Apache License" {
		t.Errorf("LICENSE starts with %q, want the heading Apache License", first)
	}
}
