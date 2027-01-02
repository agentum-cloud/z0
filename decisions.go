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
	"time"
	"unicode"

	appr "github.com/agentum-cloud/z0/internal/approval"
	dec "github.com/agentum-cloud/z0/internal/decision"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/template"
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
		JSON("template").Optional().HookSet().Comment("The ready-made rule the table was made from, with every answer; {} where the table was sent whole. A version from before this was kept has none. What counts is the table."),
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

func plugSeed(module string, data []byte, ofZ0 bool) Option {
	return func(c *config) {
		if len(data) > 0 {
			c.decisions.Seed = append(c.decisions.Seed, dec.SeedDoc{Module: module, JSON: data, OfZ0: ofZ0})
		}
	}
}

// ownerLookup is what a plugin's OwnerKey and OwnerResolve give: the plugin's handler, the key of an owner and its resolve.
type ownerLookup struct {
	h       Handler
	check   func(context.Context, pgx.Tx, map[string]string) error
	key     func(owner string) (string, error)
	resolve func(tx Tx, key string) (id string, err error)
}

// plugOwnerLookup: see Plugin.OwnerKey; h is the plugin's handler.
func plugOwnerLookup(h Handler, key func(owner string) (string, error), resolve func(tx Tx, key string) (id string, err error)) Option {
	return func(c *config) {
		c.ownerLookup, c.ownerLookups = &ownerLookup{h: h, key: key, resolve: resolve}, c.ownerLookups+1
	}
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
// then the compile of every table in force, which names the resources that are closed and why (dec.Judge.Start), then the platform Needs that no later
// start could repair ([App.meetNeeds]): one unmet rolls all of it back. A set declared before that is not the last one is a warning.
func declare(ctx context.Context, a *App, c config, owners []string, stderr io.Writer) (inserted bool, closed map[string]string, err error) {
	ctx = model.WithRequestID(model.WithAt(a.carry(ctx)), model.NewID())
	var last bool
	err = holdOwners(ctx, a, c, owners, func(people map[string]string, check func() error) error {
		return a.store.(*postgres.Store).Control().DoRaw(ctx, postgres.RunOptions{}, func(raw pgx.Tx, tx model.Tx) (err error) {
			var resolve func(context.Context, string) (string, error)
			if people != nil {
				resolve = func(_ context.Context, key string) (string, error) { return people[key], nil }
			} else if l := c.ownerLookup; l != nil {
				resolve = func(rctx context.Context, key string) (id string, err error) { // rctx carries the shipped-table mode of the rules
					actx, _ := AsHandler(l.h).ctx(rctx) // always the app's own: WithPlugin registers l.h in the option that gives the lookup, and check refuses a second handler of its Name
					err = inTx(actx, a.peers, raw, tx, nil, func(t Tx) (e error) { id, e = l.resolve(t, key); return e })
					return id, err
				}
			}
			if inserted, last, err = c.judge.Declare(ctx, tx, owners, a.peers, resolve); err != nil {
				return err
			}
			if closed, err = c.judge.Start(tx); err != nil {
				return err
			}
			if err := a.meetNeeds(ctx, c, nil, tx, closed); err != nil {
				return err
			}
			if check != nil {
				return check()
			}
			return nil
		})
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
		out, _, err := ops.Names(stored)
		return stored, out, err
	}
}

// readyMade are the ready-made rules of the resources rs.
func (c config) readyMade(rs []model.Resource) *template.Set {
	return template.New(rs, isCoreSchema, dec.ModuleTables(c.decisions.Seed), func(resource string) string {
		if hs := c.declarers[resource]; len(hs) > 0 {
			return hs[0].Name
		}
		return ""
	})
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
	o.Needs = c.needsAt // an unmet platform Need refuses activation, any other unmet Need warns
	o.SeedFlow = seedFlow(fl.Spec(rs, allowed, patchable).Check, fl.NewOps(rs))
	o.ReadyMade = c.readyMade(rs).Make
	o.Handlers = []string{} // the catalogue's names of $request.handler: every registered mark, z0_flow among them; never nil (nil checks none)
	for _, m := range c.marks {
		o.Handlers = append(o.Handlers, m.Name)
	}
	o.Declares = make(map[string]string, len(c.declarers))
	for res, hs := range c.declarers { // one plugin each (ownerFault)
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
	for i := range hooked {
		hooked[i].Only, hooked[i].Confirms = only[hooked[i].Name], confirms[hooked[i].Name]
	}
	ops := fl.NewOps(model.Link(hooked))
	walk := ops.Requirements
	needs := map[string][]model.Request{}
	for _, m := range c.marks {
		for _, n := range m.Needs {
			needs[n.Resource] = append(needs[n.Resource], model.Request{Handler: m.Name, Resource: n.Resource, Op: n.Op})
		}
	}
	for i, r := range hooked {
		if r.Name == model.ResDecisionVersion {
			hooked[i].Review = j.Replacement(walk, needs, c.anon)
		}
		if r.Name == model.ResFlowVersion {
			hooked[i].SourceWarnings = j.SourceWarnings(fl.HandlerName, ops.Sources)
			hooked[i].Reads = []model.ReadOp{j.Requirements(walk, func(def any, now time.Time) (time.Time, bool) {
				s, ok := fl.ScheduleOf(def)
				if !ok {
					return time.Time{}, false
				}
				return s.Next(now)
			})}
			hooked[i].Reads = append(hooked[i].Reads, ops.Preview(), ops.Skips())
			j.Deploy(hooked[i])
		}
	}
	for i := range hooked {
		if hs := c.declarers[hooked[i].Name]; len(hs) > 0 { // the plugins that declare it, their code opens its Secrets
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
