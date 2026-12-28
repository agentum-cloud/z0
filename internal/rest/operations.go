// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"net/http"

	"github.com/agentum-cloud/z0/internal/approval"
	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// The operations of a resource are the rows of the catalogue (model.Catalogue), written once; what the REST layer adds to a row is
// what runs it. The routes of the Handler, the OpenAPI description and the controls of a hypermedia answer read the rows, so they
// cannot disagree. The MCP server never reads them: it reads the hypermedia documents.

// operation is a row of the catalogue with what runs it.
type operation struct {
	model.Operation
	// serve is what a read does (a row with no run); run is what a write does, in a transaction: the routes and /batch both call
	// it. found is false when there is no record it can be done to. A row with neither is refused when the Handler is made.
	serve func(h resourceHandler, w http.ResponseWriter, req *http.Request)
	run   approval.Run
	// override is the handler of a module that serves the row in place of run (WithOverride), nil for none: the route and an MCP run (through
	// the route) reach it through the same checks (overridden); /batch refuses it, unless it is outside.
	override http.Handler
	// outside says the override writes outside the SERIALIZABLE transaction of a write (core's outbox actions, at READ COMMITTED, WithOutside):
	// /batch runs such items with Outside, all of them together, never beside a SERIALIZABLE item.
	outside bool
}

const (
	textForbidden         = "a policy refused the request"
	textInsufficientScope = "the token lacks a scope this request needs: ask the authorization server for the scope member and try again"
	// textAsking follows textInsufficientScope where a token lacks one of askingScopes: whoever holds the token has to know that asking for an approval takes them all
	textAsking = ". An approval_request asks for a write that waits for the yes of a person: a token that asks for one needs approval_requests:list, approval_requests:create and approval_requests:read"
	// textNoTable names a resource that no table in force rules: who is told it, and of which resource, is resourceHandler.forbidden's
	textNoTable = "no rule is in force for %s, so every request to it is refused until an owner chooses in the application who may use it: nothing in the code has to change"
	textAsker   = "the application's own code or a step of a flow asked for a write here: " + model.OnlyRequests
	textNoOwner = ". No owner is declared yet, so first whoever runs the application declares one: Z0_OWNER, or <app> init --owner OWNER"
)

// askingScopes are what a token needs to ask for an approval: to find the requests, to make one and to see whether it was approved.
var askingScopes = []string{"approval_requests:list", "approval_requests:create", "approval_requests:read"}

// moreRows is set by a test to add rows to every table: the proof that a new operation is one more row.
var moreRows seam[func(model.Resource) []operation]

// operations lists the operations of r, in a fixed order: the catalogue, each row with what runs it. An Unstored resource has none:
// no route, no batch operation, no OpenAPI path.
func operations(r model.Resource) []operation {
	if !r.Routed() {
		return nil
	}
	var rows []operation
	for _, o := range model.Catalogue(r) {
		op := attach(o)
		if op.run != nil {
			op.run = approval.Cited(o, op.run) // every write, REST, /batch and (through REST) MCP: a citation is checked and used in the write's own transaction
		}
		rows = append(rows, op)
	}
	if more := moreRows.Get(); more != nil {
		rows = append(rows, more(r)...)
	}
	return rows
}

// attach gives a catalogue row what runs it.
func attach(o model.Operation) operation {
	op := operation{Operation: o}
	if q := o.Read; q != nil { // /batch runs it in its transaction, the route in one snapshot
		op.run = func(ctx context.Context, tx model.Tx, r model.Resource, id string, body model.Record, _ engine.Names, _ model.Stamp, _ int64) (model.Record, bool, error) {
			return engine.OpRead(ctx, tx, r, *q, id, body)
		}
		op.serve = func(h resourceHandler, w http.ResponseWriter, req *http.Request) { h.read(w, req, op) }
		return op
	}
	if m := o.Action; m != nil {
		op.run = func(ctx context.Context, tx model.Tx, r model.Resource, id string, body model.Record, _ engine.Names, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
			if engine.IsCoreMove(r, m.Name) {
				return engine.OpCoreMove(ctx, tx, r, m.Name, id, body, by, ifMatch) // the action that makes the value (a declared activate is made with it)
			}
			return engine.OpAction(ctx, tx, r, *m, id, body, by, ifMatch)
		}
		return op
	}
	if o.Body == model.BodyFile {
		field := o.Field
		op.serve = func(h resourceHandler, w http.ResponseWriter, req *http.Request) { h.upload(w, req, field) }
		return op
	}
	if o.Result == model.ResultFile {
		field, inline := o.Field, o.Inline
		op.serve = func(h resourceHandler, w http.ResponseWriter, req *http.Request) { h.serveFile(w, req, field, inline) }
		return op
	}
	switch o.Op {
	case model.OpList:
		op.serve = resourceHandler.list
	case model.OpGet:
		op.serve = resourceHandler.get
	case model.OpCreate:
		op.run = func(ctx context.Context, tx model.Tx, r model.Resource, _ string, body model.Record, _ engine.Names, by model.Stamp, _ int64) (model.Record, bool, error) {
			rec, err := engine.OpCreate(ctx, tx, r, body, by)
			return rec, true, err
		}
	case model.OpUpdate:
		op.run = engine.OpUpdate // named: the members the client sent, before PrepareReplace put the Defaults into body
	case model.OpPatch:
		op.run = func(ctx context.Context, tx model.Tx, r model.Resource, id string, body model.Record, _ engine.Names, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
			return engine.OpPatch(ctx, tx, r, id, body, by, ifMatch)
		}
	case model.OpDelete:
		op.run = func(ctx context.Context, tx model.Tx, r model.Resource, id string, _ model.Record, _ engine.Names, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
			return engine.OpDelete(ctx, tx, r, id, by, ifMatch)
		}
	case model.OpRestore:
		op.run = func(ctx context.Context, tx model.Tx, r model.Resource, id string, _ model.Record, _ engine.Names, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
			return engine.OpRestore(ctx, tx, r, id, by, ifMatch)
		}
	case model.OpErase:
		op.run = func(ctx context.Context, tx model.Tx, r model.Resource, id string, _ model.Record, _ engine.Names, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
			return engine.OpErase(ctx, tx, r, id, by, ifMatch)
		}
	}
	return op
}

// batchOperation is the row of POST /batch.
func batchOperation(rs []model.Resource) operation {
	return operation{Operation: model.BatchOperation(rs)}
}
