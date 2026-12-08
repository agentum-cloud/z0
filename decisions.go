// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	dec "github.com/agentum-cloud/z0/internal/decision"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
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

// ScopeActions gives evaluate, which is no move, its own scope: "decisions:evaluate".
func (decision) ScopeActions() []string { return []string{"evaluate"} }

// decisionVersion is one version of the table of a decision.
type decisionVersion struct{ Schema }

// Fields lists the version.
func (decisionVersion) Fields() []Field {
	return []Field{
		JSON("table").Comment("The table: hit, inputs, outputs, default, rows."),
		String("reason").MaxLen(500).Optional().Comment("Why this change."),
		JSON("warnings").Optional().Comment("What the save says of the table it kept, as {code, pointer, detail}; written by the save, never by a client."),
		Enum("status").Values(dec.StatusDraft, dec.StatusActive, dec.StatusRetired, dec.StatusDiscarded).Default(dec.StatusDraft).Strict().Filter(),
	}
}

// Edges: the decision the version is of.
func (decisionVersion) Edges() []Edge { return []Edge{To("decision", decision{}).Immutable()} }

// Moves are activate, discard and retire; retire is only a step of an activation.
func (decisionVersion) Moves() []Move {
	return []Move{
		MoveTo("activate", "status", dec.StatusActive).From(dec.StatusDraft, dec.StatusRetired),
		MoveTo("discard", "status", dec.StatusDiscarded).From(dec.StatusDraft),
		MoveTo("retire", "status", dec.StatusRetired).From(dec.StatusActive),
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

// The partition marks of the core schemas are unexported methods (like partials), so no app can set or change one: the definition tables
// belong to no partition, and the tables of the runs are partitioned by the stamp the engine writes once into their column partition_id.
func (decision) partition() model.Partition { return model.Partition{Kind: model.PartitionGlobal} }
func (decisionVersion) partition() model.Partition {
	return model.Partition{Kind: model.PartitionGlobal}
}
func (decisionApproval) partition() model.Partition {
	return model.Partition{Kind: model.PartitionGlobal}
}
func (flow) partition() model.Partition        { return model.Partition{Kind: model.PartitionGlobal} }
func (flowVersion) partition() model.Partition { return model.Partition{Kind: model.PartitionGlobal} }
func (flowRun) partition() model.Partition     { return stampMark }
func (flowStep) partition() model.Partition    { return stampMark }
func (flowWait) partition() model.Partition    { return stampMark }

var stampMark = model.Partition{Kind: model.PartitionStamp, Field: "partition_id"}

// WithDecisionTables wires what core does not yet do itself of the decision tables (Experimental): at start,
// while the app has never had a decision, the first tables of the three decision resources for the actor ids owners (empty ids are
// dropped) and those of [WithSeed]; `policy force-activate -reason TEXT seed`, which puts the same tables back; and scopes no operation names, which a $request.scopes cell may then test (one word of at most 255 bytes).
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

// WithOwnerLookup gives `<app> init --owner ARG` (Experimental) the function that turns ARG into the id of the owner, the actor id the
// first decision tables name: a module that keeps the users gives it from its Options (contrib/identity: an email address makes a user
// whose address is verified, or finds the verified one; an unverified user is refused). created says the lookup made the user. It runs
// once, after init has seen that no table of the decision resources is in force, in a transaction of its own. Without it ARG is the id
// as given (the sub of an IdP's token). Given twice is refused (exit 2).
func WithOwnerLookup(f func(ctx context.Context, arg string) (id string, created bool, err error)) Option {
	return func(c *config) { c.ownerLookup, c.ownerLookups = f, c.ownerLookups+1 }
}

// judged is rs with core's judge: the hooks of the three decision resources and the evaluate row of decision, and the judge as the one rule of every resource: with no table in
// force a resource is closed.
func (c *config) judged(rs []model.Resource) []model.Resource {
	core := dec.Core{
		Credential: func(ctx context.Context) (dec.Credential, bool) {
			p, ok := PrincipalFrom(ctx)
			if !ok {
				return dec.Credential{}, false
			}
			return dec.CredentialOf(p.Scopes, p.Claims), true
		},
		Allowed: func(ctx context.Context, req model.Request) error {
			p, ok := PrincipalFrom(ctx)
			if !ok { // an app without WithAuth
				p = Principal{Actor: req.Actor, Kind: req.Kind, Via: req.Via} // the agent behind the write is part of who asks: a row on $actor.via reads it
			}
			req.Actor, req.Kind = "", ""
			return Allowed(ctx, req, p)
		},
	}
	opts := c.decisions
	if c.partitioning != nil { // the judge adds the partition row to the plan of every partitioned resource
		opts.Entitlement = &c.partitioning.ent.e
	}
	j := dec.New(rs, core, opts)
	c.judge = j
	if dec.Assembled != nil {
		dec.Assembled(j)
	}
	if c.flow != nil {
		c.flow.ops = fl.NewOps(rs)
	}
	out := fl.Hooks(j.Hooks(rs), core.Allowed, readAsRun, flowWaitTimeout.Get)
	root := "" // the root of the partitioning: the target of the root edge of the entitlement
	if ent := opts.Entitlement; ent != nil {
		for _, r := range out {
			if f, ok := r.Member(ent.Root); ok && r.Name == ent.Resource {
				root = f.Target
			}
		}
	}
	for i := range out {
		out[i].Policy = j.Rules(out[i].Name)
		if ent := opts.Entitlement; ent != nil {
			out[i].Partition.Judged = out[i].Partition.Kind == model.PartitionPath || out[i].Name == root // the judge adds its partition row to these
			if f, ok := out[i].Member(ent.Root); ok && out[i].Name == ent.Resource {
				out[i].Partition.RootEdge = f.Name // the one reference the engine checks for existence alone
				if u, ok := out[i].Member(ent.User); ok {
					out[i].Partition.UserEdge = u.Name // the user the list of partitions is read for: the declared one, never a guess
				}
			}
		}
	}
	return out
}
