// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// rows reads the rows of a query into records (without their Secret fields when hide), up to the one that takes them over model.PageBytes (a page needs no more).
func (t *table) rows(ctx context.Context, q db, hide bool, sql string, args ...any) ([]model.Record, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Record
	size := 0
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		rec := t.r.FromValues(vals)
		if hide { // an answer's page is weighed without its Secret fields
			rec = model.Hide(t.r, rec)
		}
		out = append(out, rec)
		if size += model.RecordSize(out[len(out)-1]); size > model.PageBytes && len(out) > 1 {
			break
		}
	}
	return out, rows.Err()
}

func (tx *pgTx) List(resource string, q model.Query) ([]model.Record, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, err
	}
	var where []string
	var args []any
	arg := func(v any) string { // a value is always a parameter, never part of the SQL text
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if !q.IncludeDeleted {
		where = append(where, model.LiveSQL)
	}
	for _, f := range q.Filters {
		op, ok := model.Cmps[f.Cmp]
		vals := []any{f.Value}
		if op.List {
			vals, _ = f.Value.([]any)
		}
		if !ok || len(vals) == 0 || len(vals) > model.MaxLimit || !t.cols[f.Field] {
			return nil, fmt.Errorf("postgres: cannot filter %q by %q", f.Field, f.Cmp)
		}
		marks := make([]string, len(vals)) // one parameter for each value, not = ANY($1): a generic plan for an array is far slower
		for i, x := range vals {
			v, vok := t.r.ColumnValue(f.Field, x)
			if !vok {
				return nil, fmt.Errorf("postgres: cannot filter %q by %q", f.Field, f.Cmp)
			}
			marks[i] = arg(v)
		}
		rhs := marks[0]
		if op.List {
			rhs = "(" + strings.Join(marks, ", ") + ")"
		}
		where = append(where, `"`+f.Field+`" `+op.SQL+" "+rhs)
	}
	dir, after := "ASC", ">"
	if q.Desc {
		dir, after = "DESC", "<"
	}
	if !t.cols[q.SortField] {
		return nil, fmt.Errorf("postgres: cannot sort by %q", q.SortField)
	}
	if q.After != nil {
		v, ok := t.r.ColumnValue(q.SortField, q.After.Value)
		id, idok := model.UUIDBytes(q.After.ID)
		if !ok || !idok {
			return nil, fmt.Errorf("postgres: the position does not fit the sort")
		}
		where = append(where, fmt.Sprintf(`("%s", "id") %s (%s, %s)`, q.SortField, after, arg(v), arg(id)))
	}
	sql := t.sel
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	sql += fmt.Sprintf(` ORDER BY "%s" %s, "id" %s LIMIT %s`, q.SortField, dir, dir, arg(q.Limit))
	recs, err := t.rows(tx.ctx, tx.q, q.Answer, sql, args...)
	if recs == nil {
		recs = []model.Record{}
	}
	return recs, err
}
