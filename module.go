// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"time"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// handlerMark is what a registered [Handler] is: its Name, which is $request.handler of its writes, and the writes it needs rows for. It
// holds the Handler as given, with no mark of its own, and whether core registered it (ours) and whether its Needs must be met (strict).
type handlerMark struct {
	Handler
	ours, strict bool
}

// A Need is one kind of write a handler makes as itself: the app warns unless the table in force of Resource has a row
// that admits Op for $request.handler = the handler's Name. Op is a write operation, the name of an action of the resource, or OpGet (the read of an edge's target that check A of the handler's write makes).
// An unmet Need of a module of z0 itself refuses the start or activation.
// A write of a rule or a flow (decision, decision_version, flow, flow_version) is refused at assembly: no row could let a handler make one.
type Need struct {
	Resource string
	Op       Op
}

// AsHandler is the authority of the handler h, the one [WithPlugin] returned: its writes are the handler's own, judged as
// the request described at [WithPlugin], and stamped with no created_by or updated_by (as the write-back of a handler is). A Handler the
// app did not register (a literal, the zero value, one of another app, one whose Option was not given) cannot act: the Do is refused.
func AsHandler(h Handler) Authority {
	return Authority{func(ctx context.Context) (context.Context, bool) {
		a, _ := ctx.Value(appKey{}).(*App)
		if a == nil || h.mark == nil || a.marks[h.mark.Name] != h.mark {
			return nil, false
		}
		// the Do is the handler's code, whatever code the context came from: a sealed Secret opens for the resources the handler's plugin owns
		return model.WithCode(model.WithActor(ctx, model.Actor{Handler: h.mark.Name}), h.mark.Name), true
	}}
}

// AsHandlerFor is the authority of the handler h acting for the person p: its writes carry the handler's mark, as
// [AsHandler]'s do ($request.handler is h's Name, its Hook's writes keep it), and p's Actor, Via, Kind, Scopes and other claims, as [As]'s do, so
// a row on the kind sees p's kind and never a higher one. As [As] does, it drops the claims token_kind, auth_time and amr of p: the mark
// of the handler is the guarantee a row tests, never a login. Where a request principal exists the handler passes it (PrincipalFrom of the
// request's context), never one it builds. In the handler of an override route the request's own actor and Via are covered as for [As]: the scope
// of the row was asked once, and the Do's writes ask none (the rows judge them); a Principal the module builds with that actor and Via is
// covered too, whatever its Scopes and CheckScopes, which widens nothing (the module chooses its Principal and the rows judge every write). The start check of the Needs asks as the zero actor, so a row a Need relies on tests
// $request.handler, never the kind. A Handler the app did not register, or a Principal [As] refuses, cannot act. The Do records the principal the
// verifier of the request it starts from gave, login claims included, out of reach of the module's code: only [Allowed] of the owner reads it.
func AsHandlerFor(h Handler, p Principal) Authority {
	return Authority{func(ctx context.Context) (context.Context, bool) {
		rec := verified(ctx)
		ctx, ok := AsHandler(h).ctx(ctx)
		if !ok {
			return nil, false
		}
		ctx, ok = asPrincipal(ctx, withoutLogin(p))
		if !ok {
			return nil, false
		}
		return context.WithValue(engine.UnderOverride(ctx), recordedKey{}, rec), true // Law: Replay.override_do_is_inner
	}}
}

// recordedKey holds, on the context of a Do of [AsHandlerFor], the principal the verifier gave the request the Do started from (a *Principal,
// nil for none). A Do of [As] holds it too, nil: the actor of an authority's context is never a verifier's. Only z0 sets it.
type recordedKey struct{}

// verified is the principal the edge's verifier placed on ctx ([PrincipalFrom], its login claims included), nil off a request (a job, a purge)
// and on a context whose actor an authority built ([As], [AsHandlerFor]).
// Law: ModuleWrite.only_owner_asks
func verified(ctx context.Context) *Principal {
	if _, built := ctx.Value(recordedKey{}).(*Principal); built {
		return nil
	}
	if p, ok := PrincipalFrom(ctx); ok {
		return &p
	}
	return nil
}

// plugStart: see Plugin.Start.
func plugStart(f func(ctx context.Context) error) Option {
	return func(c *config) { c.starts = append(c.starts, f) }
}

// pruneJob is the Prune of one plugin, with its name for the line a failure writes.
type pruneJob struct {
	name string
	f    func(ctx context.Context) error
}

// plugPrune: see Plugin.Prune.
func plugPrune(name string, f func(ctx context.Context) error) Option {
	return func(c *config) { c.prunes = append(c.prunes, pruneJob{name, f}) }
}

// prune runs the Prune of each plugin, in the order given, on the app's own context: an error (or a refusal of the rules) is one line on
// stderr and the next job still runs.
func (a *App) prune(ctx context.Context, jobs []pruneJob, stderr io.Writer) {
	pctx := a.carry(ctx)
	for _, j := range jobs {
		if err := j.f(model.WithCode(pctx, j.name)); err != nil && ctx.Err() == nil { // the plugin's own code
			_, _ = fmt.Fprintf(stderr, "z0: pruning for %s: %v\n", j.name, err)
		}
	}
}

// Context is ctx with this app in it: the context a module's code outside a request (a purge, a cron job, the command line) gives to [Do]
// and [Allowed]. It carries no actor and no Principal.
func (a *App) Context(ctx context.Context) context.Context { return a.carry(ctx) }

// startBudget is how long a write of the start is run again after PostgreSQL could not serialize it. A request's budget (two seconds) is for
// a client that waits and is told 503 when it is spent; the start has no client, and a replica that gave up there would end the process for
// a conflict the next run does not have: on a loaded machine one first run of the declaration alone takes longer than two seconds, and the
// replica that lost the race to a second one then found "too slow" in place of the winner's row. It is carried by the start's context
// ([startCtx]), so that every write made under it has it: the declaration, the check of the rows, the stamp of the settings, a module's Start.
// The deadline of ctx still cuts it.
const startBudget = time.Minute

// startCtx is ctx for the writes of the start (assemble, and the init command's declaration): see startBudget.
func startCtx(ctx context.Context) context.Context {
	return postgres.WithBudget(postgres.WithHousekeeping(ctx), startBudget) // and ten minutes of transaction, a minute of retry budget
}

// start runs what the options ask of the start: the declaration of owners, then the check of the rows of each handler's Needs, then the stamp of
// the settings, then the Start of each plugin. rs are the resources as the engine serves them. ctx is the app's. The declaration is the first committed step: a start refused after it keeps the row and the
// hand-over, and the redeploy of the same set writes nothing. A start that is refused says beside its error which tables in force this release
// cannot read, and why: such a table admits nobody, so a handler that needs a row of it finds none, and the row is there for whoever looks. What is
// closed is said at the end: no Start of a plugin opens anything.
func (a *App) start(ctx context.Context, c config, owners []string, rs []model.Resource, stderr io.Writer) error {
	_, shut, err := declare(ctx, a, c, owners, stderr) // every resource no table in force rules is closed
	if err != nil {
		return err
	}
	stamp := func() error { return stampSettings(ctx, c, a.store, rs, a.snap) }
	if err := a.ready(a.carry(ctx), c, shut, stamp, stderr); err != nil {
		errs := []error{err}
		for _, name := range slices.Sorted(maps.Keys(shut)) {
			if why := shut[name]; why != "" {
				errs = append(errs, errors.New("this release cannot read a table in force, so the table admits nobody: "+why))
			}
		}
		sayClosed(c, rs, shut, false, stderr) // no owner can open anything of an application that did not start
		return errors.Join(errs...)
	}
	var owned bool
	if err := a.store.View(ctx, func(tx model.Tx) error {
		ids, err := tx.OwnerIDs()
		owned = ids != ""
		return err
	}); err != nil {
		return err
	}
	sayClosed(c, rs, shut, owned, stderr)
	return nil
}

// sayClosed prints the resources of rs that shut has with no table in force ([closedNote]). owned says whether an owner was ever declared, by this start or before.
func sayClosed(c config, rs []model.Resource, shut map[string]string, owned bool, stderr io.Writer) {
	var closed, own []string
	for _, r := range rs {
		if why, is := shut[r.Name]; is && why == "" && !r.Private {
			closed = append(closed, r.Plural)
			if !isCoreSchema(r.Name) {
				own = append(own, r.Plural)
			}
		}
	}
	pages := ""
	if c.pages != nil && owned {
		pages = c.basePath + c.pages.prefix
	}
	closedNote(closed, own, pages, stderr)
}

// ready checks the rows of each handler's Needs, stamps the settings (stamp: [stampSettings]) and runs the Start of each plugin. shut are the
// closed resources, with the reason (see [declare]). The stamp follows the declarations of this release, and a reveal row reads it, so a start
// that is refused must not leave it to the release that still runs: it comes after every check, and before the code of a plugin.
func (a *App) ready(ctx context.Context, c config, shut map[string]string, stamp func() error, stderr io.Writer) error {
	for _, m := range c.marks {
		if len(m.Needs) == 0 {
			continue
		}
		missing, err := a.checkRows(ctx, c.judge, m, shut)
		if err != nil {
			return err
		}
		if m.strict && len(missing) > 0 {
			return wrongSetup(errors.Join(missing...))
		}
		for _, msg := range missing {
			_, _ = fmt.Fprintln(stderr, "z0: warning:", msg)
		}
	}
	if err := stamp(); err != nil {
		return err
	}
	for _, f := range c.starts {
		if err := f(ctx); err != nil {
			return err
		}
	}
	return nil
}

// checkRows asks the table in force of each Need of m whether any row admits the handler, and names each that none does, with what is wrong: no
// table is in force, this release cannot read it, or it has no such row; and the version of it that waits for an owner, when one does.
func (a *App) checkRows(ctx context.Context, j *dec.Judge, m *handlerMark, shut map[string]string) ([]error, error) {
	var missing []error
	err := Do(ctx, AsHandler(Handler{mark: m}), func(tx Tx) (err error) { // fn runs again after a serialization failure: missing is set anew
		missing, err = lacking(tx, m, shut, func(string) bool { return true }, func(resource string) (string, error) { return j.Newest(tx.mtx, resource) })
		return err
	})
	return missing, err
}

// lacking is [unadmitted] of the Needs of m on the resources asks says, asked in tx, a Do of the handler, with what is wrong of each table and the
// version of it that waits (newest).
func lacking(tx Tx, m *handlerMark, shut map[string]string, asks func(resource string) bool, newest func(resource string) (string, error)) ([]error, error) {
	return unadmitted(m, asks, tx.d.Admitted, func(resource string) (none, waits string, err error) {
		if why, is := shut[resource]; is {
			none = "this release cannot read the table of " + resource + " in force"
			if why == "" {
				none = "no table of " + resource + " is in force"
			}
		}
		waits, err = newest(resource)
		return none, waits, err
	})
}

// meetNeeds is the part of the check of the platform Needs that is asked in the transaction of the declaration (raw, mtx), before it commits: those on a
// resource that this start is the first to serve and that no table in force ruled, and every one at a first install (dec.Judge.Asks). Committed
// with one unmet, the resource would be known with nothing in force, and no later start would open it, so the start is refused with nothing
// written, and the repaired program finds the database as this one did. Every other Need is asked after the commit ([App.checkRows]), so
// that the draft an owner has to put in force stays.
// Law: FirstRules.unasked_need_locks
func (a *App) meetNeeds(ctx context.Context, c config, raw pgx.Tx, mtx model.Tx, shut map[string]string) error {
	missing, on, _, err := a.unmet(ctx, c, raw, mtx, shut, c.judge.Asks, true)
	if err != nil || len(missing) == 0 {
		return err
	}
	return wrongSetup(errors.Join(append(missing, c.judge.Unmet(on))...))
}

// unmet asks in the transaction raw, mtx the tables in force of each Need on a resource asks says, as its handler: what is wrong, and beside each the resource it is on.
func (a *App) unmet(ctx context.Context, c config, raw pgx.Tx, mtx model.Tx, shut map[string]string, asks func(resource string) bool, strictOnly bool) (missing []error, on, warnings []string, err error) {
	unsaid := func(string) (string, error) { return "", nil } // a draft of this start is gone with it, and one that was there is not this error's to advise
	for _, m := range c.marks {
		if strictOnly && !m.strict {
			continue
		}
		var asked []string
		for _, n := range m.Needs {
			if asks(n.Resource) && !slices.Contains(asked, n.Resource) {
				asked = append(asked, n.Resource)
			}
		}
		if len(asked) == 0 {
			continue
		}
		actx, _ := AsHandler(Handler{mark: m}).ctx(ctx) // always the app's own mark
		if err := inTx(actx, a.peers, raw, mtx, nil, func(tx Tx) error {
			for _, resource := range asked {
				got, err := lacking(tx, m, shut, func(r string) bool { return r == resource }, unsaid)
				if err != nil {
					return err
				}
				for _, msg := range got {
					if !m.strict {
						warnings = append(warnings, msg.Error())
						continue
					}
					missing, on = append(missing, msg), append(on, resource)
				}
			}
			return nil
		}); err != nil {
			return nil, nil, nil, err
		}
	}
	return missing, on, warnings, nil
}

// needsAt is the check of the start (unadmitted) asked as a table of resource is activated, in the transaction of the activation, of every
// handler with a Need on resource: ctx is the Hook's, in which the rule of resource judges by the version being activated. Its error names
// each unmet Need of the platform and refuses the activation. A Need of another plugin only warns.
// Law: FirstRules.others_need_never_refuses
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
		got, err := unadmitted(m, func(r string) bool { return r == resource }, func(res string, op model.Op) error { return engine.HookAdmitted(hctx, res, op) },
			func(string) (string, string, error) { return "", "", nil }) // the table asked is the version being activated
		if err != nil {
			return err
		}
		if m.strict {
			missing = append(missing, got...)
		} else {
			for _, msg := range got {
				slog.WarnContext(ctx, "z0: the new table leaves a handler without a row", "warning", msg)
			}
		}
	}
	return errors.Join(missing...)
}

// unadmitted asks admitted for each Need of m on a resource asks says whether any row admits the handler, and names each that
// none does; an error that is no refusal (the database's) is returned as it is. state says of the table of a resource that has no such row why it
// can have none ("": it is in force and was read), and the version of it that waits for an owner ("": none).
func unadmitted(m *handlerMark, asks func(resource string) bool, admitted func(string, model.Op) error, state func(resource string) (none, newest string, err error)) ([]error, error) {
	var missing []error
	for _, n := range m.Needs {
		if !asks(n.Resource) {
			continue
		}
		err := admitted(n.Resource, n.Op)
		ref, refused := errors.AsType[*model.Refusal](err)
		switch {
		case err == nil:
		case !refused:
			return nil, err
		case ref.Undecided || ref.Why != nil && ref.Why.Undecided:
			none, newest, err := state(n.Resource)
			if err != nil {
				return nil, err
			}
			why, waits := fmt.Sprintf("no row of the table of %s admits it to %s", n.Resource, n.Op), ""
			if none != "" {
				why = fmt.Sprintf("%s, so nothing admits it to %s", none, n.Op)
			}
			if newest != "" { // whose it is, and what it holds, nobody has looked at: it is named and not advised
				waits = " (the newest version of the table, " + newest + ", waits and is not in force: read whether it has the row)"
			}
			missing = append(missing, fmt.Errorf("the handler %q has no row: %s; an owner chooses the rule on the screen, over the API or over MCP%s", m.Name, why, waits))
		default:
			missing = append(missing, fmt.Errorf("the handler %q is denied: a row of the table of %s refuses it to %s; an owner chooses the rule on the screen, over the API or over MCP", m.Name, n.Resource, n.Op))
		}
	}
	return missing, nil
}

// logRefused logs a write of a handler that the rules refused, or that found no record (the record is absent, or the rows do not let the handler
// read it: the same answer, as a person is given): the resource, the operation and the handler, never a record.
func logRefused(ctx context.Context, resource, op string, err error) {
	h := model.InternalFrom(ctx)
	ref, _ := errors.AsType[*model.Refusal](err)
	switch {
	case ref != nil && ref.Asker != "":
		slog.ErrorContext(ctx, "z0: a write of the program was refused", "resource", resource, "op", op, "error", ref)
	case h == "":
	case errors.Is(err, ErrForbidden):
		slog.ErrorContext(ctx, "z0: a handler's write was refused by the rules (is its row there?)", "module", h, "resource", resource, "op", op)
	case errors.Is(err, ErrNotFound):
		slog.WarnContext(ctx, "z0: a handler's write found no record (absent, or its rows do not let the handler read it: is its row there?)", "module", h, "resource", resource, "op", op)
	}
}
