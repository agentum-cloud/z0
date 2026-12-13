// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"net/http"

	"github.com/agentum-cloud/z0/internal/model"
)

// ReadBody reads the request body as one JSON object of at most limit bytes and holds it to check (a route's declared fields): it answers
// 413, 415 or 400 itself, a fault of check as the 400 invalid_record of a record with one item for each fault, and reports false then.
func ReadBody(w http.ResponseWriter, req *http.Request, limit int64, check func(model.Record) error) (model.Record, bool) {
	rec, ok := readObject(w, req, limit)
	if !ok {
		return nil, false
	}
	if err := check(rec); err != nil {
		problemWith(w, http.StatusBadRequest, codeInvalidRecord, err.Error(), map[string]any{"errors": errorItems(err, 0, "", "")})
		return nil, false
	}
	return rec, true
}
