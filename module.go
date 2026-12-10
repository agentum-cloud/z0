// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// handlerMark is what a registered [Handler] is: its Name, which is $request.handler of its writes, and the writes it needs rows for. It
// holds the Handler as given, with no mark of its own, and whether z0's own code registered it (core or a contrib module: internal/model.Reserved).
type handlerMark struct {
	Handler
	ours bool
}

// A Need is one kind of write a handler makes as itself: the start of the app refuses to run unless the table in force of Resource has a row
// that admits Op for $request.handler = the handler's Name (Experimental). Op is a write operation or the name of an action of the resource.
type Need struct {
	Resource string
	Op       Op
}

// AsHandler is the authority of the handler h, the one [WithHandler] returned (Experimental): its writes are the handler's own, judged as
// the request described at [WithHandler], and stamped with no created_by or updated_by (as the write-back of a handler is). A Handler the
// app did not register (a literal, the zero value, one of another app, one whose Option was not given) cannot act: the Do is refused.
func AsHandler(h Handler) Authority {
	return Authority{func(ctx context.Context) (context.Context, bool) {
		a, _ := ctx.Value(appKey{}).(*App)
		if a == nil || h.mark == nil || a.marks[h.mark.Name] != h.mark {
			return nil, false
		}
		return model.WithActor(ctx, model.Actor{Handler: h.mark.Name}), true
	}}
}

// AsHandlerFor is the authority of the handler h acting for the person p (Experimental): its writes carry the handler's mark, as
// [AsHandler]'s do ($request.handler is h's Name, its Hook's writes keep it), and p's Actor, Via, Kind, Scopes and other claims, as [As]'s do, so
// a row on the kind sees p's kind and never a higher one. As [As] does, it drops the claims token_kind, auth_time and amr of p: the mark
// of the handler is the guarantee a row tests, never a login. Where a request principal exists the handler passes it (PrincipalFrom of the
// request's context), never one it builds. The start check of the Needs asks as the zero actor, so a row a Need relies on tests
// $request.handler, never the kind. A Handler the app did not register, or a Principal [As] refuses, cannot act.
func AsHandlerFor(h Handler, p Principal) Authority {
	return Authority{func(ctx context.Context) (context.Context, bool) {
		ctx, ok := AsHandler(h).ctx(ctx)
		if !ok {
			return nil, false
		}
		return asPrincipal(ctx, withoutLogin(p))
	}}
}

// WithStart runs f once after the store is open and the seeds are in force, and before the app serves or delivers a message (Experimental). Its
// context is [App.Context]'s, so it may call [Do]. An error stops the start: New and Run return it. Given several times, in the order given.
// The start checks of the Needs of [WithHandler] run first.
func WithStart(f func(ctx context.Context) error) Option {
	return func(c *config) { c.starts = append(c.starts, f) }
}

// Context is ctx with this app in it: the context a module's code outside a request (a purge, a cron job, the command line) gives to [Do]
// and [Allowed] (Experimental). It carries no actor and no Principal.
func (a *App) Context(ctx context.Context) context.Context { return a.carry(ctx) }

// start runs what the options ask of the start: the declaration of owners (where decision tables are wired), then the check of the rows of
// each handler's Needs, then the WithStart functions. ctx is the app's. The declaration is the first committed step: a start refused after it
// keeps the row and the hand-over, and the redeploy of the same set writes nothing. Z0_OWNER on an app with no decision tables is refused.
func (a *App) start(ctx context.Context, c config, owners []string, rs []model.Resource, stderr io.Writer) error {
	if len(owners) > 0 && !c.decisions.Tables {
		return wrongSetup(errors.New("Z0_OWNER names owners, but the app wires no decision tables (z0.WithDecisionTables or z0.WithSeed): nobody would own anything"))
	}
	if c.decisions.Tables { // every resource no table in force rules is closed, whatever its Go Policy
		_, names, err := declare(ctx, a, c, owners, stderr)
		if err != nil {
			return err
		}
		var closed []string
		for _, r := range rs {
			if slices.Contains(names, r.Name) {
				closed = append(closed, r.Plural)
			}
		}
		closedNote(strings.Join(closed, ", "), stderr)
	}
	ctx = a.carry(ctx)
	for _, m := range c.marks {
		if len(m.Needs) == 0 {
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

// checkRows asks the table in force of each Need of m whether any row admits the handler, and names each that none does.
func (a *App) checkRows(ctx context.Context, m *handlerMark) error {
	var missing []error
	err := Do(ctx, AsHandler(Handler{mark: m}), func(tx Tx) error {
		var err error
		missing, err = unadmitted(m, "", tx.d.Admitted) // fn runs again after a serialization failure: missing is set anew
		return err
	})
	return errors.Join(append(missing, err)...)
}

// needsAt is the check of the start (unadmitted) asked as a table of resource is activated, in the transaction of the activation, of every
// handler with a Need on resource: ctx is the Hook's, in which the rule of resource judges by the version being activated. Its error names
// each handler and Need that version would leave with no row, and refuses the activation (one rule, checked at the start and here).
func (c *config) needsAt(ctx context.Context, resource string) error {
	var missing []error
	for _, m := range c.marks {
		if !slices.ContainsFunc(m.Needs, func(n Need) bool { return n.Resource == resource }) {
			continue
		}
		hctx, ok := AsHandler(Handler{mark: m}).ctx(ctx)
		if !ok {
			return errors.New("z0: the activation's context is not one of this app: the Needs of its handlers cannot be checked")
		}
		got, err := unadmitted(m, resource, func(res string, op model.Op) error { return engine.HookAdmitted(hctx, res, op) })
		if err != nil {
			return err
		}
		missing = append(missing, got...)
	}
	return errors.Join(missing...)
}

// unadmitted asks admitted for each Need of m (those on resource; "" asks every one) whether any row admits the handler, and names each that
// none does; an error that is no refusal (the database's) is returned as it is.
func unadmitted(m *handlerMark, resource string, admitted func(string, model.Op) error) ([]error, error) {
	var missing []error
	for _, n := range m.Needs {
		if resource != "" && n.Resource != resource {
			continue
		}
		err := admitted(n.Resource, n.Op)
		ref, refused := errors.AsType[*model.Refusal](err)
		switch {
		case err == nil:
		case !refused:
			return nil, err
		case ref.Undecided || ref.Why != nil && ref.Why.Undecided:
			missing = append(missing, fmt.Errorf("the handler %q has no row: no row of the table of %s admits it to %s; write one for $request.handler = %q", m.Name, n.Resource, n.Op, m.Name))
		default:
			missing = append(missing, fmt.Errorf("the handler %q is denied: a row of the table of %s refuses it to %s", m.Name, n.Resource, n.Op))
		}
	}
	return missing, nil
}

// logRefused logs a write of a handler that the rules refused, or that found no record (the record is absent, or the rows do not let the handler
// read it: the same answer, as a person is given): the resource, the operation and the handler, never a record.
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
