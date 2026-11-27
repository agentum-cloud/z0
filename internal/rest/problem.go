// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"

	"github.com/agentum-cloud/z0/internal/model"
)

// Every error z0 answers with is an RFC 9457 problem. Its status says the class
// of the failure, and its code says which failure, in words that do not change:
// a client can branch on the code, where the detail is a sentence for a person.
const (
	codeNoSuchPath         = "no_such_path"          // a path no resource has
	codeMethodNotAllowed   = "method_not_allowed"    // a method the path does not take
	codeInvalidQuery       = "invalid_query"         // a query parameter that is unknown, repeated or has a bad value
	codeInvalidHeader      = "invalid_header"        // an If-Match or an Idempotency-Key that cannot be used
	codeUnsupportedMedia   = "unsupported_media"     // a body that is not JSON
	codeBodyTooLarge       = "body_too_large"        // a body over the limit
	codeNotAcceptable      = "not_acceptable"        // an Accept that names nothing the address can answer
	codeInvalidBody        = "invalid_body"          // a body that is not one JSON object
	codeInvalidRecord      = "invalid_record"        // a record whose fields do not pass their checks
	codeInvalidBatch       = "invalid_batch"         // a batch that is not made as a batch is
	codeInvalidOperation   = "invalid_operation"     // one operation of a batch that is not valid
	codeNotFound           = "not_found"             // a record that is not there (or is deleted)
	codePreconditionFailed = "precondition_failed"   // an If-Match that is not the version of the record
	codePreconditionNeeded = "precondition_required" // a write with no If-Match, or with *
	codeUniqueConflict     = "unique_conflict"       // a value that a Unique field already has
	codeContention         = "contention"            // writes that kept clashing; try again
	codeOutcomeUnknown     = "outcome_unknown"       // a write whose COMMIT was lost: it may or may not have happened
	codeKeyReused          = "key_reused"            // an Idempotency-Key used with a different request
	codeInvalidHost        = "invalid_host"          // a Host that is not the machine's own, on a loopback address
	codeInvalidOrigin      = "invalid_origin"        // a write a browser sent from another origin
	codeInternal           = "internal_error"        // the server's own fault
)

// problemCodes lists the codes, for the OpenAPI document.
var problemCodes = []string{codeNoSuchPath, codeMethodNotAllowed, codeInvalidQuery, codeInvalidHeader, codeUnsupportedMedia, codeBodyTooLarge, codeNotAcceptable,
	codeInvalidBody, codeInvalidRecord, codeInvalidBatch, codeInvalidOperation, codeNotFound, codePreconditionFailed, codePreconditionNeeded,
	codeUniqueConflict, codeContention, codeOutcomeUnknown, codeKeyReused, codeInvalidHost, codeInvalidOrigin, codeInternal}

// fieldError is one fault of a record: field is a JSON Pointer (RFC 6901) to the
// member at fault, code says which fault, detail is a sentence for a person.
type fieldError struct{ field, code, detail string }

// invalid is a request the data cannot take, such as a record that fails its
// checks. The handler answers it with 400, and errs say every fault at once.
type invalid struct {
	msg  string
	errs []fieldError
}

func (e *invalid) Error() string { return e.msg }

// newInvalid makes the error of a record from its faults (at least one): the detail
// is the sentence of the only fault, or the number of them.
func newInvalid(errs []fieldError) *invalid {
	msg := errs[0].detail
	if len(errs) > 1 {
		msg = fmt.Sprintf("%d fields are invalid; see errors", len(errs))
	}
	return &invalid{msg, errs}
}

// errorItems is the errors member of the problem for err: one item for each fault of a
// record and for a Unique field that is taken, with the index of the operation
// when it came from a batch; an item has a status only then.
func errorItems(err error, status int, code, detail string) []map[string]any {
	index := -1
	if ie, ok := errors.AsType[*itemError](err); ok {
		index, err = ie.index, ie.err
	}
	item := func(field, code, detail string) map[string]any {
		it := map[string]any{"code": code, "detail": detail}
		if field != "" {
			it["field"] = field
		}
		if index >= 0 {
			it["index"], it["status"] = index, status
		}
		return it
	}
	var inv *invalid
	var ce *model.ConflictError
	switch {
	case errors.As(err, &inv) && len(inv.errs) > 0:
		var items []map[string]any
		for _, fe := range inv.errs {
			items = append(items, item(fe.field, fe.code, fe.detail))
		}
		return items
	case errors.As(err, &ce):
		return []map[string]any{item("/"+ce.Field, code, detail)}
	case index >= 0:
		return []map[string]any{item("", code, detail)}
	}
	return nil
}

// problem answers with a problem document: the status, its title, the code of the
// failure and a sentence for a person.
// ponytail: no type or instance members; the code is what a client branches on.
func problem(w http.ResponseWriter, status int, code, detail string) {
	problemWith(w, status, code, detail, nil)
}

// problemWith adds extension members (RFC 9457 §3.2), such as the errors of a batch.
func problemWith(w http.ResponseWriter, status int, code, detail string, extra map[string]any) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	p := map[string]any{"status": status, "title": http.StatusText(status), "code": code, "detail": detail}
	maps.Copy(p, extra)
	_ = json.NewEncoder(w).Encode(p)
}

// errMissing says an operation named a record that is not there.
var errMissing = errors.New("z0: no such record")

// problemFor is the answer an error of a write stands for; known is false for an
// error that is the server's own.
func problemFor(err error) (status int, code, detail string, known bool) {
	var inv *invalid
	var ce *model.ConflictError
	switch {
	case err == nil:
	case errors.Is(err, model.ErrPreconditionFailed):
		return http.StatusPreconditionFailed, codePreconditionFailed, "the record changed since the If-Match version; fetch it again", true
	case errors.Is(err, errKeyReused):
		return http.StatusUnprocessableEntity, codeKeyReused, "this Idempotency-Key was used with a different request", true
	case errors.As(err, &ce):
		return http.StatusConflict, codeUniqueConflict, fmt.Sprintf("a record with this %s already exists", ce.Field), true
	case errors.Is(err, model.ErrContention):
		return http.StatusConflict, codeContention, "the record kept changing; try again", true
	case errors.Is(err, model.ErrOutcomeUnknown):
		return http.StatusServiceUnavailable, codeOutcomeUnknown, "the connection was lost while the write was committed, so it may or may not have happened; read the record, or send the request again with the same Idempotency-Key", true
	case errors.Is(err, errMissing):
		return http.StatusNotFound, codeNotFound, "not found", true
	case errors.As(err, &inv):
		return http.StatusBadRequest, codeInvalidRecord, inv.msg, true
	}
	return 0, "", "", false
}
