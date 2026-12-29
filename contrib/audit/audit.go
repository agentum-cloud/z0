// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package audit keeps the trail of every committed write of the app's resources, in the transaction of the write (docs/audit.md): one
// resource, Audit, the table its rows are in, and SQL, which prints the one function and the one trigger per resource that write them.
// Core announces each write to the trigger (the setting z0.write) and sets who and which request (z0.actor, z0.kind, z0.via, z0.handler,
// z0.request_id); the module holds no Hook and no code that runs at a write.
package audit

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// Audit is one write of one record: the resource, the record, the version it has after the write (record_version), the op (create,
// update, patch, delete, restore, erase), the action when the write was one, the handler that wrote it and the request it was part of, and what changed. Who, which kind, through which agent and when are
// the system columns created_by, created_kind, created_via and created_at, set by the trigger. The row is never changed. A Secret or
// Digest field the write changed (core's announcement says which), a field that the policy hides from some reader of the resource and any field of a write
// the trigger was not told of are {"changed":true}, never a value; a Secret or Digest field the write left as it was is not in it. Where the rules keep the
// record from its writer alone, the marker stands for the side they neither saw nor sent: [{"changed":true}, "approved"]. Which request
// may read it is a row of the policy: the first table of the module lets the owners, and nobody else.
type Audit struct{ z0.Schema }

// Fields lists the members of a row.
func (Audit) Fields() []z0.Field {
	return []z0.Field{
		z0.String("resource").MaxLen(63).Filter().Comment("The resource written."),
		z0.String("record_id").MaxLen(36).Filter().NotEdge().Comment("The id of the record written, of the resource named in resource. Not an edge: the trail outlives the record and an erase."),
		z0.Int("record_version").Filter().Comment("The version the record has after the write: the rows of one record carry 1, 2, 3 and so on, one for each version."),
		z0.String("op").MaxLen(16).Filter().Comment("create, update, patch, delete, restore or erase."),
		z0.String("action").MaxLen(63).Optional().Filter().Comment("The action the write was, when it was one."),
		z0.String("handler").MaxLen(63).Optional().Filter().Comment("The handler that wrote it, when one did."),
		z0.String("request_id").MaxLen(255).Optional().Filter().NotEdge().Comment("The request the write was part of. Not an edge: the id of an HTTP request (X-Request-Id), which no table holds."),
		z0.JSON("changes").Comment("A create: each field with its value. An update: each field changed, as [old, new]. {\"changed\":true} in the place of a field, or of one side of it, that holds no value here."),
	}
}

// Immutable: a trail is never changed.
func (Audit) Immutable() bool { return true }

// firstTable is the first permission table of the resource. Its one row lets the owners read the trail, who may give themselves that row in any case; who else may
// is for the owners to say in the application (docs/audit.md, "Who may read it"). An application that had the module before the row
// keeps the table it has in force, and finds this one as a draft (docs/plugins.md, "The first tables of a plugin"). The key is none that docs/audit.md gave as an
// example before, for a key is given once.
const firstTable = `[{"name":"audit","resource":"audit","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` +
	`{"key":"audit-owners-read","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$actor.owner","eq":true}]},"then":{"effect":"allow"}}]}}]`

// Plugin is what an app gives z0.Run (one app only: a plugin registers once): the resource [Audit] and the handler named audit, whose Only claims
// the create and the delete of an audit row (a claim on delete covers the erase), so no request creates a row (a forged trail), deletes one or
// erases one (an erased trail), whatever the rows of the policy say. It keeps no handle: no code of the app touches the trail. Core's pass z0_retention deletes the rows older than
// keep_for@audit and erases the deleted ones older than erase_after@audit (both 0, never, by default), as the handler audit: the rows of the policy
// that admit $request.handler = audit decide whether it may. The rows of a record are masked to names by its own erase, by the trigger (SQL).
//
// Each start compares the database with what SQL prints for the resources the application serves, and warns of each whose trigger is missing, is off or was made
// for other fields, and of a missing or older z0_audit(): without them the application serves, and the trail stays empty. [Of] says that the trail is of some
// resources alone. See [Required] for the faults that can refuse the start.
func Plugin(opts ...Option) z0.Option {
	var t trail
	for _, o := range opts {
		o(&t)
	}
	_, o := z0.WithPlugin(z0.Plugin{Name: "audit", Schemas: []z0.Interface{Audit{}}, Rules: platform.Of([]byte(firstTable)), Handler: z0.Handler{Only: []z0.Need{
		{Resource: "audit", Op: z0.OpCreate}, {Resource: "audit", Op: z0.OpDelete}}}})
	return platform.Trail.(func(z0.Option, func(z0.Host, []z0.Interface) ([]string, error)) z0.Option)(o, t.check)
}
