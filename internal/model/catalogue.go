// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// The catalogue: the operations of a resource, written once, as data. The routes of the Handler, the OpenAPI description and the
// controls of a hypermedia answer read it, so they cannot disagree on which operations there are, which method and path each has,
// what state of a record it needs, which headers it takes and what it can answer. What runs an operation is not here: the REST layer
// attaches it to each row. The MCP server never reads it: it reads the hypermedia documents.

// MaxBatch is the most operations a batch holds.
const MaxBatch = 100

// Target says what an operation is done to.
type Target int

const (
	OnCollection Target = iota // the collection of a resource: /orders
	OnRecord                   // one record of it: /orders/{id}
)

// RecState is the state of a record an operation needs.
type RecState int

const (
	StateAny     RecState = iota // no record is needed, or any one will do
	StateLive                    // a record that is not deleted
	StateDeleted                 // a record that is deleted (a live one is answered as it is)
)

// BodyKind is what an operation reads from the request body.
type BodyKind int

const (
	BodyNone   BodyKind = iota
	BodyCreate          // the fields of a record, and the id it may choose
	BodyRecord          // the fields of a record
	BodyPatch           // a JSON Merge Patch of them
	BodyAction          // an object of the input fields of an action (and the field it ends in, for one with Any)
	BodyBatch           // a list of operations
	BodyFile            // the raw bytes of a file (an upload)
	BodyRead            // the object a ReadOp reads
)

// A ReadOp is a read-only operation of a resource on one live record: POST /{plural}/{id}/{name} with a JSON object, judged as the action
// Name on the record unchanged (a refusal of a record the caller cannot get is not found), then Run answers in the snapshot of the
// request, or in the transaction of a batch, where it sees the earlier operations. It writes nothing; it is a control of the record, an op
// of /batch and a path of OpenAPI.
type ReadOp struct {
	ViewOnly      bool     // needs a read-only snapshot even in a batch, never a kept reply
	Required      []string // offer and execute only with a get showing these fields
	Name, Summary string
	// Comment says how it is asked: the description of its control, for a client that reads the document of the record and no other.
	Comment string
	// Body and Answer are the OpenAPI schemas of the object read and of the answer; Schemas the components they name.
	Body, Answer, Schemas map[string]any
	Outcomes              []Outcome // its own, beside those that every one has
	// Run is the answer for rec: rd reads the snapshot, req is the request of the caller (actor, kind, instant, id), ask asks the rules
	// in the same snapshot. An *Answer is answered as it is; any other error as a write's.
	Run func(ctx context.Context, rd Reader, req Request, ask Asks, rec, body Record) (Record, error)
}

// Review computes a comparison of one masked version with the version in force.
type Review func(context.Context, Reader, Request, Asks, Record) Record

// Asks is what a ReadOp may ask of the rules for its caller.
type Asks struct {
	Allowed func(Request) error                                        // as z0.Allowed does
	Hidden  func(resource string, rec Record) (map[string]bool, error) // the fields that a get of the stored record rec leaves out for them
	// Get is the record of that id as it is stored, a deleted one too, where a get of theirs, with their token, shows it.
	Get func(resource, id string) (Record, bool, error)
	// Shown is the caller's GET projection, including only visible fields.
	Shown func(resource, id string, withDeleted bool) (Record, bool, error)
	// Try judges a request that nobody makes, as the write of it would be.
	Try func(resource string, t Trial) (Tried, error)
}

// A Trial is a request on a resource that is judged and not made: by a rule that need not be in force, for somebody who need not be the caller.
type Trial struct {
	Op     Op
	Action string // of a patch: the declared action it is, or a read-only operation of the resource
	New    Record // the body of the request, nil for one that takes none
	By     Actor  // who makes it
	Judge  JudgeFunc
	Waits  WaitsFunc
	// Reads is asked before any data is read: actions are those the request may be judged as, whatever is stored, and sets the fields it sets, one that a
	// replace leaves out too and none that it keeps. Its error stops the trial.
	Reads func(actions, sets []string) error
	// Record is asked after it: the record that the request finds, with the set of its writers. Its error stops the trial.
	Record func() (Record, error)
}

// Tried is what the rule says of a [Trial].
type Tried struct {
	Refusal *Refusal // nil: the rule lets it through
	Asked   Request  // the first question that the rule was asked
	Stuck   bool     // the record is in a state that the action does not start from
	Shown   bool     // a get by the subject shows the record found, or the one that a create leaves
	Hidden  map[string]bool
}

// An Answer is an answer of a ReadOp that is not its success: the status, the code, the detail and the members beside them.
type Answer struct {
	Status       int
	Code, Detail string
	Members      map[string]any
}

func (a *Answer) Error() string { return a.Code + ": " + a.Detail }

// ResultKind is what an operation answers with.
type ResultKind int

const (
	ResultNone   ResultKind = iota // an answer with no body
	ResultRecord                   // one record
	ResultPage                     // a page of a list
	ResultBatch                    // the results of a batch
	ResultFile                     // the bytes of a file (a download or an open)
)

// Applies says when an Outcome applies to a resource.
type Applies int

const (
	Always       Applies = iota
	IfUnique             // the resource has a Unique field
	IfReferenced         // another resource has an edge to it
	IfEdge               // the resource has an edge: its get takes expand
)

// Holds says whether an outcome with this condition applies to r.
func (a Applies) Holds(r Resource) bool {
	switch a {
	case IfUnique:
		return len(r.UniqueIndexes()) > 0
	case IfReferenced:
		return len(r.Inbound) > 0
	case IfEdge:
		return len(ExpandNames(r)) > 0
	}
	return true
}

// Outcome is a status an operation can answer with besides its success, and what it means; the OpenAPI document joins the meanings of
// one status ("a Unique field already has this value; or the record kept changing; try again"). A 415 (the body is not JSON), a 412 (the
// version is stale) and a 422 (the Idempotency-Key was used with another request) follow from the Body, the Version and the
// Idempotent of the operation and are not listed.
type Outcome struct {
	Status int
	Text   string
	When   Applies
	Code   string // the code of the problem document it carries (see Operation.Errors)
}

// The meanings of the outcomes the rows share.
const (
	TextNotFound   = "not found"
	TextInvalid    = "invalid"
	TextClash      = "a Unique field already has this value"
	TextTaken      = "the id the client chose, or a Unique field's value, is already taken (a deleted record keeps its id)"
	TextBusy       = "the record kept changing; try again"
	TextReferenced = "a live record still names it"
	TextStillNamed = "a record, deleted or not, still names it"
	TextInUse      = "a flow run that is still going works on it"
	TextBadHeader  = "the If-Match header cannot be used"
)

// Operation is one thing that can be done to a resource.
type Operation struct {
	Name       string // "update"; with the resource, the key "order.update"
	ID         string // the operationId of OpenAPI
	Method     string
	Path       string // after "/{plural}": "", "/{id}", "/{id}/restore"
	Summary    string
	On         Target
	Needs      RecState
	Writes     bool
	Body       BodyKind
	Op         Op // the op the rule of a resource is asked for this row; "" for batch and an upload
	Result     ResultKind
	Success    int
	SuccessMsg string
	Version    bool // takes If-Match
	Idempotent bool // takes Idempotency-Key
	Returns    bool // with z0 Hypermedia it answers 200 with the record, where plain JSON answers 204
	Hooked     bool // the Hook of the resource runs on its record: a refusal is a 422
	Outcomes   []Outcome
	Action     *Action // the action this row is, nil for any other
	Read       *ReadOp // the read-only operation this row is, nil for any other
	Field      string  // for an upload: the File field it is for
	Inline     bool    // for the read of a File field: the open, which shows the bytes inline (and only a raster), not the download

	Effect Effect   // what it does to the world: read, write or high_impact (an action that carries HighImpact)
	From   []string // for an action: the values of its field it can start from (empty for an action from any value)
	To     string   // for an action: the value it ends in ("" for an action that takes it from the body)
	Scope  string   // the scope name a token needs for it ("orders:approve"), "" for batch, which needs those of its operations
	Errors []string // the codes of the problem documents it can answer, sorted: its outcomes, and what its Body, Version, Idempotent, Hooked and Writes imply; never the codes every request can meet (docs/schema.md, The catalogue)
}

// Effect is what an operation does to the world.
type Effect string

const (
	EffectRead       Effect = "read"        // it changes nothing
	EffectWrite      Effect = "write"       // it changes records of the application, and a restore can take it back
	EffectHighImpact Effect = "high_impact" // an action declared HighImpact, or a delete (and its erase) the schema lists in HighImpact()
)

// Key is the name of the operation among all resources: "order.update".
func (op Operation) Key(r Resource) string { return r.Name + "." + op.Name }

// Catalogue lists the operations of r, in a fixed order: the table, then the actions. A Private resource has none.
// Law: Scopes.one_op_one_scope
func Catalogue(r Resource) []Operation {
	if r.Private {
		return nil
	}
	rows := table(r)
	var actions []Action // an action and the activate are patches: an Immutable resource has none (Changes); a ReadOnly one keeps its actions, which a module serves
	if r.Changes(OpPatch) || r.ReadOnly {
		actions = r.Actions
		if _, digest := r.DigestField(); digest && !slices.ContainsFunc(actions, func(m Action) bool { return m.Name == ActionActivate }) {
			actions = append(slices.Clone(actions), Action{Name: ActionActivate}) // the core action of a Digest resource: it makes the value of a pending record
		}
		if d, digest := r.DigestField(); digest {
			if _, rotates := r.PreviousField(d); rotates && !slices.ContainsFunc(actions, func(m Action) bool { return m.Name == ActionRegenerate }) {
				actions = append(slices.Clone(actions), Action{Name: ActionRegenerate}) // the core action of a Digest with a previous digest: a new value, the old one open for a window
			}
		}
	}
	for _, m := range actions {
		rows = append(rows, actionRow(r, m))
	}
	for _, q := range r.Reads {
		outcomes := append([]Outcome{{400, TextInvalid, Always, CodeInvalidBody}, {404, TextNotFound, Always, CodeNotFound}, {422, "the answer cannot be computed", Always, CodeUndetermined}}, q.Outcomes...)
		rows = append(rows, Operation{
			Name: q.Name, Op: OpPatch, ID: q.Name + "_" + r.Name, Method: "POST", Path: "/{id}/" + q.Name, Summary: q.Summary, On: OnRecord, Read: &q,
			Needs: StateLive, Body: BodyRead, Result: ResultRecord, Success: 200, SuccessMsg: q.Name,
			Outcomes: outcomes,
		})
	}
	for _, f := range r.FileFields() {
		rows = append(rows, uploadRow(r, f), fileReadRow(r, f, "download"), fileReadRow(r, f, "open"))
	}
	for i, o := range rows {
		action := ""
		edge := slices.ContainsFunc(r.Fields, func(f Field) bool { return f.Type == Ref })
		if o.Action != nil {
			edge = slices.ContainsFunc(r.Fields, func(f Field) bool { return f.Type == Ref && slices.Contains(o.Action.Input, f.Name) })
			action = o.Action.Name
			rows[i].From, rows[i].To = slices.Clone(o.Action.From), o.Action.To
		}
		if o.Read != nil || o.Field != "" { // a Read, and an upload, a download or an open: the row's own name
			action = o.Name
		}
		rows[i].Scope = r.ScopeName(o.Op, action)
		rows[i].describe(r, edge)
	}
	return rows
}

// describe sets what follows from the row: its Effect and its Errors. edge says its body can name a record of another resource.
func (op *Operation) describe(r Resource, edge bool) {
	op.Effect = EffectRead
	if op.Writes || op.Body == BodyFile { // an upload writes a file, not a record: it is no row of a batch
		op.Effect = EffectWrite
	}
	if op.Action != nil && op.Action.HighImpact || op.Action == nil && (op.Name == string(OpDelete) || op.Name == string(OpErase)) && slices.Contains(r.HighImpact, OpDelete) { // an erase is the last half of a delete: never easier
		op.Effect = EffectHighImpact
	}
	var codes []string
	for _, o := range op.Outcomes {
		if o.When.Holds(r) {
			codes = append(codes, o.Code)
		}
	}
	add := func(when bool, c ...string) {
		if when {
			codes = append(codes, c...)
		}
	}
	add(op.Method == "GET", CodeTooManyParameters) // a filter and a scope that bind over 65,535 values together
	add(op.Method == "GET", CodeTimeout)           // a read the database cancelled at its statement timeout
	add(op.Method == "GET", CodeInvalidQuery)      // a list refuses a parameter it does not know; a get answers 200 to one, but ?expand=x is refused, an edge or not
	add(op.Body != BodyNone && op.Body != BodyFile, CodeInvalidBody, CodeUnsupportedMedia)
	add(op.Version, CodePreconditionFailed)
	add(op.Version && !r.ReadOnly, CodePreconditionRequired)                // a view's actions are an override's, whose If-Match is optional: none or * is no condition, an empty one is 412
	add(op.Version || op.Idempotent || op.Action != nil, CodeInvalidHeader) // a route that takes no Idempotency-Key refuses one
	add(op.Idempotent, CodeKeyReused)
	add(edge && (op.Body == BodyCreate || op.Body == BodyRecord || op.Body == BodyPatch || op.Body == BodyAction), CodeUnknownReference)
	add(op.Hooked && r.Hook != nil, CodeHookRefused)                                                          // a resource with no Hook never answers it
	add(op.Writes, CodeContention, CodeTimeout, CodeOutcomeUnknown, CodeDatabaseRefused, CodeApprovalRefused) // the last: a write may cite an approval_request; "timeout": the first try outlasted the budget
	add(r.OnOutbox() && (op.Action != nil || op.Body == BodyBatch), CodeActionRefused, CodeStale)             // the answer's own of an outbox action; elsewhere action_refused is a field's code
	add(op.Body == BodyFile, CodeInvalidBody, CodeUnsupportedMedia, CodeBodyTooLarge, CodeContention, CodeTimeout, CodeOutcomeUnknown, CodeForbidden, CodeUndetermined, CodeInsufficientScope)
	add(op.Body == BodyBatch, CodeInvalidOperation, CodePreconditionRequired, CodeInvalidRecord, CodeForbidden, CodeUndetermined) // what the operations it holds answer
	add(op.Body == BodyBatch && r.Hook != nil, CodeHookRefused)
	add(op.Body == BodyBatch && edge, CodeReferenced, CodeUnknownReference)
	slices.Sort(codes)
	op.Errors = slices.Compact(codes)
}

func table(r Resource) []Operation {
	op := func(name, id, method, path string, o Operation) Operation {
		o.Name, o.Op, o.ID, o.Method, o.Path = name, Op(name), id, method, path
		if o.Summary == "" {
			o.Summary = words(id)
		}
		if o.Path == "" {
			o.On = OnCollection
		} else {
			o.On = OnRecord
		}
		return o
	}
	notFound := Outcome{404, TextNotFound, Always, CodeNotFound}
	busy := Outcome{409, TextBusy, Always, CodeContention} // a create or a patch whose retry budget is spent: beside a Unique clash, never instead of it
	rows := []Operation{
		op("list", "list_"+r.Plural, "GET", "", Operation{
			Result: ResultPage, Success: 200, SuccessMsg: "a page of " + r.Plural,
			Outcomes: []Outcome{{400, "invalid parameter", Always, CodeInvalidQuery}},
		}),
		op("create", "create_"+r.Name, "POST", "", Operation{
			Writes: true, Body: BodyCreate, Hooked: true, Result: ResultRecord, Success: 201, SuccessMsg: "created", Idempotent: true,
			Outcomes: []Outcome{{400, TextInvalid, Always, CodeInvalidRecord}, {409, TextTaken, Always, CodeUniqueConflict}, busy},
		}),
		op("get", "get_"+r.Name, "GET", "/{id}", Operation{
			Needs: StateLive, Result: ResultRecord, Success: 200, SuccessMsg: r.Name,
			Outcomes: []Outcome{{400, "invalid parameter", IfEdge, CodeInvalidQuery}, notFound},
		}),
		op("update", "update_"+r.Name, "PUT", "/{id}", Operation{
			Needs: StateLive, Writes: true, Body: BodyRecord, Hooked: true, Result: ResultRecord, Success: 200, SuccessMsg: "updated", Version: true, Idempotent: true,
			Outcomes: []Outcome{{400, TextInvalid, Always, CodeInvalidRecord}, notFound, {409, TextClash, IfUnique, CodeUniqueConflict}},
		}),
		op("patch", "patch_"+r.Name, "PATCH", "/{id}", Operation{
			Summary: "JSON Merge Patch: a field is set, null removes it, absent is kept",
			Needs:   StateLive, Writes: true, Body: BodyPatch, Hooked: true, Result: ResultRecord, Success: 200, SuccessMsg: "patched", Version: true, Idempotent: true,
			Outcomes: []Outcome{{400, TextInvalid, Always, CodeInvalidRecord}, notFound, {409, TextClash, IfUnique, CodeUniqueConflict}, busy},
		}),
		op("delete", "delete_"+r.Name, "DELETE", "/{id}", Operation{ //nolint:dupl // one row per verb: the two rows repeat by design
			Summary: "hide the record; restore brings it back",
			Needs:   StateLive, Writes: true, Hooked: true, Result: ResultNone, Success: 204, SuccessMsg: "deleted", Version: true, Returns: true, Idempotent: true,
			Outcomes: []Outcome{{400, TextBadHeader, Always, CodeInvalidHeader}, notFound, {409, TextReferenced, IfReferenced, CodeReferenced}},
		}),
		op("restore", "restore_"+r.Name, "POST", "/{id}/restore", Operation{ //nolint:dupl // one row per verb: the two rows repeat by design
			Summary: "bring a deleted record back",
			Needs:   StateDeleted, Writes: true, Hooked: true, Result: ResultRecord, Success: 200, SuccessMsg: "restored", Version: true, Idempotent: true,
			Outcomes: []Outcome{{400, TextBadHeader, Always, CodeInvalidHeader}, notFound, {409, TextClash, IfUnique, CodeUniqueConflict}},
		}),
		op("erase", "erase_"+r.Name, "POST", "/{id}/erase", Operation{
			Summary: "remove a deleted record for good; its files are released and its history keeps the field names, who and when",
			Needs:   StateDeleted, Writes: true, Result: ResultNone, Success: 204, SuccessMsg: "erased", Version: true, Idempotent: true,
			Outcomes: []Outcome{{400, TextBadHeader, Always, CodeInvalidHeader}, notFound, {409, TextStillNamed, IfReferenced, CodeReferenced}, {409, TextInUse, Always, CodeInUse}},
		}),
	}
	if !r.Changes(OpRestore) { // an Immutable or a NoRestore resource: a deleted record never comes back
		rows[5].Summary = "hide the record for good"
	}
	return slices.DeleteFunc(rows, func(o Operation) bool { return !r.Changes(o.Op) })
}

// BatchOperation is the one write that belongs to no resource: POST /batch, with every resource's operations in its body. rs are the
// resources of the app: the batch lists the codes of a Hook and of an edge only when one of them has one.
func BatchOperation(rs []Resource) Operation {
	op := Operation{
		Name: "batch", ID: "batch", Method: "POST", Path: "/batch", On: OnCollection,
		Summary: fmt.Sprintf("Make up to %d changes to any resources, all or none", MaxBatch),
		Writes:  true, Body: BodyBatch, Result: ResultBatch, Success: 200, SuccessMsg: "every operation was done", Idempotent: true,
		Outcomes: []Outcome{
			{400, "the request or an operation is not valid; errors lists the operations at fault, and nothing was done", Always, CodeInvalidBatch},
			{404, "an operation names a record that is not there; nothing was done", Always, CodeNotFound},
			{409, "an operation clashes with a Unique field or a taken id, or the records kept changing; nothing was done", Always, CodeUniqueConflict},
			{412, "an operation's if_match is not the version of its record; nothing was done", Always, CodePreconditionFailed},
		},
	}
	// describe reads a Hook and the outbox from a resource and an edge from its flag: the batch has the whole app's
	var app Resource
	for _, r := range rs {
		if r.Hook != nil {
			app.Hook = r.Hook
		}
		if r.OnOutbox() {
			app.ReadOnly, app.Plural = r.ReadOnly, r.Plural
		}
	}
	op.describe(app, slices.ContainsFunc(rs, func(r Resource) bool {
		return slices.ContainsFunc(r.Fields, func(f Field) bool { return f.Type == Ref })
	}))
	return op
}

// actionRow is the row of a declared action: POST /{id}/{name} on a live record, with If-Match, a body of the Input fields only (none
// when the action has no input and does not end in a value of the body's choosing), and the write of engine.OpAction. Its Op stays patch
// for the rule; the From check is the engine's, after the rule and the version. An action a route serves (Action.Served) has the body of the route
// and takes no Idempotency-Key; the If-Match is what its control carries, so one with no control takes none.
func actionRow(r Resource, m Action) Operation {
	body := BodyNone
	if _, digest := r.DigestField(); len(m.Input) > 0 || m.Any || digest && (m.Name == ActionActivate || m.Name == ActionRegenerate) {
		body = BodyAction // the activate and regenerate of a Digest resource take no member, but read their body: one that names a field is refused
	}
	if m.Served != nil { // its route reads its own body, whatever the Input is
		body = BodyNone
		if len(m.Served.Body) > 0 {
			body = BodyAction
		}
	}
	return Operation{
		Name: m.Name, Op: OpPatch, ID: m.ID(r), Method: "POST", Path: "/{id}/" + m.Name, Summary: words(m.ID(r)), On: OnRecord, Action: &m,
		Needs: StateLive, Writes: true, Body: body, Hooked: true, Result: ResultRecord, Success: 200, SuccessMsg: m.Name, Version: m.Served == nil || !m.Served.NoControl, Idempotent: m.Served == nil,
		Outcomes: []Outcome{{400, "the body is not valid, or the record cannot take the action from where it is (action_refused)", Always, CodeInvalidRecord}, {404, TextNotFound, Always, CodeNotFound}, {409, TextClash, IfUnique, CodeUniqueConflict}, {409, TextBusy, Always, CodeContention}},
	}
}

// words reads "list_orders" as "List orders".
func words(id string) string {
	w := strings.ReplaceAll(id, "_", " ")
	return strings.ToUpper(w[:1]) + w[1:]
}

// uploadRow is the row of the upload of a File field: POST /{plural}/{field}/upload with the raw bytes, answered 201 with the
// file's metadata. It writes no record (Writes is false: no batch holds it, no control offers it).
func uploadRow(r Resource, f Field) Operation {
	return Operation{
		Name: "upload_" + f.Name, ID: "upload_" + r.Name + "_" + f.Name, Method: "POST", Path: "/" + f.Name + "/upload", On: OnCollection,
		Summary: "upload the bytes of the file field " + f.Name + " (the raw body; Content-Disposition names the file)",
		Body:    BodyFile, Field: f.Name, Success: 201, SuccessMsg: "the file is stored; its metadata",
	}
}

// fileReadRow is the row of the download (kind "download") or the open (kind "open") of a File field: GET /{plural}/{id}/{field}/download
// answers the bytes under the stored type as an attachment; /open shows them inline, and only a raster (the open answers 406 for any
// other stored type). It is the get of the record first: whoever cannot read the record cannot read its file.
func fileReadRow(r Resource, f Field, kind string) Operation {
	row := Operation{
		Name: kind + "_" + f.Name, ID: kind + "_" + r.Name + "_" + f.Name, Method: "GET", Path: "/{id}/" + f.Name + "/" + kind, On: OnRecord,
		Summary: kind + " the file of the field " + f.Name, Op: OpGet, Needs: StateLive, Result: ResultFile, Success: 200, SuccessMsg: "the bytes of the file", Field: f.Name, Inline: kind == "open",
		Outcomes: []Outcome{{404, TextNotFound, Always, CodeNotFound}},
	}
	if kind == "open" {
		row.Outcomes = append(row.Outcomes, Outcome{406, "the stored type is not one a browser shows safely: use download", Always, CodeNotAcceptable})
	}
	return row
}
