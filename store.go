package z0

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Record is one stored row, user fields and system fields together. A Record
// that has been stored is never changed in place; a caller that edits one copies it.
type Record map[string]any

// ErrConflict matches the error of a write that would give two live records the
// same value in a Unique field; the error itself is a *ConflictError.
var ErrConflict = errors.New("z0: unique field conflict")

// ConflictError names the Unique field that already has the value. Err, when
// set, is the error of the database it was made from.
type ConflictError struct {
	Field string
	Err   error
}

func (e *ConflictError) Error() string {
	return "z0: a record with this " + e.Field + " already exists"
}
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }
func (e *ConflictError) Unwrap() error        { return e.Err }

var (
	// ErrContention is returned by Do when PostgreSQL kept refusing to serialize the transaction.
	ErrContention = errors.New("z0: too many concurrent writes; try again")
	// ErrNotFound is returned by Update for a record that is not there.
	ErrNotFound = errors.New("z0: no such record")
	// ErrReadOnly is returned by a write in a View.
	ErrReadOnly = errors.New("z0: write in a read-only transaction")
)

// errPreconditionFailed means an If-Match did not name the version of the record.
var errPreconditionFailed = errors.New("z0: precondition failed")

// A Store keeps records and runs transactions over them. It is storage and
// nothing else: the rules of the API (versions, If-Match, soft delete, system
// fields) are written once in ops.go and run inside a Tx, so a new Store only
// has to store, find and list rows.
type Store interface {
	// Do runs fn in one transaction and commits when it returns nil. The Store may
	// run fn again from the start when the database asks for it (the PostgreSQL
	// Store does, on a serialization failure), so fn must have no effect outside
	// its Tx, and an error from fn rolls everything back.
	Do(ctx context.Context, fn func(tx Tx) error) error
	// View runs fn for reading; a write through its Tx returns ErrReadOnly.
	View(ctx context.Context, fn func(tx Tx) error) error
}

// Tx is what a transaction can do. A Record handed to Insert or Update is
// complete: id, version, created_*, updated_* and deleted_* are already set.
type Tx interface {
	// Get returns the record with id, deleted or not; ok is false when there is none.
	Get(resource, id string) (rec Record, ok bool, err error)
	// List returns the page q asks for: the records that satisfy every filter,
	// the live ones only unless q.IncludeDeleted, in the order of q, after q.After.
	List(resource string, q Query) ([]Record, error)
	// Insert stores a new record. A Unique clash with a live record is a *ConflictError.
	Insert(resource string, rec Record) error
	// Update replaces the record that has rec's id, with the same Unique rule. It
	// returns ErrNotFound when there is no such record.
	Update(resource string, rec Record) error

	// LoadKey returns the answer kept for an Idempotency-Key, if it was kept at
	// or after since.
	LoadKey(actor, key string, since time.Time) (KeyRecord, bool, error)
	// SaveKey keeps an answer under its (Actor, Key); an older one kept before
	// since is replaced, a fresher one is an error.
	SaveKey(k KeyRecord, since time.Time) error
	// PurgeKeys forgets the keys kept before the given time and says how many.
	PurgeKeys(before time.Time) (int, error)
}

// newID returns a random UUID (version 4).
func newID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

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
