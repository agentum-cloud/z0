// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"context"
	"go/build/constraint"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
)

// stubPasses is what the stubs print for a `go test -v -run ^(A|B)$`: a top-level PASS line for each name of the run, as go prints for a
// test that exists. A name in $SKIP matches nothing (a renamed test: no line), a name in $TWICE is in two packages (two lines).
const stubPasses = `r=; p=; for a; do [ "$p" = -run ] && r=$a; p=$a; done; r=${r#'^('}; r=${r%')$'}; IFS='|'
for n in $r; do case " $SKIP " in *" $n "*) ;; *) printf -- '--- PASS: %s (0s)\n' "$n"; case " $TWICE " in *" $n "*) printf -- '--- PASS: %s (0s)\n' "$n" ;; esac ;; esac; done; unset IFS`

// stubGo stands for the go command of bin/check: `go env` names a directory, and every `go test` logs the directory it ran in and the
// database settings it got, and fails when that is the module the test broke.
const stubGo = `#!/bin/sh
case "$1" in
env) echo "$STUBS" ;;
vet) pwd >>"$LOG.vet" ;;
test) pwd >>"$LOG"; echo "$@" >>"$LOG.args"; case "$*" in *" -v "*) ` + stubPasses + ` ;; esac; case "$(pwd)" in */"$BREAK") echo FAIL; exit 1 ;; esac ;;
esac
exit 0
`

// preflightCall is the one call of go that bin/check's preflight makes in the root, as stubLog logs it (-v makes the stubs print the nine
// passes the preflight counts).
const preflightCall = "go . test -count=1 -v -run ^(TestLayers|TestLiveHasOneHome|TestStabilityIsComplete|TestTheGoAPIGolden|TestOpenAPIGolden|TestDDLGolden|TestEntryDDLGolden|TestTheJoinDDLGolden|TestTheExampleMigrationsHoldTheModulesSQL)$ . ./internal/model ./internal/repo ./internal/rest"

// gateModules are the nested modules of the tree that bin/check vets, lints or tests.
const gateModules = "internal/z0vet contrib/identity contrib/settings contrib/audit contrib/mail contrib/storage-s3 contrib/ui examples/frontend-server examples/identity examples/oidc-keycloak examples/orders examples/outbox examples/pos-mcp examples/refund examples/memberships examples/relations examples/saas examples/settings-approval examples/erp examples/ui-page"

// TestEveryModuleOfTheTreeIsInTheGate: a directory with a go.mod (the root and testdata aside) is in gateModules, which TestFullGateRunsEveryStep
// ties to the steps of bin/check (vet, lint, tests and z0vet): a new contrib or example module is checked, or this fails.
func TestEveryModuleOfTheTreeIsInTheGate(t *testing.T) {
	t.Parallel()
	var found []string
	err := filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n := d.Name(); d.IsDir() && p != "../.." && (n == "testdata" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_")) {
			return filepath.SkipDir
		}
		if d.Name() == "go.mod" && filepath.Dir(p) != "../.." {
			found = append(found, filepath.ToSlash(strings.TrimPrefix(filepath.Dir(p), "../../")))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	if want := slices.Sorted(slices.Values(strings.Fields(gateModules))); !slices.Equal(found, want) {
		t.Errorf("modules with a go.mod %v, the gate checks %v: add the new module to bin/check (tmods) and to gateModules", found, want)
	}
}

// excludedTags are the build tags that no step of bin/check passes, each with its reason (none today).
var excludedTags = map[string]string{}

// untestedTags walks the tree under root and returns the build tags of its //go:build lines that bin/check (script) does not pass: a tag
// must be after -tags in the compile loop and in the go vet of the full gate, or no step compiles that file. Operating system, architecture
// and go1.N words are not tags of ours, nor is race: the toolchain sets it under -race, which every go test of the full gate passes (the
// racescale_race_test.go files), and --compile builds the !race side.
func untestedTags(root, script string, excluded map[string]string) ([]string, error) {
	var missing []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n := d.Name(); d.IsDir() && p != root && (n == "testdata" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, l := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(l, "package ") {
				break
			}
			if !constraint.IsGoBuild(l) {
				continue
			}
			x, err := constraint.Parse(l)
			if err != nil {
				return err
			}
			x.Eval(func(tag string) bool {
				_, ours := excluded[tag]
				builtin := strings.HasPrefix(tag, "go1.") || slices.Contains([]string{"linux", "darwin", "windows", "freebsd", "amd64", "arm64", "unix", "cgo", "race", "ignore"}, tag)
				if !ours && !builtin && (!strings.Contains(script, `tags="-tags `+tag+`"`) || !strings.Contains(script, "go vet -tags "+tag+" ")) && !slices.Contains(missing, tag) {
					missing = append(missing, tag)
				}
				return false
			})
		}
		return nil
	})
	slices.Sort(missing)
	return missing, err
}

// TestEveryBuildTagIsCompiled: a file under a build tag is compiled only by a step that passes the tag, so a tag no step passes (a second
// e2e-like tag in an example or a contrib) would break unseen. The real tree has e2e, which bin/check passes, and the toolchain's race; a
// temp tree shows the rest: a new tag is reported, an excluded one is not.
func TestEveryBuildTagIsCompiled(t *testing.T) {
	t.Parallel()
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := untestedTags("../..", string(script), excludedTags); err != nil || len(got) != 0 {
		t.Errorf("build tags no step of bin/check passes: %v (err %v): add -tags to the compile loop and the vet line, or to excludedTags", got, err)
	}
	for _, c := range []struct {
		name     string
		header   string
		excluded map[string]string
		want     []string
	}{
		{"a tag nothing passes", "//go:build zz\n", nil, []string{"zz"}},
		{"a tag that is passed", "//go:build e2e\n", nil, nil},
		{"an excluded tag", "//go:build zz\n", map[string]string{"zz": "needs hardware"}, nil},
		{"an expression, with a system word", "//go:build (e2e || zz) && linux\n", nil, []string{"zz"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "x_test.go"), []byte(c.header+"\npackage p\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := untestedTags(dir, string(script), c.excluded)
			if err != nil || !slices.Equal(got, c.want) {
				t.Errorf("tags reported %v (err %v), want %v", got, err, c.want)
			}
		})
	}
}

// z0vetPath is the temporary path of the z0vet binary that bin/check builds, which a test cannot know.
var z0vetPath = regexp.MustCompile(`(-vettool=|-o )\S+/z0vet\b`)

// vetCalls are the calls of go that bin/check makes to run the analyzers of internal/z0vet in module m (dir is its path as stubLog logs it,
// "." for the root): every analyzer fails the gate.
func vetCalls(m string) []string {
	tags := ""
	if m == "examples/identity" {
		tags = " -tags e2e"
	}
	return []string{"go " + m + " vet -vettool=<z0vet> -layers -txonly -panicvalue -shape -parshared -testhygiene -wrote -clock -claims" + tags + " ./..."}
}

// buildVetCall is the one build of the tool.
const buildVetCall = "go internal/z0vet build -o <z0vet> ./cmd/z0vet"

// stubLog is every tool of bin/check in the full-gate test: it logs "<tool> <directory relative to the tree, . for the root> <arguments>".
const stubLog = `#!/bin/sh
p=$(pwd); p=${p#"$ROOT"}; p=${p#/}
echo "$(basename "$0") ${p:-.} $*" >>"$LOG.calls"
[ "$(basename "$0") $1" != "go env" ] || echo "$STUBS"
[ "$(basename "$0") $1" != "go test" ] || case "$*" in *" -v "*) ` + stubPasses + ` ;; esac
exit 0
`

// TestFullGateRunsEveryStep runs the real bin/check with no flag against stubs that log each call: the full gate must vet, lint and
// test the root and each of the 14 nested modules (as jobs, Z0_FAST_JOBS at a time, the logs printed after), run deadcode, the licences and
// both scans, once each. A later edit of the module list or of a step that drops one from the full gate fails here. The parts that CI runs on
// machines of their own (the matrix of .github/workflows/check.yml) together make the same calls, once each: a job no part names fails here.
func TestFullGateRunsEveryStep(t *testing.T) {
	t.Parallel()
	parts := partsOfCI(t)
	t.Run("one run", func(t *testing.T) { t.Parallel(); fullGateRunsEveryStep(t, [][]string{nil}, nil) })
	t.Run("the parts of CI", func(t *testing.T) { t.Parallel(); fullGateRunsEveryStep(t, parts, []string{".", "contrib/identity"}) })
}

// partsOfCI is the arguments of bin/check on each machine of CI: the matrix of .github/workflows/check.yml.
func partsOfCI(t *testing.T) (parts [][]string) {
	t.Helper()
	workflow, err := os.ReadFile("../../.github/workflows/check.yml")
	if err != nil {
		t.Fatal(err)
	}
	matrix := regexp.MustCompile(`(?m)^ +part: \[(.+)\]$`).FindSubmatch(workflow)
	if matrix == nil {
		t.Fatal("check.yml has no list `part: [...]`")
	}
	for _, p := range strings.Split(string(matrix[1]), ", ") {
		parts = append(parts, strings.Fields(p))
	}
	return parts
}

// fullGateRunsEveryStep runs bin/check once with each list of arguments and wants every call of the full gate once in all the runs together; the tests of
// the modules halved in two calls, one with -run and one with -skip of the same pattern, which leave no test out.
func fullGateRunsEveryStep(t *testing.T, runs [][]string, halved []string) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	dir, stubs := t.TempDir(), t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	put := func(base, name, body string) {
		p := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(dir, "bin/check", string(script))
	for _, tool := range []string{"licenses", "scan", "protected"} {
		put(dir, "bin/"+tool, stubLog)
	}
	for _, m := range strings.Fields(gateModules) {
		put(dir, m+"/go.mod", "module m\n")
	}
	for _, tool := range []string{"go", "gofmt", "golangci-lint", "deadcode"} {
		put(stubs, tool, stubLog)
	}
	for _, args := range runs {
		cmd := exec.Command("sh", append([]string{"bin/check"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "ROOT=" + root, "LOG=" + filepath.Join(dir, "log")}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bin/check %v failed:\n%s", args, out)
		}
	}
	want := []string{
		"gofmt . -l .", "go . vet ./...", "golangci-lint . run ./...", preflightCall, "deadcode . -test ./...",
		"licenses . -check", "licenses . -check contrib/storage-s3",
		"go examples/orders run github.com/agentum-cloud/z0/cmd/z0 generate -check ./z0/schema",
		"go examples/erp run github.com/agentum-cloud/z0/cmd/z0 generate -check ./z0/app/...",
		"protected .", "scan . --test", "go . test -race -count=1 -timeout 40m ./...", "scan .", buildVetCall,
	}
	want = append(want, vetCalls(".")...) // the preflight runs it over the root and, below, over every module of the tree
	for _, m := range strings.Fields(gateModules) {
		want = append(want, vetCalls(m)...)
		want = append(want, "go "+m+" vet ./...", "golangci-lint "+m+" run ./...")
		switch m {
		case "examples/oidc-keycloak": // built and vetted, never run
		case "examples/identity":
			want = append(want, "go "+m+" vet -tags e2e ./...", "golangci-lint "+m+" run --build-tags e2e ./...", "go "+m+" test -tags e2e -count=1 .")
		case "examples/erp": // one package at a time
			want = append(want, "go "+m+" test -race -count=1 -p 1 -timeout 15m ./...")
		default:
			want = append(want, "go "+m+" test -race -count=1 -timeout 40m ./...")
		}
	}
	for _, m := range halved {
		i := slices.Index(want, "go "+m+" test -race -count=1 -timeout 40m ./...")
		want = append(want, want[i]+" -skip ^TestA")
		want[i] += " -run ^TestA"
	}
	log, _ := os.ReadFile(filepath.Join(dir, "log.calls"))
	got := map[string]int{}
	for _, l := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if !strings.HasPrefix(l, "go . env") { // go env GOCACHE is the free-disk check
			got[z0vetPath.ReplaceAllString(strings.TrimSpace(l), "$1<z0vet>")]++
		}
	}
	for _, w := range want {
		if got[w] != 1 {
			t.Errorf("the full gate ran %q %d times, want once", w, got[w])
		}
		delete(got, w)
	}
	for l, n := range got {
		t.Errorf("the full gate ran %q %d times, which the test does not expect", l, n)
	}
}

// TestTheDocsPartRunsWhatReadsADocument runs the real bin/check --docs over this tree with a go that only logs its call: a test that names a page is asked
// for, one that reads it by a function of its package too, and one that reads none is not. internal/repo is run whole.
func TestTheDocsPartRunsWhatReadsADocument(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"sh", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	stubs := t.TempDir()
	if err := os.WriteFile(filepath.Join(stubs, "go"), []byte("#!/bin/sh\n[ \"$1\" != env ] || { echo \"$STUBS\"; exit 0; }\necho \"$*\" >>\"$STUBS/log\"\n"+stubPasses+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "bin/check", "--docs")
	cmd.Dir = "../.."
	cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bin/check --docs failed:\n%s", out)
	}
	log, _ := os.ReadFile(filepath.Join(stubs, "log"))
	names := regexp.MustCompile(`\w+`).FindAllString(string(log), -1)
	for name, want := range map[string]bool{
		"TestTheSQLOfThePagesRuns": true, "TestAStrangerStartsAnApplication": true, "TestTheReadmeRuns": true, "TestThePageNamesTheTokenRoutesWhereTheyAre": true, // of four modules
		"TestTheFirstMinutesInABrowser": false, "TestTheDepartmentsOfThePolicyPage": true,
		"TestTheControlGroupOfThePolicyPage": true, // by a function
		"TestOpenAPI":                        false,
	} {
		if slices.Contains(names, name) != want {
			t.Errorf("bin/check --docs asks for %s: %v, want %v", name, !want, want)
		}
	}
	if !strings.Contains(string(log), "./internal/repo") {
		t.Error("bin/check --docs does not run internal/repo")
	}
}

// TestTheBrowserGateRunsInEachBrowser runs the real bin/check --web-e2e with stubs: with no browser named, the app, the example of the README, the sign-in, the rules, a page of an app's own, a rule that is chosen and a line that is changed are tested in
// Chromium and in WebKit, and what only Chromium can do in it; with one, in that one, and only it has to be installed. Each go test has the time limit of the other tests, said, and not
// the ten minutes of go. The parts CI runs on machines of their own (check.yml) are, together, every test in both browsers, once each.
func TestTheBrowserGateRunsInEachBrowser(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	ci := slices.DeleteFunc(partsOfCI(t), func(args []string) bool { return args[0] != "--web-e2e" })
	const built = "node --write" // examples/ui-page, whose build is not in git: once, before the first browser
	calls := func(b string) []string {
		return []string{
			"node " + b, built,
			b + " 7m examples/orders ^(TestTheAppInABrowser)$",
			b + " 7m examples/orders ^(TestTheExampleInABrowser)$",
			b + " 7m examples/identity ^(TestTheSignInInABrowser)$",
			b + " 7m examples/erp ^(TestTheRulesInABrowser)$",
			b + " 7m examples/ui-page ^(TestTheBoardInABrowser)$",
			b + " 7m contrib/ui ^(TestARuleIsChosenInABrowser)$",
			b + " 7m contrib/ui ^(TestALineIsChangedInABrowser)$",
		}
	}
	// what the pages offer for a line of a rule is asked of the service, with no browser, once
	offered := []string{"chromium 7m contrib/ui ^(TestWhatIsOfferedForALineIsSaved|TestWhatIsCountedIsWhatIsDrawn)$", "chromium 7m contrib/ui ^(TestWhatIsOfferedForAFlowIsSaved)$", "chromium 7m examples/orders ^(TestWhatIsOfferedForALineIsSaved)$", "chromium 7m examples/erp ^(TestWhatIsOfferedForALineIsSaved)$"}
	// what z0 init makes is served over http://localhost, from which WebKit keeps no Secure cookie; and WebKit has no authenticator for the passkeys after a move
	chromium := append(append(slices.Insert(calls("chromium"), 5, "chromium 7m examples/identity ^(TestThePasskeysAfterAMoveInABrowser)$"), offered...), "chromium 7m cmd/z0 ^(TestTheFirstMinutesInABrowser)$")
	both := append(append([]string{"node chromium webkit", built}, chromium[2:]...), calls("webkit")[2:]...)
	// WebKit is the slower, so CI has it on two machines: the application of examples/orders, and everything else
	webkit := calls("webkit")
	halves := [][]string{{webkit[0], webkit[2], webkit[3]}, append([]string{webkit[0], built}, webkit[4:]...)}
	for _, c := range []struct {
		name string
		runs [][]string
		want []string
	}{
		{"both", [][]string{{"--web-e2e"}}, both},
		{"chromium", [][]string{{"--web-e2e", "chromium"}}, chromium},
		{"webkit", [][]string{{"--web-e2e", "webkit"}}, calls("webkit")},
		{"CI", ci, append(append(slices.Clone(chromium), halves[0]...), halves[1]...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, stubs := t.TempDir(), t.TempDir()
			for base, files := range map[string]map[string]string{
				dir: {"bin/check": string(script), "go.mod": "module m\n", "examples/orders/go.mod": "module o\n", "examples/identity/go.mod": "module i\n", "examples/erp/go.mod": "module e\n", "examples/ui-page/go.mod": "module u\n", "contrib/ui/go.mod": "module c\n", "cmd/z0/main.go": "package main\n", "contrib/ui/web/node_modules/x": ""},
				stubs: {
					"go": `#!/bin/sh
[ "$1" != env ] || { echo "$STUBS"; exit 0; }
r=; l=; p=; for a; do case $p in -run) r=$a ;; -timeout) l=$a ;; esac; p=$a; done
at=$(basename "$(dirname "$PWD")")/$(basename "$PWD"); for a; do case $a in ./?*) at=${a#./} ;; esac; done # (a package of the root module)
echo "$Z0_WEB_BROWSER $l $at $r" >>"$LOG"
` + stubPasses + "\n",
					"node": "#!/bin/sh\nshift; echo \"node $*\" >>\"$LOG\"\n",
				},
			} {
				for name, body := range files {
					p := filepath.Join(base, name)
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, args := range c.runs {
				cmd := exec.Command("sh", append([]string{"bin/check"}, args...)...)
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "LOG=" + filepath.Join(dir, "log"), "Z0_WEB=1", "Z0_TEST_TIMEOUT=7m"}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("bin/check %v failed:\n%s", args, out)
				}
			}
			log, _ := os.ReadFile(filepath.Join(dir, "log"))
			if got := strings.Split(strings.TrimSpace(string(log)), "\n"); !slices.Equal(got, c.want) {
				t.Errorf("the browser gate made the calls\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// TestFullGateFailsWhenTheTestOfAModuleFails breaks the test of one module at a time (a plain one and the one with a tag) and runs the
// real bin/check with no flag: the gate fails, says FAIL, and keeps the log of the broken module. This is the red case of the merge gate,
// whose jobs run side by side.
func TestFullGateFailsWhenTheTestOfAModuleFails(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	// jobs is Z0_FAST_JOBS: the tests of the modules one after the other, two at a time (the default) or three at a time
	for _, c := range []struct{ broken, jobs string }{{"contrib/settings", "1"}, {"contrib/settings", "2"}, {"examples/identity", "2"}, {"examples/identity", "3"}} {
		broken := c.broken
		t.Run(broken+" jobs "+c.jobs, func(t *testing.T) {
			dir, stubs := t.TempDir(), t.TempDir()
			put := func(base, name, body string, mode os.FileMode) {
				p := filepath.Join(base, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			put(dir, "bin/check", string(script), 0o755)
			put(dir, "bin/licenses", "#!/bin/sh\n", 0o755)
			put(dir, "bin/scan", "#!/bin/sh\n", 0o755)
			put(dir, "bin/protected", "#!/bin/sh\n", 0o755)
			for _, m := range strings.Fields(gateModules) {
				put(dir, m+"/go.mod", "module m\n", 0o644)
			}
			put(stubs, "go", stubGo, 0o755)
			for _, tool := range []string{"gofmt", "golangci-lint", "deadcode"} {
				put(stubs, tool, "#!/bin/sh\n", 0o755)
			}
			cmd := exec.Command("sh", "bin/check")
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "LOG=" + filepath.Join(dir, "log"), "BREAK=" + broken, "Z0_FAST_JOBS=" + c.jobs}
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("bin/check passed with the test of %s broken:\n%s", broken, out)
			}
			if want := "tests, " + c.jobs + " at a time"; !strings.Contains(string(out), want) {
				t.Errorf("the gate does not say %q:\n%s", want, out)
			}
			if !strings.Contains(string(out), "FAIL") {
				t.Errorf("bin/check failed, but not in the test of %s:\n%s", broken, out)
			}
		})
	}
}

// TestCompileBuildsEveryModuleAndRunsNothing runs the real bin/check --compile against logging stubs: gofmt once, and a build, a vet and a
// test compile (-run '^$') of the root and of each nested module (examples/identity with -tags e2e); no -race test, no lint, no deadcode,
// licences, generate or scan. A module left out of the list, or a step that starts to run tests, fails here.
func TestCompileBuildsEveryModuleAndRunsNothing(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	dir, stubs := t.TempDir(), t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	put := func(base, name, body string) {
		p := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(dir, "bin/check", string(script))
	for _, m := range strings.Fields(gateModules) {
		put(dir, m+"/go.mod", "module m\n")
	}
	for _, tool := range []string{"go", "gofmt", "golangci-lint", "deadcode"} {
		put(stubs, tool, stubLog)
	}
	cmd := exec.Command("sh", "bin/check", "--compile")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "ROOT=" + root, "LOG=" + filepath.Join(dir, "log")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bin/check --compile failed:\n%s", out)
	}
	if !strings.Contains(string(out), "bin/check --compile: ok (compiles only: run the tests of the change; the full bin/check is the gate)") {
		t.Errorf("the last line does not say it only compiles:\n%s", out)
	}
	want := []string{"gofmt . -l .", "go . build -o /dev/null ./...", "go . vet ./...", "go . test -count=1 -run ^$ ./..."}
	for _, m := range strings.Fields(gateModules) {
		tags := ""
		if m == "examples/identity" {
			tags = "-tags e2e "
		}
		want = append(want, "go "+m+" build -o /dev/null "+tags+"./...", "go "+m+" vet "+tags+"./...", "go "+m+" test "+tags+"-count=1 -run ^$ ./...")
	}
	log, _ := os.ReadFile(filepath.Join(dir, "log.calls"))
	got := map[string]int{}
	for _, l := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if !strings.HasPrefix(l, "go . env") { // go env GOCACHE is the free-disk check
			got[z0vetPath.ReplaceAllString(strings.TrimSpace(l), "$1<z0vet>")]++
		}
	}
	for _, w := range want {
		if got[w] != 1 {
			t.Errorf("--compile ran %q %d times, want once", w, got[w])
		}
		delete(got, w)
	}
	for l, n := range got {
		t.Errorf("--compile ran %q %d times, which the test does not expect", l, n)
	}
}

// TestARedPreflightStartsNoHeavyTest runs the real bin/check in every mode that has the preflight (the full gate, --preflight) in a scratch
// tree where the root test fails: the only go test that
// ran is the preflight, the output stops there, and no later step (deadcode, the tests, a module) started. The same for a preflight
// that passes eight tests of nine (a renamed test drops out of go test -run silently). A green preflight runs once and the gate goes on.
func TestARedPreflightStartsNoHeavyTest(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		args   []string
		env    []string // BREAK is added: "root" breaks the root test, "none" nothing
		broken bool
		want   string // in the output when the gate stops
	}{
		{"full gate", nil, nil, true, "FAIL"},
		{"preflight", []string{"--preflight"}, nil, true, "FAIL"},
		{"eight of nine", nil, []string{"SKIP=TestOpenAPIGolden"}, false, "preflight: cheap tests not passed: TestOpenAPIGolden (renamed or removed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, stubs := t.TempDir(), t.TempDir()
			put := func(base, name, body string, mode os.FileMode) {
				p := filepath.Join(base, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			put(dir, "bin/check", string(script), 0o755)
			put(dir, "bin/licenses", "#!/bin/sh\n", 0o755)
			put(dir, "bin/scan", "#!/bin/sh\necho ran >>\"$LOG.scan\"\n", 0o755)
			for _, m := range strings.Fields(gateModules) {
				put(dir, m+"/go.mod", "module m\n", 0o644)
			}
			put(stubs, "go", stubGo, 0o755)
			for _, tool := range []string{"gofmt", "golangci-lint", "deadcode"} {
				put(stubs, tool, "#!/bin/sh\necho \"$0\" >>\"$LOG.late\"\n", 0o755)
			}
			brk := "none"
			if c.broken {
				brk = filepath.Base(dir) // the root of the scratch tree: the preflight is the first test to run there
			}
			cmd := exec.Command("sh", append([]string{"bin/check"}, c.args...)...)
			cmd.Dir = dir
			cmd.Env = append([]string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "LOG=" + filepath.Join(dir, "log"), "BREAK=" + brk}, c.env...)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("bin/check %v passed with a red preflight:\n%s", c.args, out)
			}
			if !strings.Contains(string(out), c.want) {
				t.Errorf("the output does not say %q:\n%s", c.want, out)
			}
			args, _ := os.ReadFile(filepath.Join(dir, "log.args"))
			if lines := strings.Split(strings.TrimSpace(string(args)), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "-count=1 -v -run ^(TestLayers|") || !strings.HasSuffix(lines[0], " . ./internal/model ./internal/repo ./internal/rest") {
				t.Errorf("want one go test, the preflight, got:\n%s", args)
			}
			for _, later := range []string{"deadcode", "go test", "(test)", "bin/scan", "tests, 2 at a time"} {
				if strings.Contains(string(out), later) {
					t.Errorf("a step after the preflight started (%q):\n%s", later, out)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "log.scan")); err == nil {
				t.Errorf("bin/scan ran after a red preflight")
			}
		})
	}
	// green: z0vet runs over the modules the tree holds, not over a list: contrib/zz is in no list of bin/check, and the go.mod files under
	// testdata, a dot directory and an underscore one are no modules of the tree
	t.Run("green", func(t *testing.T) {
		dir, stubs := t.TempDir(), t.TempDir()
		tree := map[string]string{"bin/check": string(script), "internal/z0vet/go.mod": "module m\n", "contrib/zz/go.mod": "module m\n"}
		for _, skipped := range []string{"internal/z0vet/testdata/src/a", ".cache/x", "_old/y"} {
			tree[skipped+"/go.mod"] = "module m\n"
		}
		for base, files := range map[string]map[string]string{dir: tree, stubs: {"go": stubGo}} {
			for name, body := range files {
				p := filepath.Join(base, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
		cmd := exec.Command("sh", "bin/check", "--preflight")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "LOG=" + filepath.Join(dir, "log"), "BREAK=none"}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "bin/check --preflight: ok (9 cheap tests") {
			t.Fatalf("--preflight with nine passes: err=%v\n%s", err, out)
		}
		if args, _ := os.ReadFile(filepath.Join(dir, "log.args")); strings.Count(string(args), "\n") != 1 {
			t.Errorf("--preflight ran more than one go test:\n%s", args)
		}
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		vet, _ := os.ReadFile(filepath.Join(dir, "log.vet"))
		var vetted []string
		for _, l := range strings.Fields(string(vet)) {
			p, _ := filepath.EvalSymlinks(l)
			vetted = append(vetted, strings.TrimPrefix(strings.TrimPrefix(p, root), "/"))
		}
		slices.Sort(vetted)
		if want := []string{"", "contrib/zz", "internal/z0vet"}; !slices.Equal(vetted, want) {
			t.Errorf("--preflight ran z0vet in %q, want the root and the two modules of the tree %q", vetted, want)
		}
	})
}

// TestRunNeedsEachNameToPass runs the real bin/check --run against the stub go: it passes when each name has its own top-level PASS line (a
// name in two packages has two), and fails naming the one that has none, though the number of PASS lines equals the number of names (a name
// that matches nothing, covered by a twin in a second package); a directory that is not one is refused at once.
func TestRunNeedsEachNameToPass(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	dir, stubs := t.TempDir(), t.TempDir()
	for base, files := range map[string]map[string]string{dir: {"bin/check": string(script), "go.mod": "module m\n", "internal/repo/x.go": "package repo\n"}, stubs: {"go": stubGo}} {
		for name, body := range files {
			p := filepath.Join(base, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name string
		args []string
		env  []string
		want string // in the output; "" when the run passes
	}{
		{"every name passes", []string{"internal/repo", ".", "TestA", "TestB"}, nil, ""},
		{"a name in two packages", []string{"internal/repo", ".", "TestA", "TestB"}, []string{"TWICE=TestA"}, ""},
		{"a name that matches nothing", []string{"internal/repo", "TestA", "TestNoSuchTestAnywhere"}, []string{"SKIP=TestNoSuchTestAnywhere"}, "bin/check --run: tests not passed: TestNoSuchTestAnywhere"},
		{"a twin covers it", []string{"internal/repo", ".", "TestA", "TestB"}, []string{"SKIP=TestB", "TWICE=TestA"}, "bin/check --run: tests not passed: TestB"},
		{"not a directory", []string{"/no/such", "TestA"}, nil, "bin/check --run: /no/such is not a directory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", append([]string{"bin/check", "--run"}, c.args...)...)
			cmd.Dir = dir
			cmd.Env = append([]string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "LOG=" + filepath.Join(dir, "log"), "BREAK=none"}, c.env...)
			out, err := cmd.CombinedOutput()
			switch {
			case ctx.Err() != nil:
				t.Fatalf("bin/check --run %v did not end:\n%s", c.args, out)
			case c.want == "" && (err != nil || !strings.Contains(string(out), "bin/check --run: ok")):
				t.Errorf("bin/check --run %v: err=%v, want ok:\n%s", c.args, err, out)
			case c.want != "" && (err == nil || !strings.Contains(string(out), c.want)):
				t.Errorf("bin/check --run %v: err=%v, want a failure saying %q:\n%s", c.args, err, c.want, out)
			}
		})
	}
}

// TestPkgRefusesADirectoryOutsideTheTree: a directory outside the tree (or above it) is refused at once; it used to loop for ever
// looking for a go.mod above /.
func TestPkgRefusesADirectoryOutsideTheTree(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	dir, stubs, outside := t.TempDir(), t.TempDir(), t.TempDir()
	for base, files := range map[string]map[string]string{dir: {"bin/check": string(script), "go.mod": "module m\n"}, stubs: {"go": stubGo}} {
		for name, body := range files {
			p := filepath.Join(base, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, arg := range []string{outside, "..", "/"} {
		ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
		cmd := exec.CommandContext(ctx, "sh", "bin/check", "--pkg", arg)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs}
		out, err := cmd.CombinedOutput()
		timedOut := ctx.Err() != nil
		cancel()
		if timedOut || err == nil || !strings.Contains(string(out), "is outside the tree") {
			t.Errorf("--pkg %s: want an immediate refusal, got timeout=%v err=%v:\n%s", arg, timedOut, err, out)
		}
	}
}

// TestAPartThatRunsNothingIsRefused: a flag that bin/check does not have (--fast, a planner it had) and --tests with no job are usage errors
// (exit 2, the usage line), never a gate that passes with less.
func TestAPartThatRunsNothingIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	dir, stubs := t.TempDir(), t.TempDir()
	for base, files := range map[string]map[string]string{dir: {"bin/check": string(script)}, stubs: {"go": stubGo}} {
		for name, body := range files {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(base, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(base, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, args := range [][]string{{"--fast"}, {"--tests"}, {"--tests", " "}, {"--web-e2e", "firefox"}, {"--web-e2e", "chromium", "webkit"}, {"--web-e2e", ""}} {
		cmd := exec.Command("sh", append([]string{"bin/check"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "LOG=" + filepath.Join(dir, "log")}
		out, err := cmd.CombinedOutput()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 || !strings.Contains(string(out), "usage: bin/check ") {
			t.Errorf("bin/check %q: want exit 2 and the usage line, got err=%v:\n%s", args, err, out)
		}
	}
}

// TestPkgChecksOnePackageInItsModule runs the real bin/check --pkg with stubs: the test runs in the module that holds the directory, with
// the path inside it; a directory with a go.mod of its own is its whole module.
func TestPkgChecksOnePackageInItsModule(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ arg, wantDir, wantArg string }{
		{"internal/rest", "", "./internal/rest"},
		{"contrib/policy/internal/fixture", "/contrib/policy", "./internal/fixture"},
		{"contrib/policy", "/contrib/policy", "./..."},
	} {
		dir, stubs := t.TempDir(), t.TempDir()
		for name, body := range map[string]string{"bin/check": string(script), "go.mod": "module m\n", "contrib/policy/go.mod": "module p\n"} {
			p := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, d := range []string{"internal/rest", "contrib/policy/internal/fixture"} {
			if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for name, body := range map[string]string{"go": stubGo, "gofmt": "#!/bin/sh\n", "golangci-lint": "#!/bin/sh\n"} {
			if err := os.WriteFile(filepath.Join(stubs, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("sh", "bin/check", "--pkg", c.arg)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "LOG=" + filepath.Join(dir, "log"), "BREAK=none"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bin/check --pkg %s failed:\n%s", c.arg, out)
		}
		log, _ := os.ReadFile(filepath.Join(dir, "log"))
		args, _ := os.ReadFile(filepath.Join(dir, "log.args"))
		if !strings.HasSuffix(strings.TrimSpace(string(log)), c.wantDir) || !strings.HasSuffix(strings.TrimSpace(string(args)), c.wantArg) {
			t.Errorf("--pkg %s: the test ran in %q with %q, want a path ending %q and an argument ending %q", c.arg, log, args, c.wantDir, c.wantArg)
		}
	}
}
