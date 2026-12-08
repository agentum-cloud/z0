// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package memstore is a model.Store that lives in memory, for tests, demos and Z0_STORE=memory.
package memstore

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

type memTable struct {
	order []string // every id ever inserted, deleted ones included, so a restore keeps its place
	rows  map[string]model.Record
}

// uniq is a unique index: its columns, and the type of each, which compares their values.
type uniq struct {
	cols     []string
	types    []model.Type
	field    string                  // the column that limits the tuple, "" for none
	in       []string                // with field: the values it holds a value for, none for null
	deferred bool                    // checked at the end of the write
	pred     func(model.Record) bool // a core partial index (model.Partial): the rows it holds; nil for every row
}

// holds says rec holds a value of the tuple: it is inside the limit of the index (the live check is the caller's).
func (u uniq) holds(rec model.Record) bool {
	if u.pred != nil {
		return u.pred(rec)
	}
	if u.field == "" {
		return true
	}
	v, ok := rec[u.field].(string)
	if len(u.in) == 0 {
		return rec[u.field] == nil
	}
	return ok && slices.Contains(u.in, v)
}

type memStore struct {
	mu     sync.Mutex
	tables map[string]*memTable
	unique map[string][]uniq // the unique indexes of each resource
	keys   map[[2]string]model.KeyRecord
	outbox outbox
	opLog  []model.OperatorLogRow

	filesOnce sync.Once
	files     *fileRows

	depth func(context.Context) int // K of a path, by the context of the request; nil is model.DefaultPathDepth
}

// PathDepth makes K, the most steps a path walks, the answer of f (asked with the context of each read) in s, a store of [New].
func PathDepth(s model.Store, f func(context.Context) int) {
	s.(*memStore).depth = f
}

// New returns a Store that lives in memory, for tests and demos. It enforces
// the Unique fields of rs and keeps a table for each of them.
// ponytail: a uniqueness check scans the table (the PostgreSQL Store uses an index); index it when a test with thousands of rows is slow.
func New(rs ...model.Resource) model.Store {
	s := &memStore{tables: map[string]*memTable{}, unique: map[string][]uniq{}, keys: map[[2]string]model.KeyRecord{}, outbox: outbox{rows: map[rowKey]model.Message{}}}
	for _, r := range rs {
		s.tables[r.Name] = &memTable{rows: map[string]model.Record{}}
		for _, u := range r.UniqueIndexes() {
			x := uniq{cols: u.Columns, field: u.Field, in: u.In, deferred: u.Deferred}
			for _, c := range u.Columns {
				f, _ := r.Member(c) // a declared column, or created_by
				x.types = append(x.types, f.Type)
			}
			s.unique[r.Name] = append(s.unique[r.Name], x)
		}
		for _, p := range r.Partials {
			if !p.Unique {
				continue
			}
			x := uniq{cols: p.Columns, pred: p.Holds}
			for _, c := range p.Columns {
				f, _ := r.Member(c)
				x.types = append(x.types, f.Type)
			}
			s.unique[r.Name] = append(s.unique[r.Name], x)
		}
	}
	return s
}

// table must be called with s.mu held. A resource New was not given has no table, as in the PostgreSQL Store.
func (s *memStore) table(name string) (*memTable, error) {
	t := s.tables[name]
	if t == nil {
		return nil, fmt.Errorf("memstore: unknown resource %q", name)
	}
	return t, nil
}

type memTx struct {
	s     *memStore
	ctx   context.Context
	write bool
	undos []func() // take back the changes of the transaction, last first
	// scratch is what the engine keeps for this transaction only (model.Scratcher)
	scratch model.Scratch
}

// Scratch is the memory of this transaction (model.Scratcher).
func (t *memTx) Scratch() *model.Scratch { return &t.scratch }

func (s *memStore) Do(ctx context.Context, fn func(tx model.Tx) error) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx := &memTx{s: s, ctx: ctx, write: true}
	defer func() {
		if r := recover(); r != nil {
			tx.rollback()
			panic(r)
		}
	}()
	if err = fn(tx); err == nil {
		err = tx.commitCheck()
	}
	if err != nil {
		tx.rollback()
	}
	return err
}

func (s *memStore) View(ctx context.Context, fn func(tx model.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn(&memTx{s: s, ctx: ctx})
}

func (tx *memTx) rollback() {
	for _, v := range slices.Backward(tx.undos) {
		v()
	}
	tx.undos = nil
}

// clash returns the ConflictError of rec against the other live records of t, or
// nil. A deleted record clashes with nothing.
func (tx *memTx) clash(resource string, t *memTable, rec model.Record) error {
	return tx.clashWith(resource, t, rec, false)
}

// commitCheck is the clash of the deferred tuples, asked of every record of their resources when the write ends, as the database asks
// it at COMMIT.
// ponytail: it scans each such table for every record; index it when a test with thousands of rows of one is slow.
func (tx *memTx) commitCheck() error {
	for resource, us := range tx.s.unique {
		if !slices.ContainsFunc(us, func(u uniq) bool { return u.deferred }) {
			continue
		}
		t := tx.s.tables[resource]
		for _, rec := range t.rows {
			if err := tx.clashWith(resource, t, rec, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// clashWith is clash for the deferred tuples (deferred) or the others.
func (tx *memTx) clashWith(resource string, t *memTable, rec model.Record, deferred bool) error {
	if !model.IsLive(rec) {
		return nil
	}
	id := rec["id"]
	for _, u := range tx.s.unique[resource] {
		if u.deferred != deferred || !u.holds(rec) { // outside the limit of the index it holds no value
			continue
		}
		if slices.ContainsFunc(u.cols, func(c string) bool { return rec[c] == nil }) { // a tuple with a null member holds nothing
			continue
		}
		for other, row := range t.rows {
			if other == id || !model.IsLive(row) || !u.holds(row) {
				continue
			}
			same := true
			for i, c := range u.cols {
				same = same && row[c] != nil && model.Compare(u.types[i], row[c], rec[c]) == 0
			}
			if same {
				return model.Conflict(u.cols, nil)
			}
		}
	}
	return nil
}

func (tx *memTx) Get(resource, id string) (model.Record, bool, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, false, err
	}
	rec, ok := t.rows[id]
	return rec, ok, nil
}

func (tx *memTx) Insert(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	id := rec["id"].(string)
	if _, ok := t.rows[id]; ok {
		return &model.ConflictError{Field: "id"} // taken, even by a deleted record
	}
	if err := tx.clash(resource, t, rec); err != nil {
		return err
	}
	tx.undos = append(tx.undos, func() {
		delete(t.rows, id)
		t.order = t.order[:len(t.order)-1] // the undone inserts come last first
	})
	t.rows[id] = rec
	t.order = append(t.order, id)
	return nil
}

func (tx *memTx) Update(resource string, rec model.Record) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	t, err := tx.s.table(resource)
	if err != nil {
		return err
	}
	id := rec["id"].(string)
	prev, ok := t.rows[id]
	if !ok {
		return model.ErrNotFound
	}
	if err := tx.clash(resource, t, rec); err != nil {
		return err
	}
	tx.undos = append(tx.undos, func() { t.rows[id] = prev })
	t.rows[id] = rec
	return nil
}

// check refuses a filter the Store cannot answer: a Cmp that is not a row of the table or a node, an empty or long list (a mistake of
// the caller, as in every Store), a node of the tree that is not well formed.
func (tx *memTx) check(fs []model.Where, inTree bool) error {
	for _, f := range fs {
		switch f.Cmp {
		case model.Any, model.All, model.Unless:
			if f.Cmp == model.Unless && len(f.Sub) != 2 {
				return fmt.Errorf("memstore: an Unless has %d sides, want 2", len(f.Sub))
			}
			if err := tx.check(f.Sub, true); err != nil {
				return err
			}
			continue
		case model.Null, model.IsNull, model.NotNull:
			continue
		case model.Prefix:
			if s, _ := f.Value.(string); s == "" || f.Fold == nil {
				return fmt.Errorf("memstore: cannot filter %q by %q: the text and the fold are needed", f.Field, f.Cmp)
			}
			continue
		}
		base, _ := f.Cmp.Base()
		op, ok := model.Cmps[base]
		if e, _ := f.Value.(*model.Expr); op.List && e.IsList() {
			continue
		}
		if xs, _ := f.Value.([]any); !ok || op.List && (len(xs) == 0 && !inTree || len(xs) > model.MaxIn && !f.Array) { // inside a tree an empty In is FALSE
			return fmt.Errorf("memstore: cannot filter %q by %q", f.Field, f.Cmp)
		}
	}
	return nil
}

func (tx *memTx) Aggregate(resource string, g model.Agg, field string, filters []model.Where) (string, bool, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return "", false, err
	}
	if err := tx.check(filters, true); err != nil {
		return "", false, err
	}
	rows, ok, err := tx.matching(t, filters)
	if err != nil || !ok {
		return "", false, err
	}
	vals := []any{}
	for _, rec := range rows {
		if v := rec[field]; v != nil {
			vals = append(vals, v)
		}
	}
	v, ok := model.Aggregate(g, len(rows), vals)
	return v, ok, nil
}

// matching is the live records of t that satisfy every filter. Three values: one record neither TRUE nor FALSE and nothing can be
// said of the set (Cond3 where_unknown_refuses), so ok is false.
func (tx *memTx) matching(t *memTable, filters []model.Where) (rows []model.Record, ok bool, err error) {
	// what the filters read of other records binds no field of the candidate (the record judged is bound in them), so it is asked once
	asks := model.AskOnce(tx)
	for _, id := range t.order {
		rec := t.rows[id]
		if !model.IsLive(rec) {
			continue
		}
		switch in, err := model.Eval(asks, model.Where{Cmp: model.All, Sub: filters}, rec); {
		case err != nil || in == model.TriUnknown:
			return nil, false, err
		case in == model.TriTrue:
			rows = append(rows, rec)
		}
	}
	return rows, true, nil
}

func (tx *memTx) Members(e *model.Expr) ([]any, bool, error) {
	t, err := tx.s.table(e.Resource)
	if err != nil {
		return nil, false, err
	}
	switch e.Op {
	case model.ExprValues:
		if err := tx.check(e.Where, true); err != nil {
			return nil, false, err
		}
		rows, ok, err := tx.matching(t, e.Where)
		if err != nil || !ok {
			return nil, false, err
		}
		out := []any{}
		for _, rec := range rows {
			if v := rec[e.Field]; v != nil {
				out = append(out, v)
			}
		}
		return out, true, nil
	case model.ExprPath:
		out, d, ok, err := tx.path(t, e)
		return out, ok && d <= tx.k(), err
	}
	return nil, false, fmt.Errorf("memstore: %q is not a list", e.Op)
}

func (tx *memTx) Depth(e *model.Expr) (int, error) {
	t, err := tx.s.table(e.Resource)
	if err != nil {
		return 0, err
	}
	if e.Op != model.ExprPath {
		return 0, fmt.Errorf("memstore: %q is not a path", e.Op)
	}
	_, d, _, err := tx.path(t, e)
	return d, err
}

// k is K, the most steps a path walks.
func (tx *memTx) k() int {
	if tx.s.depth != nil {
		return tx.s.depth(tx.ctx)
	}
	return model.DefaultPathDepth
}

// path is the from of e and every ancestor of it, or every descendant when e.Down, and d the last round that found an id. It walks in
// rounds: an id first found K steps from the start is the last, and one found at step K + 1 ends the walk with d = K + 1, the list not
// computable (Path.pathK); a cycle stops. A self edge walks every row, deleted ones too; a join resource (e.Key) the live link rows only.
// ok is false when the seeds cannot be computed.
func (tx *memTx) path(t *memTable, e *model.Expr) (out []any, d int, ok bool, err error) {
	var queue []any
	if from := e.Args[0]; from.IsList() {
		seeds, ok, err := tx.Members(from)
		if err != nil || !ok {
			return nil, 0, false, err
		}
		queue = seeds
	} else {
		v, ok, err := from.Compute(tx)
		if err != nil || !ok {
			return nil, 0, false, err
		}
		if v != nil {
			queue = []any{v}
		}
	}
	from, to := cmp.Or(e.Key, "id"), e.Field // up: from the row's own id to its parent
	if e.Down {
		from, to = to, from
	}
	next := map[any][]any{}
	for _, id := range t.order {
		rec := t.rows[id]
		if e.Key != "" && !model.IsLive(rec) {
			continue
		}
		if c, p := rec[from], rec[to]; c != nil && p != nil {
			next[c] = append(next[c], p)
		}
	}
	k := tx.k()
	seen := map[any]bool{}
	out = []any{}
	for _, v := range queue {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for round := 0; round <= k && len(queue) > 0; round++ {
		var found []any
		for _, v := range queue {
			for _, w := range next[v] {
				if !seen[w] {
					seen[w] = true
					found = append(found, w)
				}
			}
		}
		if len(found) > 0 {
			d = round + 1
		}
		if d > k {
			return nil, d, true, nil
		}
		out, queue = append(out, found...), found
	}
	return out, d, true, nil
}

func (tx *memTx) List(resource string, q model.Query) ([]model.Record, error) {
	t, err := tx.s.table(resource)
	if err != nil {
		return nil, err
	}
	if err := tx.check(q.Filters, false); err != nil {
		return nil, err
	}
	var rows []model.Record
	for _, id := range t.order {
		rec := t.rows[id]
		if !q.IncludeDeleted && !model.IsLive(rec) {
			continue
		}
		if in, err := model.Matches(tx, q.Filters, rec); err != nil {
			return nil, err
		} else if !in {
			continue
		}
		rows = append(rows, rec)
	}
	vals := make(map[string]any, len(rows)) // the sort value of each row: NULL where q.SortMask does not hold
	for _, rec := range rows {
		v := rec[q.SortField]
		if q.SortMask != nil {
			if in, err := model.Matches(tx, q.SortMask, rec); err != nil {
				return nil, err
			} else if !in {
				v = nil
			}
		}
		vals[rec["id"].(string)] = v
	}
	// the order is (sort value, id), both up or both down; a NULL is after every value, as PostgreSQL's ASC NULLS LAST, DESC NULLS FIRST
	order := func(rec model.Record, pos model.Position) int {
		v := vals[rec["id"].(string)]
		var c int
		switch {
		case v == nil && pos.Value == nil:
		case v == nil:
			c = 1
		case pos.Value == nil:
			c = -1
		default:
			c = model.Compare(q.SortType, v, pos.Value)
		}
		if c == 0 {
			c = strings.Compare(rec["id"].(string), pos.ID)
		}
		if q.Desc {
			c = -c
		}
		return c
	}
	sort.SliceStable(rows, func(i, j int) bool {
		id := rows[j]["id"].(string)
		return order(rows[i], model.Position{Value: vals[id], ID: id}) < 0
	})
	if q.After != nil {
		i := sort.Search(len(rows), func(i int) bool { return order(rows[i], *q.After) > 0 })
		rows = rows[i:]
	}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
	}
	for i, rec := range rows { // the field mask, judged on the record as stored: a copy without the fields hidden on it
		for name, w := range q.Mask {
			if in, err := model.Matches(tx, w, rec); err != nil {
				return nil, err
			} else if _, has := rows[i][name]; has && !in {
				if len(rows[i]) == len(rec) { // not yet a copy
					rows[i] = maps.Clone(rec)
				}
				delete(rows[i], name)
			}
		}
	}
	if rows == nil {
		rows = []model.Record{}
	}
	return rows, nil
}

func (tx *memTx) LoadKey(actor, key string, since time.Time) (model.KeyRecord, bool, error) {
	k, ok := tx.s.keys[[2]string{actor, key}]
	if !ok || k.At.Before(since) {
		return model.KeyRecord{}, false, nil
	}
	return k, true, nil
}

func (tx *memTx) SaveKey(k model.KeyRecord, since time.Time) error {
	if !tx.write {
		return model.ErrReadOnly
	}
	id := [2]string{k.Actor, k.Key}
	prev, had := tx.s.keys[id]
	if had && !prev.At.Before(since) {
		return fmt.Errorf("z0: the key %q is already kept", k.Key)
	}
	tx.undos = append(tx.undos, func() {
		if had {
			tx.s.keys[id] = prev
		} else {
			delete(tx.s.keys, id)
		}
	})
	tx.s.keys[id] = k
	return nil
}

func (tx *memTx) PurgeKeys(before time.Time) (int, error) {
	if !tx.write {
		return 0, model.ErrReadOnly
	}
	n := 0
	for id, k := range tx.s.keys {
		if k.At.Before(before) {
			prev := k
			tx.undos = append(tx.undos, func() { tx.s.keys[id] = prev })
			delete(tx.s.keys, id)
			n++
		}
	}
	return n, nil
}
