// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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
		"`z0.Act` `z0.WithPool(pool)` `z0.KindPerson` `z0.Schema`",
		"`go run .` `go run . migrate diff NAME` `go run . init --owner ann` `go run . serve`",
		"`go tool z0 init` `go tool z0 generate -check ./z0/schema`", "`Z0_LISTEN`",
		"[a](docs/schema.md) [b](docs/schema.md#5-migrations-and-the-check-at-start) [c](examples/policy/policy.go)",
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

// theSection is the command of AGENTS.md that prints one section of a page: of this one, or of another by its title and its page.
const theSection = `sed -n '/^#* Actions/,/^#/p' DIR/docs/schema.md`

// mapFaults is what is wrong with the table of guide that leads from a task to sections, whose pages are in dir/docs, and the sections it names, by their page and
// title. Each is printed by the command of the guide itself.
func mapFaults(t *testing.T, guide, dir string) (faults []string, sections map[string]string) {
	t.Helper()
	_, table, _ := strings.Cut(guide, "\n| Task | Page: sections |\n|---|---|\n")
	table, _, _ = strings.Cut(table, "\n\n")
	sections = map[string]string{}
	for row := range strings.Lines(table) {
		cells, page := strings.Split(strings.Trim(row, "| \n"), " | "), ""
		for title := range strings.SplitSeq(cells[len(cells)-1], "; ") {
			if m := regexp.MustCompile("^`([\\w-]+)`: (.+)$").FindStringSubmatch(title); m != nil {
				page, title = m[1], m[2]
			}
			sections[page+": "+title] = ""
			fault := func(what string) { faults = append(faults, page+": "+title+": "+what) }
			doc, err := os.ReadFile(filepath.Join(dir, "docs", page+".md"))
			if err != nil {
				fault("no such page")
				continue
			}
			if n := len(regexp.MustCompile(`(?m)^#* `+regexp.QuoteMeta(title)).FindAll(doc, -1)); n != 1 {
				fault("it begins " + strconv.Itoa(n) + " lines")
				continue
			}
			show := exec.CommandContext(t.Context(), "sh", "-c", strings.NewReplacer("Actions", title, "schema", page, "DIR", ".").Replace(theSection))
			show.Dir = dir
			out, err := show.CombinedOutput()
			sections[page+": "+title] = string(out)
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			switch {
			case err != nil || !strings.HasPrefix(lines[0], "#"):
				fault("not printed: " + lines[0])
			case utf8.RuneCount(out) >= maxPage:
				fault("too long")
			case strings.Count(string(out), "```")%2 != 0 || slices.ContainsFunc(lines[1:max(1, len(lines)-1)], func(line string) bool { return strings.HasPrefix(line, "#") }):
				fault("cut short: a line inside it begins with #")
			}
		}
	}
	return faults, sections
}

// TestTheMapLeadsToItsSections: each title of the table of AGENTS.md is one section of its page, which the command of the guide prints whole and within what an
// agent is shown in one piece. The skill has the same command.
func TestTheMapLeadsToItsSections(t *testing.T) {
	t.Parallel()
	guide := read(t, "AGENTS.md")
	for _, doc := range []string{guide, read(t, "skills/z0-business-app/SKILL.md")} {
		if !strings.Contains(doc, "\n"+theSection+"\n") {
			t.Errorf("a guide does not say, on a line of its own: %s\n%.200s", theSection, doc)
		}
	}
	faults, sections := mapFaults(t, guide, "../..")
	for _, f := range faults {
		t.Errorf("AGENTS.md: %s", f)
	}
	if len(sections) < 15 {
		t.Errorf("the table of AGENTS.md names %d sections: does this test still read it?", len(sections))
	}

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	page := "# A page\n## 1. Good: `x`\ntext\n### Below\n## Twice\n## Twice more\n## Long\n" + strings.Repeat("é", maxPage) + "\n## Cut\n```sh\n# a comment\n```\n## In/two\n## Last\ntext\n"
	if err := os.WriteFile(filepath.Join(dir, "docs", "a.md"), []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	for cell, want := range map[string]string{
		"`a`: 1. Good; Last": "", "`a`: Gone": "begins 0 lines", "`a`: Twice": "begins 2 lines", "`a`: Long": "too long", "`a`: Cut": "cut short", "`a`: In/two": "not printed",
		"`b`: Last": "no such page",
	} {
		got, _ := mapFaults(t, "\n| Task | Page: sections |\n|---|---|\n| a task | "+cell+" |\n\nmore", dir)
		if want == "" && len(got) != 0 || want != "" && (len(got) != 1 || !strings.Contains(got[0], want)) {
			t.Errorf("%s: %q, want %q", cell, got, want)
		}
	}
}

// aRule is a line that holds a rule about who may do what, a flow, the way to save one, or a person who is made up to try it.
// inATask is what leads whoever writes the code of an application there in words.
var (
	aRule   = regexp.MustCompile(`"(hit|when|then|effect|stepId|trigger|table|definition)"\s*:|\bWithSeed\b|\b(decision|flow)_versions?\b|/(decisions|flows)\b|\b(?i:ann|bob|alice)\b`)
	inATask = regexp.MustCompile(`\bz0\.(As|WithActor|WithAuthority)\b|\b[Ss]ave (a|the|its|each) (rule|version)|[Ww]rite its rule|you draft it|an AI has written`)
	ofRules = regexp.MustCompile(`"(hit|then|effect|stepId)"\s*:|\bWithSeed\b`) // the text of a rule or of a flow itself, and the way to bring one in code
)

// linesOf is the lines of doc that one of the patterns finds.
func linesOf(doc string, patterns ...*regexp.Regexp) (found []string) {
	for line := range strings.Lines(doc) {
		if slices.ContainsFunc(patterns, func(p *regexp.Regexp) bool { return p.MatchString(line) }) {
			found = append(found, strings.TrimSpace(line))
		}
	}
	return found
}

// sectionAt is the section of a page whose heading has the anchor, up to the next heading, and the whole page for "".
func sectionAt(doc, anchor string) (section string) {
	if anchor == "" {
		return doc
	}
	in, fenced := false, false
	for line := range strings.Lines(doc) {
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(line, "#") {
			in = slices.Contains(anchors(line), anchor)
		}
		if in {
			section += line
		}
	}
	return section
}

// linked is what each link of doc, a text beside page, leads to in the documents of the tree: the section, or the whole page where the link names none.
func linked(t *testing.T, page, doc string) map[string]string {
	t.Helper()
	to := map[string]string{}
	for _, m := range regexp.MustCompile(`\]\(([^)#: ]*)(?:#([^) ]*))?\)`).FindAllStringSubmatch(doc, -1) {
		file := path.Join(path.Dir(page), m[1])
		if m[1] == "" { // a heading of the page itself
			file = page
		}
		if path.Ext(file) != ".md" || file == "CHANGELOG.md" { // (that says what each release did)
			continue
		}
		to[file+"#"+m[2]] = sectionAt(read(t, file), m[2])
	}
	return to
}

// TestNoBuildersTextHoldsARule: what a coding agent reads that writes an application, the skill, the guide, and the two files that z0 init writes for it, with each section
// that the map of the guide names, holds no table, no flow, no way to save one and no invented person. Nor does it lead to one: a rule or a flow, or the way to give
// one to the program, is on no page or section that these link to, and on none that a section of the map or of such a link leads on to. Who may do what is chosen in the running application.
func TestNoBuildersTextHoldsARule(t *testing.T) {
	t.Parallel()
	guide := read(t, "AGENTS.md")
	seen := map[string]bool{}
	holds := func(where, doc string, patterns ...*regexp.Regexp) {
		if doc == "" {
			t.Errorf("%s: nothing is there", where)
		}
		for _, line := range linesOf(doc, patterns...) {
			t.Errorf("%s: %.160s", where, line)
		}
	}
	leads := func(from, page, doc string) (sections map[string]string) {
		sections = linked(t, page, doc)
		for where, section := range sections {
			if !seen[where] {
				holds(from+" leads to "+where, section, ofRules)
			}
			seen[where] = true
		}
		return sections
	}
	for file, doc := range map[string]string{
		"AGENTS.md": guide, "skills/z0-business-app/SKILL.md": read(t, "skills/z0-business-app/SKILL.md"),
		"cmd/z0/template/AGENTS.md.tmpl": read(t, "cmd/z0/template/AGENTS.md.tmpl"), "cmd/z0/template/README.md.tmpl": read(t, "cmd/z0/template/README.md.tmpl"),
	} {
		// The prohibition itself is the only mention of As a guide may carry.
		holds(file, strings.ReplaceAll(doc, "Never set them by SQL, `Start` or `z0.As`.", ""), aRule, inATask)
		for where, section := range leads(file, "AGENTS.md", strings.ReplaceAll(doc, "{{.Docs}}", "docs/")) {
			page, _, _ := strings.Cut(where, "#")
			leads(where, page, section)
		}
	}
	_, sections := mapFaults(t, guide, "../..")
	for title, section := range sections {
		page, _, _ := strings.Cut(title, ":")
		holds("the map leads to "+title, section, aRule)
		leads(title, "docs/"+page+".md", section)
	}
	if len(seen) < 20 {
		t.Errorf("%d links were followed: does this test still read them?", len(seen))
	}

	for line, want := range map[string]bool{
		`{"key": "own", "then": {"effect": "allow"}}`: true, `z0.WithSeed(rules)`: true, "`POST /decisions`": true, "a `flow_version`": true, `do(201, "ann", "POST")`: true,
		`{"stepId": "cancel", "when": 1}`: true, "z0.WithActor(ctx, id)": true, "You save a rule there and stop": true,
		"You make no rule about who may do what, and no flow": false, `z0.Decimal("amount", 10, 2).Check(` + "`" + `{"field": "amount", "gt": 0}` + "`)": false, "An annual plan, and a decision": false,
	} {
		if got := len(linesOf(line, aRule, inATask)) == 1; got != want {
			t.Errorf("%s: found %t, want %t", line, got, want)
		}
	}
	if got := sectionAt("# A\n```sh\n# no heading\n```\n## B: `x`\ntext\n### C\nmore\n", "b-x"); got != "## B: `x`\ntext\n" {
		t.Errorf("the section is %q", got)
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

// The choice of a ready-made rule belongs to the owner in the running application.
func TestTheBuildersTextsNameNoTemplate(t *testing.T) {
	t.Parallel()
	choice := regexp.MustCompile(`(?i)\btemplates?\b|view=templates|ready-made rule`)
	for _, file := range []string{"AGENTS.md", "skills/z0-business-app/SKILL.md", "cmd/z0/template/AGENTS.md.tmpl", "cmd/z0/template/README.md.tmpl"} {
		if lines := linesOf(read(t, file), choice); len(lines) > 0 {
			t.Errorf("%s leads to a ready-made rule: %v", file, lines)
		}
	}
}

// Keep all the copies a person starts with in agreement, including what an
// already connected host reads from the server.
func taskWords(t *testing.T, phrases ...string) {
	t.Helper()
	for _, file := range []string{"AGENTS.md", "skills/z0-business-app/SKILL.md", "cmd/z0/template/AGENTS.md.tmpl", "cmd/z0/template/README.md.tmpl", "internal/mcp/server.go", "docs/mcp.md"} {
		doc := strings.ToLower(strings.Join(strings.Fields(read(t, file)), " "))
		for _, phrase := range phrases {
			if !strings.Contains(doc, phrase) {
				t.Errorf("%s lacks %q", file, phrase)
			}
		}
	}
}

func TestWorkingInTheNamedApplication(t *testing.T) {
	t.Parallel()
	taskWords(t, "same conversation", "only when the person asks", "named application", "/mcp", "inactive draft")
}
func TestARefusalEndsTheOperation(t *testing.T) {
	t.Parallel()
	taskWords(t, "report the refusal and stop", "no other credential", "no code change")
}
func TestBackToCodeOnRequest(t *testing.T) {
	t.Parallel()
	taskWords(t, "return to code only on request", "after deployment", "open the entry again")
}

func TestAWishWhileBuildingIsHandedOver(t *testing.T) {
	t.Parallel()
	const handover = "A wish about who may do what inside a request to build is handed over to the owner. It is no request for a draft."
	taskWords(t, strings.ToLower(handover))
	if !strings.Contains(read(t, "docs/by-hand.md"), handover) {
		t.Error("the guide by hand must distinguish a wish during building from a request for a draft")
	}
}

func TestNoBuildersTextHoldsADataStatement(t *testing.T) {
	t.Parallel()
	data := regexp.MustCompile(`(?i)\b(insert\s+into|delete\s+from|update\s+[\w".]+\s+set|merge\s+into|copy\s+[\w".]+\s+from\s+(?:stdin|program|')|truncate\s+table)\b`)
	check := func(where, doc string) {
		if s := data.FindString(doc); s != "" {
			t.Errorf("%s gives the builder %q", where, s)
		}
	}
	for _, file := range []string{"AGENTS.md", "skills/z0-business-app/SKILL.md", "cmd/z0/template/AGENTS.md.tmpl", "cmd/z0/template/README.md.tmpl"} {
		doc := read(t, file)
		check(file, doc)
		for _, s := range []string{"first records", "who stands in which list", "/batch", "dry run", "z0.As"} {
			if !strings.Contains(doc, s) {
				t.Errorf("%s leaves out %q", file, s)
			}
		}
		for where, section := range linked(t, "AGENTS.md", strings.ReplaceAll(doc, "{{.Docs}}", "docs/")) {
			check(where, section)
			page, _, _ := strings.Cut(where, "#")
			for target, body := range linked(t, page, section) {
				check(target, body)
			}
		}
	}
	_, sections := mapFaults(t, read(t, "AGENTS.md"), "../..")
	for title, section := range sections {
		check(title, section)
		page, _, _ := strings.Cut(title, ":")
		for target, body := range linked(t, "docs/"+page+".md", section) {
			check(target, body)
		}
	}
}
