// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// A Module is the handle [WithModule] returns: whoever holds it can act as the module with [AsModule] (Experimental). It has no exported
// member and is not made by a name, so code that knows the name of a module but was not given its handle cannot act as it: Go's own
// visibility is the capability. Keep it in the module's package; never hand it to code that is not the module's.
type Module struct{ mark *moduleMark }

// moduleMark is what a registered module is: its name, which is $request.handler of its writes, and the writes it needs rows for.
type moduleMark struct {
	name  string
	needs []Need
}

// A Need is one kind of write a module makes: the start of the app refuses to run unless the table in force of Resource has a row that
// admits Op for $request.handler = the module's name (Experimental). Op is a write operation or the name of a move of the resource.
type Need struct {
	Resource string
	Op       Op
}

// WithModule registers a module of the app and returns its handle (Experimental). The module acts through [Do] with [AsModule] of the handle:
// its request has no actor, the kind unknown, [Request].Internal set and [Request].Handler = name, so a row on $request.handler = name admits it,
// and no row on a kind does; a request from the network never carries the mark. The rows are the app's to write (a module is given authority by
// rows, as a handler is): for each Need the start of the app (New, Run) checks that some row of the table in force admits the module, and
// refuses to start naming the resource, the operation and the module of each that does not. A write the rows refuse later (a deny row, a row
// removed since) fails the [Do] with [ErrForbidden] and is logged with the module, the resource and the operation.
//
// A module with a Need needs PostgreSQL: the start check runs a [Do], which an app on another store refuses ("the app does not run on
// PostgreSQL"), so such an app does not start.
//
// The name must match [a-z][a-z0-9_]* with at most 40 characters, differs from every [Handler]'s and every other module's (a second WithModule of
// one name is refused by New and Run, exit 2), and is not the flow engine's own. A Need names a resource of the app and a write operation or the
// name of a move the resource declares (the row asks a move by its name, as a client's POST of it is asked).
func WithModule(name string, needs ...Need) (Module, Option) {
	m := &moduleMark{name: name, needs: slices.Clone(needs)}
	return Module{m}, func(c *config) { c.modules = append(c.modules, m) }
}

// AsModule is the authority of the module m: its writes are the module's own, judged as the request described at [WithModule], and stamped
// with no created_by or updated_by (as the write-back of a handler is). A handle the app did not issue (the zero Module, one of another app,
// one whose Option was not given) cannot act: the Do is refused (Experimental).
func AsModule(m Module) Authority {
	return Authority{func(ctx context.Context) (context.Context, bool) {
		a, _ := ctx.Value(appKey{}).(*App)
		if a == nil || m.mark == nil || a.modules[m.mark.name] != m.mark {
			return nil, false
		}
		ctx = model.WithActor(noPrincipal(model.WithoutScopeCheck(ctx)), model.Actor{})
		return model.WithModuleDo(model.WithInternal(ctx, m.mark.name), m.mark.name), true
	}}
}

// WithStart runs f once after the store is open and the seeds are in force, and before the app serves or delivers a message (Experimental). Its
// context is [App.Context]'s, so it may call [Do]. An error stops the start: New and Run return it. Given several times, in the order given.
// The start checks of [WithModule] run first.
func WithStart(f func(ctx context.Context) error) Option {
	return func(c *config) { c.starts = append(c.starts, f) }
}

// Context is ctx with this app in it: the context a module's code outside a request (a purge, a cron job, the command line) gives to [Do],
// [Allowed] and [Wrote] (Experimental). It carries no actor and no Principal.
func (a *App) Context(ctx context.Context) context.Context { return a.carry(ctx) }

// moduleFault is why the modules are refused, nil when none is: a name that is not allowed, used twice or the flow engine's (a handler's
// is refused by handlerFault), a Need that names no resource or no write operation.
func (c config) moduleFault(rs []model.Resource) error {
	seen := map[string]bool{}
	var errs []error
	for i, m := range c.modules {
		switch {
		case !handlerName.MatchString(m.name):
			errs = append(errs, fmt.Errorf("WithModule: the name %q of module %d must match [a-z][a-z0-9_]* and have at most 40 characters", m.name, i+1))
		case m.name == fl.HandlerName:
			errs = append(errs, fmt.Errorf("WithModule: the name %q is the flow engine's own: take another", m.name))
		case seen[m.name]:
			errs = append(errs, fmt.Errorf("WithModule: the name %q is given to two modules", m.name))
		}
		seen[m.name] = true
		for _, n := range m.needs {
			i := slices.IndexFunc(rs, func(r model.Resource) bool { return r.Name == n.Resource })
			switch {
			case i < 0:
				errs = append(errs, fmt.Errorf("WithModule %q: the Need names %q, which is no resource of the app", m.name, n.Resource))
			case !slices.Contains([]Op{OpCreate, OpUpdate, OpPatch, OpDelete, OpRestore}, n.Op):
				if _, ok := rs[i].MoveByName(string(n.Op)); !ok {
					errs = append(errs, fmt.Errorf("WithModule %q: the Need of %q names %q, which is neither a write operation nor a move of the resource", m.name, n.Resource, n.Op))
				}
			}
		}
	}
	return errors.Join(errs...)
}

// isModule says name is the name of a module of c.
func (c config) isModule(name string) bool {
	return slices.ContainsFunc(c.modules, func(m *moduleMark) bool { return m.name == name })
}

// start runs what the options ask of the start: the check of the rows of each module, then the WithStart functions. ctx is the app's.
func (a *App) start(ctx context.Context, c config) error {
	ctx = a.carry(ctx)
	for _, m := range c.modules {
		if len(m.needs) == 0 {
			continue
		}
		if err := a.checkRows(ctx, m); err != nil {
			return wrongSetup(err)
		}
	}
	for _, f := range c.starts {
		if err := f(ctx); err != nil {
			return err
		}
	}
	return nil
}

// checkRows asks the table in force of each Need of m whether any row admits the module, and names each that none does.
func (a *App) checkRows(ctx context.Context, m *moduleMark) error {
	var missing []error
	err := Do(ctx, AsModule(Module{m}), func(tx Tx) error {
		missing = nil // fn runs again after a serialization failure
		for _, n := range m.needs {
			err := tx.d.Admitted(n.Resource, n.Op)
			ref, refused := errors.AsType[*model.Refusal](err)
			switch {
			case err == nil:
			case !refused:
				return err
			case ref.Undecided || ref.Why != nil && ref.Why.Undecided:
				missing = append(missing, fmt.Errorf("the module %q has no row: no row of the table of %s admits it to %s; write one for $request.handler = %q", m.name, n.Resource, n.Op, m.name))
			default:
				missing = append(missing, fmt.Errorf("the module %q is denied: a row of the table of %s refuses it to %s", m.name, n.Resource, n.Op))
			}
		}
		return nil
	})
	return errors.Join(append(missing, err)...)
}

// logRefused logs a write of a module that the rules refused, or that found no record (the record is absent, or the rows do not let the module
// read it: the same answer, as a person is given): the resource, the operation and the module, never a record.
func logRefused(ctx context.Context, resource, op string, err error) {
	h := model.InternalFrom(ctx)
	switch {
	case h == "":
	case errors.Is(err, ErrForbidden):
		slog.ErrorContext(ctx, "z0: a module's write was refused by the rules (is its row there?)", "module", h, "resource", resource, "op", op)
	case errors.Is(err, ErrNotFound):
		slog.WarnContext(ctx, "z0: a module's write found no record (absent, or its rows do not let the module read it: is its row there?)", "module", h, "resource", resource, "op", op)
	}
}
