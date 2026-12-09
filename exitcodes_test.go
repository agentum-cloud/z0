// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
)

// TestTheExitCodes holds every row of the exit-code rule of docs/schema.md: 0 done; 1 it failed on contact (the database, the
// files), a declaration error, or found something (migrate lint, migrate check); 2 it was refused before contact, because the command line or the
// environment is wrong (an unknown command or flag, a bad variable, two in conflict).
func TestTheExitCodes(t *testing.T) {
	t.Parallel()
	mem := []string{"DATABASE_URL", scratch(t)} // a database no command here opens: each ends before the store, or prints
	with := func(kv ...string) []string { return append(append([]string{}, mem...), kv...) }
	for _, c := range []struct {
		what string
		env  []string
		args []string
		code int
	}{
		{"ddl", mem, []string{"ddl"}, 0},
		{"unknown command", mem, []string{"bogus"}, 2},
		{"a Z0_DEV_DATABASE_URL that is no URL", append([]string{"Z0_DEV_DATABASE_URL", "%"}, mem...), []string{"migrate", "check"}, 2},
		{"unknown flag of serve", mem, []string{"serve", "-bogus"}, 2},
		{"a word after mcp", mem, []string{"mcp", "extra"}, 2},
		{"migrate without a subcommand", mem, []string{"migrate"}, 2},
		{"migrate lint with an unknown flag", mem, []string{"migrate", "lint", "-bogus"}, 2},
		{"migrate hash with an unknown flag", mem, []string{"migrate", "hash", "-bogus"}, 2},
		{"migrate hash of a directory that is not there", mem, []string{"migrate", "hash", "-dir", "/nonexistent/z0"}, 1},
		{"migrate without the scratch database", mem, []string{"migrate", "check"}, 2},
		{"migrate down without a name", mem, []string{"migrate", "down"}, 2},
		{"migrate down without the scratch database", mem, []string{"migrate", "down", "x"}, 2},
		{"migrate down with an unknown flag", mem, []string{"migrate", "down", "-bogus", "x"}, 2},
		{"Z0_STORE=mem", []string{"Z0_STORE", "mem"}, nil, 2},
		{"Z0_STORE=mem for mcp", []string{"Z0_STORE", "mem"}, []string{"mcp"}, 2},
		{"no store", nil, nil, 2},
		{"DATABASE_URL with Z0_STORE=memory", []string{"Z0_STORE", "memory", "DATABASE_URL", "postgres://x"}, nil, 2},
		{"a DATABASE_URL that is no URL", []string{"DATABASE_URL", "%"}, nil, 2},
		{"PORT=abc", with("PORT", "abc"), nil, 2},
		{"PORT=70000", with("PORT", "70000"), nil, 2},
		{"Z0_TRUSTED_ORIGINS that is no origin", with("Z0_TRUSTED_ORIGINS", "https://app.example.com/path"), nil, 2},
		{"Z0_TRUSTED_ORIGINS without a scheme", with("Z0_TRUSTED_ORIGINS", "app.example.com"), nil, 2},
		{"Z0_LISTEN without a port", with("Z0_LISTEN", "localhost"), nil, 2},
		{"Z0_SCHEMA_CHECK=foo with a scratch database", with("Z0_SCHEMA_CHECK", "foo"), nil, 2},
		{"Z0_SCHEMA_CHECK=foo with a database", []string{"DATABASE_URL", "postgres://x", "Z0_SCHEMA_CHECK", "foo"}, nil, 2},
		{"a database that does not answer", []string{"DATABASE_URL", "postgres://z0:z0@127.0.0.1:1/none?connect_timeout=1"}, nil, 1},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			code, _, errs := do(t, envOf(c.env...), []Interface{Order{}}, c.args...)
			if code != c.code || (c.code != 0 && errs == "") {
				t.Errorf("exit %d, want %d: %q", code, c.code, errs)
			}
			if env := c.args == nil || c.args[0] == "mcp" && len(c.args) == 1; c.code == 2 && env && strings.Count(strings.TrimPrefix(errs, coreNote), "\n") != 1 { // after core's closed note
				t.Errorf("a wrong environment is one line on stderr: %q", errs)
			}
		})
	}
}

// help, -h and --help are no mistake: the usage on stdout, exit 0; an unknown command is exit 2 with the usage on stderr.
func TestHelpIsExitZeroOnStdout(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}, {"serve", "-h"}, {"ddl", "--help"}, {"migrate", "-h"}, {"migrate", "lint", "-h"}} {
		code, out, errs := do(t, envOf(), []Interface{Order{}}, args...)
		if code != 0 || !strings.HasPrefix(out, "usage: <app> ") || errs != "" {
			t.Errorf("%v: exit %d, stdout %.40q, stderr %q", args, code, out, errs)
		}
	}
	code, out, errs := do(t, envOf(), []Interface{Order{}}, "bogus")
	if code != 2 || out != "" || !strings.Contains(errs, "usage: <app> ") {
		t.Errorf("an unknown command: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}

// A declaration error is exit 1 in every command that reads the declarations, migrate included: it is no mistake of the command line.
func TestADeclarationErrorIsExitOneInEveryCommand(t *testing.T) {
	t.Parallel()
	env := envOf("DATABASE_URL", scratch(t), "Z0_DEV_DATABASE_URL", "postgres://z0:z0@127.0.0.1:1/none?connect_timeout=1")
	for _, args := range [][]string{nil, {"ddl"}, {"migrate", "check"}, {"migrate", "lint"}, {"migrate", "diff", "x"}} {
		if code, _, errs := do(t, env, []Interface{nilField{}}, args...); code != 1 || !strings.Contains(errs, `"nil_field"`) {
			t.Errorf("%v: exit %d, stderr %q", args, code, errs)
		}
	}
}
