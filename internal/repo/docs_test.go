// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// examples lists the Go files of examples/orders (not its tests), read from the directory so that a new file cannot be left out.
func examples(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, dir := range []string{"examples/orders", "examples/orders/z0/schema"} {
		entries, err := os.ReadDir("../../" + dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
				files = append(files, dir+"/"+e.Name())
			}
		}
	}
	return files
}

var goBlock = regexp.MustCompile("(?s)```go\n(.*?)```")

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Every example file (but the other types) is in the README and in schema.md byte for byte, and every Go block of both is an example file
// (which go build compiles).
func TestGoBlocksAreTheExamples(t *testing.T) {
	t.Parallel()
	names := examples(t)
	var files []string
	for _, e := range names {
		files = append(files, read(t, e))
	}
	for _, doc := range []string{"README.md", "docs/schema.md"} {
		text := read(t, doc)
		blocks := goBlock.FindAllStringSubmatch(text, -1)
		for i, f := range files {
			found := false
			for _, b := range blocks {
				found = found || b[1] == f
			}
			if !found && !strings.HasSuffix(names[i], "/product.go") && !strings.HasSuffix(names[i], "/customer.go") && !strings.HasSuffix(names[i], "/dev.go") { // more types, like order.go; the demo login
				t.Errorf("%s: no Go block is the bytes of %s", doc, names[i])
			}
		}
		for _, b := range blocks {
			if !slices.Contains(files, b[1]) {
				t.Errorf("%s: a Go block is not an example file:\n%s", doc, b[1])
			}
		}
	}
}

// LICENSE is the unmodified standard text of Apache-2.0: its heading, and 201 lines.
func TestLicenseIsApache(t *testing.T) {
	t.Parallel()
	text := read(t, "LICENSE")
	if got := strings.Count(text, "\n"); got != 201 {
		t.Errorf("LICENSE has %d lines, want 201", got)
	}
	if first, _, _ := strings.Cut(strings.TrimSpace(text), "\n"); strings.TrimSpace(first) != "Apache License" {
		t.Errorf("LICENSE starts with %q, want the heading Apache License", first)
	}
}

type sorted struct{ z0.Schema }

func (sorted) Fields() []z0.Field { return []z0.Field{z0.Int("total").Optional().Sort()} }

// The error message that schema.md shows for a declaration error is the one z0.New gives (without the file and line it is led by).
func TestTheDeclarationErrorOfTheDocIsReal(t *testing.T) {
	t.Parallel()
	_, err := z0.New([]z0.Interface{sorted{}})
	if err == nil {
		t.Fatal("a Sort on an optional Int was accepted")
	}
	shown := regexp.MustCompile("(?s)```text\n\\S+:\\d+: (.*?)\n```").FindStringSubmatch(read(t, "docs/schema.md"))
	if shown == nil {
		t.Fatal("docs/schema.md has no text block that shows a declaration error")
	}
	want := strings.Replace(shown[1], `"order"`, `"sorted"`, 1)
	if !strings.Contains(err.Error(), want) {
		t.Errorf("schema.md shows\n%s\nz0.New says\n%v", want, err)
	}
}

// The one Go block of docs/policy.md is examples/policy/policy.go byte for byte, and its text block is the output of the example
// that runs it (examples/policy/example_test.go), so what the document shows is what compiles and what happens.
func TestPolicyDocIsTheExample(t *testing.T) {
	t.Parallel()
	doc := read(t, "docs/policy.md")
	blocks := goBlock.FindAllStringSubmatch(doc, -1)
	if len(blocks) != 1 {
		t.Fatalf("docs/policy.md has %d Go blocks, want 1", len(blocks))
	}
	if blocks[0][1] != read(t, "examples/policy/policy.go") {
		t.Error("the Go block of docs/policy.md is not the bytes of examples/policy/policy.go")
	}
	out := regexp.MustCompile("(?s)// Output:\n(.*?)\n}\n").FindStringSubmatch(read(t, "examples/policy/example_test.go"))
	if out == nil {
		t.Fatal("examples/policy/example_test.go has no Output comment")
	}
	want := regexp.MustCompile(`(?m)^\t// ?`).ReplaceAllString(out[1], "")
	if !strings.Contains(doc, "```text\n"+want+"\n```") {
		t.Errorf("docs/policy.md has no text block that is the output of the example:\n%s", want)
	}
}

// The README shows the refusals of the demo of examples/orders as a text block, and that block is the output of the example that makes them
// (examples/orders/demo_test.go), so what the README shows is what happens.
func TestTheReadmeShowsTheRefusalsOfTheDemo(t *testing.T) {
	t.Parallel()
	out := regexp.MustCompile("(?s)// Output:\n(.*?)\n}\n").FindStringSubmatch(read(t, "examples/orders/demo_test.go"))
	if out == nil {
		t.Fatal("examples/orders/demo_test.go has no Output comment")
	}
	want := regexp.MustCompile(`(?m)^\t// ?`).ReplaceAllString(out[1], "")
	if !strings.Contains(read(t, "README.md"), "```text\n"+want+"\n```") {
		t.Errorf("README.md has no text block that is the output of the demo:\n%s", want)
	}
}

// The one Go block of docs/outbox.md is examples/outbox/outbox.go byte for byte, and its text block is the output of the example that
// runs it (examples/outbox/example_test.go).
func TestOutboxDocIsTheExample(t *testing.T) {
	t.Parallel()
	doc := read(t, "docs/outbox.md")
	blocks := goBlock.FindAllStringSubmatch(doc, -1)
	if len(blocks) != 1 {
		t.Fatalf("docs/outbox.md has %d Go blocks, want 1", len(blocks))
	}
	if blocks[0][1] != read(t, "examples/outbox/outbox.go") {
		t.Error("the Go block of docs/outbox.md is not the bytes of examples/outbox/outbox.go")
	}
	out := regexp.MustCompile("(?s)// Output:\n(.*?)\n}\n").FindStringSubmatch(read(t, "examples/outbox/example_test.go"))
	if out == nil {
		t.Fatal("examples/outbox/example_test.go has no Output comment")
	}
	want := regexp.MustCompile(`(?m)^\t// ?`).ReplaceAllString(out[1], "")
	if !strings.Contains(doc, "```text\n"+want+"\n```") {
		t.Errorf("docs/outbox.md has no text block that is the output of the example:\n%s", want)
	}
}

// The one Go block of docs/relations.md is examples/relations/relations.go byte for byte, and its text blocks are the outputs of the
// examples that run it (examples/relations/example_test.go).
func TestRelationsDocIsTheExample(t *testing.T) {
	t.Parallel()
	doc := read(t, "docs/relations.md")
	blocks := goBlock.FindAllStringSubmatch(doc, -1)
	if len(blocks) != 1 {
		t.Fatalf("docs/relations.md has %d Go blocks, want 1", len(blocks))
	}
	if blocks[0][1] != read(t, "examples/relations/relations.go") {
		t.Error("the Go block of docs/relations.md is not the bytes of examples/relations/relations.go")
	}
	outs := regexp.MustCompile("(?s)// Output:\n(.*?)\n}\n").FindAllStringSubmatch(read(t, "examples/relations/example_test.go"), -1)
	if len(outs) == 0 {
		t.Fatal("examples/relations/example_test.go has no Output comment")
	}
	for _, out := range outs {
		want := regexp.MustCompile(`(?m)^\t// ?`).ReplaceAllString(out[1], "")
		if !strings.Contains(doc, "```text\n"+want+"\n```") {
			t.Errorf("docs/relations.md has no text block that is the output of an example:\n%s", want)
		}
	}
}

// TestTheUpgradeSQLOfTheOutboxPageIsTheOneTheStoreTestRuns: v0.4.0 changed z0_outbox (Breaking), and the page tells an operator the
// SQL that converts the rows of v0.3.0; internal/postgres runs the same text on the rows of the first release.
func TestTheUpgradeSQLOfTheOutboxPageIsTheOneTheStoreTestRuns(t *testing.T) {
	t.Parallel()
	block := regexp.MustCompile("(?s)## Upgrading from v0.3.0.*?```sql\n(.*?)```").FindStringSubmatch(read(t, "docs/outbox.md"))
	if block == nil {
		t.Fatal(`docs/outbox.md has no "Upgrading from v0.3.0" with a sql block`)
	}
	if got := read(t, "internal/postgres/testdata/upgrade-v0.3.0.sql"); got != block[1] {
		t.Errorf("internal/postgres/testdata/upgrade-v0.3.0.sql is not the sql block of docs/outbox.md; copy the block:\n%s", block[1])
	}
}

// Every Go block of docs/who-is-who.md is a file of examples/memberships byte for byte (nothing on the page is typed by hand), both files are
// on the page, and the page stays under 1,200 words.
func TestWhoIsWhoDocIsTheExample(t *testing.T) {
	t.Parallel()
	doc := read(t, "docs/who-is-who.md")
	want := []string{"examples/memberships/z0/schema/membership.go", "examples/memberships/z0/schema/doc.go"}
	blocks := goBlock.FindAllStringSubmatch(doc, -1)
	if len(blocks) != len(want) {
		t.Fatalf("docs/who-is-who.md has %d Go blocks, want %d", len(blocks), len(want))
	}
	for i, path := range want {
		if blocks[i][1] != read(t, path) {
			t.Errorf("Go block %d of docs/who-is-who.md is not the bytes of %s", i+1, path)
		}
	}
	if n := len(strings.Fields(doc)); n > 1200 {
		t.Errorf("docs/who-is-who.md has %d words, at most 1,200", n)
	}
}
