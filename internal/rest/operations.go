// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// The operations of a resource, written once. The routes of the Handler, the OpenAPI description and the controls of a
// hypermedia answer are read from this table, so they cannot disagree on which operations there are, which method and path
// each has, what state of a record it needs, which headers it takes and what it can answer. The MCP server never reads it:
// it reads the hypermedia documents.

// target says what an operation is done to.
type target int

const (
	onCollection target = iota // the collection of a resource: /orders
	onRecord                   // one record of it: /orders/{id}
)

// recState is the state of a record an operation needs.
type recState int

const (
	stateAny     recState = iota // no record is needed, or any one will do
	stateLive                    // a record that is not deleted
	stateDeleted                 // a record that is deleted (a live one is answered as it is)
)

// bodyKind is what an operation reads from the request body.
type bodyKind int

const (
	bodyNone   bodyKind = iota
	bodyRecord          // the fields of a record
	bodyPatch           // a JSON Merge Patch of them
	bodyBatch           // a list of operations
)

// resultKind is what an operation answers with.
type resultKind int

const (
	resultNone   resultKind = iota // an answer with no body
	resultRecord                   // one record
	resultPage                     // a page of a list
	resultBatch                    // the results of a batch
)

// cond says when an Outcome applies to a resource.
type cond int

const (
	always       cond = iota
	ifUnique          // the resource has a Unique field
	ifNotUnique       // it has none
	ifReferenced      // another resource has an edge to it
	ifEdge            // the resource has an edge: its get takes expand
)

// outcome is a status an operation can answer with besides its success, and what
// it means. A 415 (the body is not JSON), a 412 (the version is stale) and a 422
// (the Idempotency-Key was used with another request) follow from the Body, the
// Version and the Idempotent of the operation and are not listed.
type outcome struct {
	Status int
	Text   string
	When   cond
}

// operation is one thing that can be done to a resource.
type operation struct {
	Name       string // "update"; with the resource, the key "order.update"
	ID         string // the operationId of OpenAPI
	Method     string
	Path       string // after "/{plural}": "", "/{id}", "/{id}/restore"
	Summary    string
	On         target
	Needs      recState
	Writes     bool
	Body       bodyKind
	Result     resultKind
	Success    int
	SuccessMsg string
	Version    bool // takes If-Match
	Idempotent bool // takes Idempotency-Key
	Returns    bool // with z0 Hypermedia it answers 200 with the record, where plain JSON answers 204
	Outcomes   []outcome
}

// Key is the name of the operation among all resources: "order.update".
func (op operation) Key(r model.Resource) string { return r.Name + "." + op.Name }

const (
	textNotFound          = "not found"
	textForbidden         = "a policy refused the request"
	textInsufficientScope = "the token lacks a scope this request needs: ask the authorization server for the scope member and try again"
	textInvalid           = "invalid"
	textClash             = "a Unique field already has this value"
	textTaken             = "the id the client chose, or a Unique field's value, is already taken (a deleted record keeps its id)"
	textBusy              = "the record kept changing; try again"
	textReferenced        = "a live record still names it"
	textBadHeader         = "the If-Match header cannot be used"
)

// operations lists the operations of r, in a fixed order.
func operations(r model.Resource) []operation {
	words := func(id string) string { // "list_orders" reads "List orders"
		w := strings.ReplaceAll(id, "_", " ")
		return strings.ToUpper(w[:1]) + w[1:]
	}
	op := func(name, id, method, path string, o operation) operation {
		o.Name, o.ID, o.Method, o.Path = name, id, method, path
		if o.Summary == "" {
			o.Summary = words(id)
		}
		if o.Path == "" {
			o.On = onCollection
		} else {
			o.On = onRecord
		}
		return o
	}
	notFound := outcome{404, textNotFound, always}
	return []operation{
		op("list", "list_"+r.Plural, http.MethodGet, "", operation{
			Result: resultPage, Success: 200, SuccessMsg: "a page of " + r.Plural,
			Outcomes: []outcome{{400, "invalid parameter", always}},
		}),
		op("create", "create_"+r.Name, http.MethodPost, "", operation{
			Writes: true, Body: bodyRecord, Result: resultRecord, Success: 201, SuccessMsg: "created", Idempotent: true,
			Outcomes: []outcome{{400, textInvalid, always}, {409, textTaken, always}},
		}),
		op("get", "get_"+r.Name, http.MethodGet, "/{id}", operation{
			Needs: stateLive, Result: resultRecord, Success: 200, SuccessMsg: r.Name,
			Outcomes: []outcome{{400, "invalid parameter", ifEdge}, notFound},
		}),
		op("update", "update_"+r.Name, http.MethodPut, "/{id}", operation{
			Needs: stateLive, Writes: true, Body: bodyRecord, Result: resultRecord, Success: 200, SuccessMsg: "updated", Version: true,
			Outcomes: []outcome{{400, textInvalid, always}, notFound, {409, textClash, ifUnique}},
		}),
		op("patch", "patch_"+r.Name, http.MethodPatch, "/{id}", operation{
			Summary: "JSON Merge Patch: a field is set, null removes it, absent is kept",
			Needs:   stateLive, Writes: true, Body: bodyPatch, Result: resultRecord, Success: 200, SuccessMsg: "patched", Version: true, Idempotent: true,
			Outcomes: []outcome{{400, textInvalid, always}, notFound, {409, textClash, ifUnique}, {409, textBusy, ifNotUnique}},
		}),
		op("delete", "delete_"+r.Name, http.MethodDelete, "/{id}", operation{
			Summary: "hide the record; restore brings it back",
			Needs:   stateLive, Writes: true, Result: resultNone, Success: 204, SuccessMsg: "deleted", Version: true, Returns: true,
			Outcomes: []outcome{{400, textBadHeader, always}, notFound, {409, textReferenced, ifReferenced}},
		}),
		op("restore", "restore_"+r.Name, http.MethodPost, "/{id}/restore", operation{
			Summary: "bring a deleted record back",
			Needs:   stateDeleted, Writes: true, Result: resultRecord, Success: 200, SuccessMsg: "restored", Version: true, Idempotent: true,
			Outcomes: []outcome{{400, textBadHeader, always}, notFound, {409, textClash, ifUnique}},
		}),
	}
}

// batchOperation is the one write that belongs to no resource: POST /batch, with every resource's operations in its body.
func batchOperation() operation {
	return operation{
		Name: "batch", ID: "batch", Method: http.MethodPost, Path: "/batch", On: onCollection,
		Summary: fmt.Sprintf("Make up to %d changes to any resources, all or none", maxBatch),
		Writes:  true, Body: bodyBatch, Result: resultBatch, Success: 200, SuccessMsg: "every operation was done", Idempotent: true,
		Outcomes: []outcome{
			{400, "the request or an operation is not valid; errors lists the operations at fault, and nothing was done", always},
			{404, "an operation names a record that is not there; nothing was done", always},
			{409, "an operation clashes with a Unique field or a taken id, or the records kept changing; nothing was done", always},
			{412, "an operation's if_match is not the version of its record; nothing was done", always},
		},
	}
}
