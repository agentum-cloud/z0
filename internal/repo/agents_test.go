// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// commandRows is the words that name each command of an app: the first word of each row of the table `commands` in cli.go, and what follows it
// up to an argument (`migrate diff NAME` is migrate, diff).
func commandRows(t *testing.T) (rows [][]string) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "../../cli.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if !ok || v.Names[0].Name != "commands" {
			return true
		}
		for _, e := range v.Values[0].(*ast.CompositeLit).Elts {
			var row []string
			for _, w := range strings.Fields(strings.Trim(str(e.(*ast.CompositeLit).Elts[0]), "[]")) {
				if w != strings.ToUpper(w) {
					row = append(row, w)
				}
			}
			rows = append(rows, row)
		}
		return false
	})
	if len(rows) == 0 {
		t.Fatal("cli.go has no table named commands")
	}
	return rows
}

// toolCommands is the commands of cmd/z0, read from its usage text.
func toolCommands(t *testing.T) (names []string) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "../../cmd/z0/main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok && v.Names[0].Name == "usage" {
			for _, m := range regexp.MustCompile(`(?m)^(?:usage:)? +z0 (\w+)`).FindAllStringSubmatch(str(v.Values[0]), -1) {
				names = append(names, m[1])
			}
		}
		return true
	})
	if len(names) == 0 {
		t.Fatal("cmd/z0/main.go has no usage that names a command")
	}
	return names
}

// anchors is the fragments a Markdown page answers: each heading outside a code block in lower case, its spaces as dashes, its punctuation gone.
func anchors(doc string) (as []string) {
	doc = regexp.MustCompile("(?ms)^```.*?^```").ReplaceAllString(doc, "")
	for _, m := range regexp.MustCompile(`(?m)^#+ (.*)$`).FindAllStringSubmatch(doc, -1) {
		as = append(as, strings.ReplaceAll(regexp.MustCompile(`[^\w -]`).ReplaceAllString(strings.ToLower(m[1]), ""), " ", "-"))
	}
	return as
}

// staleIn is what an agent guide says that the code or the tree does not: a name of package z0 that is not in the golden of its API, a
// command that is no row of the table of an app or of cmd/z0, a variable stability.md does not list, a link to no file, to a heading that is
// gone or to a file of a nested module (which is not in the module zip the reader has), and a source of a request policy-reference.md does not name.
func staleIn(t *testing.T, doc string) (faults []string) {
	t.Helper()
	api, vars, rows, tool := read(t, "internal/repo/testdata/api.txt"), read(t, "docs/stability.md"), commandRows(t), toolCommands(t)
	for _, m := range regexp.MustCompile(`\bz0\.([A-Z]\w*)`).FindAllStringSubmatch(doc, -1) {
		if !regexp.MustCompile(`(?m)^(?:func|type|var|const) ` + m[1] + `\b|^\t` + m[1] + `\b.*=`).MatchString(api) {
			faults = append(faults, "no name of package z0: "+m[0])
		}
	}
	for _, m := range regexp.MustCompile("go run \\.([^`|#\n]*)").FindAllStringSubmatch(doc, -1) {
		if words := strings.Fields(m[1]); len(words) > 0 && !slices.ContainsFunc(rows, func(row []string) bool {
			return len(words) >= len(row) && slices.Equal(words[:len(row)], row)
		}) {
			faults = append(faults, "no command of an app: "+m[0])
		}
	}
	for _, m := range regexp.MustCompile(`go tool z0 ?(\w*)`).FindAllStringSubmatch(doc, -1) {
		if !slices.Contains(tool, m[1]) {
			faults = append(faults, "no command of cmd/z0: "+m[0])
		}
	}
	for _, v := range regexp.MustCompile(`\bZ0_[A-Z0-9_]+`).FindAllString(doc, -1) {
		if !strings.Contains(vars, "`"+v+"`") {
			faults = append(faults, "no variable of stability.md: "+v)
		}
	}
	for _, v := range regexp.MustCompile(`\$request\.\w+`).FindAllString(doc, -1) {
		if !strings.Contains(read(t, "docs/policy-reference.md"), "`"+v+"`") {
			faults = append(faults, "no source of policy-reference.md: "+v)
		}
	}
	for _, m := range regexp.MustCompile(`(?:\]\(|(?:src|srcset|href)=")([^)#" ]*)#?([^)" ]*)(?: "[^"]*")?[)"]`).FindAllStringSubmatch(doc, -1) {
		file, heading := m[1], m[2]
		if strings.HasPrefix(file, "https://") { // another site: not asked here
			continue
		}
		b, err := os.ReadFile("../../" + file)
		if file == "" { // a heading of the page itself
			b, err = []byte(doc), nil
		}
		if err != nil {
			faults = append(faults, "a link to no file: "+file)
			continue
		}
		if heading != "" && !slices.Contains(anchors(string(b)), heading) {
			faults = append(faults, "a link to no heading: "+file+"#"+heading)
		}
		for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
			if _, err := os.Stat("../../" + dir + "/go.mod"); err == nil {
				faults = append(faults, "a link into a nested module: "+file)
			}
		}
	}
	return faults
}

// maxPage is what an AI agent is shown of a file in one piece by the tools we know: of a longer page it loses the middle without a word.
const maxPage = 10_000

// TestAgentsMDIsCurrent: AGENTS.md, which an AI agent that writes an app reads in the module of its version, says nothing stale (staleIn).
// What its blocks do is run by cmd/z0 (TestAgentsMDIsWhatAnInitAppRuns).
func TestAgentsMDIsCurrent(t *testing.T) {
	t.Parallel()
	doc := read(t, "AGENTS.md")
	for _, f := range staleIn(t, doc) {
		t.Errorf("AGENTS.md: %s", f)
	}
	if n := utf8.RuneCountInString(doc); n >= maxPage {
		t.Errorf("AGENTS.md has %d characters, want fewer than %d", n, maxPage)
	}
}

// TestAStaleAgentsMDIsFound: each fault staleIn looks for is one, and the forms the guide may use are none.
func TestAStaleAgentsMDIsFound(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{
		"`z0.Act` `z0.WithSeed(data)` `z0.KindPerson` `z0.Schema`",
		"`go run .` `go run . migrate diff NAME` `go run . init --owner ann` `go run . serve`",
		"`go tool z0 init` `go tool z0 generate -check ./z0/schema`", "`Z0_LISTEN`",
		"[a](docs/schema.md) [b](docs/schema.md#5-migrations-and-the-check-at-start) [c](examples/policy/seed.json)",
		"## A page\n[a](#a-page) [b](https://example.com/x#y)",
	} {
		if f := staleIn(t, ok); len(f) > 0 {
			t.Errorf("%s: %q", ok, f)
		}
	}
	for bad, want := range map[string]string{
		"`z0.MoveTo`":                      "no name of package z0",
		"`z0.Ac`":                          "no name of package z0",
		"`z0.Actor`":                       "no name of package z0", // a member of a struct
		"`go run . policy force-activate`": "no command of an app",
		"`go run . migrate`":               "no command of an app",
		"`go run . migrate up`":            "no command of an app",
		"`go tool z0 new`":                 "no command of cmd/z0",
		"`Z0_STORE=memory`":                "no variable of stability.md",
		"[a](docs/moves.md)":               "a link to no file",
		"[a](docs/schema.md#moves)":        "a link to no heading",
		"[a](#moves)":                      "a link to no heading",
		`<img src="docs/none.svg">`:        "a link to no file",
		"[a](examples/orders/README.md)":   "a link into a nested module",
		"`$request.type`":                  "no source of policy-reference.md",
	} {
		if f := staleIn(t, bad); len(f) != 1 || !strings.Contains(f[0], want) {
			t.Errorf("%.40s: %q, want one fault %q", bad, f, want)
		}
	}
}

// TestTheSkillSaysNothingStale: the skill that is given to a coding agent has the form every agent reads (its name is its directory, the description fits),
// is short, and says nothing that the code does not (staleIn). It is read outside the tree, so it links to nothing beside it.
func TestTheSkillSaysNothingStale(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("../../skills/*/*")
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != "SKILL.md" {
		t.Fatalf("the skills hold %q (%v), want one SKILL.md", files, err)
	}
	doc := read(t, strings.TrimPrefix(filepath.ToSlash(files[0]), "../../"))
	head := regexp.MustCompile(`^---\nname: ([a-z0-9-]{1,64})\ndescription: (.+)\n---\n`).FindStringSubmatch(doc)
	if head == nil {
		t.Fatalf("the skill does not begin with its name and its description:\n%.300s", doc)
	}
	if dir := filepath.Base(filepath.Dir(files[0])); head[1] != dir {
		t.Errorf("the skill %s is in the directory %s", head[1], dir)
	}
	if n := utf8.RuneCountInString(head[2]); n > 1024 || strings.Contains(head[2], ": ") || strings.Contains(head[2], " #") {
		t.Errorf("the description has %d characters, at most 1,024, or a sign that YAML reads as its own: %s", n, head[2])
	}
	if n := utf8.RuneCountInString(doc); n >= 5000 {
		t.Errorf("the skill has %d characters, want fewer than 5,000", n)
	}
	for _, m := range regexp.MustCompile(`\]\(([^)]*)\)`).FindAllStringSubmatch(doc, -1) {
		if !strings.HasPrefix(m[1], "https://") {
			t.Errorf("the skill links to %s, which is not where it is read", m[1])
		}
	}
	for _, f := range append(staleIn(t, doc), overclaims("", doc)...) {
		t.Errorf("the skill: %s", f)
	}
}

// TestTheLinksOfThePagesAreThere: each Markdown link, `[text](target)`, of each page of the tree to a file or a heading of the tree finds it.
func TestTheLinksOfThePagesAreThere(t *testing.T) {
	t.Parallel()
	link, seen := regexp.MustCompile(`\]\(([^)#: ]*)(?:#([^) ]*))?\)`), 0
	err := filepath.WalkDir("../..", func(page string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(page) != ".md" {
			if d != nil && d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") { // (.git is a file in a worktree, and SkipDir of a file leaves out all that is beside it)
				return filepath.SkipDir
			}
			return err
		}
		doc, err := os.ReadFile(page)
		if err != nil {
			return err
		}
		for _, m := range link.FindAllStringSubmatch(string(doc), -1) {
			target := page
			if m[1] != "" {
				target = filepath.Join(filepath.Dir(page), m[1])
			}
			seen++
			if _, err := os.Stat(target); err != nil {
				t.Errorf("%s: a link to no file: %s", page, m[0])
			} else if m[2] != "" && filepath.Ext(target) == ".md" {
				if b, err := os.ReadFile(target); err != nil || !slices.Contains(anchors(string(b)), m[2]) {
					t.Errorf("%s: a link to no heading: %s", page, m[0])
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 100 {
		t.Errorf("%d links read, want the hundreds the pages have", seen)
	}
}
