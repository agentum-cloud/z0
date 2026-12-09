// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// stubGo stands for the go command of bin/check: `go env` names a directory, `go run ./internal/affected` prints the plan the test
// wrote, and every `go test` logs the directory it ran in and the database settings it got, and fails when that is the module the test broke.
const stubGo = `#!/bin/sh
case "$1" in
env) echo "$STUBS" ;;
run) [ "$2" = ./internal/affected ] && cat "$PLAN" ;;
vet) pwd >>"$LOG.vet" ;;
test) pwd >>"$LOG"; echo "$@" >>"$LOG.args"; echo "$Z0_REQUIRE_PG $Z0_TEST_PGBOUNCER" >>"$LOG.env"; case "$*" in *" -v "*) printf -- '--- PASS: T%s (0s)\n' ${PASSES:-1 2 3 4 5 6 7} ;; esac; case "$(pwd)" in */"$BREAK") echo FAIL; exit 1 ;; esac ;;
esac
exit 0
`

// preflightCall is the one call of go that bin/check's preflight makes in the root, as stubLog logs it (-v makes the stubs print the seven
// passes the preflight counts).
const preflightCall = "go . test -count=1 -v -run ^(TestLayers|TestStabilityIsComplete|TestTheGoAPIGolden|TestOpenAPIGolden|TestDDLGolden|TestEntryDDLGolden|TestTheJoinDDLGolden)$ . ./internal/repo ./internal/rest"

// gateModules are the nested modules of the tree that bin/check vets, lints or tests.
const gateModules = "internal/z0vet contrib/identity contrib/settings contrib/storage-s3 contrib/ui examples/identity examples/oidc-keycloak examples/orders examples/outbox examples/refund examples/memberships examples/relations examples/settings-approval"

// TestEveryModuleOfTheTreeIsInTheGate: a directory with a go.mod (the root and testdata aside) is in gateModules, which TestFullGateRunsEveryStep
// ties to the steps of bin/check (vet, lint, tests and z0vet): a new contrib or example module is checked, or this fails.
func TestEveryModuleOfTheTreeIsInTheGate(t *testing.T) {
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

// z0vetPath is the temporary path of the z0vet binary that bin/check builds, which a test cannot know.
var z0vetPath = regexp.MustCompile(`(-vettool=|-o )\S+/z0vet\b`)

// vetCalls are the calls of go that bin/check makes to run the analyzers of internal/z0vet in module m (dir is its path as stubLog logs it,
// "." for the root): every analyzer fails the gate.
func vetCalls(m string) []string {
	tags := ""
	if m == "examples/identity" {
		tags = " -tags e2e"
	}
	return []string{"go " + m + " vet -vettool=<z0vet> -layers -testglobal -txonly -panicvalue -shape -parshared -testhygiene -wrote" + tags + " ./..."}
}

// buildVetCall is the one build of the tool.
const buildVetCall = "go internal/z0vet build -o <z0vet> ./cmd/z0vet"

// stubLog is every tool of bin/check in the full-gate test: it logs "<tool> <directory relative to the tree, . for the root> <arguments>".
const stubLog = `#!/bin/sh
p=$(pwd); p=${p#"$ROOT"}; p=${p#/}
echo "$(basename "$0") ${p:-.} $*" >>"$LOG.calls"
[ "$(basename "$0") $1" != "go env" ] || echo "$STUBS"
[ "$(basename "$0") $1 $2" != "go run ./internal/affected" ] || cat "$PLAN"
[ "$(basename "$0") $1" != "go test" ] || case "$*" in *" -v "*) printf -- '--- PASS: T%s (0s)\n' 1 2 3 4 5 6 7 ;; esac
exit 0
`

// TestFullGateRunsEveryStep runs the real bin/check with no flag against stubs that log each call: the full gate must vet, lint and
// test the root and each of the 14 nested modules (as jobs, Z0_FAST_JOBS at a time, the logs printed after), run deadcode, the licences and
// both scans, once each. A later edit of the module list or of a step that drops one from the full gate fails here.
func TestFullGateRunsEveryStep(t *testing.T) {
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
	for _, tool := range []string{"licenses", "scan"} {
		put(dir, "bin/"+tool, stubLog)
	}
	put(dir, "contrib/identity/migrations/001_x.sql", "select 1;\n")
	put(dir, "examples/identity/z0/migrations/20260101_identity_x.sql", "select 1;\n")
	for _, m := range strings.Fields(gateModules) {
		put(dir, m+"/go.mod", "module m\n")
	}
	for _, tool := range []string{"go", "gofmt", "golangci-lint", "deadcode"} {
		put(stubs, tool, stubLog)
	}
	cmd := exec.Command("sh", "bin/check")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "ROOT=" + root, "LOG=" + filepath.Join(dir, "log")}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bin/check failed:\n%s", out)
	}
	want := []string{
		"gofmt . -l .", "go . vet ./...", "golangci-lint . run ./...", preflightCall, "deadcode . -test ./...",
		"licenses . -check", "licenses . -check contrib/storage-s3",
		"go examples/orders run github.com/agentum-cloud/z0/cmd/z0 generate -check ./z0/schema",
		"scan . --test", "go . test -race -count=1 -timeout 20m ./...", "scan .", buildVetCall,
	}
	want = append(want, vetCalls(".")...) // the preflight runs it over the root
	for _, m := range strings.Fields(gateModules) {
		want = append(want, vetCalls(m)...)
		want = append(want, "go "+m+" vet ./...", "golangci-lint "+m+" run ./...")
		switch m {
		case "examples/oidc-keycloak": // built and vetted, never run
		case "examples/identity":
			want = append(want, "go "+m+" vet -tags e2e ./...", "golangci-lint "+m+" run --build-tags e2e ./...", "go "+m+" test -tags e2e -count=1 .")
		default:
			want = append(want, "go "+m+" test -race -count=1 -timeout 20m ./...")
		}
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

// TestFullGateFailsWhenTheTestOfAModuleFails breaks the test of one module at a time (a plain one and the one with a tag) and runs the
// real bin/check with no flag: the gate fails, says FAIL, and keeps the log of the broken module. This is the red case of the merge gate,
// whose jobs run side by side.
func TestFullGateFailsWhenTheTestOfAModuleFails(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	for _, broken := range []string{"contrib/settings", "examples/identity"} {
		t.Run(broken, func(t *testing.T) {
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
			put(dir, "contrib/identity/migrations/001_x.sql", "select 1;\n", 0o644)
			put(dir, "examples/identity/z0/migrations/20260101_identity_x.sql", "select 1;\n", 0o644)
			for _, m := range strings.Fields(gateModules) {
				put(dir, m+"/go.mod", "module m\n", 0o644)
			}
			put(stubs, "go", stubGo, 0o755)
			for _, tool := range []string{"gofmt", "golangci-lint", "deadcode"} {
				put(stubs, tool, "#!/bin/sh\n", 0o755)
			}
			cmd := exec.Command("sh", "bin/check")
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "LOG=" + filepath.Join(dir, "log"), "BREAK=" + broken}
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("bin/check passed with the test of %s broken:\n%s", broken, out)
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
	if !strings.Contains(string(out), "bin/check --compile: ok (compiles only: run the story's tests and bin/check --fast before asking for the gate)") {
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

// TestStaticRunsEveryStaticStepOfThePlanAndNoTest runs the real bin/check --static against logging stubs with a plan of one package and two
// modules: gofmt, vet, lint, deadcode, the licences, generate and the migrations copy run as in --fast, vet and lint only for the planned
// modules, and the test compile (-run '^$') only for the planned package and modules; no -race test, no scan, no unplanned module.
func TestStaticRunsEveryStaticStepOfThePlanAndNoTest(t *testing.T) {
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
	for _, tool := range []string{"licenses", "scan"} {
		put(dir, "bin/"+tool, stubLog)
	}
	put(dir, "contrib/identity/migrations/001_x.sql", "select 1;\n")
	put(dir, "examples/identity/z0/migrations/20260101_identity_x.sql", "select 1;\n")
	planned := map[string]bool{"contrib/storage-s3": true, "examples/identity": true}
	plan := "run pkg github.com/agentum-cloud/z0/internal/repo\nskip pkg github.com/agentum-cloud/z0/internal/rest\n"
	for _, m := range strings.Fields(gateModules) {
		verb := "skip"
		if planned[m] {
			verb = "run"
		}
		plan += verb + " mod " + m + "\n"
		put(dir, m+"/go.mod", "module m\n")
	}
	put(dir, "plan", plan)
	for _, tool := range []string{"go", "gofmt", "golangci-lint", "deadcode"} {
		put(stubs, tool, stubLog)
	}
	cmd := exec.Command("sh", "bin/check", "--static", "HEAD")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "ROOT=" + root, "LOG=" + filepath.Join(dir, "log"), "PLAN=" + filepath.Join(dir, "plan")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bin/check --static failed:\n%s", out)
	}
	if !strings.Contains(string(out), "bin/check --static: ok (static only: no test ran but the preflight; run the story's tests and bin/check --fast before asking for the gate)") {
		t.Errorf("the last line does not say that no test ran but the preflight:\n%s", out)
	}
	want := []string{
		"go . run ./internal/affected HEAD", "gofmt . -l .", "go . vet ./internal/repo", "golangci-lint . run ./internal/repo", preflightCall, "deadcode . -test ./...",
		"licenses . -check", "licenses . -check contrib/storage-s3",
		"go examples/orders run github.com/agentum-cloud/z0/cmd/z0 generate -check ./z0/schema",
		"go . test -count=1 -run ^$ github.com/agentum-cloud/z0/internal/repo",
		"go contrib/storage-s3 vet ./...", "golangci-lint contrib/storage-s3 run ./...", "go contrib/storage-s3 test -count=1 -run ^$ ./...",
		"go examples/identity vet ./...", "go examples/identity vet -tags e2e ./...", "golangci-lint examples/identity run ./...",
		"golangci-lint examples/identity run --build-tags e2e ./...", "go examples/identity test -tags e2e -count=1 -run ^$ ./...",
		buildVetCall,
	}
	// the analyzers: over the root with the preflight, then over each planned module
	want = append(want, vetCalls(".")...)
	want = append(want, vetCalls("contrib/storage-s3")...)
	want = append(want, vetCalls("examples/identity")...)
	log, _ := os.ReadFile(filepath.Join(dir, "log.calls"))
	got := map[string]int{}
	for _, l := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if !strings.HasPrefix(l, "go . env") { // go env GOCACHE is the free-disk check
			got[z0vetPath.ReplaceAllString(strings.TrimSpace(l), "$1<z0vet>")]++
		}
	}
	for _, w := range want {
		if got[w] != 1 {
			t.Errorf("--static ran %q %d times, want once", w, got[w])
		}
		delete(got, w)
	}
	for l, n := range got {
		t.Errorf("--static ran %q %d times, which the test does not expect", l, n)
	}
}

// TestARedPreflightStartsNoHeavyTest runs the real bin/check in every mode that has the preflight (the full gate, --fast one test at a time
// and three at a time, --static, --preflight) in a scratch tree where everything is planned and the root test fails: the only go test that
// ran is the preflight, the output stops there, and no later step (deadcode, the planned tests, a module) started. The same for a preflight
// that passes six tests of seven (a renamed test drops out of go test -run silently). A green preflight runs once and the gate goes on.
func TestARedPreflightStartsNoHeavyTest(t *testing.T) {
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
		{"fast (two at a time)", []string{"--fast", "HEAD"}, nil, true, "FAIL"},
		{"fast one at a time", []string{"--fast", "HEAD"}, []string{"Z0_FAST_JOBS=1"}, true, "FAIL"},
		{"fast three at a time", []string{"--fast", "HEAD"}, []string{"Z0_FAST_JOBS=3"}, true, "FAIL"},
		{"static", []string{"--static", "HEAD"}, nil, true, "FAIL"},
		{"preflight", []string{"--preflight"}, nil, true, "FAIL"},
		{"six of seven", []string{"--fast", "HEAD"}, []string{"PASSES=1 2 3 4 5 6"}, false, "preflight: 6 of the 7 cheap tests passed"},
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
			put(dir, "contrib/identity/migrations/001_x.sql", "select 1;\n", 0o644)
			put(dir, "examples/identity/z0/migrations/20260101_identity_x.sql", "select 1;\n", 0o644)
			plan := "run pkg github.com/agentum-cloud/z0/internal/repo\n"
			for _, m := range strings.Fields(gateModules) {
				put(dir, m+"/go.mod", "module m\n", 0o644)
				plan += "run mod " + m + "\n"
			}
			put(dir, "plan", plan, 0o644)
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
			cmd.Env = append([]string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "PLAN=" + filepath.Join(dir, "plan"), "LOG=" + filepath.Join(dir, "log"), "BREAK=" + brk}, c.env...)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("bin/check %v passed with a red preflight:\n%s", c.args, out)
			}
			if !strings.Contains(string(out), c.want) {
				t.Errorf("the output does not say %q:\n%s", c.want, out)
			}
			args, _ := os.ReadFile(filepath.Join(dir, "log.args"))
			if lines := strings.Split(strings.TrimSpace(string(args)), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "-count=1 -v -run ^(TestLayers|") || !strings.HasSuffix(lines[0], " . ./internal/repo ./internal/rest") {
				t.Errorf("want one go test, the preflight, got:\n%s", args)
			}
			for _, later := range []string{"deadcode", "go test", "(test)", "bin/scan", "tests, 2 at a time", "tests, 3 at a time"} {
				if strings.Contains(string(out), later) {
					t.Errorf("a step after the preflight started (%q):\n%s", later, out)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "log.scan")); err == nil {
				t.Errorf("bin/scan ran after a red preflight")
			}
		})
	}
	t.Run("green", func(t *testing.T) {
		dir, stubs := t.TempDir(), t.TempDir()
		for base, files := range map[string]map[string]string{dir: {"bin/check": string(script), "internal/z0vet/go.mod": "module m\n"}, stubs: {"go": stubGo}} {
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
		if err != nil || !strings.Contains(string(out), "bin/check --preflight: ok (7 cheap tests") {
			t.Fatalf("--preflight with seven passes: err=%v\n%s", err, out)
		}
		if args, _ := os.ReadFile(filepath.Join(dir, "log.args")); strings.Count(string(args), "\n") != 1 {
			t.Errorf("--preflight ran more than one go test:\n%s", args)
		}
	})
}

// TestPkgRefusesADirectoryOutsideTheTree: a directory outside the tree (or above it) is refused at once; it used to loop for ever
// looking for a go.mod above /.
func TestPkgRefusesADirectoryOutsideTheTree(t *testing.T) {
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
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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

// TestFastRunsTheTestOfEveryPlannedModule runs the real bin/check --fast in a scratch tree with stubs for the tools, and breaks the
// test of one module: the gate must fail when the broken module is planned, whether it is the only one or one of three, and must
// not fail (and must not run it) when it is not. This is the wiring between the plan and the tests of the modules, which the table
// test of the plan cannot see.
func TestFastRunsTheTestOfEveryPlannedModule(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script, err := os.ReadFile("../../bin/check")
	if err != nil {
		t.Fatal(err)
	}
	all := gateModules
	for _, c := range []struct {
		name, planned, broken string
		fails                 bool
	}{
		{"one planned, broken", "contrib/storage-s3", "contrib/storage-s3", true},
		{"three planned, the first broken", "contrib/storage-s3 contrib/identity examples/identity", "contrib/storage-s3", true},
		{"three planned, the middle broken", "contrib/storage-s3 contrib/identity examples/identity", "contrib/identity", true},
		{"three planned, the last broken", "contrib/storage-s3 contrib/identity examples/identity", "examples/identity", true},
		{"three planned, a module that is not planned broken", "contrib/storage-s3 contrib/identity examples/identity", "contrib/settings", false},
		{"none planned, one broken", "", "contrib/identity", false},
	} {
		for _, jobs := range []string{"default", "1", "3"} { // Z0_FAST_JOBS: unset (two at a time), the tests one after the other, or three at a time
			t.Run(c.name+" jobs "+jobs, func(t *testing.T) {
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
				put(dir, "contrib/identity/migrations/001_x.sql", "select 1;\n", 0o644)
				put(dir, "examples/identity/z0/migrations/20260101_identity_x.sql", "select 1;\n", 0o644)
				for _, m := range strings.Fields(all) {
					put(dir, m+"/go.mod", "module m\n", 0o644)
				}
				put(stubs, "go", stubGo, 0o755)
				for _, tool := range []string{"gofmt", "golangci-lint", "deadcode"} {
					put(stubs, tool, "#!/bin/sh\n", 0o755)
				}
				plan := "run pkg github.com/agentum-cloud/z0/internal/repo\n"
				for _, m := range strings.Fields(all) {
					verb := "skip"
					if strings.Contains(" "+c.planned+" ", " "+m+" ") {
						verb = "run"
					}
					plan += verb + " mod " + m + "\n"
				}
				put(dir, "plan", plan, 0o644)
				cmd := exec.Command("sh", "bin/check", "--fast", "HEAD")
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + stubs + ":/usr/bin:/bin", "STUBS=" + stubs, "PLAN=" + filepath.Join(dir, "plan"), "LOG=" + filepath.Join(dir, "log"), "BREAK=" + c.broken}
				if jobs != "default" {
					cmd.Env = append(cmd.Env, "Z0_FAST_JOBS="+jobs)
				}
				out, err := cmd.CombinedOutput()
				if want := map[string]string{"default": "tests, 2 at a time", "1": "tests, 1 at a time", "3": "tests, 3 at a time"}[jobs]; !strings.Contains(string(out), want) {
					t.Errorf("jobs %s: the gate does not say %q:\n%s", jobs, want, out)
				}
				if c.fails && err == nil {
					t.Errorf("bin/check --fast passed with the test of %s broken:\n%s", c.broken, out)
				}
				if !c.fails && err != nil {
					t.Errorf("bin/check --fast failed:\n%s", out)
				}
				if !c.fails && !strings.Contains(string(out), "partial: run bin/check before the merge") {
					t.Errorf("the last line does not say it is partial:\n%s", out)
				}
				if c.fails && !strings.Contains(string(out), "FAIL") {
					t.Errorf("bin/check --fast failed, but not in the test of the broken module:\n%s", out)
				}
				// a test that needs a PostgreSQL must fail without one, not skip: the gate sets Z0_REQUIRE_PG and the PgBouncer address
				env, _ := os.ReadFile(filepath.Join(dir, "log.env"))
				if got := strings.Fields(string(env)); len(got) == 0 || len(got)%2 != 0 {
					t.Errorf("no go test ran, or its settings are unreadable: %q", env)
				} else {
					for i := 0; i < len(got); i += 2 {
						if got[i] != "1" || got[i+1] != "127.0.0.1:6432" {
							t.Errorf("go test ran with Z0_REQUIRE_PG=%q Z0_TEST_PGBOUNCER=%q, want 1 and 127.0.0.1:6432", got[i], got[i+1])
						}
					}
				}
				// --fast vets only the planned modules (and the root) and never runs the scanners
				vets, _ := os.ReadFile(filepath.Join(dir, "log.vet"))
				if !c.fails && c.broken != "" && !strings.Contains(c.planned, c.broken) && strings.Contains(string(vets), "/"+c.broken+"\n") {
					t.Errorf("%s was vetted, but it is not planned:\n%s", c.broken, vets)
				}
				if _, err := os.Stat(filepath.Join(dir, "log.scan")); err == nil {
					t.Errorf("bin/check --fast ran bin/scan")
				}
				log, _ := os.ReadFile(filepath.Join(dir, "log"))
				if !c.fails {
					for _, m := range strings.Fields(c.planned) {
						if !strings.Contains(string(log), "/"+m+"\n") {
							t.Errorf("the test of the planned module %s did not run:\n%s", m, log)
						}
					}
					if c.broken != "" && !strings.Contains(c.planned, c.broken) && strings.Contains(string(log), "/"+c.broken+"\n") {
						t.Errorf("the test of %s ran, but it is not planned:\n%s", c.broken, log)
					}
				}
			})
		}
	}
}

// TestPkgChecksOnePackageInItsModule runs the real bin/check --pkg with stubs: the test runs in the module that holds the directory, with
// the path inside it; a directory with a go.mod of its own is its whole module.
func TestPkgChecksOnePackageInItsModule(t *testing.T) {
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
