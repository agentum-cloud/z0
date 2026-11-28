// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgconn"
)

// fail turns the violation of a unique index into the ConflictError of its
// field. The error keeps the database's, so the retry rule in run still sees 23505.
func (t *table) fail(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		if field, ok := t.unique[pe.ConstraintName]; ok {
			return &model.ConflictError{Field: field, Err: err}
		}
	}
	return err
}
