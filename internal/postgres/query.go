// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0/internal/model"
)

// tooMany refuses a statement that binds more parameters than PostgreSQL takes, before it is sent: the protocol's own error says no count.
func tooMany(args []any) error {
	if len(args) > model.MaxParameters {
		return &model.TooManyParameters{N: len(args)}
	}
	return nil
}

// rows reads the rows of a query into records (without their Secret fields when hide), up to the one that takes them over model.PageBytes (a page needs no more).
// open says the sealed values are opened (t.record); else they are left out. The query's last columns are one boolean for each of masked,
// whether that field is shown: a hidden field is left out of its record (the query selected it as NULL), so the page is weighed as masked.
func (t *table) rows(ctx context.Context, q db, hide, open bool, masked []string, sql string, args ...any) ([]model.Record, error) {
	if err := tooMany(args); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return t.read(rows, hide, open, masked)
}

// read is rows of the rows of a query already sent (a statement of a batch: UpdateAll), and closes them.
func (t *table) read(rows pgx.Rows, hide, open bool, masked []string) ([]model.Record, error) {
	defer rows.Close()
	var out []model.Record
	size := 0
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		shown := vals[len(vals)-len(masked):]
		rec, err := t.record(vals[:len(vals)-len(masked)], open && !hide)
		if err != nil {
			return nil, err
		}
		if hide { // an answer's page is weighed without its Secret fields
			rec = model.Hide(t.r, rec)
		}
		for i, name := range masked {
			if shown[i] != true {
				delete(rec, name)
			}
		}
		out = append(out, rec)
		size += model.RecordSize(rec)
		if size > model.PageBytes && len(out) > 1 {
			break
		}
	}
	return out, rows.Err()
}

// conds is the SQL of the filters fs of the table t, one condition for each, to be ANDed. alias names t in a subquery ("" for the
// table of the list itself, whose columns are unqualified); root is the record judged, which an ExprOuter reads at any depth, nil when
// there is none; n numbers the aliases of the query. A leaf names a column of t; an Any is (a OR b) and FALSE for none, an All is
// (a AND b) and TRUE for none. A comparison with an expression is exprCond.
func (s *Store) conds(t *table, alias string, root *table, fs []model.Where, arg func(any) string, n *laterals, inTree bool) ([]string, error) {
	var out []string
	for _, f := range fs {
		if f.Left != nil || model.HasExpr(f.Value) {
			c, err := s.exprCond(t, alias, root, f, arg, n, inTree)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
			continue
		}
		switch f.Cmp {
		case model.Any, model.All:
			parts, err := s.conds(t, alias, root, f.Sub, arg, n, true)
			if err != nil {
				return nil, err
			}
			sep, none := " OR ", "FALSE"
			if f.Cmp == model.All {
				sep, none = " AND ", "TRUE"
			}
			if len(parts) == 0 {
				out = append(out, none)
			} else {
				out = append(out, "("+strings.Join(parts, sep)+")")
			}
			continue
		case model.Not: // Kleene's NOT: a NULL stays NULL, and a set operator has no complement atom
			if len(f.Sub) != 1 {
				return nil, fmt.Errorf("postgres: a Not has %d conditions, want 1", len(f.Sub))
			}
			a, err := s.conds(t, alias, root, f.Sub, arg, n, true)
			if err != nil {
				return nil, err
			}
			out = append(out, "(NOT ("+a[0]+"))")
			continue
		case model.Unless:
			if len(f.Sub) != 2 {
				return nil, fmt.Errorf("postgres: an Unless has %d sides, want 2", len(f.Sub))
			}
			a, err := s.conds(t, alias, root, f.Sub[:1], arg, n, true)
			if err != nil {
				return nil, err
			}
			d, err := s.conds(t, alias, root, f.Sub[1:], arg, n, true)
			if err != nil {
				return nil, err
			}
			out = append(out, "((("+a[0]+") IS TRUE) AND (("+d[0]+") IS FALSE))") // two-valued: a Not over an Unless never sees NULL
			continue
		case model.Null:
			out = append(out, "NULL")
			continue
		}
		c, err := leaf(t, alias, f, arg, inTree)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// params makes the placeholder of a value and keeps the value in args: a value is always a parameter, never part of the SQL text.
func params(args *[]any) func(any) string {
	return func(v any) string {
		*args = append(*args, v)
		return fmt.Sprintf("$%d", len(*args))
	}
}

// likeEscaper writes \, % and _ as letters of a LIKE pattern whose ESCAPE is \: in one pass, so a backslash is never escaped twice.
// Law: Contains.contains_like
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// likeContains is the pattern of the values that hold the folded text s: s as letters, with a % on each side.
func likeContains(s string) string { return "%" + likeEscaper.Replace(s) + "%" }

// leaf is the SQL of a comparison of one column of t.
func leaf(t *table, alias string, f model.Where, arg func(any) string, inTree bool) (string, error) {
	col := `"` + f.Field + `"`
	if alias != "" {
		col = alias + "." + col
	}
	cannot := fmt.Errorf("postgres: cannot filter %q by %q", f.Field, f.Cmp)
	if f.Cmp == model.IsNull || f.Cmp == model.NotNull {
		if !t.cols[f.Field] {
			return "", cannot
		}
		sql := " IS NULL"
		if f.Cmp == model.NotNull {
			sql = " IS NOT NULL"
		}
		return col + sql, nil
	}
	if f.Cmp == model.Contains { // the folded column of the field: the same text, folded by the same function, when the field was written
		want, _ := f.Value.(string)
		fold := f.Field + model.FoldSuffix
		if want == "" || !t.r.IsFoldColumn(fold) || !t.cols[fold] {
			return "", cannot
		}
		fcol := `"` + fold + `"`
		if alias != "" {
			fcol = alias + "." + fcol
		}
		return fcol + ` LIKE ` + arg(likeContains(want)) + ` ESCAPE '\'`, nil
	}
	base, neg := f.Cmp.Base()
	op, ok := model.Cmps[base]
	vals := []any{f.Value}
	if op.List {
		vals, _ = f.Value.([]any)
	}
	if ok && op.List && len(vals) == 0 && inTree && t.cols[f.Field] { // an empty In is FALSE inside a tree (at the top it is a mistake of the caller), an empty NotIn TRUE
		return map[bool]string{false: "FALSE", true: "TRUE"}[neg], nil
	}
	if !ok || len(vals) == 0 || len(vals) > model.MaxIn || !t.cols[f.Field] {
		return "", cannot
	}
	marks := make([]string, len(vals)) // one parameter for each value, not = ANY($1): a generic plan for an array is far slower
	for i, x := range vals {
		if x == nil && op.List { // SQL's NULL in a list
			marks[i] = "NULL"
			continue
		}
		v, vok := t.r.ColumnValue(f.Field, x)
		if !vok {
			return "", cannot
		}
		marks[i] = arg(v)
	}
	rhs := marks[0]
	if op.List {
		rhs = "(" + strings.Join(marks, ", ") + ")"
	}
	sql := op.SQL
	if neg {
		sql = map[string]string{"=": "<>", "IN": "NOT IN"}[sql]
	}
	return col + " " + sql + " " + rhs, nil
}

func (tx *pgTx) List(resource string, q model.Query) ([]model.Record, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, err
	}
	if err := tx.readable(t); err != nil {
		return nil, err
	}
	var where []string
	var args []any
	arg := params(&args)
	if !q.IncludeDeleted {
		where = append(where, model.LiveSQL)
	}
	if q.ControlOnly && tx.s.privileged {
		if guard := controlRows(resource, ""); guard != "" {
			where = append(where, guard)
		}
	}
	masked := slices.Sorted(maps.Keys(q.Mask))
	all := slices.Concat(q.Filters, q.SortMask)
	for _, name := range masked {
		all = append(all, q.Mask[name]...)
	}
	n := hoisting(tx.s.depth(tx.ctx), all)
	n.tx = model.AskOnce(bounded{tx})
	parts, err := tx.s.conds(t, "", t, q.Filters, arg, n, false)
	if err != nil {
		return nil, err
	}
	where = append(where, parts...)
	dir, after := "ASC", ">"
	if q.Desc {
		dir, after = "DESC", "<"
	}
	if !t.cols[q.SortField] {
		return nil, fmt.Errorf("postgres: cannot sort by %q", q.SortField)
	}
	sortBy := `"` + q.SortField + `"`
	if q.SortMask != nil { // the masked value: NULL where the field is hidden, the same Where the engine masks the record with
		shown, err := tx.s.conds(t, "", t, []model.Where{{Cmp: model.All, Sub: q.SortMask}}, arg, n, false)
		if err != nil {
			return nil, err
		}
		sortBy = "CASE WHEN " + shown[0] + " THEN " + sortBy + " END"
	}
	if q.After != nil {
		where = append(where, keyset(t, q, sortBy, after, arg))
		if where[len(where)-1] == "" {
			return nil, fmt.Errorf("postgres: the position does not fit the sort")
		}
	}
	// A list answered to a client, or read in a read-only transaction, neither selects nor opens a Secret: only a write's own reads do (the engine
	// hands the value on to the code that owns the resource alone: model.Resource.OpenedBy), so a seal that does not open fails no list.
	open := tx.write && !q.Answer
	sel, base := t.selCut, t.cut
	if open {
		sel, base = t.sel, t.all
	}
	if len(masked) > 0 { // a masked field is NULL where it is hidden, so its value never leaves the database; then whether it is shown (rows)
		cols := slices.Clone(base)
		for _, name := range masked {
			bound, undo := len(args), n.mark()
			on := "FALSE" // a condition SQL cannot compile hides its field (fail closed), and leaves no parameter, join or CTE behind
			if shown, err := tx.s.conds(t, "", t, []model.Where{{Cmp: model.All, Sub: q.Mask[name]}}, arg, n, false); err == nil {
				on = "(" + shown[0] + ") IS TRUE"
			} else {
				args = args[:bound]
				undo()
			}
			if i := slices.IndexFunc(t.r.Columns(), func(c model.Column) bool { return c.Name == name }); i >= 0 {
				cols[i] = "CASE WHEN " + on + " THEN " + cols[i] + " END"
			}
			cols = append(cols, on)
		}
		sel = "SELECT " + strings.Join(cols, ", ") + " FROM " + t.name
	}
	sql := n.with() + sel + n.joins.String()
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	// NULL sorts last ascending and first descending (the default of PostgreSQL)
	sql += fmt.Sprintf(` ORDER BY %s %s, "id" %s LIMIT %s`, sortBy, dir, dir, arg(q.Limit))
	recs, err := t.rows(tx.ctx, tx.q, q.Answer, open, masked, sql, args...)
	if recs == nil {
		recs = []model.Record{}
	}
	return recs, err
}

// keyset is the condition of the rows after q.After in the order of v (the sort value, sortBy of List) and id, op ">" ascending and "<"
// descending; "" when the position does not fit the sort. It is NULL-safe on v, the order of (v IS NULL, v, id): ascending, after a value
// come the greater values and every NULL, after a NULL the NULLs of a greater id; descending, after a value the smaller values, after a
// NULL the NULLs of a smaller id and every value. An unmasked sort column is NOT NULL (Sort needs a required field) and keeps the plain
// row comparison, which its index answers.
func keyset(t *table, q model.Query, v, op string, arg func(any) string) string {
	id, ok := model.UUIDBytes(q.After.ID)
	if !ok {
		return ""
	}
	if q.After.Value == nil {
		rest := " IS NULL AND " // ascending: the NULLs after it
		if q.Desc {
			rest = " IS NOT NULL OR " // descending: every value, and the NULLs after it
		}
		return "(" + v + rest + `"id" ` + op + " " + arg(id) + ")"
	}
	val, ok := t.r.ColumnValue(q.SortField, q.After.Value)
	if !ok {
		return ""
	}
	rows := fmt.Sprintf(`(%s, "id") %s (%s, %s)`, v, op, arg(val), arg(id))
	switch {
	case q.SortMask == nil:
		return rows
	case q.Desc:
		return "(" + v + " IS NOT NULL AND " + rows + ")"
	}
	return "(" + v + " IS NULL OR " + rows + ")"
}
