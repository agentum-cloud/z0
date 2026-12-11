// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"fmt"
	"testing"
)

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
