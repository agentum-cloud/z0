package z0

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// Every error z0 answers with is an RFC 9457 problem. Its status says the class
// of the failure, and its code says which failure, in words that do not change:
// a client can branch on the code, where the detail is a sentence for a person.
const (
	codeNoSuchPath         = "no_such_path"        // a path no resource has
	codeMethodNotAllowed   = "method_not_allowed"  // a method the path does not take
	codeInvalidQuery       = "invalid_query"       // a query parameter that is unknown, repeated or has a bad value
	codeInvalidHeader      = "invalid_header"      // an If-Match or an Idempotency-Key that cannot be used
	codeUnsupportedMedia   = "unsupported_media"   // a body that is not JSON
	codeInvalidBody        = "invalid_body"        // a body that is not one JSON object
	codeInvalidRecord      = "invalid_record"      // a record whose fields do not pass their checks
	codeInvalidBatch       = "invalid_batch"       // a batch that is not made as a batch is
	codeInvalidOperation   = "invalid_operation"   // one operation of a batch that is not valid
	codeNotFound           = "not_found"           // a record that is not there (or is deleted)
	codePreconditionFailed = "precondition_failed" // an If-Match that is not the version of the record
	codeUniqueConflict     = "unique_conflict"     // a value that a Unique field already has
	codeContention         = "contention"          // writes that kept clashing; try again
	codeKeyReused          = "key_reused"          // an Idempotency-Key used with a different request
	codeInternal           = "internal_error"      // the server's own fault
)

// problemCodes lists the codes, for the OpenAPI document.
var problemCodes = []string{codeNoSuchPath, codeMethodNotAllowed, codeInvalidQuery, codeInvalidHeader, codeUnsupportedMedia,
	codeInvalidBody, codeInvalidRecord, codeInvalidBatch, codeInvalidOperation, codeNotFound, codePreconditionFailed,
	codeUniqueConflict, codeContention, codeKeyReused, codeInternal}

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
	for k, v := range extra {
		p[k] = v
	}
	_ = json.NewEncoder(w).Encode(p)
}

// errMissing says an operation named a record that is not there.
var errMissing = errors.New("z0: no such record")

// problemFor is the answer an error of a write stands for; known is false for an
// error that is the server's own.
func problemFor(err error) (status int, code, detail string, known bool) {
	var inv *invalid
	var ce *ConflictError
	switch {
	case err == nil:
	case errors.Is(err, errPreconditionFailed):
		return http.StatusPreconditionFailed, codePreconditionFailed, "the record changed since the If-Match version; fetch it again", true
	case errors.Is(err, errKeyReused):
		return http.StatusUnprocessableEntity, codeKeyReused, "this Idempotency-Key was used with a different request", true
	case errors.As(err, &ce):
		return http.StatusConflict, codeUniqueConflict, fmt.Sprintf("a record with this %s already exists", ce.Field), true
	case errors.Is(err, ErrContention):
		return http.StatusConflict, codeContention, "the record kept changing; try again", true
	case errors.Is(err, errMissing):
		return http.StatusNotFound, codeNotFound, "not found", true
	case errors.As(err, &inv):
		return http.StatusBadRequest, codeInvalidRecord, inv.msg, true
	}
	return 0, "", "", false
}
