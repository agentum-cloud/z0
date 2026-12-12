// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
)

// A request may cite an approval_request: the one the client names in the header Approval-Request (REST), or in the member approval_request
// of an operation of a batch. The citation is the id only and binds nothing: internal/approval checks it against the write and marks it used
// (or, for a read, checks it read-only) and only then marks it Verified, and a table of permissions reads that as $request.approval_request.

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

// Verified is ctx with the approval_request id marked as checked for this request. Only internal/approval sets it (after the check of a
// write, or the read-only check of a read): the engine binds $request.approval_request from this mark alone, never from the header.
func Verified(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, verifiedKey{}, id)
}

// VerifiedFrom is the approval_request id ctx carries as checked, "" for none.
func VerifiedFrom(ctx context.Context) string {
	id, _ := ctx.Value(verifiedKey{}).(string)
	return id
}

// CodeApprovalRefused is the code of the 409 a write that cites a request answers when the request does not allow this run: it is not open or
// past its end, is for another operation, record, version, body or principal, or is not there.
const CodeApprovalRefused = "approval_refused"

// TextApprovalRefused is the detail of that answer. It names nothing: a request that is another's, one that is not there and one that does
// not fit the run are answered alike.
const TextApprovalRefused = "the approval request cited does not allow this run"

// ErrApprovalRefused is what a write that cites a request answers when the request does not allow this run (CodeApprovalRefused).
var ErrApprovalRefused = errors.New(TextApprovalRefused)
