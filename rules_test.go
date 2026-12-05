// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func engineAllow(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }

// Alpha and Beta keep a Go Policy; Gamma and Delta have none.
type Alpha struct{ Schema }

func (Alpha) Plural() string  { return "alphas" }
func (Alpha) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }
func (Alpha) Policy() Rule    { return engineAllow }

type Beta struct{ Schema }

func (Beta) Plural() string  { return "betas" }
func (Beta) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }
func (Beta) Policy() Rule    { return engineAllow }

type Gamma struct{ Schema }

func (Gamma) Plural() string  { return "gammas" }
func (Gamma) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }

type Delta struct{ Schema }

func (Delta) Plural() string  { return "deltas" }
func (Delta) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }

// engineSource rules alpha (a refusal, over its own Policy), leaves beta and gamma to their own (ErrUngoverned), allows delta, knows no other.
func engineSource(name string) Rule {
	switch name {
	case "alpha":
		return func(context.Context, Reader, Request) (Decision, error) { return Deny(), nil }
	case "beta", "gamma":
		return func(context.Context, Reader, Request) (Decision, error) { return Deny(), ErrUngoverned }
	case "delta":
		return engineAllow
	}
	return nil
}

func engineApp(t *testing.T) (*App, []Option) {
	t.Helper()
	opts := []Option{InMemory(), WithRules(engineSource)}
	a, err := New([]Interface{Alpha{}, Beta{}, Gamma{}, Delta{}}, append(allowAllSeed([]Interface{Alpha{}, Beta{}, Gamma{}, Delta{}}), opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, opts
}

func engineGet(a *App, path string) int {
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil))
	return w.Code
}

// The source ranks above the resource's own Policy where it answers, and leaves it where it says ErrUngoverned; a resource with no Policy
// and no answer is closed.
func TestEngineSourceOutranksThePolicyAndUngovernedFallsBack(t *testing.T) {
	a, _ := engineApp(t)
	for path, want := range map[string]int{"/alphas": 403, "/betas": 200, "/gammas": 403, "/deltas": 200} {
		if got := engineGet(a, path); got != want {
			t.Errorf("GET %s: %d, want %d", path, got, want)
		}
	}
}

// The start probe asks the source's Rule: delta (allowed to no user) and beta (its own Policy allows) are open; alpha (refused by the source,
// whatever its Policy says) and gamma are closed.
func TestEngineTheStartProbeAsksTheSource(t *testing.T) {
	a, opts := engineApp(t)
	rs, err := resources([]Interface{Alpha{}, Beta{}, Gamma{}, Delta{}})
	if err != nil {
		t.Fatal(err)
	}
	open, err := a.openResources(context.Background(), rs, newConfig(opts))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range open {
		names = append(names, o.name)
	}
	if strings.Join(names, ",") != "beta,delta" {
		t.Errorf("open resources: %v", names)
	}
}

// The operator command refuses a wrong setup and writes nothing; over PostgreSQL one run is one row of the operator log, a failed one none.
func TestEngineForceActivateCommand(t *testing.T) {
	schemas := []Interface{Alpha{}}
	var o, e syncBuffer
	stub := WithDecisionTables([]string{"ann"})
	for name, c := range map[string]struct {
		opts []Option
		args []string
	}{
		"no module":         {[]Option{WithRules(engineSource)}, []string{"-reason", "ops", "seed"}},
		"no reason":         {[]Option{stub}, []string{"seed"}},
		"a blank reason":    {[]Option{stub}, []string{"-reason", "  ", "seed"}},
		"a memory store":    {[]Option{stub, InMemory()}, []string{"-reason", "ops", "seed"}},
		"no version at all": {[]Option{stub}, []string{"-reason", "ops"}},
	} {
		if code := run(context.Background(), append([]string{"policy", "force-activate"}, c.args...), envOf("DATABASE_URL", "postgres://nobody@127.0.0.1:1/x"), nil, &o, &e, schemas, append(allowAllSeed(schemas), c.opts...)...); code != 2 {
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
