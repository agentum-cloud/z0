// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"

	"github.com/agentum-cloud/z0/internal/model"
)

type formKey struct{}

// AsForm marks req as one of a route that takes application/x-www-form-urlencoded (Route.Form): ReadBody then reads that form and no JSON.
func AsForm(req *http.Request) *http.Request {
	return req.WithContext(context.WithValue(req.Context(), formKey{}, true))
}

// ReadBody reads the request body as one JSON object of at most limit bytes (a form, for a request AsForm marked: every member once, a
// text) and holds it to check (a route's declared fields): it answers 413, 415 or 400 itself, a fault of check as the 400 invalid_record
// of a record with one item for each fault, and reports false then (with [AnyOrigin] at a request [AsCross] marked, if the handler has set no
// Access-Control-Allow-Origin).
func ReadBody(w http.ResponseWriter, req *http.Request, limit int64, check func(model.Record) error) (model.Record, bool) {
	if req.Context().Value(crossKey{}) != nil { // a refusal of core at a cross-origin route is readable by the script that sent the body
		// the cap is held by the server's own writer first: past it, the server closes the connection (requestTooLarge), which the wrapper
		// would hide; the reader below passes this one's *http.MaxBytesError through, with the same Limit
		req.Body = http.MaxBytesReader(w, req.Body, limit)
		w = anyOriginOnRefusal{w}
	}
	read := readObject
	if req.Context().Value(formKey{}) != nil {
		read = readForm
	}
	rec, ok := read(w, req, limit)
	if !ok {
		return nil, false
	}
	if err := check(rec); err != nil {
		refuseBody(w, http.StatusBadRequest, model.CodeInvalidRecord, err.Error(), map[string]any{"errors": errorItems(err, 0, "", "")})
		return nil, false
	}
	return rec, true
}

// readForm reads the request body as a form of at most limit bytes: each member once, as the text it carries (a repeated member is a 400,
// as a repeated member of a JSON object is). It answers 400, 413 or 415 itself on failure, never echoing a value.
func readForm(w http.ResponseWriter, req *http.Request, limit int64) (model.Record, bool) {
	if !oneHeader(w, req, "Content-Type") {
		return nil, false
	}
	if mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		refuseBody(w, http.StatusUnsupportedMediaType, model.CodeUnsupportedMedia, "Content-Type must be application/x-www-form-urlencoded", nil)
		return nil, false
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, req.Body, limit))
	if e, ok := errors.AsType[*http.MaxBytesError](err); ok { // e.Limit: a handler may hold the body to less than limit
		refuseBody(w, http.StatusRequestEntityTooLarge, model.CodeBodyTooLarge, fmt.Sprintf("body is larger than %d bytes", e.Limit), nil)
		return nil, false
	}
	vals, perr := url.ParseQuery(string(b))
	if err != nil || perr != nil {
		refuseBody(w, http.StatusBadRequest, model.CodeInvalidBody, "body is not a valid form", nil)
		return nil, false
	}
	rec := model.Record{}
	for k, vs := range vals {
		if len(vs) != 1 {
			refuseBody(w, http.StatusBadRequest, model.CodeInvalidBody, "a form member must be sent once", nil)
			return nil, false
		}
		rec[k] = vs[0]
	}
	return rec, true
}
