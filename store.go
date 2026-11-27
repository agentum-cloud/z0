package z0

import (
	"strconv"
	"sync"
)

// Record is one stored row; "id" is set by the Store.
type Record map[string]any

// Store keeps the records of every resource. A false ok means no such id.
type Store interface {
	List(resource string) ([]Record, error)
	Get(resource, id string) (rec Record, ok bool, err error)
	Create(resource string, rec Record) (Record, error)
	Update(resource, id string, rec Record) (Record, bool, error)
	Delete(resource, id string) (bool, error)
}

type memTable struct {
	next  int
	order []string
	rows  map[string]Record
}

type memStore struct {
	mu     sync.Mutex
	tables map[string]*memTable
}

// NewMemoryStore returns a Store that lives in memory, for tests and demos.
func NewMemoryStore() Store { return &memStore{tables: map[string]*memTable{}} }

// table must be called with s.mu held.
func (s *memStore) table(name string) *memTable {
	t := s.tables[name]
	if t == nil {
		t = &memTable{rows: map[string]Record{}}
		s.tables[name] = t
	}
	return t
}

func (s *memStore) List(resource string) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	out := make([]Record, 0, len(t.order))
	for _, id := range t.order {
		out = append(out, t.rows[id])
	}
	return out, nil
}

func (s *memStore) Get(resource, id string) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.table(resource).rows[id]
	return rec, ok, nil
}

func (s *memStore) Create(resource string, rec Record) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	t.next++
	id := strconv.Itoa(t.next)
	rec["id"] = id
	t.rows[id] = rec
	t.order = append(t.order, id)
	return rec, nil
}

func (s *memStore) Update(resource, id string, rec Record) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	if _, ok := t.rows[id]; !ok {
		return nil, false, nil
	}
	rec["id"] = id
	t.rows[id] = rec
	return rec, true, nil
}

func (s *memStore) Delete(resource, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.table(resource)
	if _, ok := t.rows[id]; !ok {
		return false, nil
	}
	delete(t.rows, id)
	for i, v := range t.order { // ponytail: O(n) delete, an index when a real store replaces this
		if v == id {
			t.order = append(t.order[:i], t.order[i+1:]...)
			break
		}
	}
	return true, nil
}
