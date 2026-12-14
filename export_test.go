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
func (*exampleT) Fatal(a ...any)            { panic(fmt.Sprint(a...)) }
func (*exampleT) Fatalf(f string, a ...any) { panic(fmt.Sprintf(f, a...)) }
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
func plugHandler(h Handler) (Handler, Option) { return registerHandler(h, false) }

// withTuning gives the app the test seams t (tuneOf).
func withTuning(t *tuning) Option { return func(c *config) { c.tune = t } }

// tunings are the test seams of each top-level test that asked for them, by its name: its subtests share them, as they share its apps.
var tunings sync.Map

// tuneOf is the test seams of t's top-level test, made on first use: every app maker of the tests gives them to its app (withTuning), so a
// test that shortens a poll or taps the driver changes its own apps alone and runs in parallel with the others. Made by the top-level test,
// they end with it; made first by a subtest, they last to the end of the process (a -count=2 run finds them as its helpers leave them).
func tuneOf(t testing.TB) *tuning {
	top, _, _ := strings.Cut(t.Name(), "/")
	v, loaded := tunings.LoadOrStore(top, new(tuning))
	if !loaded && top == t.Name() {
		t.Cleanup(func() { tunings.Delete(top) })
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
