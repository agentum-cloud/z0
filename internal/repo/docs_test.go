// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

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

// Every example file (but the other types) is in schema.md byte for byte, and every Go block of it is an example file (which go build
// compiles). A Go block of the README is parts of order.go in their order, each a run of whole lines, with an empty line between two.
func TestGoBlocksAreTheExamples(t *testing.T) {
	t.Parallel()
	names := examples(t)
	var files []string
	for _, e := range names {
		files = append(files, read(t, e))
	}
	blocks := goBlock.FindAllStringSubmatch(read(t, "docs/schema.md"), -1)
	for i, f := range files {
		found := false
		for _, b := range blocks {
			found = found || b[1] == f
		}
		if !found && !strings.HasSuffix(names[i], "/product.go") && !strings.HasSuffix(names[i], "/customer.go") && !strings.HasSuffix(names[i], "/dev.go") && !strings.HasSuffix(names[i], "/screens.go") { // more types, like order.go; the demo login; the screens (docs/ui.md)
			t.Errorf("docs/schema.md: no Go block is the bytes of %s", names[i])
		}
	}
	for _, b := range blocks {
		if !slices.Contains(files, b[1]) {
			t.Errorf("docs/schema.md: a Go block is not an example file:\n%s", b[1])
		}
	}
	shown := goBlock.FindAllStringSubmatch(read(t, "README.md"), -1)
	if len(shown) == 0 {
		t.Error("README.md shows no Go")
	}
	for _, b := range shown {
		partsOf(t, "README.md", b[1], "examples/orders/z0/schema/order.go")
	}
}

// partsOf holds a block of doc to file: its parts, each a run of whole lines, with an empty line between two, are in the file in their order.
func partsOf(t *testing.T, doc, block, file string) {
	t.Helper()
	rest := read(t, file)
	for part := range strings.SplitSeq(strings.TrimSpace(block), "\n\n") {
		var found bool
		if _, rest, found = strings.Cut("\n"+rest, "\n"+part+"\n"); !found {
			t.Errorf("%s: not in %s, or not after the part before it:\n%s", doc, file, part)
		}
	}
}

// Each TypeScript block of docs/frontend.md is parts of examples/frontend-server/server.ts, which the test of that example runs, and its JSON blocks are
// what the owner of that test sends: the client she makes, and the row that lets her. The page is at most 1,000 words without its code.
func TestTheFrontendDocIsTheExample(t *testing.T) {
	t.Parallel()
	const page = "docs/frontend.md"
	doc := read(t, page)
	block := func(lang string) [][]string {
		return regexp.MustCompile("(?s)```"+lang+"\n(.*?)```").FindAllStringSubmatch(doc, -1)
	}
	ts, js := block("ts"), block("json")
	if len(ts) == 0 || len(js) != 2 || strings.Count(doc, "```") != 2*(len(ts)+2) {
		t.Fatalf("%s has %d ts and %d json blocks, want some, two, and no other", page, len(ts), len(js))
	}
	for _, b := range ts {
		partsOf(t, page, b[1], "examples/frontend-server/server.ts")
	}
	if js[0][1] != read(t, "examples/frontend-server/testdata/client.json") {
		t.Errorf("%s: the client is not the one of examples/frontend-server/testdata/client.json", page)
	}
	var row any
	var rules []struct{ Table struct{ Rows []any } }
	if err := errors.Join(json.Unmarshal([]byte(js[1][1]), &row), json.Unmarshal([]byte(read(t, "examples/frontend-server/testdata/rules.json")), &rules)); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rules {
		found = found || slices.ContainsFunc(r.Table.Rows, func(its any) bool { return reflect.DeepEqual(its, row) })
	}
	if !found {
		t.Errorf("%s: the row is none of those that the owner of the test puts in force", page)
	}
	if n := len(strings.Fields(regexp.MustCompile("(?s)```.*?```").ReplaceAllString(doc, ""))); n > 1000 {
		t.Errorf("%s has %d words without its code, at most 1,000", page, n)
	}
}

// Each block of code of docs/balances.md is a file of examples/points, whole, whose tests run it, but one: the fields that keep a sum, for points and for money,
// are those of the forms these tests run. The request of the page and its answer are held by TestTheRequestOfThePage there, and the four lines of the mistake by
// nobody. The page is within maxPage, what an AI agent is shown in one piece.
func TestTheBalancesPageIsTheExample(t *testing.T) {
	t.Parallel()
	doc, dir := read(t, "docs/balances.md"), "examples/points/"
	files := []string{"schema/points.go", "testdata/rules.json", "", "stored/balance.sql", "stored/check.sql", "stored/balance.json"}
	shown := regexp.MustCompile("(?s)```(?:go|json|sql)\n(.*?)```").FindAllStringSubmatch(doc, -1)
	if len(shown) != len(files) {
		t.Fatalf("docs/balances.md has %d blocks of code, want %d", len(shown), len(files))
	}
	for i, f := range files {
		if f != "" && shown[i][1] != read(t, dir+f) {
			t.Errorf("block %d of docs/balances.md is not %s%s", i+1, dir, f)
		}
	}
	points, money := read(t, dir+"schema/points.go")+read(t, dir+"stored/points.go"), read(t, dir+"points_test.go")
	kept := strings.Split(strings.TrimSpace(shown[2][1]), "\n\n")
	if len(kept) != 2 {
		t.Fatalf("docs/balances.md keeps the sums\n%s\nwant those of points and of money", shown[2][1])
	}
	for i, form := range []string{points, money} {
		lines := strings.Split(kept[i], "\n")
		if len(lines) != 2 || !strings.Contains(lines[0], `("points"`) || !strings.Contains(lines[1], `("balance"`) {
			t.Errorf("docs/balances.md keeps a sum by %q, want the field of a move and then that of its card", lines)
		}
		for _, line := range lines {
			if !strings.Contains(form, line) {
				t.Errorf("docs/balances.md says %s, which no form of the example does", line)
			}
		}
	}
	if part := `z0.To("card", Card{}).Part()`; !strings.Contains(doc, "`"+part+"`") || !strings.Contains(points, part) {
		t.Errorf("docs/balances.md or the example does not say %s", part)
	}
	if n := utf8.RuneCountInString(doc); n >= maxPage {
		t.Errorf("docs/balances.md has %d characters, want fewer than %d", n, maxPage)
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

// docs/policy.md and docs/deploy.md are read in one piece by an AI agent (maxPage).
func TestThePolicyPageIsShort(t *testing.T) {
	t.Parallel()
	for page, other := range map[string]string{"docs/policy.md": "docs/policy-reference.md", "docs/deploy.md": "docs/operating.md"} {
		if n := utf8.RuneCountInString(read(t, page)); n >= maxPage {
			t.Errorf("%s has %d characters, want fewer than %d: move a detail to %s", page, n, maxPage, other)
		}
	}
}

// The one Go block of docs/policy-example.md is examples/policy/policy.go byte for byte, and its text block is the output of the example
// that runs it (examples/policy/example_test.go), so what the document shows is what compiles and what happens.
func TestPolicyDocIsTheExample(t *testing.T) {
	t.Parallel()
	doc := read(t, "docs/policy-example.md")
	blocks := goBlock.FindAllStringSubmatch(doc, -1)
	if len(blocks) != 1 {
		t.Fatalf("docs/policy-example.md has %d Go blocks, want 1", len(blocks))
	}
	if blocks[0][1] != read(t, "examples/policy/policy.go") {
		t.Error("the Go block of docs/policy-example.md is not the bytes of examples/policy/policy.go")
	}
	out := regexp.MustCompile("(?s)// Output:\n(.*?)\n}\n").FindStringSubmatch(read(t, "examples/policy/example_test.go"))
	if out == nil {
		t.Fatal("examples/policy/example_test.go has no Output comment")
	}
	want := regexp.MustCompile(`(?m)^\t// ?`).ReplaceAllString(out[1], "")
	if !strings.Contains(doc, "```text\n"+want+"\n```") {
		t.Errorf("docs/policy-example.md has no text block that is the output of the example:\n%s", want)
	}
}

// The README shows the first refusal of the demo of examples/orders, whole, as its one text block: the output of the example that makes it
// (examples/orders/demo_test.go), so what the README shows is what happens.
func TestTheReadmeShowsTheRefusalOfTheDemo(t *testing.T) {
	t.Parallel()
	out := regexp.MustCompile("(?s)// Output:\n(.*?)\n}\n").FindStringSubmatch(read(t, "examples/orders/demo_test.go"))
	if out == nil {
		t.Fatal("examples/orders/demo_test.go has no Output comment")
	}
	want, _, more := strings.Cut(regexp.MustCompile(`(?m)^\t// ?`).ReplaceAllString(out[1], ""), "\n412 ")
	if doc := read(t, "README.md"); !more || strings.Count(doc, "```text\n") != 1 || !strings.Contains(doc, "```text\n"+want+"\n```") {
		t.Errorf("README.md's one text block is not the first answer of the demo:\n%s", want)
	}
}

// The README shows one row of a permission table, and that row is the row `not-by-who-wrote-it` of the rules the demo runs.
func TestTheReadmeShowsTheRowOfTheDemo(t *testing.T) {
	t.Parallel()
	var tables []struct {
		Table struct{ Rows []map[string]any }
	}
	if err := json.Unmarshal([]byte(read(t, "examples/orders/testdata/rules.json")), &tables); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	for _, table := range tables {
		for _, row := range table.Table.Rows {
			if row["key"] == "not-by-who-wrote-it" {
				want = row
			}
		}
	}
	blocks := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(read(t, "README.md"), -1)
	if want == nil || len(blocks) != 1 {
		t.Fatalf("the row not-by-who-wrote-it of the demo is %v, README.md has %d JSON blocks, want 1", want, len(blocks))
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(blocks[0][1]), &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("README.md shows the row (%v)\n%v\nthe demo has\n%v", err, got, want)
	}
}

// TestNobodyIsSentToAFileOfRules: no page that a user or an AI reads, no file that z0 init writes, and no message or comment of the packages says that the rules
// of an application are in a file: they are data in it, which an owner puts in force. Nor does one lead to the rules that the test of an example puts in force.
func TestNobodyIsSentToAFileOfRules(t *testing.T) {
	t.Parallel()
	list, err := exec.CommandContext(t.Context(), "git", "-C", "../..", "ls-files", "-z", "--cached", "--others", "--exclude-standard",
		"README.md", "AGENTS.md", ":(glob)docs/*.md", ":(glob)contrib/**/*.md", ":(glob)cmd/z0/**", ":(glob)*.go", ":(glob)internal/**/*.go").Output()
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, file := range strings.FieldsFunc(string(list), func(r rune) bool { return r == 0 }) {
		if _, err := os.Stat("../../" + file); err != nil || strings.HasSuffix(file, "_test.go") {
			continue // deleted and not committed yet, or a test, which may bring rules along
		}
		seen++
		// (a sample that hands a file or a variable of rules to the program: records and an invitation have names of their own)
		if m := regexp.MustCompile(`WithSeed\(seed\)|[Yy]our seed is`).FindString(read(t, file)); m != "" && !strings.HasSuffix(file, ".go") {
			t.Errorf("%s: %q gives the rules of an application to the program: an owner puts them in force in the application", file, m)
		}
		if m := regexp.MustCompile(`policy/seed\.json|examples/[\w-]+/(seed|rules|testdata/\w+)\.json|testdata/(rules|provider|chosen)\.json`).FindString(read(t, file)); m != "" {
			t.Errorf("%s names %s for the rules of an application: an owner puts them in force in the application, and an AI saves one and stops", file, m)
		}
	}
	if seen < 100 {
		t.Errorf("%d files were read", seen)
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

// TestTheReadmeIsShortAndCurrent: a reader sees at most 1,250 words (not counted: code, the pictures' descriptions, and the one fold, which
// holds the two tables of features and nothing else, so no limit or warning is hidden), its names, commands and links are not stale (staleIn), and
// the sentences on the proofs are those of docs/lean.md.
func TestTheReadmeIsShortAndCurrent(t *testing.T) {
	t.Parallel()
	doc := read(t, "README.md")
	folds := regexp.MustCompile(`(?s)<details><summary>.*?</summary>(.*?)</details>`).FindAllStringSubmatch(doc, -1)
	if n := strings.Count(doc, "<details"); n != 1 || len(folds) != 1 {
		t.Fatalf("README.md has %d folds, %d of the form this test reads, want 1", n, len(folds))
	}
	for line := range strings.SplitSeq(strings.TrimSpace(folds[0][1]), "\n") {
		if line != "" && !strings.HasPrefix(line, "| ") && line != "|---|---|---|" { // (an empty line is between the two tables)
			t.Errorf("the fold of README.md hides more than the table: %q", line)
		}
	}
	shown := regexp.MustCompile("(?s)```.*?```|<picture>.*?</picture>").ReplaceAllString(strings.Replace(doc, folds[0][0], "", 1), "")
	if n := len(strings.Fields(shown)); n > 1250 {
		t.Errorf("README.md shows %d words, at most 1,250", n)
	}
	for _, f := range staleIn(t, doc) {
		if !strings.HasPrefix(f, "a link into a nested module: ") { // the module zip is AGENTS.md's: the README is read in the repository
			t.Errorf("README.md: %s", f)
		}
	}
	lean := strings.SplitN(read(t, "docs/lean.md"), "\n\n", 3)
	if len(lean) < 3 || !strings.HasPrefix(lean[1], "Like Cedar") || !strings.Contains(plain(doc), plain(lean[1])) {
		t.Error("README.md does not say the first paragraph of docs/lean.md word for word")
	}
}

// codeLines is the lines of the files under dir that end in ext and keep admits, without the empty ones and those that begin with comment.
func codeLines(t *testing.T, dir, ext, comment string, keep func(path string) bool) (n int) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ext) || !keep(filepath.ToSlash(path)) {
			return err
		}
		b, err := os.ReadFile(path) // #nosec G122 -- the repository's own files
		for line := range strings.SplitSeq(string(b), "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, comment) {
				n++
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTheSizesOfTheReadme: the size of the example ERP in the README is counted, and so is what it stands on: the packages of z0 it links.
func TestTheSizesOfTheReadme(t *testing.T) {
	t.Parallel()
	const erp = "../../examples/erp"
	byHand := func(path string) bool { // no test, no test helper (erptest, banktest, opstest), nothing generated
		return !strings.HasSuffix(path, "_test.go") && !strings.HasSuffix(path, "_gen.go") && !strings.HasSuffix(filepath.ToSlash(filepath.Dir(path)), "test")
	}
	size := 0
	rules, err := filepath.Glob(erp + "/internal/erptest/rules/*.json") // what the owner of its tests puts in force: the program has none
	if err != nil || len(rules) == 0 {
		t.Fatalf("no rules of the ERP: %v", err)
	}
	for _, f := range rules {
		size += len(read(t, strings.TrimPrefix(filepath.ToSlash(f), "../../")))
	}
	thousands := func(n int) string {
		if n < 1000 {
			return strconv.Itoa(n)
		}
		return fmt.Sprintf("%d,%03d", n/1000, n%1000)
	}
	want := fmt.Sprintf("**%s lines of go, %s of sql and %d kb of rules and workflows written as json**",
		thousands(codeLines(t, erp, ".go", "//", byHand)), thousands(codeLines(t, erp+"/z0", ".sql", "--", byHand)), (size+500)/1000)
	if !strings.Contains(plain(read(t, "README.md")), want) {
		t.Errorf("README.md does not say %q", want)
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-f", `{{if .Module}}{{.ImportPath}} {{.Dir}} {{range .GoFiles}}{{.}},{{end}}{{end}}`, ".")
	cmd.Dir = erp
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for line := range strings.Lines(string(out)) {
		p := strings.Fields(line)
		if len(p) != 3 || !strings.HasPrefix(p[0], "github.com/agentum-cloud/z0") || strings.Contains(p[0], "/examples/") {
			continue
		}
		files := strings.Split(p[2], ",")
		n += codeLines(t, p[1], ".go", "//", func(path string) bool {
			return filepath.Dir(path) == filepath.Clean(p[1]) && slices.Contains(files, filepath.Base(path))
		})
	}
	if n <= 50_000 || !strings.Contains(plain(read(t, "README.md")), "more than 50,000 lines of z0") {
		t.Errorf("the ERP stands on %d lines of z0; README.md says more than 50,000", n)
	}
}

// TestThePicturesAreTheirSource: each picture of docs/diagrams is what render.sh makes of its source, and the declaration it shows is one of
// the example's. The operations of one-model.svg.in and the descriptions of the pictures in the README are not held by a test.
func TestThePicturesAreTheirSource(t *testing.T) {
	t.Parallel()
	sources, err := filepath.Glob("../../docs/diagrams/*.svg.in")
	if err != nil || len(sources) == 0 {
		t.Fatalf("no picture: %v", err)
	}
	order := read(t, "examples/orders/z0/schema/order.go")
	for _, src := range sources {
		base := "docs/diagrams/" + strings.TrimSuffix(filepath.Base(src), ".svg.in")
		text := read(t, base+".svg.in")
		for _, theme := range []string{"light", "dark"} {
			want := text
			for _, m := range regexp.MustCompile(`(?m)^s/(\w+)/(#\w+)/g$`).FindAllStringSubmatch(read(t, "docs/diagrams/"+theme+".sed"), -1) {
				want = strings.ReplaceAll(want, m[1], m[2])
			}
			if read(t, base+"-"+theme+".svg") != want {
				t.Errorf("%s-%s.svg is not made from its source: run docs/diagrams/render.sh", base, theme)
			}
		}
		for _, call := range regexp.MustCompile(`z0\.\w+\("\w+"\)`).FindAllString(text, -1) {
			if !strings.Contains(order, call) {
				t.Errorf("%s shows %s, which order.go does not say", base, call)
			}
		}
	}
}

// TestEveryScreenIsShownInBothModes: a document that shows a picture of docs/screens (contrib/ui/web/scripts/pictures.sh makes them) shows the light and the
// dark one, each to whom it is for, both are there and not the same, and no picture is there that no document shows.
func TestEveryScreenIsShownInBothModes(t *testing.T) {
	t.Parallel()
	list, err := exec.CommandContext(t.Context(), "git", "-C", "../..", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "*.md").Output()
	if err != nil {
		t.Fatal(err)
	}
	pair := regexp.MustCompile(`<source media="\(prefers-color-scheme: dark\)" srcset="([^"]*\bscreens/[^"]+)">\s*<img src="([^"]*\bscreens/[^"]+)"`)
	shown := map[string]bool{}
	for _, doc := range strings.FieldsFunc(string(list), func(r rune) bool { return r == 0 }) {
		text := read(t, doc)
		pairs := pair.FindAllStringSubmatch(text, -1)
		if n := strings.Count(text, `screens/`); n != 2*len(pairs) {
			t.Errorf("%s names docs/screens %d times, and shows %d pictures as a dark source and a light image", doc, n, len(pairs))
		}
		for _, m := range pairs {
			dark, light := filepath.ToSlash(filepath.Join(filepath.Dir(doc), m[1])), filepath.ToSlash(filepath.Join(filepath.Dir(doc), m[2]))
			if !strings.Contains(dark, "-dark.") || strings.Replace(dark, "-dark.", "-light.", 1) != light {
				t.Errorf("%s shows %s in dark and %s in light", doc, dark, light)
			}
			shown[dark], shown[light] = true, true
			a, errA := os.ReadFile("../../" + dark)
			b, errB := os.ReadFile("../../" + light)
			if errA != nil || errB != nil || bytes.Equal(a, b) {
				t.Errorf("%s shows %s and %s: %v, %v, the same: %t", doc, dark, light, errA, errB, bytes.Equal(a, b))
			}
		}
	}
	files, err := os.ReadDir("../../docs/screens")
	if err != nil || len(files) == 0 {
		t.Fatalf("no picture: %v", err)
	}
	for _, f := range files {
		if !shown["docs/screens/"+f.Name()] {
			t.Errorf("no document shows docs/screens/%s", f.Name())
		}
	}
}

// maxLine and maxParagraph are the most characters of a line of prose, and of a paragraph once its lines are joined as a page shows it: a longer one holds
// more facts than a reader finds in it. It is cut into sentences of their own, a list or a table, and not wrapped.
const maxLine, maxParagraph = 300, 700

// prose is the paragraphs of a Markdown page, each by the number of its first line, from 1: an item of a list and a heading are one each. Left out are a
// fenced block and a row of a table. unclosed is the line of a fence that nothing closes, which would hide the rest of the page, or 0.
func prose(doc string) (paragraphs map[int][]string, unclosed int) {
	paragraphs = map[int][]string{}
	starts := regexp.MustCompile(`^([-*+]|\d+\.|#+) `)
	fence, first := "", 0 // the fence we are in, and the first line of the paragraph we are in
	for i, line := range strings.Split(doc, "\n") {
		text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "> "))
		mark := text[:len(text)-len(strings.TrimLeft(text, "`"))]
		switch {
		case fence != "":
			if text == mark && len(mark) >= len(fence) {
				fence, unclosed = "", 0
			}
		case len(mark) >= 3 && !strings.Contains(text[len(mark):], "`"): // (with one it is code in a line of prose)
			fence, first, unclosed = mark, 0, i+1
		case text == "", strings.HasPrefix(text, "| ") && strings.HasSuffix(text, "|"):
			first = 0
		default:
			if first == 0 || starts.MatchString(text) {
				first = i + 1
			}
			paragraphs[first] = append(paragraphs[first], line)
			if strings.HasPrefix(text, "#") {
				first = 0
			}
		}
	}
	return paragraphs, unclosed
}

// longLines is the lines of a Markdown page that are over maxLine, the first lines of the paragraphs over maxParagraph, and the line of a fence that
// nothing closes. The address of a link is not counted. A block of HTML, which begins with a tag alone on its line, is no paragraph: its lines alone count.
func longLines(doc string) (long []int) {
	address, tag := regexp.MustCompile(`\]\([^) ]*`), regexp.MustCompile(`^\s*</?[a-z][^<>]*>\s*$`)
	size := func(text string) int { return utf8.RuneCountInString(address.ReplaceAllString(text, "](")) }
	paragraphs, unclosed := prose(doc)
	if unclosed > 0 {
		long = append(long, unclosed)
	}
	for first, lines := range paragraphs {
		for i, line := range lines {
			if size(line) > maxLine {
				long = append(long, first+i)
			}
		}
		if size(strings.Join(strings.Fields(strings.Join(lines, " ")), " ")) > maxParagraph && !tag.MatchString(lines[0]) {
			long = append(long, first)
		}
	}
	slices.Sort(long)
	return slices.Compact(long)
}

// TestNoLineOfThePagesIsLong: the pages of docs/, the README, AGENTS.md and the READMEs of contrib/ hold no line of prose over maxLine and no
// paragraph over maxParagraph.
func TestNoLineOfThePagesIsLong(t *testing.T) {
	t.Parallel()
	list, err := exec.CommandContext(t.Context(), "git", "-C", "../..", "ls-files", "-z", "--cached", "--others", "--exclude-standard",
		"README.md", "AGENTS.md", ":(glob)docs/*.md", ":(glob)contrib/**/README.md").Output()
	if err != nil {
		t.Fatal(err)
	}
	pages := strings.FieldsFunc(string(list), func(r rune) bool { return r == 0 })
	if len(pages) < 30 || !slices.Contains(pages, "docs/identity.md") || !slices.Contains(pages, "contrib/identity/oidc/README.md") {
		t.Fatalf("%d pages: %q", len(pages), pages)
	}
	for _, page := range pages {
		for _, n := range longLines(read(t, page)) {
			t.Errorf("%s:%d: a line of over %d characters, a paragraph of over %d, or a fence that nothing closes: a sentence for each fact, a list where they are alike, a table where they have the same columns", page, n, maxLine, maxParagraph)
		}
	}
}

func TestALongLineIsFound(t *testing.T) {
	t.Parallel()
	fits, long := strings.Repeat("é", maxLine), strings.Repeat("é", maxLine+1)
	half := strings.Repeat("é", maxParagraph/3) // with two spaces between them, three are a paragraph that is too long
	for doc, want := range map[string][]int{
		fits:                                     nil,
		"a\n" + long:                             {2},
		"- " + fits:                              {1},
		"> " + fits:                              {1},
		"# " + fits:                              {1},
		"| " + long + " |":                       nil,
		"|" + long:                               {1},
		"| no row: " + long:                      {1},
		"[a](" + long + ")":                      nil,
		"[" + long + "](a)":                      {1},
		"[a](b \"" + long + "\")":                {1},
		"```sh\n" + long + "\n```":               nil,
		"  ```\n" + long + "\n  ```":             nil,
		"```\n```\n" + long:                      {3},
		"````\n```\n" + long + "\n````\n" + long: {5},
		"```\n```sh\n" + long + "\n```\n" + long: {5},
		"```a``` " + long:                        {1},
		"a\n```\n" + long:                        {2},
		half + "\n" + half:                       nil,
		"a\n\n" + half + "\n" + half + "\n  " + half + "é":    {3},
		"- " + half + "\n  " + half + "\n  " + half + "é":     {1},
		"> " + half + "\n> " + half + "\n> " + half + "é":     {1},
		half + "\n- " + half + "\n- " + half + "\n1. " + half: nil,
		half + "\n" + half + "\n\n" + half + "\n" + half:      nil,
		"<picture>\n" + half + "\n" + half + "\n" + half:      nil,
		"<b>a</b> " + half + "\n" + half + "\n" + half:        {1},
		"<picture>\n" + long:                                  {2},
	} {
		if got := longLines(doc); !slices.Equal(got, want) {
			t.Errorf("%.40q: %d, want %d", doc, got, want)
		}
	}
}

// TestTheRootHasOneTestFileForEachSubject: GitHub lists every file of the root above the README, so a new test goes into the file of its subject,
// not into a file of its own (docs/contributing.md).
func TestTheRootHasOneTestFileForEachSubject(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("../../*_test.go")
	if err != nil || len(files) == 0 || len(files) > 40 {
		t.Errorf("%d test files in the root (%v), want 1 to 40: add to the file of the subject", len(files), err)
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

// TestTheTestsOfTheReadmeExist: in the README's two tables, of what is Stable and of what may change, each test is a link to the file that has it, with
// its name as the title; each law is a link to a module of z0-laws that a comment of the Go code cites; and only what is not built has no test.
func TestTheTestsOfTheReadmeExist(t *testing.T) {
	t.Parallel()
	doc, tests, name := read(t, "README.md"), testNames(t), regexp.MustCompile(`\bTest[A-Z]\w+`)
	for _, n := range name.FindAllString(doc, -1) {
		if !tests[n] {
			t.Errorf("README.md names %s, which is no test", n)
		}
	}
	cited, law := map[string]bool{}, regexp.MustCompile(`// Law: (\w+)\.`)
	if err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() && slices.Contains([]string{".git", "testdata", "node_modules"}, d.Name()) {
			return cmp.Or(err, fs.SkipDir)
		}
		if strings.HasSuffix(path, ".go") {
			src, err := os.ReadFile(path) // #nosec G304 -- a file of this repository
			for _, m := range law.FindAllSubmatch(src, -1) {
				cited[string(m[1])] = true
			}
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	link := regexp.MustCompile(`^\[[^\]]+\]\(([^ )]+)(?: "(Test\w+)")?\)$`)
	const laws = "https://github.com/agentum-cloud/z0-laws/blob/main/Z0laws/"
	parts := strings.Split(doc, " | Tests | Laws |\n|---|---|---|\n")
	if len(parts) != 3 || !strings.HasSuffix(parts[0], "\n| Stable") || !strings.HasSuffix(parts[1], "\n| Works, may change") {
		t.Fatalf("README.md has not the two tables of features")
	}
	rows := 0
	for _, part := range parts[1:] {
		table, _, _ := strings.Cut(part, "\n\n")
		for row := range strings.SplitSeq(table, "\n") {
			rows++
			cells := strings.Split(strings.Trim(row, "| "), " | ")
			if len(cells) != 3 {
				t.Errorf("not three cells: %s", row)
				continue
			}
			if built := !strings.HasSuffix(cells[0], ", not built yet"); built == (cells[1] == "none") {
				t.Errorf("only what is not built has no test: %s", row)
			}
			for _, one := range strings.Split(cells[1], "), ") {
				m := link.FindStringSubmatch(strings.TrimSuffix(one, ")") + ")")
				if cells[1] != "none" && (m == nil || m[2] == "" || !strings.Contains(read(t, m[1]), "\nfunc "+m[2]+"(")) {
					t.Errorf("no link to the file of a test: %s", one)
				}
			}
			for _, one := range strings.Split(cells[2], ", ") {
				m := link.FindStringSubmatch(one)
				if cells[2] != "none" && (m == nil || !cited[strings.TrimSuffix(strings.TrimPrefix(m[1], laws), ".lean")]) {
					t.Errorf("no link to a law that the code cites: %s", one)
				}
			}
		}
	}
	if rows < 20 {
		t.Errorf("the tables of README.md have %d rows", rows)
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

func TestFlowPreviewWords(t *testing.T) {
	t.Parallel()
	const about = "This preview shows what you can see, but the flow's own account may see less and send something different or stop."
	for _, path := range []string{"docs/flow.md", "contrib/ui/web/src/locales/en.json"} {
		if !strings.Contains(read(t, path), about) {
			t.Errorf("%s must explain whose view the preview uses", path)
		}
	}
	ui := read(t, "docs/ui.md")
	_, after, found := strings.Cut(ui, "### Trying a flow")
	if !found || !strings.Contains(ui, "- What you changed is kept in this tab") || strings.Contains(after, "- What you changed is kept in this tab") {
		t.Error("the note about unsaved edits belongs to the editor")
	}
}
