package z0

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Record is one stored row, user fields and system fields together.
type Record map[string]any

// ErrConflict matches the error of a write that would give two live records the
// same value in a Unique field; the error itself is a *ConflictError.
var ErrConflict = errors.New("z0: unique field conflict")

// ConflictError names the Unique field that already has the value.
type ConflictError struct{ Field string }

func (e *ConflictError) Error() string {
	return "z0: a record with this " + e.Field + " already exists"
}
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

// ErrPreconditionFailed is returned by Update and Delete when ifMatch is set
// and is not the version of the record.
var ErrPreconditionFailed = errors.New("z0: precondition failed")

// Store keeps the records of every resource. A stored Record is never changed
// in place; callers that edit one copy it first. A Store keeps the values it is
// given: the handler has already put them in their canonical form (typeInfo.normalize).
//
// The Store owns the system fields (see systemFields) and applies the Stamp*
// functions for them. A false ok means no such live record (for Restore, no
// such deleted one).
type Store interface {
	// List returns the page q asks for: the records that satisfy every filter,
	// live ones only unless q.IncludeDeleted, in the order of q, after q.After.
	List(ctx context.Context, resource string, q Query) ([]Record, error)
	Get(ctx context.Context, resource, id string) (rec Record, ok bool, err error)
	Create(ctx context.Context, resource string, rec Record, by Stamp) (Record, error)
	// Update and Delete write only if ifMatch is 0 (no condition) or the
	// version of the record; otherwise they return ErrPreconditionFailed.
	Update(ctx context.Context, resource, id string, rec Record, by Stamp, ifMatch int64) (Record, bool, error)
	// Delete hides the record from List, Get, Update and Delete; Restore brings it back.
	Delete(ctx context.Context, resource, id string, by Stamp, ifMatch int64) (bool, error)
	Restore(ctx context.Context, resource, id string, by Stamp) (rec Record, ok bool, err error)
}

type memTable struct {
	order []string // every id ever created, deleted ones included, so a restore keeps its place
	rows  map[string]Record
}

type memStore struct {
	mu     sync.Mutex
	tables map[string]*memTable
	unique map[string][]Field // the Unique fields of each resource
}

// NewMemoryStore returns a Store that lives in memory, for tests and demos. It
// needs rs to know which fields are Unique.
// ponytail: a uniqueness check scans the table; the PostgreSQL Store uses an index.
func NewMemoryStore(rs []Resource) Store {
	s := &memStore{tables: map[string]*memTable{}, unique: map[string][]Field{}}
	for _, r := range rs {
		for _, f := range r.Fields {
			if f.Unique {
				s.unique[r.Name] = append(s.unique[r.Name], f)
			}
		}
	}
	return s
}

// clash returns the ConflictError of rec (the record with id, or a new one when
// id is "") against the live records of t, or nil. s.mu must be held.
func (s *memStore) clash(resource string, t *memTable, id string, rec Record) error {
	for _, f := range s.unique[resource] {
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

// newID returns a random UUID (version 4).
func newID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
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

// live returns the record when it exists and is not deleted.
func (t *memTable) live(id string) (Record, bool) {
	rec, ok := t.rows[id]
	return rec, ok && rec["deleted_at"] == nil
}

func (s *memStore) List(_ context.Context, resource string, q Query) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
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

func (s *memStore) Get(_ context.Context, resource, id string) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.table(resource).live(id)
	return rec, ok, nil
}

func (s *memStore) Create(_ context.Context, resource string, rec Record, by Stamp) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	if err := s.clash(resource, t, "", rec); err != nil {
		return nil, err
	}
	rec = StampCreate(rec, by)
	id := rec["id"].(string)
	t.rows[id] = rec
	t.order = append(t.order, id)
	return rec, nil
}

func (s *memStore) Update(_ context.Context, resource, id string, rec Record, by Stamp, ifMatch int64) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	old, ok := t.live(id)
	if !ok {
		return nil, false, nil
	}
	if ifMatch != 0 && Version(old) != ifMatch {
		return nil, false, ErrPreconditionFailed
	}
	if err := s.clash(resource, t, id, rec); err != nil {
		return nil, false, err
	}
	rec = StampUpdate(old, rec, by)
	t.rows[id] = rec
	return rec, true, nil
}

func (s *memStore) Delete(_ context.Context, resource, id string, by Stamp, ifMatch int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	old, ok := t.live(id)
	if !ok {
		return false, nil
	}
	if ifMatch != 0 && Version(old) != ifMatch {
		return false, ErrPreconditionFailed
	}
	t.rows[id] = StampDelete(old, by)
	return true, nil
}

func (s *memStore) Restore(_ context.Context, resource, id string, by Stamp) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	old, ok := t.rows[id]
	if !ok || old["deleted_at"] == nil {
		return nil, false, nil
	}
	if err := s.clash(resource, t, id, old); err != nil {
		return nil, false, err
	}
	rec := StampRestore(old, by)
	t.rows[id] = rec
	return rec, true, nil
}
