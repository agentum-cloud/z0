// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"strings"
	"testing"
)

// Alpha is a resource whose table allows every request (rowsOf, s32_r2_helpers_test.go).
type Alpha struct{ Schema }

func (Alpha) Plural() string  { return "alphas" }
func (Alpha) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }

// The operator command refuses a wrong setup and writes nothing; over PostgreSQL one run is one row of the operator log, a failed one none.
func TestEngineForceActivateCommand(t *testing.T) {
	schemas := []Interface{Alpha{}}
	var o, e syncBuffer
	stub := WithDecisionTables([]string{"ann"})
	for name, c := range map[string]struct {
		opts []Option
		args []string
		bare bool // no seed: the app wires no tables
	}{
		"no module":         {nil, []string{"-reason", "ops", "seed"}, true},
		"no reason":         {[]Option{stub}, []string{"seed"}, false},
		"a blank reason":    {[]Option{stub}, []string{"-reason", "  ", "seed"}, false},
		"a memory store":    {[]Option{stub, InMemory()}, []string{"-reason", "ops", "seed"}, false},
		"no version at all": {[]Option{stub}, []string{"-reason", "ops"}, false},
	} {
		opts := c.opts
		if !c.bare {
			opts = append(allowAllSeed(schemas), opts...)
		}
		if code := run(context.Background(), append([]string{"policy", "force-activate"}, c.args...), envOf("DATABASE_URL", "postgres://nobody@127.0.0.1:1/x"), nil, &o, &e, schemas, opts...); code != 2 {
			t.Errorf("%s: exit %d, want 2 (%s)", name, code, e.String())
		}
	}
	u := scratch(t)
	withLog := []Option{stub, quick}
	var ddl, ee syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &ddl, &ee, schemas, append(allowAllSeed(schemas), withLog...)...); code != 0 {
		t.Fatal(ee.String())
	}
	exec(t, u, ddl.String())
	code, out, errs := do2(t, envOf("DATABASE_URL", u), schemas, withLog, "policy", "force-activate", "-reason", "nobody can decide", "seed")
	if code != 0 || !strings.Contains(out, "logged") || logCount(t, u) != 1 {
		t.Fatalf("force-activate: %d %q %q, rows %d", code, out, errs, logCount(t, u))
	}
	if code, _, _ = do2(t, envOf("DATABASE_URL", u), schemas, withLog, "policy", "force-activate", "-reason", "x", "v2"); code != 1 || logCount(t, u) != 1 {
		t.Fatalf("a failed force wrote a row or exited %d", code)
	}
}
