// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// The operations of a resource, written once. The routes of the Handler, the
// OpenAPI description, and later the controls of a hypermedia answer and the
// tools of an MCP server are all read from this table, so they cannot disagree
// on which operations there are, which method and path each has, what state of a
// record it needs, which headers it takes and what it can answer.

// On says what an operation is done to.
type On int

const (
	OnCollection On = iota // the collection of a resource: /orders
	OnRecord               // one record of it: /orders/{id}
)

// State is the state of a record an operation needs.
type State int

const (
	StateAny     State = iota // no record is needed, or any one will do
	StateLive                 // a record that is not deleted
	StateDeleted              // a record that is deleted (a live one is answered as it is)
)

// Body is what an operation reads from the request body.
type Body int

const (
	BodyNone   Body = iota
	BodyRecord      // the fields of a record
	BodyPatch       // a JSON Merge Patch of them
	BodyBatch       // a list of operations
)

// Result is what an operation answers with.
type Result int

const (
	ResultNone   Result = iota // an answer with no body
	ResultRecord               // one record
	ResultPage                 // a page of a list
	ResultBatch                // the results of a batch
)

// Cond says when an Outcome applies to a resource.
type Cond int

const (
	Always      Cond = iota
	IfUnique         // the resource has a Unique field
	IfNotUnique      // it has none
)

// Outcome is a status an operation can answer with besides its success, and what
// it means. A 415 (the body is not JSON), a 412 (the version is stale) and a 422
// (the Idempotency-Key was used with another request) follow from the Body, the
// Version and the Idempotent of the operation and are not listed.
type Outcome struct {
	Status int
	Text   string
	When   Cond
}

// Operation is one thing that can be done to a resource.
type Operation struct {
	Name       string // "update"; with the resource, the key "order.update"
	ID         string // the operationId of OpenAPI
	Method     string
	Path       string // after "/{plural}": "", "/{id}", "/{id}/restore", "/batch"
	Summary    string
	On         On
	Needs      State
	Writes     bool
	Body       Body
	Result     Result
	Success    int
	SuccessMsg string
	Version    bool // takes If-Match
	Idempotent bool // takes Idempotency-Key
	Returns    bool // with z0 Hypermedia it answers 200 with the record, where plain JSON answers 204
	Outcomes   []Outcome
}

// Key is the name of the operation among all resources: "order.update".
func (op Operation) Key(r model.Resource) string { return r.Name + "." + op.Name }

const (
	textNotFound  = "not found"
	textInvalid   = "invalid"
	textClash     = "a Unique field already has this value"
	textBusy      = "the record kept changing; try again"
	textBadHeader = "the If-Match header cannot be used"
)

// operations lists the operations of r, in a fixed order.
func operations(r model.Resource) []Operation {
	words := func(id string) string { // "list_orders" reads "List orders"
		w := strings.ReplaceAll(id, "_", " ")
		return strings.ToUpper(w[:1]) + w[1:]
	}
	op := func(name, id, method, path string, o Operation) Operation {
		o.Name, o.ID, o.Method, o.Path = name, id, method, path
		if o.Summary == "" {
			o.Summary = words(id)
		}
		if o.Path == "" || o.Path == "/batch" {
			o.On = OnCollection
		} else {
			o.On = OnRecord
		}
		return o
	}
	notFound := Outcome{404, textNotFound, Always}
	return []Operation{
		op("list", "list_"+r.Plural, http.MethodGet, "", Operation{
			Result: ResultPage, Success: 200, SuccessMsg: "a page of " + r.Plural,
			Outcomes: []Outcome{{400, "invalid parameter", Always}},
		}),
		op("create", "create_"+r.Name, http.MethodPost, "", Operation{
			Writes: true, Body: BodyRecord, Result: ResultRecord, Success: 201, SuccessMsg: "created", Idempotent: true,
			Outcomes: []Outcome{{400, textInvalid, Always}, {409, textClash, IfUnique}},
		}),
		op("get", "get_"+r.Name, http.MethodGet, "/{id}", Operation{
			Needs: StateLive, Result: ResultRecord, Success: 200, SuccessMsg: r.Name,
			Outcomes: []Outcome{notFound},
		}),
		op("update", "update_"+r.Name, http.MethodPut, "/{id}", Operation{
			Needs: StateLive, Writes: true, Body: BodyRecord, Result: ResultRecord, Success: 200, SuccessMsg: "updated", Version: true,
			Outcomes: []Outcome{{400, textInvalid, Always}, notFound, {409, textClash, IfUnique}},
		}),
		op("patch", "patch_"+r.Name, http.MethodPatch, "/{id}", Operation{
			Summary: "JSON Merge Patch: a field is set, null removes it, absent is kept",
			Needs:   StateLive, Writes: true, Body: BodyPatch, Result: ResultRecord, Success: 200, SuccessMsg: "patched", Version: true, Idempotent: true,
			Outcomes: []Outcome{{400, textInvalid, Always}, notFound, {409, textClash, IfUnique}, {409, textBusy, IfNotUnique}},
		}),
		op("delete", "delete_"+r.Name, http.MethodDelete, "/{id}", Operation{
			Summary: "hide the record; restore brings it back",
			Needs:   StateLive, Writes: true, Result: ResultNone, Success: 204, SuccessMsg: "deleted", Version: true, Returns: true,
			Outcomes: []Outcome{{400, textBadHeader, Always}, notFound},
		}),
		op("restore", "restore_"+r.Name, http.MethodPost, "/{id}/restore", Operation{
			Summary: "bring a deleted record back",
			Needs:   StateDeleted, Writes: true, Result: ResultRecord, Success: 200, SuccessMsg: "restored", Version: true, Idempotent: true,
			Outcomes: []Outcome{notFound, {409, textClash, IfUnique}},
		}),
		op("batch", "batch_"+r.Plural, http.MethodPost, "/batch", Operation{
			Summary: fmt.Sprintf("Make up to %d changes to %s, all or none", maxBatch, strings.ReplaceAll(r.Plural, "_", " ")),
			Writes:  true, Body: BodyBatch, Result: ResultBatch, Success: 200, SuccessMsg: "every operation was done", Idempotent: true,
			Outcomes: []Outcome{
				{400, "the request or an operation is not valid; errors lists the operations at fault, and nothing was done", Always},
				{404, "an operation names a record that is not there; nothing was done", Always},
				{409, "an operation clashes with a Unique field, or the records kept changing; nothing was done", Always},
				{412, "an operation's if_match is not the version of its record; nothing was done", Always},
			},
		}),
	}
}
