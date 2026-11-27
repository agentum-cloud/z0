package z0

import (
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
)

// Record is one stored row, user fields and system fields together.
type Record map[string]any

// ErrBadCursor is returned by List when after is not an id the Store knows.
var ErrBadCursor = errors.New("z0: bad cursor")

// Store keeps the records of every resource. A stored Record is never changed
// in place; callers that edit one copy it first.
//
// The Store owns the system fields (see systemFields): Create sets id,
// created_* and updated_*; Update keeps id and created_* and sets updated_*;
// Delete sets deleted_*; Restore clears deleted_* and sets updated_*. A false
// ok means no such live record (for Restore, no such deleted one).
type Store interface {
	// List returns at most limit live records after the record with id after
	// ("" means from the start), in the Store's own stable order. The cursor is
	// the id of the last record of a page, so it stays valid when that record is deleted.
	List(resource, after string, limit int) ([]Record, error)
	Get(resource, id string) (rec Record, ok bool, err error)
	Create(resource string, rec Record, by Stamp) (Record, error)
	Update(resource, id string, rec Record, by Stamp) (Record, bool, error)
	// Delete hides the record from List, Get, Update and Delete; Restore brings it back.
	Delete(resource, id string, by Stamp) (bool, error)
	Restore(resource, id string, by Stamp) (rec Record, ok bool, err error)
}

type memTable struct {
	order []string       // every id ever created, deleted ones included, so a restore keeps its place
	pos   map[string]int // id to index in order
	rows  map[string]Record
}

type memStore struct {
	mu     sync.Mutex
	tables map[string]*memTable
}

// NewMemoryStore returns a Store that lives in memory, for tests and demos.
func NewMemoryStore() Store { return &memStore{tables: map[string]*memTable{}} }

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
		t = &memTable{pos: map[string]int{}, rows: map[string]Record{}}
		s.tables[name] = t
	}
	return t
}

// live returns the record when it exists and is not deleted.
func (t *memTable) live(id string) (Record, bool) {
	rec, ok := t.rows[id]
	return rec, ok && rec["deleted_at"] == nil
}

func (s *memStore) List(resource, after string, limit int) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	start := 0
	if after != "" {
		i, ok := t.pos[after]
		if !ok {
			return nil, ErrBadCursor
		}
		start = i + 1
	}
	out := []Record{}
	for _, id := range t.order[start:] {
		if len(out) == limit {
			break
		}
		if rec, ok := t.live(id); ok {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (s *memStore) Get(resource, id string) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.table(resource).live(id)
	return rec, ok, nil
}

func (s *memStore) Create(resource string, rec Record, by Stamp) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	id := newID()
	rec["id"] = id
	by.set(rec, "created")
	by.set(rec, "updated")
	t.rows[id] = rec
	t.pos[id] = len(t.order)
	t.order = append(t.order, id)
	return rec, nil
}

func (s *memStore) Update(resource, id string, rec Record, by Stamp) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	old, ok := t.live(id)
	if !ok {
		return nil, false, nil
	}
	rec["id"] = id
	rec["created_at"] = old["created_at"]
	if v, ok := old["created_by"]; ok {
		rec["created_by"] = v
	}
	by.set(rec, "updated")
	t.rows[id] = rec
	return rec, true, nil
}

func (s *memStore) Delete(resource, id string, by Stamp) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	old, ok := t.live(id)
	if !ok {
		return false, nil
	}
	rec := copyRecord(old)
	by.set(rec, "deleted")
	t.rows[id] = rec
	return true, nil
}

func (s *memStore) Restore(resource, id string, by Stamp) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	old, ok := t.rows[id]
	if !ok || old["deleted_at"] == nil {
		return nil, false, nil
	}
	rec := copyRecord(old)
	delete(rec, "deleted_at")
	delete(rec, "deleted_by")
	by.set(rec, "updated")
	t.rows[id] = rec
	return rec, true, nil
}

func copyRecord(r Record) Record {
	c := make(Record, len(r))
	for k, v := range r {
		c[k] = v
	}
	return c
}
