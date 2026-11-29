// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgconn"
)

// fail turns the violation of a unique index into the ConflictError of its field or fields, and a CHECK or a RAISE EXCEPTION of the
// app into a DatabaseRefusal. The error keeps the database's, so the retry rule in run still sees its code.
func (t *table) fail(err error) error {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		return err
	}
	switch pe.Code { // never pe.Detail or pe.Where: for a 23514 Detail is "Failing row contains (...)", every column, a Secret too
	case "23505":
		if cols, ok := t.unique[pe.ConstraintName]; ok {
			return model.Conflict(cols, err)
		}
	case "P0001": // RAISE EXCEPTION in a trigger or function of the app: the author's own words
		return &model.DatabaseRefusal{Msg: pe.Message, Err: err}
	case "23514":
		return &model.DatabaseRefusal{Msg: pe.ConstraintName, Err: err}
	}
	return err
}
