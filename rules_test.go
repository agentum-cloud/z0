// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

func engineAllow(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }

// Alpha and Beta keep a Go Policy; Gamma has none; Delta's hook asks Governed.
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

// decided counts the requests alpha's source Rule was asked to decide, not only asked whether it rules.
var decided atomic.Int32

var governedSeen struct {
	sync.Mutex
	alpha, beta, gamma, nobody bool
}

type Delta struct{ Schema }

func (Delta) Plural() string  { return "deltas" }
func (Delta) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }
func (Delta) Hook() Hook {
	return func(ctx context.Context, _ Request, _ map[string]any) error {
		governedSeen.Lock()
		defer governedSeen.Unlock()
		governedSeen.alpha, governedSeen.beta, governedSeen.gamma, governedSeen.nobody = Governed(ctx, "alpha"), Governed(ctx, "beta"), Governed(ctx, "gamma"), Governed(ctx, "nobody")
		return nil
	}
}

// engineSource rules alpha (a refusal, over its own Policy), leaves beta and gamma to their own (ErrUngoverned), allows delta, knows no other.
func engineSource(name string) Rule {
	switch name {
	case "alpha":
		return func(ctx context.Context, _ Reader, _ Request) (Decision, error) {
			if !Governing(ctx) {
				decided.Add(1)
			}
			return Deny(), nil
		}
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
	a, err := New([]Interface{Alpha{}, Beta{}, Gamma{}, Delta{}}, opts...)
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

// Governed tells a Hook whether the source rules a resource; it is false for a resource it leaves to its Policy, one it does not know, and
// outside a Hook.
func TestEngineGovernedInAHook(t *testing.T) {
	a, _ := engineApp(t)
	decided.Store(0)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "http://localhost/deltas", strings.NewReader(`{"n":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	a.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	governedSeen.Lock()
	defer governedSeen.Unlock()
	if !governedSeen.alpha || governedSeen.beta || governedSeen.gamma || governedSeen.nobody {
		t.Errorf("Governed: alpha %t beta %t gamma %t nobody %t", governedSeen.alpha, governedSeen.beta, governedSeen.gamma, governedSeen.nobody)
	}
	if decided.Load() != 0 {
		t.Errorf("Governed made the source decide %d requests that never happened", decided.Load())
	}
	if Governed(context.Background(), "alpha") {
		t.Error("Governed outside a Hook is true")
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
	stub := func(context.Context, pgx.Tx, string, string) (OperatorEntry, error) {
		return OperatorEntry{Action: "policy.force_activate", Key: "v1", NewDigest: strings.Repeat("a", 64)}, nil
	}
	failing := func(context.Context, pgx.Tx, string, string) (OperatorEntry, error) {
		return OperatorEntry{}, errors.New("not checked")
	}
	for name, c := range map[string]struct {
		opts []Option
		args []string
	}{
		"no module":         {[]Option{WithRules(engineSource)}, []string{"-reason", "ops", "v1"}},
		"no reason":         {[]Option{WithForceActivate(stub)}, []string{"v1"}},
		"a blank reason":    {[]Option{WithForceActivate(stub)}, []string{"-reason", "  ", "v1"}},
		"a memory store":    {[]Option{WithForceActivate(stub), InMemory()}, []string{"-reason", "ops", "v1"}},
		"no version at all": {[]Option{WithForceActivate(stub)}, []string{"-reason", "ops"}},
	} {
		if code := run(context.Background(), append([]string{"policy", "force-activate"}, c.args...), envOf("DATABASE_URL", "postgres://nobody@127.0.0.1:1/x"), nil, &o, &e, schemas, c.opts...); code != 2 {
			t.Errorf("%s: exit %d, want 2 (%s)", name, code, e.String())
		}
	}
	u := scratch(t)
	withLog := []Option{WithForceActivate(stub), quick}
	var ddl, ee syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &ddl, &ee, schemas, withLog...); code != 0 {
		t.Fatal(ee.String())
	}
	exec(t, u, ddl.String())
	code, out, errs := do2(t, envOf("DATABASE_URL", u), schemas, withLog, "policy", "force-activate", "-reason", "nobody can decide", "v1")
	if code != 0 || !strings.Contains(out, "logged") || logCount(t, u) != 1 {
		t.Fatalf("force-activate: %d %q %q, rows %d", code, out, errs, logCount(t, u))
	}
	if code, _, _ = do2(t, envOf("DATABASE_URL", u), schemas, []Option{WithForceActivate(failing), quick}, "policy", "force-activate", "-reason", "x", "v2"); code != 1 || logCount(t, u) != 1 {
		t.Fatalf("a failed force wrote a row or exited %d", code)
	}
}

// The startup function runs once at start in a transaction over PostgreSQL, an error of it stops the start, and over the memory store it
// is not run.
func TestEngineStartupRunsOnceAtStartOverPostgreSQL(t *testing.T) {
	schemas := []Interface{Alpha{}}
	u := scratch(t)
	var ddl, e syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &ddl, &e, schemas, quick); code != 0 {
		t.Fatal(e.String())
	}
	exec(t, u, ddl.String())
	t.Setenv("DATABASE_URL", u)
	calls := 0
	a, err := New(schemas, quick, WithStartup(func(ctx context.Context, tx pgx.Tx) error {
		calls++
		_, err := tx.Exec(ctx, `SELECT 1`)
		return err
	}))
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	if calls != 1 {
		t.Fatalf("the startup ran %d times", calls)
	}
	if a, err = New(schemas, quick, WithStartup(func(context.Context, pgx.Tx) error { return errors.New("no seed") })); err == nil {
		a.Close()
		t.Fatal("a failed startup did not stop the start")
	}
	t.Setenv("DATABASE_URL", "")
	m, err := New(schemas, InMemory(), WithStartup(func(context.Context, pgx.Tx) error { return errors.New("never") }))
	if err != nil {
		t.Fatalf("the memory store ran the startup: %v", err)
	}
	m.Close()
}

// Eps keeps a Go Policy that shows only the records whose n is "ok"; its Hook asks HighImpactIn about the key "k".
type Eps struct{ Schema }

var highSeen struct {
	sync.Mutex
	high, governed bool
}

func (Eps) Plural() string  { return "epses" }
func (Eps) Fields() []Field { return []Field{String("n").MaxLen(5).Optional()} }
func (Eps) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(Eq("n", "ok")), nil }
}
func (Eps) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		high, governed, err := HighImpactIn(ctx, req.Resource, "k")
		highSeen.Lock()
		highSeen.high, highSeen.governed = high, governed
		highSeen.Unlock()
		return err
	}
}

// The source of WithHighImpact answers the Hook through HighImpactIn, and for a resource it answers for the resource's own Policy still narrows a
// get and a list besides the Rule of the source (both must allow); for a resource it does not answer for, the Rule of the source alone decides.
func TestEngineHighImpactSourceAndTheOwnReads(t *testing.T) {
	for _, governed := range []bool{true, false} {
		src := func(name string) Rule {
			if name == "eps" {
				return engineAllow
			}
			return nil
		}
		a, err := New([]Interface{Eps{}}, InMemory(), WithRules(src), WithHighImpact(func(_ context.Context, _ Reader, resource, key string) (bool, bool, error) {
			return resource == "eps" && key == "k", governed, nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		for _, n := range []string{"ok", "no"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "http://localhost/epses", strings.NewReader(`{"n":"`+n+`"}`))
			r.Header.Set("Content-Type", "application/json")
			a.ServeHTTP(w, r)
			if w.Code != 201 {
				t.Fatalf("create %s: %d %s", n, w.Code, w.Body.String())
			}
		}
		highSeen.Lock()
		if highSeen.governed != governed || governed && !highSeen.high {
			t.Errorf("governed=%t: the Hook was told high %t governed %t", governed, highSeen.high, highSeen.governed)
		}
		highSeen.Unlock()
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/epses", nil))
		if got, both := strings.Count(w.Body.String(), `"n":"ok"`), strings.Contains(w.Body.String(), `"n":"no"`); got != 1 || both == governed {
			t.Errorf("governed=%t: the list is %s", governed, w.Body.String())
		}
	}
	if _, governed, err := HighImpactIn(context.Background(), "eps", "k"); governed || err != nil {
		t.Errorf("HighImpactIn outside a Hook: governed %t, %v", governed, err)
	}
}
