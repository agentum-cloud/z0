// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package policy holds a policy as data: versioned JSON documents of decision tables and meta rows, stored as the ordinary records of
// four resources (PolicyVersion, PolicyHead, PolicyApproval, PolicyActivation). This part is the skeleton: the resources, the strict
// decoder of the document ([ParseDocument]) and its check against the running catalogue ([Document.Validate]). The module's SQL (the
// triggers that keep a checked document, the approvals and the trail unchanged) is [Migrations]. Experimental.
package policy

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrations is the SQL the four resources need beside the tables z0 makes: the number and the digest of a version, one head row, the
// sequence of the trail, and the triggers that refuse an edit of a checked document, of an approval and of the trail. Copy the files into
// the migration directory of the app after the migration that creates the four tables, as the identity module's.
func Migrations() fs.FS {
	sub, _ := fs.Sub(migrations, "migrations")
	return sub
}

// The statuses of a version: it is drafted, checked, then active; a later activation retires it; a draft may be discarded.
const (
	StatusDraft     = "draft"
	StatusChecked   = "checked"
	StatusActive    = "active"
	StatusRetired   = "retired"
	StatusDiscarded = "discarded"
)

// PolicyVersion is one version of the policy: its document, why it was written and where it stands. The digest of the document is made
// by the database; once a version is checked its document never changes. The moves are the edges of status the
// lifecycle takes; who may make them is the meta rows' to say, never this resource's.
type PolicyVersion struct{ z0.Schema }

// running is the catalogue of the app, as a document is checked against it when a version is saved. A Hook is built from the type, not
// from a value an app holds, so the module cannot hold the catalogue per app: it holds one per process, and [Schemas] refuses a second,
// different catalogue, so no app can be checked against another's. With none registered the Hook refuses to save. ponytail: one catalogue
// per process; a catalogue the core hands to a Hook or a Rule replaces it with the engine's wiring.
var (
	runningMu sync.Mutex
	running   Catalogue
	// runningSchemas are the schemas of the resources of the catalogue by name: a case that depends on a record is judged against its schema.
	runningSchemas map[string]z0.Interface
)

// Plural is policy_versions.
func (PolicyVersion) Plural() string { return "policy_versions" }

// Writers keeps everyone who wrote the version: the writers an approval is apart from.
func (PolicyVersion) Writers() bool { return true }

// Fields lists the version.
func (PolicyVersion) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("number").Generated().Unique().Comment("The number of the version, given by the database."),
		z0.String("title").MaxLen(120),
		z0.String("description").MaxLen(2000).Optional(),
		z0.JSON("tags").Optional().Comment("At most 16 strings."),
		z0.String("reason").MinLen(1).MaxLen(500).Comment("Why this change."),
		z0.JSON("document").Comment("The tables, the meta rows and the cases: at most 256 KB, schema 1."),
		z0.String("digest").MaxLen(64).Generated().Comment("The sha256 of the document, given by the database."),
		z0.String("catalogue_hash").MaxLen(64).Optional().Comment("The hash of the catalogue the check ran against, set by the check."),
		z0.JSON("report").Optional().Comment("What the check found, set by the check."),
		z0.JSON("acknowledge").Optional().Comment("The codes of the findings the activation acknowledges; only an activation writes it, and a check clears it."),
		z0.String("report_digest").MaxLen(64).Generated().Comment("The sha256 of the report and the catalogue hash: what an approval is bound to, made by the database."),
		z0.Enum("status").Values(StatusDraft, StatusChecked, StatusActive, StatusRetired, StatusDiscarded).Default(StatusDraft).Strict().Filter(),
	}
}

// Edges: the version this one was written from.
func (PolicyVersion) Edges() []z0.Edge {
	return []z0.Edge{z0.To("parent", PolicyVersion{}).Optional().Immutable()}
}

// Moves are the edges of status; the lifecycle gives them their Hook, and every one is refused to a direct request until then.
func (PolicyVersion) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("check", "status", StatusChecked).From(StatusDraft, StatusRetired),
		z0.MoveTo("activate", "status", StatusActive).From(StatusChecked, StatusRetired).Input("acknowledge").HighImpact(),
		z0.MoveTo("retire", "status", StatusRetired).From(StatusActive),
		z0.MoveTo("discard", "status", StatusDiscarded).From(StatusDraft, StatusChecked),
	}
}

// Hook reads the document of a version as it is saved: the strict decoder, and the catalogue when the resource has one; a refusal
// names every fault at its pointer. A version past draft keeps the document it was checked with.
func (PolicyVersion) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpDelete || req.Op == z0.OpRestore {
			return nil
		}
		if err := versionDocument(req, rec); err != nil {
			return err
		}
		return versionMove(ctx, req, rec) // the document is judged first: a move writes other records
	}
}

// frozen are the fields of a version that no write changes once it is past draft: a check makes the report, the catalogue hash and the
// digest of the report, a move makes the status, and nothing else is written. The database refuses it too (the triggers of the module's SQL).
var frozen = []string{"title", "description", "tags", "reason", "document", "parent_id"}

// changedContent names the first frozen field a write to a version past draft changes.
func changedContent(old, rec map[string]any) string {
	for _, k := range frozen {
		a, _ := json.Marshal(old[k])
		b, _ := json.Marshal(rec[k])
		if string(a) != string(b) {
			return k
		}
	}
	return ""
}

// versionDocument is the part of the Hook that reads the document and the tags. The tags are read for a version of every status; a version
// past draft is not written at all but by its checks and moves.
func versionDocument(req z0.Request, rec map[string]any) error {
	if err := versionTags(rec); err != nil {
		return err
	}
	raw, ok := rec["document"]
	if !ok || raw == nil {
		return errors.New("the document is required")
	}
	if req.Old != nil && req.Old["status"] != StatusDraft {
		if k := changedContent(req.Old, rec); k != "" {
			return fmt.Errorf("the %s of a version that is no longer a draft does not change: write a new version", k)
		}
		return nil // it was checked when it was a draft
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	doc, err := ParseDocument(b)
	if err == nil {
		runningMu.Lock()
		cat := running
		runningMu.Unlock()
		if cat == nil {
			return errors.New("no catalogue: the app did not build its schemas with policy.Schemas, so a document cannot be checked and is not saved")
		}
		err = doc.Validate(cat)
	}
	return err
}

func versionTags(rec map[string]any) error {
	tags, ok := rec["tags"].([]any)
	if !ok {
		if rec["tags"] != nil {
			return errors.New("tags: a list of strings")
		}
		return nil
	}
	if len(tags) > 16 {
		return errors.New("tags: at most 16")
	}
	for _, t := range tags {
		if s, ok := t.(string); !ok || s == "" || len(s) > 64 {
			return errors.New("tags: each is 1 to 64 characters")
		}
	}
	return nil
}

// PolicyHead is the one row that says which version is in force and which was before it. A request reads it in its own transaction.
type PolicyHead struct{ z0.Schema }

// Plural is policy_head: one row, so no plural.
func (PolicyHead) Plural() string { return "policy_head" }

// Fields: the head of the trail chain as of the last write of the head, kept by the database; the rest of the row is two edges.
func (PolicyHead) Fields() []z0.Field {
	return []z0.Field{z0.String("trail_hash").MaxLen(64).Optional().Generated().Comment("The hash of the last trail row, kept by the database at every write of the head.")}
}

// Edges: the active version and the one before it.
func (PolicyHead) Edges() []z0.Edge {
	return []z0.Edge{z0.To("active", PolicyVersion{}).Optional(), z0.To("previous", PolicyVersion{}).Optional().Ref("previous_of_head")}
}

// PolicyApproval is one person's approval of a version, bound to the digest of the report they read.
type PolicyApproval struct{ z0.Schema }

// Plural is policy_approvals.
func (PolicyApproval) Plural() string { return "policy_approvals" }

// Fields lists the approval. Who approved is its created_by, which z0 sets from the token and no body can set; the digest it is bound to
// is copied from the version by the database. A trigger refuses any change of the row.
func (PolicyApproval) Fields() []z0.Field {
	return []z0.Field{
		z0.String("report_digest").MaxLen(64).Generated().Comment("What the approval is bound to, copied from the version by the database."),
		z0.String("reason").MinLen(1).MaxLen(500).Immutable(),
		z0.String("request_id").MaxLen(128).Optional().Immutable().Comment("The id of the request that made the row, set by the server."),
		z0.String("actor_kind").MaxLen(16).Optional().Immutable().Comment("The kind of the token that approved, set by the server."),
		z0.String("via").MaxLen(255).Optional().Immutable().Comment("The agent that approved for the actor, set by the server."),
	}
}

// Edges: the version approved.
func (PolicyApproval) Edges() []z0.Edge {
	return []z0.Edge{z0.To("policy_version", PolicyVersion{}).Immutable()}
}

// PolicyActivation is one row of the trail: append-only, chained by hash.
type PolicyActivation struct{ z0.Schema }

// Plural is policy_activations.
func (PolicyActivation) Plural() string { return "policy_activations" }

// Fields lists the trail row. Who acted is its created_by (empty: the operator); seq, the digest and the hash chain (prev_hash, hash) are
// made by the database in the transaction of the row, so no body can name them. A trigger refuses any change and any delete.
func (PolicyActivation) Fields() []z0.Field {
	return []z0.Field{
		z0.Int("seq").Generated().Unique(),
		z0.Enum("kind").Values("activate", "rollback", "seed", "break_glass").Immutable(),
		z0.String("report_digest").MaxLen(64).Generated().Comment("The report digest of the version put in force, copied by the database."),
		z0.String("reason").MinLen(1).MaxLen(500).Immutable(),
		z0.String("request_id").MaxLen(128).Optional().Immutable().Comment("The id of the request that made the row, set by the server."),
		z0.String("actor_kind").MaxLen(16).Optional().Immutable().Comment("The kind of the token that acted, set by the server (system for the seed)."),
		z0.String("via").MaxLen(255).Optional().Immutable().Comment("The agent that acted for the actor, set by the server."),
		z0.String("acknowledged").MaxLen(255).Optional().Immutable().Comment("The codes of the findings the activation acknowledged, sorted and joined with commas, set by the server."),
		z0.String("prev_hash").MaxLen(64).Generated().Comment("The hash of the row before, made by the database."),
		z0.String("hash").MaxLen(64).Generated().Comment("The hash of the row and of prev_hash, made by the database."),
	}
}

// Edges: the version put in force and the one it replaced.
func (PolicyActivation) Edges() []z0.Edge {
	return []z0.Edge{z0.To("policy_version", PolicyVersion{}).Immutable(), z0.To("from_version", PolicyVersion{}).Optional().Immutable().Ref("from_activations")}
}

// Schemas is the list of the app with the four resources added, and makes the catalogue of that list the one a document is checked
// against: `schemas, err := policy.Schemas(schema.All)`, then `z0.Run(schemas)`.
func Schemas(app []z0.Interface, opts ...CatalogueOption) ([]z0.Interface, error) {
	all := append(slicesClone(app), PolicyVersion{}, PolicyHead{}, PolicyApproval{}, PolicyActivation{})
	cat, err := NewCatalogue(all, opts...)
	if err != nil {
		return nil, err
	}
	if err := refuseFirstParty(cat); err != nil {
		return nil, err
	}
	runningMu.Lock()
	defer runningMu.Unlock()
	if running != nil && !reflect.DeepEqual(running, cat) {
		return nil, errors.New("policy: this process already runs another catalogue: a document is checked against one, so every app of a process shares the schemas of the first")
	}
	running = cat
	runningSchemas = map[string]z0.Interface{}
	for _, sc := range all {
		_, name := typeAndName(sc)
		runningSchemas[name] = sc
	}
	return all, nil
}

func slicesClone(s []z0.Interface) []z0.Interface { return append([]z0.Interface(nil), s...) }

// Policy is the engine's: see rule.
func (PolicyVersion) Policy() z0.Rule { return rule }

// Policy is the engine's: see rule.
func (PolicyHead) Policy() z0.Rule { return rule }

// Policy is the engine's: see rule.
func (PolicyApproval) Policy() z0.Rule { return rule }

// Policy is the engine's: see rule.
func (PolicyActivation) Policy() z0.Rule { return rule }

// Hook stamps who approved and the request: the kind of the token, the agent behind it and the id of the request, never what a body says.
func (PolicyApproval) Hook() z0.Hook { return stampWho }

// Hook stamps who acted and the request, and refuses a kind of row the API does not write: the seed and the operator's rows are made by
// the server, not through a request.
func (PolicyActivation) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpCreate && rec["kind"] != "activate" && rec["kind"] != "rollback" {
			return errors.New("a trail row of this kind is not written through the API")
		}
		return stampWho(ctx, req, rec)
	}
}

func stampWho(_ context.Context, req z0.Request, rec map[string]any) error {
	if req.Op != z0.OpCreate {
		return nil
	}
	rec["actor_kind"] = string(req.Kind)
	rec["via"] = orNil(req.Via)
	rec["request_id"] = orNil(req.ID)
	return nil
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// firstParty are the resources of the other modules whose Go rule holds mechanism a table cannot say yet (the reveal of a Redacted setting,
// a user's own record, the keys of a person): the name, the fields that tell it is that module's resource and not an app's own of the
// same name, and where it comes from.
var firstParty = []struct {
	name, module string
	fields       []string
}{
	{"setting", "contrib/settings", []string{"key", "value", "proposal", "proposers", "redacted"}},
	{"user", "contrib/identity", []string{"email", "email_verified_at", "disabled_at"}},
	{"api_key", "contrib/identity", []string{"prefix", "minted_by_family", "scopes"}},
}

// testAllowFirstParty names first-party resources the refusal lets through: set only by tests of a module's moves, never by an app (nil).
var testAllowFirstParty map[string]bool

// holds is whether cat has the resource of that name of the first-party module (its fields tell it from an app's own of the same name).
func holds(cat Catalogue, name string) bool {
	r, ok := cat[name]
	if !ok {
		return false
	}
	for _, f := range firstParty {
		if f.name == name {
			return !slices.ContainsFunc(f.fields, func(n string) bool { _, has := r.Fields[n]; return !has })
		}
	}
	return false
}

// refuseFirstParty refuses an app that holds a resource of contrib/settings or contrib/identity: once a version is in force the engine rules
// EVERY resource, so their Go rules would no longer be asked, and a table cannot yet say what they say (the reveal filter of a Redacted value,
// a user's own record). ponytail: until the policy of those modules moves to data.
func refuseFirstParty(cat Catalogue) error {
	var found []string
	for _, f := range firstParty {
		if !testAllowFirstParty[f.name] && f.name != "setting" && holds(cat, f.name) { // the settings: lifted once a version carries the reveal row (the start asks)
			found = append(found, f.name+" ("+f.module+")")
		}
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("policy: the app holds %s: once a version is in force the engine rules every resource and their Go rules are not asked, and a table cannot yet say what those rules say (the reveal of a Redacted value, a user's own record): the engine cannot be wired in the same app until the policy of those modules moves to data", strings.Join(found, ", "))
}
