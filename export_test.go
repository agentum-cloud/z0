// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"hash/crc32"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
)

// plugPublic is the one test shim of the legacy Plugin.Public: h served at each of paths for every method, as public Routes (the IDs are
// made from the method and the path, so two paths never share one). A path that is no path of a module is the route fault of that path.
func plugPublic(h http.Handler, paths ...string) Option {
	var rs []Route
	for _, p := range paths {
		for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			rs = append(rs, Route{Method: m, Path: p, ID: fmt.Sprintf("pub_%08x_%s", crc32.ChecksumIEEE([]byte(p)), strings.ToLower(m)), Public: true, Handler: h})
		}
	}
	return plugRoutes("shim", rs)
}

// plugCrossOrigin is the shim of the legacy Plugin.CrossOrigin: a public POST route at each path that answers nothing, open to another origin.
func plugCrossOrigin(paths ...string) Option {
	var rs []Route
	for _, p := range paths {
		rs = append(rs, Route{Method: http.MethodPost, Path: p, ID: fmt.Sprintf("cross_%08x", crc32.ChecksumIEEE([]byte(p))), Public: true, CrossOrigin: true, Handler: http.NotFoundHandler()})
	}
	return plugRoutes("shim", rs)
}

// exampleT is the testing.TB an Example has none of: what the scratch database needs of one.
type exampleT struct {
	testing.TB
	done []func()
}

func (*exampleT) Helper()                   {}
func (*exampleT) Name() string              { return "Example" }
func (*exampleT) Logf(string, ...any)       {}
func (*exampleT) Fatal(a ...any)            { panic(fmt.Sprint(a...)) }
func (*exampleT) Fatalf(f string, a ...any) { panic(fmt.Sprintf(f, a...)) }
func (*exampleT) Errorf(f string, a ...any) { panic(fmt.Sprintf(f, a...)) }
func (e *exampleT) Cleanup(f func())        { e.done = append(e.done, f) }
func (e *exampleT) drop() {
	for i := len(e.done) - 1; i >= 0; i-- {
		e.done[i]()
	}
}

// PoolFor is the store of an Example (documentation, with no *testing.T): WithPool over a scratch database with the tables of schemas,
// and the function that drops it, to be deferred before the app's Close.
func PoolFor(schemas []Interface, opts ...Option) (Option, func()) {
	e := &exampleT{}
	return pgStoreWith(e, nil, schemas, opts...), e.drop
}

// plugHandler registers h as a plugin's Handler does (see Plugin.Handler): the handle of [AsHandler] and its option.
func plugHandler(h Handler) (Handler, Option) { return registerHandler(h, false, true) }

// testKEK is the key encryption key of every app the tests make that names none (fallbackKeys), so an app with a Secret field starts;
// testKeys are its ciphers, for a store a test makes by hand.
var (
	testKEK     = []byte("0123456789abcdef0123456789abcdef")
	testKeys, _ = model.NewKeys(testKEK)
)

func init() { fallbackKeys = testKeys }

// withoutKEK takes away the key encryption key of the tests (fallbackKeys): an app that holds none.
func withoutKEK() Option { return func(c *config) { c.keys = nil } }

// withTuning gives the app the test seams t (tuneOf).
func withTuning(t *tuning) Option { return func(c *config) { c.tune = t } }

// tunings are the test seams of each test that asked for them first, by its name: its subtests share them, as they share its apps.
var tunings sync.Map

// tuneOf is the test seams of t, made on first use by the test that first asks (t, or an ancestor of t that asked before): every app maker of
// the tests gives them to its app (withTuning), so a test that shortens a poll or taps the driver changes its own apps alone and runs in
// parallel with the others. The seams end with the test that made them (a subtest included), so a -count=2 run starts clean.
func tuneOf(t testing.TB) *tuning {
	for name := t.Name(); ; {
		if v, ok := tunings.Load(name); ok {
			return v.(*tuning)
		}
		i := strings.LastIndex(name, "/")
		if i < 0 {
			break
		}
		name = name[:i]
	}
	name := t.Name()
	v, loaded := tunings.LoadOrStore(name, new(tuning))
	if !loaded {
		t.Cleanup(func() { tunings.CompareAndDelete(name, v) })
	}
	return v.(*tuning)
}

// withSpy tells f of each request the rule of resource is asked, before the rule answers: a test double that records, as identity's Spy;
// the rows alone answer. Spies of several resources add up.
func withSpy(resource string, f func(context.Context, Request)) Option {
	return func(c *config) {
		was := c.spy
		c.spy = func(ctx context.Context, req Request) {
			if was != nil {
				was(ctx, req)
			}
			if req.Resource == resource {
				f(ctx, req)
			}
		}
	}
}

// FixtureTables supplies tables to tests of the root package alone.
func FixtureTables(doc []byte) Option { return plugSeed("", doc, false) }

// FixturePool gives an embedded host its business pool in either mode.
func FixturePool(t *testing.T, schemas []Interface) *pgxpool.Pool {
	var c config
	pgStore(t, schemas)(&c)
	return c.pool
}
