// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
)

// A request may cite an approval_request: the one the client names in the header Approval-Request (REST), or in the member approval_request
// of an operation of a batch. The citation is the id only and binds nothing: internal/approval checks it against the write and marks it used
// (or, for a read, checks it read-only) and only then marks it Verified, and a table of permissions reads that as $request.approval_request.

// ResApprovalRequest is the resource of the approval requests, and ApprovalOpen the status of one that can still be voted on and run: the
// two words that internal/approval and the hand-over of internal/decision (a layer apart) both spell.
const (
	ResApprovalRequest = "approval_request"
	ApprovalOpen       = "open"
)

type citeKey struct{}

// Cite is ctx with the approval_request id cited; "" cites none (a batch operation that names none clears the one of its request).
func Cite(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, citeKey{}, id)
}

// CitationFrom is the approval_request id ctx cites, "" for none.
func CitationFrom(ctx context.Context) string {
	id, _ := ctx.Value(citeKey{}).(string)
	return id
}

type verifiedKey struct{}

// Citation is an approval_request that internal/approval checked, and what it was checked for: the resource, the record ("" for an
// operation on a collection) and the principal (actor, via, kind) of the run or the read. A question for another resource or another
// principal, which a hook may ask in the same context, is none of these, so the request binds nothing there.
type Citation struct {
	ID, Resource, Record string
	Actor, Via           string
	Kind                 Kind
}

// CitationFor is the citation of the request id for resource and record, for the principal ctx acts as.
func CitationFor(ctx context.Context, id, resource, record string) Citation {
	a := ActorFrom(ctx)
	return Citation{ID: id, Resource: resource, Record: record, Actor: a.ID, Via: a.Via, Kind: a.Kind}
}

// Verified is ctx with c marked as checked for this request. Only internal/approval sets it (after the check of a write, or the read-only
// check of a read): the engine binds $request.approval_request from this mark alone, never from the header.
func Verified(ctx context.Context, c Citation) context.Context {
	return context.WithValue(ctx, verifiedKey{}, c)
}

// VerifiedFrom is the citation ctx carries as checked, the zero Citation for none.
func VerifiedFrom(ctx context.Context) Citation {
	c, _ := ctx.Value(verifiedKey{}).(Citation)
	return c
}

// Bind is req with the request of c bound, only when req is a client's own request (no Outer: a write a Hook makes binds none) for the
// resource and the principal c was checked for.
// Law: ApprovalRequest.never_widens
func (c Citation) Bind(req Request) Request {
	if c.ID != "" && req.Outer == nil && req.Resource == c.Resource && req.Actor == c.Actor && req.Via == c.Via && req.Kind == c.Kind {
		req.Approval, req.approvalRec = c.ID, c.Record
	}
	return req
}

// OfRecord is req with no citation when it names another record (by its Old or New) than the one the citation was checked for. It is a
// function and not a method, so that the public Request has no new name. A citation of a collection operation (a create: no record) binds
// no question about a stored record, one that has an Old with an id.
func OfRecord(req Request) Request {
	if req.approvalRec == "" {
		if id, _ := req.Old["id"].(string); id != "" {
			req.Approval = ""
		}
		return req
	}
	for _, rec := range []map[string]any{req.Old, req.New} {
		if id, _ := rec["id"].(string); id != "" && id != req.approvalRec {
			req.Approval = ""
		}
	}
	return req
}

// Pending is the citation of an override (a row a module serves itself): the request ID it cites, the row (Op) and the record it was cited
// for. Only core makes one (internal/rest, for the route, an MCP run and a /batch item alike); the first z0.Do of the override's handler
// takes it (Take) and binds it to its first write, which must be the row's own as the request's own principal. Every later Do cites nothing.
// Law: OverridePaths.binds_row_write_only
type Pending struct {
	ID       string
	Op       Operation
	Resource string
	Record   string
	taken    atomic.Bool
}

// Take says this call is the first to take p: true once, false after.
func (p *Pending) Take() bool { return p != nil && p.taken.CompareAndSwap(false, true) }

type pendingKey struct{}

// WithPending is ctx carrying p for the handler of an override.
func WithPending(ctx context.Context, p *Pending) context.Context {
	return context.WithValue(ctx, pendingKey{}, p)
}

// PendingFrom is the Pending ctx carries, nil for none.
func PendingFrom(ctx context.Context) *Pending {
	p, _ := ctx.Value(pendingKey{}).(*Pending)
	return p
}

// OpenTx is the transaction of a /batch, open while the handler of one of its override items runs: a z0.Do of that handler runs on it
// (never on a second transaction, which would neither roll back with the batch nor see its writes). Use runs one Do at a time; once the
// item's handler has returned the transaction is closed to it, so a Do the handler left running later is refused.
// Law: OverridePaths.batch_one_isolation
type OpenTx struct {
	mu     sync.Mutex
	tx     Tx
	closed bool
}

// NewOpenTx is tx, open to the handler of one item.
func NewOpenTx(tx Tx) *OpenTx { return &OpenTx{tx: tx} }

// Use runs fn on the transaction, unless it is closed.
func (o *OpenTx) Use(fn func(Tx) error) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return errors.New("z0.Do: the batch item this Do belongs to has ended")
	}
	return fn(o.tx)
}

// Close ends the item: every later Use is refused.
func (o *OpenTx) Close() {
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
}

type openTxKey struct{}

// WithOpenTx is ctx whose z0.Do runs on o.
func WithOpenTx(ctx context.Context, o *OpenTx) context.Context {
	return context.WithValue(ctx, openTxKey{}, o)
}

// OpenTxFrom is the OpenTx ctx carries, nil for none.
func OpenTxFrom(ctx context.Context) *OpenTx {
	o, _ := ctx.Value(openTxKey{}).(*OpenTx)
	return o
}

// CodeApprovalRefused is the code of the 409 a write that cites a request answers when the request does not allow this run: it is not open or
// past its end, is for another operation, record, version, body or principal, or is not there.
const CodeApprovalRefused = "approval_refused"

// TextApprovalRefused is the detail of that answer. It names nothing: a request that is another's, one that is not there and one that does
// not fit the run are answered alike.
const TextApprovalRefused = "the approval request cited does not allow this run"

// ErrApprovalRefused is what a write that cites a request answers when the request does not allow this run (CodeApprovalRefused).
var ErrApprovalRefused = errors.New(TextApprovalRefused)
