// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	dec "github.com/agentum-cloud/z0/internal/decision"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/versionlife"
	"github.com/jackc/pgx/v5"
)

// The decision tables are core resources of every app: a decision, the versions of its table and the approvals of a version. The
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
		String("active_version_id").MaxLen(36).Optional().Comment("The version in force; only an activation writes it."),
	}
}

// decisionVersion is one version of the table of a decision.
type decisionVersion struct{ Schema }

// Fields lists the version.
func (decisionVersion) Fields() []Field {
	return []Field{
		JSON("table").grammar(dec.TableGrammar).Comment("The table: hit, inputs, outputs, default, rows. Its JSON Schema is the entry z0_decision_table of components/schemas (OpenAPI; in /catalogue.json a row holds it under $defs); the words are in docs/policy.md."),
		String("reason").MaxLen(500).Optional().Comment("Why this change."),
		JSON("warnings").Optional().HookSet().Comment("What the save says of the table it kept, as {code, pointer, detail}; written by the save, never by a client."),
		Enum("status").Values(versionlife.StatusDraft, versionlife.StatusActive, versionlife.StatusRetired, versionlife.StatusDiscarded).Default(versionlife.StatusDraft).Strict().Filter(),
	}
}

// Edges: the decision the version is of.
func (decisionVersion) Edges() []Edge { return []Edge{To("decision", decision{}).Immutable()} }

// Actions are activate, discard and retire; retire is only a step of an activation.
func (decisionVersion) Actions() []Action {
	return []Action{
		Act("activate").Sets("status", versionlife.StatusActive).From(versionlife.StatusDraft, versionlife.StatusRetired),
		Act("discard").Sets("status", versionlife.StatusDiscarded).From(versionlife.StatusDraft),
		Act("retire").Sets("status", versionlife.StatusRetired).From(versionlife.StatusActive),
	}
}

// decisionApproval is one actor's approval of the content of a version: record_version is the version of the record the approver read.
// Deleting it withdraws it. Who may approve and withdraw are rows of its permission table.
type decisionApproval struct{ Schema }

// Immutable: an approval is never changed and a withdrawn one never comes back; a later version is approved by a new one.
func (decisionApproval) Immutable() bool { return true }

// Fields lists the approval.
func (decisionApproval) Fields() []Field {
	return []Field{
		Int("record_version").Immutable(),
		String("reason").MaxLen(500).Optional().Immutable(),
	}
}

// Edges: the version approved.
func (decisionApproval) Edges() []Edge {
	return []Edge{To("decision_version", decisionVersion{}).Immutable()}
}

// Indexes: one approval for each version, content and actor, so a count of approvals counts actors; a second is the 409 of the index.
func (decisionApproval) Indexes() []Index {
	return []Index{Unique("decision_version", "record_version", "created_by")}
}

// coreSchemas are the schema types core declares for every app, after the app's own.
var coreSchemas = []Interface{decision{}, decisionVersion{}, decisionApproval{}, flow{}, flowVersion{}, flowRun{}, flowStep{}, flowWait{}}

// WithDecisionTables wires what core does not yet do itself of the decision tables (Experimental): the owners the deploy declares when
// Z0_OWNER (a comma list, which wins) is not set, the actor ids that manage the decision tables (empty ids are dropped), and scopes no
// operation names, which a $request.scopes cell may then test (one word of at most 255 bytes). The start declares the set once: a set never
// declared puts core's tables in force for its owners (and those of [WithSeed] when the app never had a decision) and withdraws every
// pending approval; a set declared before changes nothing; no set declares nothing (the tables of [WithSeed] go in force on a store that
// never had a decision, and nobody manages the decision tables).
func WithDecisionTables(owners []string, scopes ...string) Option {
	return func(c *config) {
		for _, id := range owners {
			if strings.TrimSpace(id) != "" { // the actor id of nobody is empty: it owns nothing
				c.decisions.Owners = append(c.decisions.Owners, id)
			}
		}
		c.decisions.Tables = true
		for _, sc := range scopes {
			if sc == "" || len(sc) > 255 || strings.ContainsFunc(sc, unicode.IsSpace) {
				c.decisionsErr = fmt.Errorf("WithDecisionTables: %q is not a scope name (one word of at most 255 bytes)", sc)
			}
			c.decisions.Scopes = append(c.decisions.Scopes, sc)
		}
	}
}

// WithLoginMethods declares the methods of a login that a module writes into the amr of its tokens (Experimental): the values a
// `$request.amr` cell of a permission table may name. A table whose cell names another (`$request.amr has "mfa "`, a typo) is refused at
// save, as one that names a scope no operation names is, and a version in force that names one closes its resource at the next start.
// Given more than once (by several modules) the names are the union. While no module declares any, the cell is an open string: an app
// whose tokens come from an outside issuer alone (contrib/oidc) has methods of that issuer's own. A name is one word of at most 255 bytes.
func WithLoginMethods(names ...string) Option {
	return func(c *config) {
		for _, n := range names {
			if n == "" || len(n) > 255 || strings.ContainsFunc(n, unicode.IsSpace) {
				c.decisionsErr = errors.Join(c.decisionsErr, fmt.Errorf("WithLoginMethods: %q is not a method name (one word of at most 255 bytes)", n))
				continue
			}
			c.decisions.LoginMethods = append(c.decisions.LoginMethods, n)
		}
	}
}

// WithSeed gives first permission tables (Experimental), put in force beside core's by the seed of [WithDecisionTables], which it
// implies: data is a JSON array of {"name", "resource", "table"}, each table checked against the app's resources. A table that does
// not check stops the start. It may be given more than once, by the app and by each module that keeps a resource of its own (identity
// seeds its `session`): the entries are taken in the order given. A resource or a name given twice is refused (exit 2) with both
// entries named. A seed is a first table only: a table in force is changed later as a new version.
func WithSeed(data []byte) Option {
	return func(c *config) {
		if len(data) > 0 {
			c.decisions.Seed = append(c.decisions.Seed, data)
		}
		c.decisions.Tables = true
	}
}

// ownerLookup is what WithOwnerLookup gives: the module's handler, the key of an owner and its resolve.
type ownerLookup struct {
	h       Handler
	key     func(owner string) (string, error)
	resolve func(tx Tx, key string) (id string, err error)
}

// WithOwnerLookup gives the declaration of owners (Z0_OWNER, [WithDecisionTables], `<app> init --owner`) the users of a module
// (Experimental). key turns each owner as written into the key the set is stored and compared by (contrib/identity: an address in its
// normal form), before the set is written; an error refuses the start (exit 2). resolve turns a key into the actor id the decision tables
// name, after the set is written and only when it is new, in the declaration's transaction, writing as the handler h (contrib/identity:
// finds the user of the address, or makes it unverified with no password); an error, or no id, rolls the declaration back. Without it an
// owner is the actor id as given (the sub of an IdP's token). Given twice is refused (exit 2).
func WithOwnerLookup(h Handler, key func(owner string) (string, error), resolve func(tx Tx, key string) (id string, err error)) Option {
	return func(c *config) { c.ownerLookup, c.ownerLookups = &ownerLookup{h, key, resolve}, c.ownerLookups+1 }
}

// ownerSet is the owner set the deploy declares: Z0_OWNER (a comma list) when it is set, else the owners of WithDecisionTables, in its one
// stored form (ownerKeys).
func ownerSet(getenv func(string) string, c config) ([]string, error) {
	if env := getenv("Z0_OWNER"); strings.TrimSpace(env) != "" {
		return ownerKeys(c, strings.Split(env, ","))
	}
	return ownerKeys(c, c.decisions.Owners)
}

// ownerKeys is the stored form of a set (dec.OwnerSet) of the keys WithOwnerLookup makes of ids (the ids as given without one).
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
// loser of two starts of one set then finds the winner's row and writes nothing): the set owners, written once (dec.Judge.Declare, which
// resolves a new set through WithOwnerLookup's resolve, as its handler, in the same transaction), then the compile of every table in force,
// which names the resources none rules. A set declared before that is not the last one is a warning.
func declare(ctx context.Context, a *App, c config, owners []string, stderr io.Writer) (inserted bool, closed []string, err error) {
	ctx = model.WithRequestID(model.WithAt(a.carry(ctx)), model.NewID())
	var last bool
	err = a.store.(*postgres.Store).DoRaw(ctx, postgres.RunOptions{}, func(raw pgx.Tx, tx model.Tx) (err error) {
		var resolve func(context.Context, string) (string, error)
		if l := c.ownerLookup; l != nil {
			if _, ok := AsHandler(l.h).ctx(ctx); !ok {
				return wrongSetup(errors.New("WithOwnerLookup: the Handler is not one this app registered (z0.WithHandler)"))
			}
			resolve = func(rctx context.Context, key string) (id string, err error) { // rctx carries the shipped-table mode of the rules
				actx, _ := AsHandler(l.h).ctx(rctx)
				err = inTx(actx, a.peers, raw, tx, func(t Tx) (e error) { id, e = l.resolve(t, key); return e })
				return id, err
			}
		}
		if inserted, last, err = c.judge.Declare(ctx, tx, owners, a.peers, resolve); err != nil {
			return err
		}
		closed, err = c.judge.Start(tx)
		return err
	})
	if err == nil && len(owners) > 0 && !inserted && !last {
		_, _ = fmt.Fprintf(stderr, "z0: warning: the owners %s were declared before and are not the last set declared: nothing is changed (an old release?)\n", strings.Join(owners, ", "))
	}
	return inserted, closed, err
}

// judged is rs with core's judge: the hooks of the three decision resources and the evaluate row of decision, and the judge as the one rule of every resource: with no table in
// force a resource is closed.
func (c *config) judged(rs []model.Resource) []model.Resource {
	allowed := func(ctx context.Context, req model.Request) error {
		if a := model.ActorFrom(ctx); a.ID == "" && a.Handler != "" { // a handler's own write (AsHandler): no id, so no Principal; it asks as itself
			return allowedOwn(ctx, req)
		}
		return allowedAs(ctx, req, principal(model.ActorFrom(ctx))) // the actor of the context: its Via is part of who asks, a row on $actor.via reads it
	}
	o := c.decisions
	o.Needs = c.needsAt     // an activation that would fail a handler's Need is refused, as the start is
	o.Handlers = []string{} // the catalogue's names of $request.handler: every registered mark, z0_flow among them; never nil (nil checks none)
	for _, m := range c.marks {
		o.Handlers = append(o.Handlers, m.Name)
	}
	j := dec.New(rs, allowed, o)
	c.judge = j
	if dec.Assembled != nil {
		dec.Assembled(j)
	}
	if c.flow != nil {
		c.flow.ops = fl.NewOps(rs)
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
	}
	out := fl.Hooks(hooked, allowed, readAsRun, flowWaitTimeout.Get)
	for i := range out {
		out[i].Policy = j.Rules(out[i].Name)
	}
	return out
}
