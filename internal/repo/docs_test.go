// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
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

// The README shows one row of a permission table, and that row is the row `four-eyes` of the seed the demo runs.
func TestTheReadmeShowsTheRowOfTheDemo(t *testing.T) {
	t.Parallel()
	var tables []struct {
		Table struct{ Rows []map[string]any }
	}
	if err := json.Unmarshal([]byte(read(t, "examples/orders/policy/seed.json")), &tables); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	for _, table := range tables {
		for _, row := range table.Table.Rows {
			if row["key"] == "four-eyes" {
				want = row
			}
		}
	}
	blocks := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(read(t, "README.md"), -1)
	if want == nil || len(blocks) != 1 {
		t.Fatalf("the seed's row four-eyes is %v, README.md has %d JSON blocks, want 1", want, len(blocks))
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(blocks[0][1]), &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("README.md shows the row (%v)\n%v\nthe seed has\n%v", err, got, want)
	}
}

// plain is a document as one line of lower-case words: a phrase is found across a line break and inside a quote.
func plain(doc string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(doc, "\n>", "\n")), " "))
}

// neverUsed is what no page says of z0, because it is false, promises more than the tests hold, or names what z0 is not.
var neverUsed = []string{
	"formally verified", "proved correct", "mathematically guaranteed", "the same method as cedar", "your rules are proved", "unhackable",
	"secure by default", "admin panel", "enterprise-ready", "full hateoas", "go library",
}

// denials is the sentences that hold such a phrase to deny it, by page, each with the reason it stays.
var denials = []struct{ file, text, reason string }{
	{"README.md", "not an admin panel", "it says what the explorer is not"},
}

// overclaims is the phrases of neverUsed a page still says once its denials are taken out.
func overclaims(file, doc string) (found []string) {
	doc = plain(doc)
	for _, d := range denials {
		if d.file == file {
			doc = strings.ReplaceAll(doc, d.text, "")
		}
	}
	for _, phrase := range neverUsed {
		if strings.Contains(doc, phrase) {
			found = append(found, phrase)
		}
	}
	return found
}

// TestTheDocsAvoidTheNeverUseList: README.md, AGENTS.md and the pages of docs/ say no phrase of neverUsed, but in a sentence of denials; a
// denial that is gone from its page goes from the list.
func TestTheDocsAvoidTheNeverUseList(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir("../../docs")
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"README.md", "AGENTS.md"}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			files = append(files, "docs/"+e.Name())
		}
	}
	for _, file := range files {
		for _, phrase := range overclaims(file, read(t, file)) {
			t.Errorf("%s says %q", file, phrase)
		}
	}
	for _, d := range denials {
		if !strings.Contains(plain(read(t, d.file)), d.text) {
			t.Errorf("%s no longer says %q (%s): take it off the list", d.file, d.text, d.reason)
		}
	}
	for text, want := range map[string]int{
		"z0 is Formally\n> verified": 1, "an admin panel, not an admin panel": 1, "not an admin panel": 0, "z0 is a Go framework": 0,
	} {
		if got := overclaims("README.md", text); len(got) != want {
			t.Errorf("%q: %q, want %d", text, got, want)
		}
	}
	if len(overclaims("docs/schema.md", "not an admin panel")) != 1 {
		t.Error("a denial of the README is let through on another page")
	}
}

// TestTheReadmeIsShortAndCurrent: a reader sees at most 1,200 words (the one fold, which holds nothing but Go files of the example, is
// closed on the page), its names, commands and links are not stale (staleIn), and the sentences on the proofs are those of docs/lean.md.
func TestTheReadmeIsShortAndCurrent(t *testing.T) {
	t.Parallel()
	doc := read(t, "README.md")
	folds := regexp.MustCompile(`(?s)<details>.*?</details>`).FindAllString(doc, -1)
	if len(folds) != 1 {
		t.Fatalf("README.md has %d folds, want 1", len(folds))
	}
	if rest := strings.TrimSpace(goBlock.ReplaceAllString(folds[0], "")); len(strings.Fields(rest)) > 8 {
		t.Errorf("the fold of README.md hides more than Go files: %q", rest)
	}
	if n := len(strings.Fields(strings.Replace(doc, folds[0], "", 1))); n > 1200 {
		t.Errorf("README.md shows %d words, at most 1,200", n)
	}
	for _, f := range staleIn(t, doc) {
		// the limit and the module zip are AGENTS.md's: the README is read in the repository
		if !strings.HasSuffix(f, " words, at most 1,000") && !strings.HasPrefix(f, "a link into a nested module: ") {
			t.Errorf("README.md: %s", f)
		}
	}
	lean := strings.SplitN(read(t, "docs/lean.md"), "\n\n", 3)
	if len(lean) < 3 || !strings.HasPrefix(lean[1], "Like Cedar") || !strings.Contains(plain(doc), plain(lean[1])) {
		t.Error("README.md does not say the first paragraph of docs/lean.md word for word")
	}
}

// testNames is the tests of every module of the repository, read from the syntax of its _test.go files.
func testNames(t *testing.T) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "testdata" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
				names[fn.Name.Name] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// TestTheTestsOfTheReadmeExist: each row of the README's table has a status, the tests it names exist, and only what is not built names none.
func TestTheTestsOfTheReadmeExist(t *testing.T) {
	t.Parallel()
	doc, tests, name := read(t, "README.md"), testNames(t), regexp.MustCompile(`\bTest\w+`)
	for _, n := range name.FindAllString(doc, -1) {
		if !tests[n] {
			t.Errorf("README.md names %s, which is no test", n)
		}
	}
	_, table, _ := strings.Cut(doc, "\n|---|---|---|\n")
	table, _, _ = strings.Cut(table, "\n\n")
	rows := strings.Split(table, "\n")
	if len(rows) < 10 {
		t.Fatalf("the table of README.md has %d rows", len(rows))
	}
	for _, row := range rows {
		cells := strings.Split(strings.Trim(row, "| "), " | ")
		if len(cells) != 3 {
			t.Errorf("not three cells: %s", row)
			continue
		}
		named := len(name.FindAllString(cells[2], -1))
		if ok := map[string]bool{"Available": named > 0, "Experimental": named > 0, "Roadmap": named == 0}[cells[1]]; !ok {
			t.Errorf("the status %q with %d tests: %s", cells[1], named, row)
		}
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
