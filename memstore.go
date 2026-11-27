package z0

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

type memTable struct {
	order []string // every id ever inserted, deleted ones included, so a restore keeps its place
	rows  map[string]Record
}

type memStore struct {
	mu     sync.Mutex
	tables map[string]*memTable
	unique map[string][]Field // the Unique fields of each resource
	keys   map[[2]string]KeyRecord
}

// NewMemoryStore returns a Store that lives in memory, for tests and demos. It
// learns which fields are Unique from rs, and from the resources a Handler is
// built with.
// ponytail: a uniqueness check scans the table; the PostgreSQL Store uses an index.
func NewMemoryStore(rs ...Resource) Store {
	s := &memStore{tables: map[string]*memTable{}, unique: map[string][]Field{}, keys: map[[2]string]KeyRecord{}}
	s.declare(rs)
	return s
}

// declare records the Unique fields of rs; Handler calls it, so a Store built
// without resources still enforces what the handler's resources say.
func (s *memStore) declare(rs []Resource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range rs {
		s.unique[r.Name] = nil
		for _, f := range r.Fields {
			if f.Unique {
				s.unique[r.Name] = append(s.unique[r.Name], f)
			}
		}
	}
}

// table must be called with s.mu held.
func (s *memStore) table(name string) *memTable {
	t := s.tables[name]
	if t == nil {
		t = &memTable{rows: map[string]Record{}}
		s.tables[name] = t
	}
	return t
}

type memTx struct {
	s     *memStore
	write bool
	undos []func() // take back the changes of the transaction, last first
}

func (s *memStore) Do(_ context.Context, fn func(tx Tx) error) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx := &memTx{s: s, write: true}
	defer func() {
		if r := recover(); r != nil {
			tx.rollback()
			panic(r)
		}
	}()
	if err = fn(tx); err != nil {
		tx.rollback()
	}
	return err
}

func (s *memStore) View(_ context.Context, fn func(tx Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn(&memTx{s: s})
}

func (tx *memTx) rollback() {
	for i := len(tx.undos) - 1; i >= 0; i-- {
		tx.undos[i]()
	}
	tx.undos = nil
}

// clash returns the ConflictError of rec against the other live records of t, or
// nil. A deleted record clashes with nothing.
func (tx *memTx) clash(resource string, t *memTable, rec Record) error {
	if rec["deleted_at"] != nil {
		return nil
	}
	id := rec["id"]
	for _, f := range tx.s.unique[resource] {
		v := rec[f.Name]
		if v == nil {
			continue
		}
		for other, row := range t.rows {
			if other != id && row["deleted_at"] == nil && row[f.Name] != nil && compareValue(f.Type, row[f.Name], v) == 0 {
				return &ConflictError{Field: f.Name}
			}
		}
	}
	return nil
}

func (tx *memTx) Get(resource, id string) (Record, bool, error) {
	rec, ok := tx.s.table(resource).rows[id]
	return rec, ok, nil
}

func (tx *memTx) Insert(resource string, rec Record) error {
	if !tx.write {
		return ErrReadOnly
	}
	t := tx.s.table(resource)
	id := rec["id"].(string)
	if _, ok := t.rows[id]; ok {
		return fmt.Errorf("z0: record %s already exists", id)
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

func (tx *memTx) Update(resource string, rec Record) error {
	if !tx.write {
		return ErrReadOnly
	}
	t := tx.s.table(resource)
	id := rec["id"].(string)
	prev, ok := t.rows[id]
	if !ok {
		return ErrNotFound
	}
	if err := tx.clash(resource, t, rec); err != nil {
		return err
	}
	tx.undos = append(tx.undos, func() { t.rows[id] = prev })
	t.rows[id] = rec
	return nil
}

func (tx *memTx) List(resource string, q Query) ([]Record, error) {
	t := tx.s.table(resource)
	var rows []Record
next:
	for _, id := range t.order {
		rec := t.rows[id]
		if !q.IncludeDeleted && rec["deleted_at"] != nil {
			continue
		}
		for _, f := range q.Filters {
			if !matches(rec, f) {
				continue next
			}
		}
		rows = append(rows, rec)
	}
	// the order is (sort value, id), both up or both down
	order := func(rec Record, pos Position) int {
		c := compareValue(q.SortType, rec[q.SortField], pos.Value)
		if c == 0 {
			c = strings.Compare(rec["id"].(string), pos.ID)
		}
		if q.Desc {
			c = -c
		}
		return c
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return order(rows[i], Position{rows[j][q.SortField], rows[j]["id"].(string)}) < 0
	})
	if q.After != nil {
		i := sort.Search(len(rows), func(i int) bool { return order(rows[i], *q.After) > 0 })
		rows = rows[i:]
	}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
	}
	if rows == nil {
		rows = []Record{}
	}
	return rows, nil
}

func (tx *memTx) LoadKey(actor, key string, since time.Time) (KeyRecord, bool, error) {
	k, ok := tx.s.keys[[2]string{actor, key}]
	if !ok || k.At.Before(since) {
		return KeyRecord{}, false, nil
	}
	return k, true, nil
}

func (tx *memTx) SaveKey(k KeyRecord, since time.Time) error {
	if !tx.write {
		return ErrReadOnly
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
		return 0, ErrReadOnly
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

// compareValue orders two values of type t in their Record form.
func compareValue(t Type, a, b any) int {
	switch t {
	case Int:
		x, _ := a.(json.Number).Int64()
		y, _ := b.(json.Number).Int64()
		return cmp.Compare(x, y)
	case Time:
		x, _ := time.Parse(time.RFC3339, a.(string))
		y, _ := time.Parse(time.RFC3339, b.(string))
		return x.Compare(y)
	case Bool:
		x, y := a.(bool), b.(bool)
		switch {
		case x == y:
			return 0
		case !x:
			return -1
		}
		return 1
	}
	return strings.Compare(a.(string), b.(string))
}

// matches says whether rec satisfies f; a field that is NULL satisfies nothing.
func matches(rec Record, f Filter) bool {
	v := rec[f.Field]
	if v == nil {
		return false
	}
	c := compareValue(f.Type, v, f.Value)
	switch f.Op {
	case "eq":
		return c == 0
	case "gt":
		return c > 0
	case "gte":
		return c >= 0
	case "lt":
		return c < 0
	}
	return c <= 0 // lte
}
