// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package approval holds the Hooks of core's two approval resources: the request to run one operation once, and the votes on it. The
// Hooks stamp what the request is about (its resource, the version of its record, its authors) and keep one live vote for each account.
package approval

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The two resources, and the one status a request is voted on in.
const (
	ResRequest = "approval_request"
	ResVote    = "approval"
	Open       = "open"
)

// The codes of the faults of the two Hooks.
const (
	codeUnknownOperation = "unknown_operation"
	codeNoTarget         = "no_target"
	codeNoInput          = "no_input"
	codeInPast           = "in_past"
	codeClosed           = "request_closed"
	codeOneVote          = "one_vote"
)

type operation struct {
	model.Operation
	res model.Resource
}

// catalogue is the writes of the app by operationId, and its resources by name.
type catalogue struct {
	ops map[string]operation
	res map[string]model.Resource
}

// Hooks is rs with the Hook of each approval resource; every other resource is left as it is. The writes it names are those of rs.
func Hooks(rs []model.Resource) []model.Resource {
	c := catalogue{ops: map[string]operation{}, res: map[string]model.Resource{}}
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
		case ResRequest:
			out[i].Hook = c.request
		case ResVote:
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
		return fault("/operation", codeUnknownOperation, "no write of the app has this operationId")
	}
	if rec["status"] != Open { // core alone writes used, and a request is made open
		return fault("/status", model.CodeGenerated, "a request is made open: cancel and the run change it")
	}
	rec["resource"] = op.res.Name
	if err := target(ctx, op, rec); err != nil {
		return err
	}
	authors := account(req.Actor, req.Via)
	more, err := c.input(ctx, op, rec)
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
		return fault("/expires_at", codeInPast, "expires_at must be after now")
	}
	return nil
}

// target reads the record the operation acts on as the requester's own get shows it (a record the requester cannot read is answered as
// one that is not there), and stamps its version, read raw: a mask of the table must not hide it.
func target(ctx context.Context, op operation, rec map[string]any) error {
	if _, ok := rec["record_id"]; !ok {
		rec["record_id"] = nil // so that the pointer of a fault names a member
	}
	id, has := rec["record_id"].(string)
	if op.On == model.OnCollection {
		if has {
			return fault("/record_id", codeNoTarget, op.ID+" acts on a collection: it has no record")
		}
		return nil
	}
	if !has || id == "" {
		return fault("/record_id", model.CodeRequired, op.ID+" acts on a record: record_id is required")
	}
	unknown := fault("/record_id", model.CodeUnknownReference, "no such record")
	if _, ok := model.UUIDBytes(id); !ok {
		return unknown
	}
	if _, found, err := model.GetterFrom(ctx)(ctx, op.res.Name, id); err != nil || !found {
		return orElse(err, unknown)
	}
	cur, found, err := model.ReaderFrom(ctx).Get(op.res.Name, id)
	if err != nil || !found {
		return orElse(err, unknown)
	}
	rec["record_version"] = json.Number(strconv.FormatInt(model.Version(cur), 10))
	return nil
}

func orElse(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

// input prepares the body the run must send the way the engine prepares the body of the operation, and stores that form. It returns the ids
// of the makers of the records of an Immutable resource that an edge of the input names; a record named that is not stored is refused.
func (c catalogue) input(ctx context.Context, op operation, rec map[string]any) ([]string, error) {
	in, isObject := rec["input"].(map[string]any)
	if !isObject {
		return nil, fault("/input", model.CodeWrongType, "input must be an object")
	}
	body := model.CloneRecord(in)
	switch op.Body {
	case model.BodyCreate, model.BodyRecord, model.BodyPatch, model.BodyMove:
		if err := engine.PrepareBody(op.res, op.Body, body); err != nil {
			return nil, underInput(rec, err)
		}
		if op.Body == model.BodyPatch || op.Body == model.BodyMove {
			for k := range body { // a patch is checked after it is merged: a name that is no field is known now
				if _, ok := op.res.Field(k); !ok {
					return nil, fault("/input/"+k, model.CodeUnknownField, "unknown field")
				}
			}
		}
	default:
		if len(body) > 0 {
			return nil, fault("/input", codeNoInput, op.ID+" takes no body")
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
		row, found, err := model.ReaderFrom(ctx).Get(f.Target, id)
		if err != nil || !found {
			return nil, orElse(err, unknown)
		}
		if c.res[f.Target].Immutable {
			makers = append(makers, account(versionlife.Str(row, "created_by"), versionlife.Str(row, "created_via"))...)
		}
	}
	rec["input"] = map[string]any(body)
	return makers, nil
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
	if _, ok := model.UUIDBytes(id); !ok {
		return unknown
	}
	r, found, err := model.ReaderFrom(ctx).Get(ResRequest, id)
	if err != nil || !found {
		return orElse(err, unknown)
	}
	closed := fault("/approval_request_id", codeClosed, "the request is used, cancelled or past its end")
	if r["status"] != Open {
		return closed
	}
	if req.Op == model.OpDelete {
		return nil
	}
	if end, err := time.Parse(time.RFC3339Nano, versionlife.Str(r, "expires_at")); err != nil || !end.After(req.At) {
		return closed
	}
	mine := account(req.Actor, req.Via)
	votes, err := model.ReaderFrom(ctx).List(ResVote, model.MaxLimit, model.CondEq("approval_request_id", id))
	if err != nil {
		return err
	}
	for _, v := range votes {
		if meets(mine, account(versionlife.Str(v, "created_by"), versionlife.Str(v, "created_via"))) {
			return fault("/approval_request_id", codeOneVote, "this account has a live vote on the request: withdraw it first")
		}
	}
	rec["by_author"] = meets(mine, idsOf(r["authors"]))
	return nil
}
