// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// ColumnSQL is e, a value bound over one record of r (condition.RecordValue), as the expression of a STORED generated column of r's table:
// the twins of a filter (Store.expr), each literal written in the text and each column of the row named bare. Where e cannot be computed the
// column is NULL. It reads no database: e holds no read of records.
// Law: Builtins.compile_faithful
func ColumnSQL(r model.Resource, e *model.Expr) (string, error) {
	arg, failed := inlined()
	v, ok, err := (&Store{}).expr(e, bare(r), arg, &laterals{})
	if err = errors.Join(err, *failed); err != nil {
		return "", err
	}
	if ok != "TRUE" {
		v = "CASE WHEN " + ok + " THEN " + v + " END"
	}
	return v, nil
}

// CheckSQL is ws, the scope of a condition bound over one record of r (condition.RecordNode), as the expression of a CHECK constraint of r's
// table, written as ColumnSQL writes a value.
func CheckSQL(r model.Resource, ws []model.Where) (string, error) {
	arg, failed := inlined()
	t := bare(r)
	parts, err := (&Store{}).conds(t, "", t, ws, arg, &laterals{}, false)
	if err = errors.Join(err, *failed); err != nil {
		return "", err
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("postgres: a CHECK of %s tests nothing", r.Name)
	}
	return strings.Join(parts, " AND "), nil
}

// bare is the table of r as a statement of DDL names it: its columns, and no name, so each column is bare.
func bare(r model.Resource) *table {
	t := &table{r: r, cols: map[string]bool{}}
	for _, c := range r.Columns() {
		t.cols[c.Name] = true
	}
	return t
}

// inlined is the arg of a statement of DDL, which takes no parameter: each value written as a literal of SQL, a text quoted with its quotes
// doubled (standard_conforming_strings: a backslash is a letter; the grammar refuses U+0000 in a text). failed is the first value it cannot write.
func inlined() (arg func(any) string, failed *error) {
	failed = new(error)
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return func(v any) string {
		switch x := v.(type) {
		case string:
			return quote(x)
		case int64:
			return strconv.FormatInt(x, 10)
		case bool:
			return strconv.FormatBool(x)
		case time.Time:
			return quote(x.UTC().Format(time.RFC3339Nano))
		case [16]byte:
			return quote(model.UUIDText(x))
		case netip.Prefix:
			return quote(x.String())
		}
		if *failed == nil {
			*failed = fmt.Errorf("postgres: %v cannot be written in a statement", v)
		}
		return "NULL"
	}, failed
}
