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
		z0.String("catalogue_hash").MaxLen(64).Generated().Comment("The hash of the catalogue the check ran against."),
		z0.JSON("report").Generated().Comment("What the check found."),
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
		z0.MoveTo("check", "status", StatusChecked).From(StatusDraft),
		z0.MoveTo("activate", "status", StatusActive).From(StatusChecked, StatusRetired).HighImpact(),
		z0.MoveTo("retire", "status", StatusRetired).From(StatusActive),
		z0.MoveTo("discard", "status", StatusDiscarded).From(StatusDraft, StatusChecked),
	}
}

// Hook reads the document of a version as it is saved: the strict decoder, and the catalogue when the resource has one; a refusal
// names every fault at its pointer. A version past draft keeps the document it was checked with.
func (PolicyVersion) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		if req.Op == z0.OpDelete || req.Op == z0.OpRestore {
			return nil
		}
		raw, ok := rec["document"]
		if !ok || raw == nil {
			return errors.New("the document is required")
		}
		if req.Old != nil && req.Old["status"] != StatusDraft && !reflect.DeepEqual(req.Old["document"], raw) {
			return errors.New("the document of a version that is no longer a draft does not change: write a new version")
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
		if err != nil {
			return err
		}
		if tags, ok := rec["tags"].([]any); ok {
			if len(tags) > 16 {
				return errors.New("tags: at most 16")
			}
			for _, t := range tags {
				if s, ok := t.(string); !ok || s == "" || len(s) > 64 {
					return fmt.Errorf("tags: each is 1 to 64 characters")
				}
			}
		} else if rec["tags"] != nil {
			return errors.New("tags: a list of strings")
		}
		return nil
	}
}

// PolicyHead is the one row that says which version is in force and which was before it. A request reads it in its own transaction.
type PolicyHead struct{ z0.Schema }

// Plural is policy_head: one row, so no plural.
func (PolicyHead) Plural() string { return "policy_head" }

// Fields: none; the row is two edges.
func (PolicyHead) Fields() []z0.Field { return nil }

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
		z0.String("request_id").MaxLen(128).Optional().Immutable(),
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
		z0.String("request_id").MaxLen(128).Optional().Immutable(),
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
func Schemas(app []z0.Interface) ([]z0.Interface, error) {
	all := append(slicesClone(app), PolicyVersion{}, PolicyHead{}, PolicyApproval{}, PolicyActivation{})
	cat, err := NewCatalogue(all)
	if err != nil {
		return nil, err
	}
	runningMu.Lock()
	defer runningMu.Unlock()
	if running != nil && !reflect.DeepEqual(running, cat) {
		return nil, errors.New("policy: this process already runs another catalogue: a document is checked against one, so every app of a process shares the schemas of the first")
	}
	running = cat
	return all, nil
}

func slicesClone(s []z0.Interface) []z0.Interface { return append([]z0.Interface(nil), s...) }

// closed is the Rule of every resource of the module until an active meta document says otherwise: it refuses every request of every
// principal, reads included. Who may draft, read, approve or activate is data (the meta rows of the version in force, read from the head in
// the request's transaction), never a rule written here: that reading comes with the lifecycle and the engine's wiring, and until it is
// there the policy tables answer no direct request at all. The module's own writes go through no API.
func closed() z0.Rule {
	return func(context.Context, z0.Reader, z0.Request) (z0.Decision, error) { return z0.Deny(), nil }
}

// Policy is closed: see closed.
func (PolicyVersion) Policy() z0.Rule { return closed() }

// Policy is closed: see closed.
func (PolicyHead) Policy() z0.Rule { return closed() }

// Policy is closed: see closed.
func (PolicyApproval) Policy() z0.Rule { return closed() }

// Policy is closed: see closed.
func (PolicyActivation) Policy() z0.Rule { return closed() }
