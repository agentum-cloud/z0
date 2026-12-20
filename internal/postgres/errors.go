// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/jackc/pgx/v5/pgconn"
)

// fail turns the violation of a unique index into the ConflictError of its field or fields, and a CHECK or a RAISE EXCEPTION of the
// app into a DatabaseRefusal. The error keeps the database's, so the retry rule in run still sees its code.
func (t *table) fail(err error) error {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23505" {
		if cols, ok := t.unique[pe.ConstraintName]; ok {
			return model.Conflict(cols, err)
		}
	}
	return refusal(err)
}

// refuse is refusal for the error of a whole transaction: a unique index or an exclusion constraint of the store that the database
// checked at COMMIT (a deferred tuple, 23P01; or 23505) is the ConflictError of its columns, as fail makes it of a statement's.
func (s *Store) refuse(err error) error {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && (pe.Code == "23505" || pe.Code == "23P01") {
		if cols, ok := s.unique[pe.ConstraintName]; ok {
			return model.Conflict(cols, err)
		}
	}
	return refusal(err)
}

// stillNamed is refusal for the error of an erase: a foreign key (23503) that still names the row is model.ErrStillNamed, the
// error keeps the database's.
func stillNamed(err error) error {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "23503" {
		return fmt.Errorf("%w: %w", model.ErrStillNamed, err)
	}
	return refusal(err)
}

// Refusal is refusal for the error of a module's own transaction (z0.Serializable): the same mapping as core's writes get, so a module reads a
// plugin's rule by its code and never by its text. An error of contention or of an unknown outcome is left as it is by refusal itself: it
// wraps a 40001, a 40P01, a FATAL or a class 08 error, none of which it maps.
func Refusal(err error) error { return refusal(err) }

// refusal turns the RAISE of model.SQLStateLastOwner into model.ErrLastOwner (the one code of the class Z0 core keeps: the write would leave
// the owners with no live member), a RAISE EXCEPTION (P0001) of the app's trigger or function, a RAISE of a plugin's rule with an SQLSTATE of the class Z0 (its
// code kept), a CHECK (23514) or a number out of range (22003), into a DatabaseRefusal, and an exclusion
// violation (23P01) into the ConflictError of its constraint; any other error is returned as it is, so the retry classes (40001, 40P01,
// 23505) are never mapped here, and a 23P01 only when run has retried it (the error keeps the database's, so run still sees it). run calls it on the error of a whole
// transaction too, for a rule that refuses at COMMIT (a deferred constraint trigger). Never pe.Detail or pe.Where: for a 23514 Detail is
// "Failing row contains (...)", every column, a Secret too.
func refusal(err error) error {
	if _, ok := errors.AsType[*model.DatabaseRefusal](err); ok {
		return err
	}
	pe, ok := errors.AsType[*pgconn.PgError](err)
	switch {
	case !ok:
	case pe.Code == "P0001": // the author's own words
		return &model.DatabaseRefusal{Msg: pe.Message, Err: err}
	case pe.Code == model.SQLStateLastOwner: // after the rows: they allowed the write, and its statement met the rule
		return fmt.Errorf("%w: %w", model.ErrLastOwner, err)
	case strings.HasPrefix(pe.Code, "Z0"): // a plugin's rule (Plugin.SQL): its words and its code
		return &model.DatabaseRefusal{Msg: pe.Message, Code: pe.Code, Err: err}
	case pe.Code == "23514": // the name of the constraint; one with none (a RAISE with that ERRCODE) has the author's message
		return &model.DatabaseRefusal{Msg: cmp.Or(pe.ConstraintName, pe.Message), Err: err}
	case pe.Code == "22003": // a number past its column (a generated total past bigint or numeric(p,s)): fixed words, since PostgreSQL's
		// quote the value of a cast of text ('99…9'::bigint in an app's trigger), which may be a row's
		return &model.DatabaseRefusal{Msg: OutOfRange, Err: err}
	case pe.Code == "23P01": // an exclusion constraint of the app, still there after the retry: a clash like a unique index's, named by the constraint
		return model.Conflict([]string{cmp.Or(pe.ConstraintName, pe.TableName, "record")}, err)
	}
	return err
}

// OutOfRange is the words of the refusal of a number out of range of its column (SQLSTATE 22003): they hold no value.
const OutOfRange = "a number is out of range of its column"
