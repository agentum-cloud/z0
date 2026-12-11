// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package audit keeps the trail of every committed write of the app's resources, in the transaction of the write (docs/audit.md): one
// resource, Audit, the table its rows are in, and SQL, which prints the one function and the one trigger per resource that write them.
// Core announces each write to the trigger (the setting z0.write) and sets who and which request (z0.actor, z0.kind, z0.via, z0.handler,
// z0.request_id); the module holds no Hook and no code that runs at a write.
package audit

import "github.com/agentum-cloud/z0"

// Audit is one write of one record: the resource, the record, the op (create, update, patch, delete, restore), the action when the write
// was one, the handler that wrote it and the request it was part of, and what changed. Who, which kind, through which agent and when are
// the system columns created_by, created_kind, created_via and created_at, set by the trigger. The row is never changed; a Secret or
// Digest field, a field the policy hid on the record and any field of a write the trigger was not told of are {"changed":true}, never a
// value. Which request may read it is a row of the policy: with none the resource is closed.
type Audit struct{ z0.Schema }

// Fields lists the members of a row.
func (Audit) Fields() []z0.Field {
	return []z0.Field{
		z0.String("resource").MaxLen(63).Filter().Comment("The resource written."),
		z0.String("record_id").MaxLen(36).Filter().Comment("The id of the record written."),
		z0.String("op").MaxLen(16).Filter().Comment("create, update, patch, delete or restore."),
		z0.String("action").MaxLen(63).Optional().Filter().Comment("The action the write was, when it was one."),
		z0.String("handler").MaxLen(63).Optional().Filter().Comment("The handler that wrote it, when one did."),
		z0.String("request_id").MaxLen(255).Optional().Filter().Comment("The request the write was part of."),
		z0.JSON("changes").Comment("A create: each field with its value. An update: each field changed, as [old, new]. {\"changed\":true} for a field that holds no value here."),
	}
}

// Immutable: a trail is never changed.
func (Audit) Immutable() bool { return true }

// Module is the audit plugin of one app: [New] makes it, Plugin registers it and Handle is the handle of its handler. Each app has its own,
// so two apps in one process (or parallel tests) never share a handle.
type Module struct {
	h z0.Handler
	o z0.Option
}

// New makes the module: the resource [Audit] and the handler named audit, whose Only claims the create and the delete of an audit row, so no
// request creates a row (a forged trail) or deletes one (an erased trail), whatever the rows of the policy say.
func New() *Module {
	h, o := z0.WithPlugin(z0.Plugin{Name: "audit", Schemas: []z0.Interface{Audit{}}, Handler: z0.Handler{Only: []z0.Need{{Resource: "audit", Op: z0.OpCreate}, {Resource: "audit", Op: z0.OpDelete}}}})
	return &Module{h: h, o: o}
}

// Plugin is what an app gives z0.Run: z0.Run(schema.All, audit.New().Plugin()). Give it to one app only (a plugin registers once).
func (m *Module) Plugin() z0.Option { return m.o }

// Handle is the handle of the handler named audit: z0.Do(app.Context(ctx), z0.AsHandler(m.Handle()), fn) acts as it (a retention job that
// deletes old rows), in the app that has m.Plugin() only.
func (m *Module) Handle() z0.Handler { return m.h }
