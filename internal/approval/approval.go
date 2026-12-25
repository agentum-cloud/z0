// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package approval holds the Hooks of core's two approval resources: the request to run one operation once, and the votes on it. The
// Hooks stamp what the request is about (its resource, the version of its record, its authors) and keep one live vote for each account.
package approval

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

type operation struct {
	model.Operation
	res model.Resource
}

// Hidden names the members of the body of a write of r, besides the Secret fields of r, whose values no answer may hold (the value of a
// setting its table hides from some readers): target is the record the write acts on, as stored (nil for a create). Nil names none.
type Hidden = func(ctx context.Context, r model.Resource, target, body model.Record) []string

// Outside reads the record id of r, a resource whose rows no write transaction reads (model.Resource.OnOutbox), for a request made on it: in a
// snapshot of its own, with the requester's get question asked of it (found is false for a row the requester may not read, as for one that
// is not there). It answers the row raw: its version is the row's revision. Prefetch calls it before the request's create opens its
// transaction.
// Law: OverridePaths.outbox_right_revision
type Outside = func(ctx context.Context, r model.Resource, id string) (rec model.Record, found bool, err error)

type outsideKey struct{}

// outsideRead is what Prefetch read of one row.
type outsideRead struct {
	rec   model.Record
	found bool
	err   error
}

// Prefetch is ctx with the row that body, the body of the create of an approval_request, names read by read when its operation is one of a
// resource of peers whose rows no write transaction reads (an outbox row): the create's caller calls it before the create's transaction
// opens, so that transaction neither waits on a second connection of the pool nor reads z0_outbox. The Hook takes the row from ctx; a row
// moved after this read leaves the request stamped with a revision that is gone, which its run's binding refuses. Any other body, and a nil
// read, leave ctx as it is.
// Law: OverridePaths.outbox_right_revision
func Prefetch(ctx context.Context, peers map[string]model.Resource, body model.Record, read Outside) context.Context {
	opID, _ := body["operation"].(string)
	id, _ := body["record_id"].(string)
	if _, ok := model.UUIDBytes(id); !ok || read == nil {
		return ctx
	}
	id = model.CanonicalID(id)
	for _, r := range peers {
		named := func(o model.Operation) bool { return o.ID == opID } //mutant:equivalent cmp-flip it only adds a read no Hook takes: every answer is the same
		if !r.OnOutbox() {                                            //mutant:equivalent drop-cond it only adds a read no Hook takes: every answer is the same
			continue
		}
		if !slices.ContainsFunc(model.Catalogue(r), named) { //mutant:equivalent drop-cond it only adds a read no Hook takes: every answer is the same
			continue
		}
		reads := maps.Clone(outsideReads(ctx))
		if reads == nil {
			reads = map[string]outsideRead{}
		}
		rec, found, err := read(ctx, r, id)
		reads[r.Name+"/"+id] = outsideRead{rec, found, err}
		return context.WithValue(ctx, outsideKey{}, reads)
	}
	return ctx
}

func outsideReads(ctx context.Context) map[string]outsideRead {
	m, _ := ctx.Value(outsideKey{}).(map[string]outsideRead)
	return m
}

// catalogue is the writes of the app by operationId, and its resources by name.
type catalogue struct {
	ops     map[string]operation
	res     map[string]model.Resource
	allowed func(context.Context, model.Request) error
	hidden  Hidden
}

// Hooks is rs with the Hook of each approval resource; every other resource is left as it is. The writes it names are those of rs. allowed
// asks the rules of a vote before the Hook reads its request.
func Hooks(rs []model.Resource, allowed func(context.Context, model.Request) error, hidden Hidden) []model.Resource {
	c := catalogue{ops: map[string]operation{}, res: map[string]model.Resource{}, allowed: allowed, hidden: hidden}
	for _, r := range rs {
		c.res[r.Name] = r
		if r.Unstored {
			continue
		}
		for _, o := range model.Catalogue(r) {
			if o.Writes && o.Read == nil {
				c.ops[o.ID] = operation{o, r}
			}
		}
	}
	out := slices.Clone(rs)
	for i, r := range out {
		switch r.Name {
		case model.ResApprovalRequest:
			out[i].Hook = c.request
		case model.ResApproval:
			out[i].Hook = c.vote
		}
	}
	return out
}

func fault(ptr, code, detail string) error {
	return model.FieldError{Field: ptr, Code: code, Detail: detail}
}

// account is the ids a principal acts as: the actor and every id of the chain it acts through. Until one person is one internal id the actor
// is the sign-in id.
func account(actor, via string) []string {
	var ids []string
	for _, id := range append([]string{actor}, model.ViaIDs(via)...) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// meets says the two accounts share an id.
func meets(a, b []string) bool {
	return slices.ContainsFunc(a, func(id string) bool { return slices.Contains(b, id) })
}

func idsOf(v any) []string {
	var out []string
	l, _ := v.([]any)
	for _, x := range l {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// request is the Hook of the request: a create stamps resource, record_version and authors from the operation, its record and its input,
// read in this transaction, and refuses what could never run. Any other write leaves them as they are (they are HookSet).
// Law: ApprovalRequest.activation_binds_snapshot
func (c catalogue) request(ctx context.Context, req model.Request, rec map[string]any) error {
	if req.Op != model.OpCreate {
		return nil
	}
	op, ok := c.ops[versionlife.Str(rec, "operation")]
	if !ok {
		return fault("/operation", model.CodeUnknownOperation, "no write of the app has this operationId")
	}
	if rec["status"] != model.RequestOpen { // core alone writes used, and a request is made open
		return fault("/status", model.CodeGenerated, "a request is made open: cancel and the run change it")
	}
	rec["resource"] = op.res.Name
	cur, err := target(ctx, op, rec)
	if err != nil {
		return err
	}
	authors := account(req.Actor, req.Via)
	more, err := c.input(ctx, op, rec, cur)
	if err != nil {
		return err
	}
	for _, id := range more {
		if !slices.Contains(authors, id) {
			authors = append(authors, id)
		}
	}
	list := make([]any, len(authors))
	for i, id := range authors {
		list[i] = id
	}
	rec["authors"] = list
	at, err := time.Parse(time.RFC3339Nano, versionlife.Str(rec, "expires_at"))
	switch {
	case err != nil:
		return fault("/expires_at", model.CodeWrongType, "expires_at must be an instant")
	case !at.After(req.At):
		return fault("/expires_at", model.CodeInPast, "expires_at must be after now")
	}
	return nil
}

// target reads the record the operation acts on as the requester's own get shows it (a record the requester cannot read is answered as
// one that is not there), and stamps its version, read raw: a mask of the table must not hide it. It returns that raw record (nil for an
// operation on a collection). The id is stored in its canonical form, the one a run's route gives. A row of the outbox is the one Prefetch read.
func target(ctx context.Context, op operation, rec map[string]any) (model.Record, error) {
	if _, ok := rec["record_id"]; !ok {
		rec["record_id"] = nil // so that the pointer of a fault names a member
	}
	id, has := rec["record_id"].(string)
	if op.On == model.OnCollection {
		if has {
			return nil, fault("/record_id", model.CodeNoTarget, op.ID+" acts on a collection: it has no record")
		}
		return nil, nil
	}
	if !has || id == "" {
		return nil, fault("/record_id", model.CodeRequired, op.ID+" acts on a record: record_id is required")
	}
	unknown := fault("/record_id", model.CodeUnknownReference, "no such record")
	if _, ok := model.UUIDBytes(id); !ok {
		return nil, unknown
	}
	id = model.CanonicalID(id)
	rec["record_id"] = id
	var cur model.Record
	if op.res.OnOutbox() { // no write transaction reads the outbox: the row and the requester's get of it were read before this transaction
		got, ok := outsideReads(ctx)[op.res.Name+"/"+id]
		if !ok {
			return nil, errors.New("z0: a request on a row of " + op.res.Name + " is made by its route, MCP or /batch, which read the row first; never in a Do")
		}
		if got.err != nil || !got.found {
			return nil, orElse(got.err, unknown)
		}
		cur = got.rec
	} else if op.Needs == model.StateDeleted { // a restore and an erase act on a deleted record, which the requester's own call would judge as a get that includes deleted
		got, found, err := model.DeletedGetterFrom(ctx)(ctx, op.res.Name, id)
		if err != nil || !found || model.IsLive(got) { // a live record is not erased, and has nothing to restore
			return nil, orElse(err, unknown)
		}
		cur = got
	} else {
		if _, found, err := model.GetterFrom(ctx)(ctx, op.res.Name, id); err != nil || !found {
			return nil, orElse(err, unknown)
		}
		got, found, err := model.ReaderFrom(ctx).Get(op.res.Name, id)
		if err != nil || !found {
			return nil, orElse(err, unknown)
		}
		cur = got
	}
	rec["record_version"] = json.Number(strconv.FormatInt(model.Version(cur), 10))
	return cur, nil
}

func orElse(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

// input prepares the body the run must send the way the engine prepares the body of the operation, and stores that form, except for the
// members no answer may hold (a Secret field of the resource, or what c.hidden names): each is stored as true and its digest in secrets. It
// returns the ids of the makers of the records of an Immutable resource that an edge of the input names; a record named that is not stored
// is refused. A replace's input that leaves empty a field whose Default the write gives by the caller's mask (engine.LateDefault) is refused,
// required at /input/<field>: four-eyes binds to what the write makes, so the client names that value.
// Law: Secret.outputs_independent_of_secrets
func (c catalogue) input(ctx context.Context, op operation, rec map[string]any, cur model.Record) ([]string, error) {
	in, isObject := rec["input"].(map[string]any)
	if !isObject {
		return nil, fault("/input", model.CodeWrongType, "input must be an object")
	}
	body := model.CloneRecord(in)
	switch op.Body {
	case model.BodyCreate, model.BodyRecord, model.BodyPatch, model.BodyAction:
		if _, err := engine.PrepareBody(op.res, op.Body, body); err != nil { // a replace's Defaults stay in: the input is what the write makes
			return nil, underInput(rec, err)
		}
		if op.Body == model.BodyRecord { // a Default the write gives by the caller's mask is no member the request could seal: the input names it
			var errs []error
			for _, f := range op.res.Fields {
				if engine.LateDefault(op.res, f) && body[f.Name] == nil {
					in[f.Name] = nil // so that the pointer of the fault names a member: the request is refused
					errs = append(errs, fault("/input/"+f.Name, model.CodeRequired, op.ID+" gives "+f.Name+" its Default when the body leaves it out: the input names its value"))
				}
			}
			if len(errs) > 0 {
				return nil, errors.Join(errs...)
			}
		}
		if op.Body == model.BodyPatch || op.Body == model.BodyAction {
			for k := range body { // a patch is checked after it is merged: a name that is no field is known now
				if _, ok := op.res.Field(k); !ok {
					return nil, fault("/input/"+k, model.CodeUnknownField, "unknown field")
				}
			}
		}
	default:
		if len(body) > 0 {
			return nil, fault("/input", model.CodeNoInput, op.ID+" takes no body")
		}
	}
	var makers []string
	for _, f := range op.res.Fields {
		if f.Type != model.Ref || body[f.Name] == nil {
			continue
		}
		unknown := fault("/input/"+f.Name, model.CodeUnknownReference, "no such record")
		id, _ := body[f.Name].(string)
		if _, ok := model.UUIDBytes(id); !ok {
			return nil, unknown
		}
		if _, found, err := model.GetterFrom(ctx)(ctx, f.Target, id); err != nil || !found { // as the requester's own get shows it: a record they cannot read is one that is not there
			return nil, orElse(err, unknown)
		}
		row, found, err := model.ReaderFrom(ctx).Get(f.Target, id) // raw: the maker is stamped whatever a mask hides
		if err != nil || !found {
			return nil, orElse(err, unknown)
		}
		if c.res[f.Target].Immutable {
			makers = append(makers, account(versionlife.Str(row, "created_by"), versionlife.Str(row, "created_via"))...)
		}
	}
	hidden := c.hiddenNames(ctx, op, cur, body)
	sealed, digests := seal(body, hidden)
	rec["input"] = sealed
	if len(digests) > 0 {
		rec["secrets"] = digests
	}
	return makers, nil
}

// hiddenNames are the members of body no answer may hold: the Secret fields of the resource and what the app's Hidden names.
func (c catalogue) hiddenNames(ctx context.Context, op operation, cur model.Record, body model.Record) []string {
	var names []string
	for _, f := range op.res.Fields {
		if f.Secret {
			names = append(names, f.Name)
		}
	}
	if c.hidden != nil {
		names = append(names, c.hidden(ctx, op.res, cur, body)...)
	}
	return names
}

// seal is body with each member of names that it holds (not null) replaced by true, and the digest of each value that went: the stored form
// of a request's input and of its secrets. The digest is core's own (model.DigestHex) of the value as JSON.
func seal(body map[string]any, names []string) (sealed, digests map[string]any) {
	sealed, digests = maps.Clone(body), map[string]any{}
	for _, n := range names {
		if v, has := body[n]; has && v != nil {
			b, _ := json.Marshal(v) // a decoded value marshals
			sealed[n], digests[n] = true, model.DigestHex(string(b))
		}
	}
	return sealed, digests
}

// underInput says each fault of the prepared body under /input; a pointer that names a member the body lacks (a required one) is /input.
func underInput(rec map[string]any, err error) error {
	inv, ok := errors.AsType[*engine.Invalid](err)
	if !ok {
		return err
	}
	var out []error
	for _, e := range inv.Errs {
		ptr := "/input" + e.Field
		if !model.ResolvePointer(rec, ptr) {
			ptr = "/input"
		}
		out = append(out, model.FieldError{Field: ptr, Code: e.Code, Detail: e.Detail})
	}
	return errors.Join(out...)
}

// vote is the Hook of a vote. A create reads its request in this transaction: it must be open and not past its end, and no live vote of it
// may be of the voter's account (the actor and its chain meet); then by_author is the voter's account meeting the authors. A delete is a
// withdrawal, refused once the request is not open. A vote is never changed (it is Immutable).
// Law: ApprovalRequest.one_account_one_vote
func (c catalogue) vote(ctx context.Context, req model.Request, rec map[string]any) error {
	id := versionlife.Str(rec, "approval_request_id")
	unknown := fault("/approval_request_id", model.CodeUnknownReference, "no such request")
	switch req.Op {
	case model.OpCreate, model.OpDelete:
	default:
		return nil
	}
	// The rules are asked first, so that a caller no row lets vote is told the same whatever the request is (not there, closed, open): a create
	// is refused as the rule does (ErrAsRule), a delete is left to the rule that follows the Hook.
	if req.Op == model.OpCreate {
		if err := versionlife.MayCreate(ctx, c.allowed, req, rec); err != nil {
			return err
		}
	} else if err := c.allowed(ctx, model.Request{Resource: req.Resource, Op: req.Op, Old: maps.Clone(rec), At: req.At, Handler: req.Handler}); errors.Is(err, model.ErrForbidden) {
		return nil
	}
	if _, ok := model.UUIDBytes(id); !ok {
		return unknown
	}
	r, found, err := model.ReaderFrom(ctx).Get(model.ResApprovalRequest, id)
	if err != nil || !found {
		return orElse(err, unknown)
	}
	closed := fault("/approval_request_id", model.CodeRequestClosed, "the request is used, cancelled or past its end")
	if r["status"] != model.RequestOpen {
		return closed
	}
	if req.Op == model.OpDelete {
		return nil
	}
	if end, err := time.Parse(time.RFC3339Nano, versionlife.Str(r, "expires_at")); err != nil || !end.After(req.At) {
		return closed
	}
	mine := account(req.Actor, req.Via)
	// Every live vote of the request is read, a page at a time: the check never decides on a cut list.
	err = model.EachPage(model.ReaderFrom(ctx), model.ResApproval, []model.Cond{model.CondEq("approval_request_id", id)}, func(votes []map[string]any) (bool, error) {
		for _, v := range votes {
			if meets(mine, account(versionlife.Str(v, "created_by"), versionlife.Str(v, "created_via"))) {
				return true, fault("/approval_request_id", model.CodeOneVote, "this account has a live vote on the request: withdraw it first")
			}
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	rec["by_author"] = meets(mine, idsOf(r["authors"]))
	return nil
}

// Run is what a write row does, in its transaction: the row of the REST table (internal/rest.operation.run). body is prepared
// (engine.PrepareBody), and named is what PrepareBody answered with it.
type Run = func(ctx context.Context, tx model.Tx, r model.Resource, id string, body model.Record, named engine.Names, by model.Stamp, ifMatch int64) (model.Record, bool, error)

// Cited is run for the write row o, that a citation of an approval_request lets through. A run that cites none is run as it is (the table of
// permissions then judges it with $request.approval_request NULL). One that cites R, in the transaction of the write, reads R and the record
// raw and refuses it, as ErrApprovalRefused, unless R is open and not past its end and is the one this principal made for this very run:
// the operation, the resource, the record, the version the record has now, the body as prepared, and the actor, the chain behind it and the
// kind. Then it runs the write, which the table judges counting the votes of R in this same transaction, and only when the write is done and
// found it marks R used (core's own write: no client route reaches it). A write refused leaves R open. A second run, a concurrent one and a
// second item of a batch read R used or conflict, and are refused.
// Law: ApprovalRequest.used_once
func Cited(o model.Operation, run Run) Run {
	if !o.Writes || o.Read != nil {
		return run
	}
	return func(ctx context.Context, tx model.Tx, r model.Resource, id string, body model.Record, named engine.Names, by model.Stamp, ifMatch int64) (model.Record, bool, error) {
		rid := model.CitationFrom(ctx)
		if rid == "" {
			return run(ctx, tx, r, id, body, named, by, ifMatch)
		}
		req, err := Check(ctx, tx, o, r, id, body, by, rid, nil)
		if err != nil {
			return nil, false, err
		}
		rec, found, err := run(model.Verified(ctx, model.CitationFor(ctx, rid, r.Name, id)), tx, r, id, body, named, by, ifMatch) // the engine binds the request from this mark alone, for this resource, record and principal
		if err != nil || !found {
			return rec, found, err
		}
		created := ""
		if o.Body == model.BodyCreate && id == "" { // a create names no record until it has made one: the request is stamped with it, so that an erase of it finds the request
			created = versionlife.Str(rec, "id")
		}
		return rec, true, Use(ctx, tx, r.Peers[model.ResApprovalRequest], req, by, created)
	}
}

// BindOutside binds the request rid for the action o of r on the record id whose effect runs after tx, at READ COMMITTED (core's outbox actions):
// cur is the record as a View of the caller judged it, never read again here (no SERIALIZABLE transaction reads z0_outbox). In tx it checks rid
// against cur (its version is the row's revision, which never repeats), asks ask with the citation verified (the action's question, which
// counts the votes of rid), and marks rid used. The effect may still find the row changed after this commits: the request is then used with
// nothing done (fail closed).
// Law: OverridePaths.outbox_right_revision
func BindOutside(ctx context.Context, tx model.Tx, o model.Operation, r model.Resource, id string, cur model.Record, rid string, ask func(context.Context) error) error {
	by := model.StampOf(ctx)
	req, err := Check(ctx, tx, o, r, id, model.Record{}, by, rid, cur)
	if err != nil {
		return err
	}
	if err := ask(model.Verified(ctx, model.CitationFor(ctx, rid, r.Name, id))); err != nil {
		return err
	}
	return Use(ctx, tx, r.Peers[model.ResApprovalRequest], req, by, "")
}

// Readable says whether a read of the record id of resource may bind the request rid, which its header cites: rid is open, not past its end,
// and made by this principal (actor, via and kind) for this resource and this record (id "" is a read of the collection, which binds only a
// request with no record), and which operation rid lets run. It marks nothing used. A read that fails it goes on citing nothing, and its answer says nothing about rid.
// Law: ApprovalRequest.never_widens
func Readable(ctx context.Context, tx model.Tx, resource, id, rid string, a model.Actor) (operation string, ok bool) {
	req, found, err := tx.Get(model.ResApprovalRequest, rid)
	if err != nil || !found || a.ID == "" || !holds(ctx, req, resource, id, a.ID, a.Via, a.Kind) {
		return "", false
	}
	return versionlife.Str(req, "operation"), true
}

// Reading is ctx, of an override whose handler asks the rows itself (model.Served.AsksRows), with the request it cites (model.Pending) bound as a get
// binds one: when it is [Readable] in tx for the record of the row. A question asked with it counts the votes; the citation stays pending, and the
// first write of the handler's first Do alone uses it. Any other ctx comes back as it is.
// Law: OverridePaths.owner_asks_what_core_asks
func Reading(ctx context.Context, tx model.Tx, peers map[string]model.Resource) context.Context {
	p := model.PendingFrom(ctx)
	_, kept := peers[model.ResApprovalRequest]
	if p == nil || !kept || p.Op.Action == nil || p.Op.Action.Served == nil || !p.Op.Action.Served.AsksRows {
		return ctx
	}
	if _, ok := Readable(ctx, tx, p.Resource, p.Record, p.ID, model.ActorFrom(ctx)); !ok {
		return ctx
	}
	return model.Verified(ctx, model.CitationFor(ctx, p.ID, p.Resource, p.Record))
}

// holds says the request req is live, open and not past its end, and was made by the principal (actor, via, kind) for this resource and
// record: the test a read and a run both put to the request they cite.
func holds(ctx context.Context, req model.Record, resource, id, actor, via string, kind model.Kind) bool {
	end, err := time.Parse(time.RFC3339Nano, versionlife.Str(req, "expires_at"))
	return model.IsLive(req) && req["status"] == model.RequestOpen && err == nil && end.After(model.AtFrom(ctx)) && versionlife.Str(req, "resource") == resource &&
		versionlife.Str(req, "record_id") == id && versionlife.Str(req, "created_by") == actor && versionlife.Str(req, "created_via") == via &&
		versionlife.Str(req, "created_kind") == string(kind)
}

// Check reads the request rid and the record, raw, and says whether the run o of r on id with body, by by, is the one the request holds; it
// answers the request. cur, when not nil, is the record as the caller read it in another snapshot, which is not read again.
// Law: ApprovalRequest.run_binds
func Check(ctx context.Context, tx model.Tx, o model.Operation, r model.Resource, id string, body model.Record, by model.Stamp, rid string, cur model.Record) (model.Record, error) {
	req, found, err := tx.Get(model.ResApprovalRequest, rid)
	if err != nil {
		return nil, err
	}
	if body == nil {
		body = model.Record{}
	}
	if !found || versionlife.Str(req, "operation") != o.ID || !holds(ctx, req, r.Name, id, by.By, by.Via, by.Kind) || !sameBody(map[string]any(body), req) {
		return nil, model.ErrApprovalRefused
	}
	if id == "" {
		return req, nil
	}
	found = cur != nil
	if !found {
		if cur, found, err = tx.Get(r.Name, id); err != nil { // the state the operation needs: a restore and an erase hold a deleted record, the rest a live one
			return nil, err
		}
	}
	state := found && model.IsLive(cur) == (o.Needs != model.StateDeleted)
	want, _ := req["record_version"].(json.Number)
	if n, perr := want.Int64(); !state || perr != nil || model.Version(cur) != n {
		return nil, model.ErrApprovalRefused
	}
	return req, nil
}

// sameBody says the body of a run is the input the request holds: the members the request keeps as digests (its secrets) are compared by
// the digest of the body's own, the rest as they are.
func sameBody(body map[string]any, req model.Record) bool {
	stored, _ := req["secrets"].(map[string]any)
	if stored == nil {
		stored = map[string]any{}
	}
	sealed, digests := seal(body, slices.Collect(maps.Keys(stored)))
	return versionlife.SameJSON(sealed, req["input"]) && versionlife.SameJSON(digests, stored)
}

// Use marks the request used: a raw write of core, in the transaction of the run, with its outbox rows. created is the id of the record the
// run made (a create's request has none before), which becomes the request's record_id so that the mask of an erase of that record finds it.
func Use(ctx context.Context, tx model.Tx, r model.Resource, old model.Record, by model.Stamp, created string) error {
	rec := model.StampUpdate(old, maps.Clone(old), by)
	rec["status"] = model.RequestUsed
	if created != "" {
		rec["record_id"] = created
	}
	if err := tx.Update(model.ResApprovalRequest, rec); err != nil {
		return err
	}
	return engine.Emit(ctx, tx, r, model.OpUpdate, "", old, rec, by)
}
