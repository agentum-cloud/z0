// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stubGo stands for the go command of bin/check: `go env` names a directory, `go run ./internal/affected` prints the plan the test
// wrote, and every `go test` logs the directory it ran in and the database settings it got, and fails when that is the module the test broke.
const stubGo = `#!/bin/sh
case "$1" in
env) echo "$STUBS" ;;
run) [ "$2" = ./internal/affected ] && cat "$PLAN" ;;
test) pwd >>"$LOG"; echo "$Z0_REQUIRE_PG $Z0_TEST_PGBOUNCER" >>"$LOG.env"; case "$(pwd)" in */"$BREAK") echo FAIL; exit 1 ;; esac ;;
esac
exit 0
`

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
	const all = "contrib/casbin contrib/oidc contrib/identity contrib/settings contrib/storage-s3 contrib/policy contrib/flow examples/identity examples/oidc-keycloak examples/orders examples/outbox examples/flow examples/memberships examples/relations examples/settings-approval"
	for _, c := range []struct {
		name, planned, broken string
		fails                 bool
	}{
		{"one planned, broken", "contrib/casbin", "contrib/casbin", true},
		{"three planned, the first broken", "contrib/casbin contrib/identity examples/identity", "contrib/casbin", true},
		{"three planned, the middle broken", "contrib/casbin contrib/identity examples/identity", "contrib/identity", true},
		{"three planned, the last broken", "contrib/casbin contrib/identity examples/identity", "examples/identity", true},
		{"three planned, a module that is not planned broken", "contrib/casbin contrib/identity examples/identity", "contrib/oidc", false},
		{"none planned, one broken", "", "contrib/identity", false},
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
			put(dir, "bin/scan", "#!/bin/sh\n", 0o755)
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
			out, err := cmd.CombinedOutput()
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
