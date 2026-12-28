// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	appr "github.com/agentum-cloud/z0/internal/approval"
	dec "github.com/agentum-cloud/z0/internal/decision"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/jackc/pgx/v5"
)

// The decision tables are core resources of every app: a decision and the versions of its table. The approvals are core's too (approvals.go). The
// permission table in force of a resource judges it (internal/decision); a resource with none is closed. Their hooks are the judge's, set at assembly.

// decision is one decision table kept as records; with a resource it is the permission table of that resource, one per resource. The
// table itself is the content of its versions.
type decision struct{ Schema }

// Fields lists the decision.
func (decision) Fields() []Field {
	return []Field{
		String("name").MinLen(1).MaxLen(63).Unique().Filter(),
		String("title").MaxLen(120).Optional(),
		String("description").MaxLen(2000).Optional(),
		String("resource").MaxLen(40).Optional().Unique().Immutable().Filter().Comment("The resource this table is the permission table of, by name."),
	}
}

// Edges: the version in force, written by the activate action alone (its Input; any other write of it is 400 immutable).
func (decision) Edges() []Edge {
	return []Edge{To("active_version", decisionVersion{}).Optional().Immutable()}
}

// Actions: activate puts a version of this decision in force; the request is judged by the table in force of decision.
// Law: Decisions.one_activation_per_revision
func (decision) Actions() []Action {
	return []Action{Act(model.ActionActivate).Input("active_version_id")}
}

// decisionVersion is one version of the table of a decision.
type decisionVersion struct{ Schema }

// Immutable: a version is created, read and deleted, never written; the decision's activate action puts one in force.
// Law: Decisions.immutable_resource_constant
func (decisionVersion) Immutable() bool { return true }

// Fields lists the version.
func (decisionVersion) Fields() []Field {
	return []Field{
		JSON("table").grammar(dec.TableGrammar).Comment("The table: hit, inputs, outputs, default, rows. Its JSON Schema is the entry z0_decision_table of components/schemas (OpenAPI; in /catalogue.json a row holds it under $defs); the words are in docs/policy-reference.md."),
		String("reason").MaxLen(500).Optional().Comment("Why this change."),
		JSON("warnings").Optional().HookSet().Comment("What the save says of the table it kept, as {code, field, detail}, field a JSON Pointer; written by the save, never by a client."),
	}
}

// Edges: the decision the version is of.
func (decisionVersion) Edges() []Edge { return []Edge{To("decision", decision{}).Immutable()} }

// coreSchemas are the schema types core declares for every app, after the app's own.
var coreSchemas = []Interface{decision{}, decisionVersion{}, flow{}, flowVersion{}, flowRun{}, flowStep{}, flowWait{}, flowScan{}, flowTask{}, approvalRequest{}, approval{}}

// isCoreSchema says name is a resource of [coreSchemas], never an app's or a plugin's.
func isCoreSchema(name string) bool {
	return slices.ContainsFunc(append([]Interface{outboxMessage{}}, coreSchemas...), func(s Interface) bool { r, _, _ := resourceOf(s); return r.Name == name })
}

// seedRecordFault is the fault of a seed record whose resource is no resource of the app, or that no plugin declares (Schemas; two plugins that
// declare one resource are refused by config.ownerFault before): a record is made as that one plugin, whatever its Handler needs. The app's own
// and core's resources have none. A record names no secret: a member that is a Secret or a Digest field of its resource, or the hint of one, is refused, so no secret value sits in the seed (the repository) or in a column.
func (c config) seedRecordFault(rs []model.Resource) error {
	var errs []error
	for _, rec := range dec.Records(c.decisions.Seed) {
		at := slices.IndexFunc(rs, func(r model.Resource) bool { return r.Name == rec.Resource })
		if len(c.seedMakers[rec.Resource]) == 0 || at < 0 {
			errs = append(errs, fmt.Errorf("WithSeed: the record %q of the resource %q: no plugin of the app declares it (a seed record is made as the plugin that declares its resource in Schemas)", rec.Name, rec.Resource))
			continue
		}
		for _, f := range rs[at].Fields {
			if (f.Secret || f.Digest || f.Hint != "") && slices.Contains(rec.Members, f.Name) {
				errs = append(errs, fmt.Errorf("WithSeed: the record %q of the resource %q names %q, a secret value (a Secret or Digest field, or its hint): the seed holds none, it is made through the API", rec.Name, rec.Resource, f.Name))
			}
		}
	}
	return errors.Join(errs...)
}

// plugLoginMethods: see Plugin.LoginMethods.
func plugLoginMethods(names ...string) Option {
	return func(c *config) {
		for _, n := range names {
			if n == "" || len(n) > 255 || strings.ContainsFunc(n, unicode.IsSpace) {
				c.decisionsErr = errors.Join(c.decisionsErr, fmt.Errorf("Plugin.LoginMethods: %q is not a method name (one word of at most 255 bytes)", n))
				continue
			}
			c.decisions.LoginMethods = append(c.decisions.LoginMethods, n)
		}
	}
}

// WithSeed gives first permission tables, for a test, for rows that a [Need] asks for at the start and for a module's resource. The rules of an
// application's own resources need none: its owners put them in force while it runs. They are put in force beside core's by the declaration of the owners (Z0_OWNER):
// data is a JSON array of {"name", "resource", "table"}, each table checked against the app's resources, and of {"name", "definition"}, a flow:
// made once at the first install, its definition saved as a version after the tables, and put in force when every resource it calls has a
// table of that start, else left a draft; and of {"name", "resource", "record"}, a first record of a resource a [Plugin] declares (identity's
// static client): made once at the first install, in the declaration's transaction, as the Handler of that plugin and judged by the app's own tables
// of this seed (never the live ones), so the seed holds a row that admits `$request.handler` of the plugin to create it. A record names no table or
// definition and no other record: a secret or a link to another record is made through the API, and a record that names a Secret or Digest field is refused
// (exit 2). A resource that no plugin declares in its [Plugin].Schemas is refused (exit 2): the plugin that declares it is the maker, and no other. A record
// is first data: one added by a later release is never made (each later start logs the entry), and is made through the API.
// A table may name a seed flow by {"flow": name}. A table that does not check stops the start. It may be given more than once, by the app and by each module that keeps a resource of its own (identity
// seeds its `session`): the entries are taken in the order given. A resource or a name given twice is refused (exit 2) with both
// entries named, but for a table of the app for a resource a plugin seeds, which takes the place of the plugin's, and for a table entry marked "extend": true, whose inputs and rows are appended to the table another entry, or core, seeds for
// its resource (a module's rows on identity's `invitation`); a plugin's table of a resource it does not declare is a draft and takes nobody's place, core's neither; a row key or an input name given twice, or an extend with no table to extend, is
// refused (exit 2) naming both sources, and the reason of the merged version names the rows of each extend. A seed is a first table only: a table in force is never replaced by a later seed. In an app that runs, the first table of a
// plugin's resource is put in force by the first start that serves the resource (docs/plugins.md, "The first tables of a plugin"); any other later start whose seed has changed saves
// the new table or flow definition as a draft of the same decision or flow, once, for the owners to activate or delete (docs/policy-reference.md, "The first policy").
func WithSeed(data []byte) Option { return plugSeed("", data) }

// plugSeed: see Plugin.Seed; module is the plugin's name, "" for the application's own ([WithSeed]).
func plugSeed(module string, data []byte) Option {
	return func(c *config) {
		if len(data) > 0 {
			c.decisions.Seed = append(c.decisions.Seed, dec.SeedDoc{Module: module, JSON: data})
		}
	}
}

// ownerLookup is what a plugin's OwnerKey and OwnerResolve give: the plugin's handler, the key of an owner and its resolve.
type ownerLookup struct {
	h       Handler
	key     func(owner string) (string, error)
	resolve func(tx Tx, key string) (id string, err error)
}

// plugOwnerLookup: see Plugin.OwnerKey; h is the plugin's handler.
func plugOwnerLookup(h Handler, key func(owner string) (string, error), resolve func(tx Tx, key string) (id string, err error)) Option {
	return func(c *config) { c.ownerLookup, c.ownerLookups = &ownerLookup{h, key, resolve}, c.ownerLookups+1 }
}

// ownerSet is the owner set the deploy declares: Z0_OWNER (a comma list), in its one stored form (ownerKeys).
func ownerSet(getenv func(string) string, c config) ([]string, error) {
	return ownerKeys(c, strings.Split(getenv("Z0_OWNER"), ",")) // OwnerSet drops the empty ids: an unset variable declares nobody
}

// ownerKeys is the stored form of a set (dec.OwnerSet) of the keys Plugin.OwnerKey makes of ids (the ids as given without one).
func ownerKeys(c config, ids []string) ([]string, error) {
	ids = dec.OwnerSet(ids)
	if c.ownerLookup == nil {
		return ids, nil
	}
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		k, err := c.ownerLookup.key(id)
		if err != nil {
			return nil, wrongSetup(fmt.Errorf("the owner %q: %w", id, err))
		}
		keys = append(keys, k)
	}
	return dec.OwnerSet(keys), nil
}

// declare is the owner declaration of the start and of `init --owner`, in one SERIALIZABLE transaction of a's store, run again on 40001 (the
// loser of two starts of one set then finds the winner's row and writes nothing): the set owners, written once, and the first tables of a module
// that is new here (dec.Judge.Declare, which resolves a new set through Plugin.OwnerResolve, as the plugin's handler, in the same transaction),
// then the compile of every table in force, which names the resources that are closed and why (dec.Judge.Start), then the Needs that no later
// start could repair ([App.meetNeeds]): one unmet rolls all of it back. A set declared before that is not the last one is a warning.
func declare(ctx context.Context, a *App, c config, owners []string, stderr io.Writer) (inserted bool, closed map[string]string, err error) {
	ctx = model.WithRequestID(model.WithAt(a.carry(ctx)), model.NewID())
	var last bool
	err = a.store.(*postgres.Store).DoRaw(ctx, postgres.RunOptions{}, func(raw pgx.Tx, tx model.Tx) (err error) {
		var resolve func(context.Context, string) (string, error)
		if l := c.ownerLookup; l != nil {
			resolve = func(rctx context.Context, key string) (id string, err error) { // rctx carries the shipped-table mode of the rules
				actx, _ := AsHandler(l.h).ctx(rctx) // always the app's own: WithPlugin registers l.h in the option that gives the lookup, and check refuses a second handler of its Name
				err = inTx(actx, a.peers, raw, tx, nil, func(t Tx) (e error) { id, e = l.resolve(t, key); return e })
				return id, err
			}
		}
		makeRecord := func(rctx context.Context, resource string, rec map[string]any) error { // a seed record is made as the plugin that declares its resource
			hs := c.seedMakers[resource]
			if len(hs) != 1 { // check has refused it
				return wrongSetup(fmt.Errorf("no one plugin of the app declares the resource %q", resource))
			}
			actx, _ := AsHandler(hs[0]).ctx(rctx) // always the app's own, as the lookup's above
			return inTx(actx, a.peers, raw, tx, nil, func(t Tx) error { _, err := t.Create(resource, rec); return err })
		}
		if inserted, last, err = c.judge.Declare(ctx, tx, owners, a.peers, resolve, makeRecord); err != nil {
			return err
		}
		if closed, err = c.judge.Start(tx); err != nil {
			return err
		}
		return a.meetNeeds(ctx, c, raw, tx, closed)
	})
	if err == nil {
		c.judge.Say()
	}
	if _, wrong := errors.AsType[*dec.SeedRefusal](err); wrong { // a table of the program, whichever command puts it in force
		err = wrongSetup(err)
	}
	if err == nil && len(owners) > 0 && !inserted && !last {
		_, _ = fmt.Fprintf(stderr, "z0: warning: the owners %s were declared before and are not the last set declared: the owners are not changed (an old release?)\n", strings.Join(owners, ", "))
	}
	return inserted, closed, err
}

// seedFlow is the check of a seed flow's definition by the version Hook of the flows (check, asked with nothing saved): the form its version
// would hold, and the resources the stored definition calls: the operation of each step, of its compensate, of an each and of the steps of its
// body. The start puts a seed flow in force only when each has a table of the same start, and offers a later seed as a draft when no
// version holds its stored form.
func seedFlow(check func(context.Context, model.Request, map[string]any, map[string]any) (map[string]any, error), ops fl.Ops) func(context.Context, model.Request, any) (any, []string, error) {
	return func(ctx context.Context, req model.Request, def any) (any, []string, error) {
		set, err := check(ctx, req, nil, map[string]any{"definition": def})
		if err != nil {
			return nil, nil, err
		}
		stored := set["definition"]
		steps, err := fl.StepsOf(stored)
		var out []string
		var walk func([]fl.Step)
		walk = func(ss []fl.Step) {
			for _, s := range ss {
				ids := []string{s.Operation}
				if s.Undo != nil {
					ids = append(ids, s.Undo.Operation)
				}
				if s.Each != nil {
					ids = append(ids, s.Each.Operation)
					walk(s.Each.Body)
				}
				for _, id := range ids {
					if _, r, ok := ops.Find(id); ok {
						out = append(out, r.Name)
					}
				}
			}
		}
		walk(steps)
		return stored, out, err
	}
}

// judged is rs with core's judge: the hooks of the two decision resources and the evaluate row of decision, and the judge as the one rule of every resource: with no table in
// force a resource is closed.
func (c *config) judged(rs []model.Resource) []model.Resource {
	rs = c.mounted(rs) // first: the flow engine and the approvals read the rows of the catalogue below
	allowed := func(ctx context.Context, req model.Request) error {
		if a := model.ActorFrom(ctx); a.ID == "" && a.Handler != "" { // a handler's own write (AsHandler): no id, so no Principal; it asks as itself
			return allowedOwn(ctx, req)
		}
		return allowedAs(ctx, req, principal(model.ActorFrom(ctx))) // the actor of the context: its Via is part of who asks, a row on $actor.via reads it
	}
	var j *dec.Judge
	patchable := func(ctx context.Context, resource, flowID string) (bool, bool, error) { // a flow save's warnings read the tables in force
		return j.Patchable(model.ReaderFrom(ctx), resource, flowID)
	}
	o := c.decisions
	o.Needs = c.needsAt // an activation that would fail a handler's Need is refused, as the start is
	o.SeedFlow = seedFlow(fl.Spec(rs, allowed, patchable).Check, fl.NewOps(rs))
	o.Handlers = []string{} // the catalogue's names of $request.handler: every registered mark, z0_flow among them; never nil (nil checks none)
	for _, m := range c.marks {
		o.Handlers = append(o.Handlers, m.Name)
	}
	o.Declares = make(map[string]string, len(c.seedMakers))
	for res, hs := range c.seedMakers { // one plugin each (ownerFault)
		o.Declares[res] = hs[0].Name
	}
	j = dec.New(rs, allowed, o)
	c.judge = j
	if dec.Assembled != nil {
		dec.Assembled(j)
	}
	if c.flow != nil {
		c.flow.Ops = fl.NewOps(rs)
	}
	only := map[string]map[string]string{} // the Only entries, by resource (handlerFault has checked them)
	for _, n := range c.onlyClaims(rs) {
		if only[n.Resource] == nil {
			only[n.Resource] = map[string]string{}
		}
		only[n.Resource][string(n.Op)] = n.owner
		if n.Op == OpPatch { // onlyClaims keys a PUT as a patch: one claim covers both
			only[n.Resource][string(OpUpdate)] = n.owner
		}
	}
	for res, m := range only { // a claim on delete covers erase (an erase is never easier than a delete), unless an entry claims erase itself
		if o, ok := m[string(OpDelete)]; ok && m[string(OpErase)] == "" {
			only[res][string(OpErase)] = o
		}
	}
	confirms := map[string]map[string]bool{} // the Confirms entries, by resource (handlerFault has checked each is an Only action of its handler)
	for _, m := range c.marks {
		for _, n := range m.Confirms {
			if confirms[n.Resource] == nil {
				confirms[n.Resource] = map[string]bool{}
			}
			confirms[n.Resource][string(n.Op)] = true
		}
	}
	hooked := j.Hooks(rs)
	for i := range hooked { // before the flow engine reads them: the save of a flow refuses a step core's route alone makes
		hooked[i].Only, hooked[i].Confirms = only[hooked[i].Name], confirms[hooked[i].Name]
		if hs := c.seedMakers[hooked[i].Name]; len(hs) > 0 { // the plugins that declare it, as they make its seed records: their code opens its Secrets
			owners := make([]string, len(hs))
			for k, h := range hs {
				owners[k] = h.Name
			}
			hooked[i].Owners = owners
		}
	}
	out := appr.Hooks(fl.Hooks(hooked, allowed, readAsRun, flowWaitTimeout.Get, c.tune.sending, patchable), allowed, c.hiddenValue(rs))
	for i := range out {
		out[i].Judge, out[i].Hides, out[i].Waits, out[i].Tells = j.Rules(out[i].Name), j.Hides(out[i].Name), j.Waits(out[i].Name), j.Tells(out[i].Name)
	}
	return out
}
