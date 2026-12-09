// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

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
// The query's last columns are one boolean for each of masked, whether that field is shown: a hidden field is left out of its record (the
// query selected it as NULL), so the page is weighed as masked.
func (t *table) rows(ctx context.Context, q db, hide bool, masked []string, sql string, args ...any) ([]model.Record, error) {
	if err := tooMany(args); err != nil {
		return nil, err
	}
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
		shown := vals[len(vals)-len(masked):]
		rec := t.r.FromValues(vals[:len(vals)-len(masked)])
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

// outerRef is what a subquery reads of the records outside it: root is the record judged, which an ExprOuter reads at any depth; nil
// when there is none.
type outerRef struct {
	root *table
}

// conds is the SQL of the filters fs of the table t, one condition for each, to be ANDed. alias names t in the subquery of an
// Exists ("" for the table of the list itself, whose columns are unqualified); n numbers the aliases of the query. A leaf names
// a column of t; an Any is (a OR b) and FALSE for none, an All is (a AND b) and TRUE for none; an Exists is
// EXISTS (SELECT 1 FROM <table> e WHERE e.<ref> = <outer>.id AND <live> AND ...), the live rows only, with its own filters; an Exists with no
// ref has no join, and an Outer in it is e.<field> <op> <outer>.<name>. A comparison with an expression is exprCond.
func (s *Store) conds(t *table, alias string, up outerRef, fs []model.Where, arg func(any) string, n *laterals, inTree bool) ([]string, error) {
	var out []string
	for _, f := range fs {
		if f.Left != nil || model.HasExpr(f.Value) {
			c, err := s.exprCond(t, alias, up.root, f, arg, n, inTree)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
			continue
		}
		switch f.Cmp {
		case model.Any, model.All:
			parts, err := s.conds(t, alias, up, f.Sub, arg, n, true)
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
		case model.Unless:
			if len(f.Sub) != 2 {
				return nil, fmt.Errorf("postgres: an Unless has %d sides, want 2", len(f.Sub))
			}
			a, err := s.conds(t, alias, up, f.Sub[:1], arg, n, true)
			if err != nil {
				return nil, err
			}
			d, err := s.falseSide(t, alias, up, f.Sub[1], arg, n)
			if err != nil {
				return nil, err
			}
			out = append(out, "(("+a[0]+") AND "+d+")")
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
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// likePrefix is the pattern of the values that start with the folded text s: s as letters, then %.
func likePrefix(s string) string { return likeEscaper.Replace(s) + "%" }

// arrayLeaf is the SQL of an In or a NotIn (neg) whose list is the one of the request (Where.Array): the whole list is ONE array parameter,
// col = ANY($n) or col <> ALL($n), so a list of any length binds one value. positive writes col = ANY($n) for a NotIn too: it is the SQL of "the
// NotIn is definitely FALSE", which holds only for a column that is NOT NULL and a list with no NULL (Cond3 isFalse_notInQ_eq_inQ); the caller
// says so. fits is false for a value the column does not hold or a NULL member.
func arrayLeaf(t *table, col string, f model.Where, vals []any, neg, positive bool, arg func(any) string) (sql string, fits bool) {
	bind, typ, fits := arrayBind(t, f, vals)
	if !fits {
		return "", false
	}
	cmp := " = ANY("
	if neg && !positive {
		cmp = " <> ALL("
	}
	return col + cmp + arg(bind) + "::" + typ + ")", true
}

// arrayBind is the value of the one array parameter of the list vals of the field of f (ids or texts) and the SQL type of the array; fits is
// false for a value the column does not hold or a NULL member.
func arrayBind(t *table, f model.Where, vals []any) (bind any, typ string, fits bool) {
	var ids [][16]byte
	var texts []string
	for _, x := range vals {
		v, vok := t.r.ColumnValue(f.Field, x)
		switch id := v.(type) {
		case [16]byte:
			ids = append(ids, id)
		case string:
			texts = append(texts, id)
		default:
			return nil, "", false
		}
		if !vok || len(ids) > 0 && len(texts) > 0 {
			return nil, "", false
		}
	}
	typ = model.Types[f.Type].SqlType + "[]"
	if len(ids) > 0 {
		return ids, typ, true
	}
	return texts, typ, true
}

// partitionAlias names the partitions of the list in the merge of a list page; no table or column is named so.
const partitionAlias = `"the list"`

// partitionList is a list page of a partitioned resource that is read one partition at a time: the distinct ids of the list of the request,
// and the filters of the query without it.
type partitionList struct {
	col     string
	ids     [][16]byte
	typ     string
	filters []model.Where
}

// partitionList says the page q of t is read as the merge of one index scan for each partition of the list: the list of the request is a
// deny of the scope on the partition column (a NOT NULL edge), it names more than one partition, the client names no partition itself, and
// the sort has the index (column, sort, id). Any other page is read as one query, with the list as a filter.
func (t *table) partitionList(q model.Query) (partitionList, bool) {
	col := t.r.PartitionColumn()
	_, hidden := q.Mask[q.SortField]
	if col == "" || !t.cols[col] || !t.notNull(col) || q.SortMask != nil || hidden || !t.partitionSorted(q.SortField) {
		return partitionList{}, false
	}
	at := -1
	var rest, list model.Where
	var vals []any
	for i, f := range q.Filters {
		if f.Left == nil && f.Field == col && f.Cmp != model.Unless && f.Cmp != model.Any && f.Cmp != model.All {
			return partitionList{}, false // the client names the partition: the plain query reads its one index range
		}
		if at < 0 && f.Cmp == model.Unless && len(f.Sub) == 2 && f.Left == nil {
			if r, l, v, ok := splitList(col, f.Sub[1]); ok {
				at, rest, list, vals = i, r, l, v
			}
		}
	}
	if at < 0 || len(vals) < 2 {
		return partitionList{}, false
	}
	bind, typ, fits := arrayBind(t, list, vals)
	ids, isIDs := bind.([][16]byte)
	if !fits || !isIDs {
		return partitionList{}, false
	}
	slices.SortFunc(ids, func(a, b [16]byte) int { return bytes.Compare(a[:], b[:]) })
	ids = slices.Compact(ids)
	if len(ids) < 2 {
		return partitionList{}, false
	}
	unless := q.Filters[at]
	unless.Sub = []model.Where{unless.Sub[0], rest}
	filters := slices.Clone(q.Filters)
	filters[at] = unless
	return partitionList{col: col, ids: ids, typ: typ, filters: filters}, true
}

// splitList is the deny side w of an Unless without the list of the partition column col (an Any of the denies that held it, or none), the
// list itself (its field and type bind the array) and its values; ok is false when w holds no such list as itself or as a member of its Any.
func splitList(col string, w model.Where) (rest, list model.Where, vals []any, ok bool) {
	isList := func(m model.Where) bool { return m.Array && m.Cmp == model.NotIn && m.Left == nil && m.Field == col }
	if isList(w) {
		vals, _ = w.Value.([]any)
		return model.Where{Cmp: model.Any}, w, vals, true
	}
	i := slices.IndexFunc(w.Sub, isList)
	if w.Cmp != model.Any || w.Left != nil || i < 0 {
		return w, model.Where{}, nil, false
	}
	list = w.Sub[i]
	vals, _ = list.Value.([]any)
	rest = w
	rest.Sub = slices.Delete(slices.Clone(w.Sub), i, i+1)
	return rest, list, vals, true
}

// partitionSorted says the sort of field has an index that leads with the partition column, (column, field, id): created_at and updated_at
// (every resource sorts by them) and a field that declares Sort.
func (t *table) partitionSorted(field string) bool {
	if field == "created_at" || field == "updated_at" {
		return true
	}
	f, ok := t.r.Field(field)
	return ok && f.Sort
}

// notNull says the column name of t is NOT NULL: the id, or a field that is not Optional (a Generated one is).
func (t *table) notNull(name string) bool {
	if name == "id" {
		return true
	}
	f, found := t.r.Field(name)
	return found && !f.Optional && !f.Generated
}

// falseSide is the SQL that the deny side w of an Unless is definitely FALSE (NULL denies). An Any is FALSE when each of its members is; the
// list of the request on a NOT NULL column is written col = ANY($n), the positive form an index of the column serves (Cond3
// isFalse_notInQ_eq_inQ), and any other side is (w) IS FALSE. notNull reads the declaration, not the database: while the stored column is
// still nullable (an app that turned partitioning on over rows, before its contract) a record whose column is NULL gives NULL to the
// positive form, which differs from (w) IS FALSE and agrees with it only because the form stands in a WHERE, where NULL drops the row
// either way; a test keeps it so (a record with no partition is reached by nobody). Do not put the form where NULL is read as true.
func (s *Store) falseSide(t *table, alias string, up outerRef, w model.Where, arg func(any) string, n *laterals) (string, error) {
	switch {
	case w.Cmp == model.Any && w.Left == nil:
		parts := make([]string, len(w.Sub))
		for i, sub := range w.Sub {
			p, err := s.falseSide(t, alias, up, sub, arg, n)
			if err != nil {
				return "", err
			}
			parts[i] = p
		}
		if len(parts) == 0 {
			return "TRUE", nil
		}
		return "(" + strings.Join(parts, " AND ") + ")", nil
	case w.Array && w.Cmp == model.NotIn && w.Left == nil && t.cols[w.Field] && t.notNull(w.Field):
		if vals, _ := w.Value.([]any); len(vals) > 0 {
			col := `"` + w.Field + `"`
			if alias != "" {
				col = alias + "." + col
			}
			if sql, fits := arrayLeaf(t, col, w, vals, true, true, arg); fits {
				return sql, nil
			}
		}
	}
	c, err := s.conds(t, alias, up, []model.Where{w}, arg, n, true)
	if err != nil {
		return "", err
	}
	return "((" + c[0] + ") IS FALSE)", nil
}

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
	if f.Cmp == model.Prefix { // the folded column of the field: the same text, folded by the same function, when the field was written
		want, _ := f.Value.(string)
		fold := f.Field + model.FoldSuffix
		if want == "" || !t.r.IsFoldColumn(fold) || !t.cols[fold] {
			return "", cannot
		}
		fcol := `"` + fold + `"`
		if alias != "" {
			fcol = alias + "." + fcol
		}
		return fcol + ` LIKE ` + arg(likePrefix(want)) + ` ESCAPE '\'`, nil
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
	if f.Array && ok && op.List && len(vals) > 0 && t.cols[f.Field] {
		sql, fits := arrayLeaf(t, col, f, vals, neg, false, arg)
		if !fits {
			return "", cannot
		}
		return sql, nil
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

// walkPages is how many pages of the sort index the first read of a list page of several partitions takes at most (the rows the index
// returns, whether the list holds them or not): 20 pages are 1,000 rows of the index for a page of 50, a few milliseconds.
const walkPages = 20

// List reads a page. The page of a list of several partitions is read in at most two statements: first the walk, the plain query over the
// first walkPages pages of the sort index (it reads those rows and no more, however few of them the list holds), which is the answer when it
// fills the page: uniform data costs what the plain query costs. A short page of the walk is read again, from the same cursor, as one index
// scan for each partition, merged (at most a page of rows of each). Two round trips, not one statement that tests the walk first: the second
// runs only after a short walk, and when that walk ended the table it reads fewer rows than the walk did. So a page reads at most walkPages
// pages of the sort index plus a page of each partition: never the table.
func (tx *pgTx) List(resource string, q model.Query) ([]model.Record, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, err
	}
	by, several := t.partitionList(q)
	if !several {
		return tx.page(t, q, nil, 0)
	}
	if q.IncludeDeleted { // the walk reads the live index of the sort: the merge only, which reads the deleted rows of each partition too
		return tx.page(t, q, &by, 0)
	}
	recs, err := tx.page(t, q, nil, walkPages*max(q.Limit, 1))
	if err != nil || len(recs) >= q.Limit {
		return recs, err
	}
	return tx.page(t, q, &by, 0)
}

// page reads the page of q as one statement: the plain query; with by, one scan of the partitions of the list, the inner one of each; with
// walk > 0, the plain query over the first walk rows of the sort index.
func (tx *pgTx) page(t *table, q model.Query, by *partitionList, walk int) ([]model.Record, error) {
	var where []string
	var args []any
	arg := params(&args)
	if !q.IncludeDeleted {
		where = append(where, model.LiveSQL)
	}
	base := slices.Clone(where) // the rows of the table that the walk reads: the live ones after the cursor
	masked := slices.Sorted(maps.Keys(q.Mask))
	filters := q.Filters
	if by != nil {
		filters = by.filters
	}
	all := slices.Concat(filters, q.SortMask)
	for _, name := range masked {
		all = append(all, q.Mask[name]...)
	}
	n := hoisting(tx.s.depth(tx.ctx), all)
	parts, err := tx.s.conds(t, "", outerRef{root: t}, filters, arg, n, false)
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
		shown, err := tx.s.conds(t, "", outerRef{root: t}, []model.Where{{Cmp: model.All, Sub: q.SortMask}}, arg, n, false)
		if err != nil {
			return nil, err
		}
		sortBy = "CASE WHEN " + shown[0] + " THEN " + sortBy + " END"
	}
	if q.After != nil {
		where = append(where, keyset(t, q, sortBy, after, by, arg))
		if where[len(where)-1] == "" {
			return nil, fmt.Errorf("postgres: the position does not fit the sort")
		}
		base = append(base, where[len(where)-1])
	}
	if by != nil {
		where = append(where, `"`+by.col+`" = `+partitionAlias+`.id`)
	}
	sel := t.sel
	if len(masked) > 0 { // a masked field is NULL where it is hidden, so its value never leaves the database; then whether it is shown (rows)
		cols := slices.Clone(t.all)
		for _, name := range masked {
			bound, undo := len(args), n.mark()
			on := "FALSE" // a condition SQL cannot compile hides its field (fail closed), and leaves no parameter, join or CTE behind
			if shown, err := tx.s.conds(t, "", outerRef{root: t}, []model.Where{{Cmp: model.All, Sub: q.Mask[name]}}, arg, n, false); err == nil {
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
	if walk > 0 { // the plain query over the first walk rows of the sort index: its scan of the table reads those and no more
		from, ok := strings.CutSuffix(sel, " FROM "+t.name)
		if !ok {
			return nil, fmt.Errorf("postgres: the select of %s does not end with its table", t.name)
		}
		sel = fmt.Sprintf(`%s FROM (SELECT * FROM %s WHERE %s ORDER BY %s %s, "id" %s LIMIT %s) %s`,
			from, t.name, strings.Join(base, " AND "), sortBy, dir, dir, arg(walk), t.name)
	}
	from := n.with() + sel + n.joins.String()
	sql := from
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	// NULL sorts last ascending and first descending (the default of PostgreSQL), as memstore does
	limit := arg(q.Limit)
	tail := fmt.Sprintf(` ORDER BY %s %s, "id" %s LIMIT %s`, sortBy, dir, dir, limit)
	sql += tail
	if by != nil && q.IncludeDeleted { // the live rows and the deleted rows of the partition, each by its own index: at most a page of each
		one := func(rows string) string {
			return "(" + from + " WHERE " + strings.Join(append([]string{rows}, where...), " AND ") + tail + ")"
		}
		sql = one(model.LiveSQL) + " UNION ALL " + one("deleted_at IS NOT NULL")
	}
	if by != nil { // the first page of the merge of the first pages: no row of a page is later than the limit-th of its own partition
		sql = fmt.Sprintf(`SELECT x.* FROM unnest(%s::%s) AS %s(id) CROSS JOIN LATERAL (%s) AS x ORDER BY x.%s %s, x."id" %s LIMIT %s`,
			arg(by.ids), by.typ, partitionAlias, sql, sortBy, dir, dir, limit)
	}
	recs, err := t.rows(tx.ctx, tx.q, q.Answer, masked, sql, args...)
	if recs == nil {
		recs = []model.Record{}
	}
	return recs, err
}

// keyset is the condition of the rows after q.After in the order of v (the sort value, sortBy of List) and id, op ">" ascending and "<"
// descending; "" when the position does not fit the sort. It is NULL-safe on v, the order of (v IS NULL, v, id): ascending, after a value
// come the greater values and every NULL, after a NULL the NULLs of a greater id; descending, after a value the smaller values, after a
// NULL the NULLs of a smaller id and every value. An unmasked sort column is NOT NULL (Sort needs a required field) and keeps the plain
// row comparison, which its index answers. Inside the merge of the partitions (by) the row starts with the partition column, compared with
// the id of the partition of the scan: the same rows (the scan holds that partition only), but the condition is a range of the index of the
// partition, so the planner does not choose the index of the sort over the whole table when many rows share the value v.
func keyset(t *table, q model.Query, v, op string, by *partitionList, arg func(any) string) string {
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
	lead, bound := "", ""
	if by != nil {
		lead, bound = `"`+by.col+`", `, partitionAlias+".id, "
	}
	rows := fmt.Sprintf(`(%s%s, "id") %s (%s%s, %s)`, lead, v, op, bound, arg(val), arg(id))
	switch {
	case q.SortMask == nil:
		return rows
	case q.Desc:
		return "(" + v + " IS NOT NULL AND " + rows + ")"
	}
	return "(" + v + " IS NULL OR " + rows + ")"
}
