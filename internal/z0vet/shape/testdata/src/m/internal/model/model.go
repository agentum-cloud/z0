package model

type Record map[string]any
type Query struct{}

// Tx is the transaction the guarded packages must not read with.
type Tx interface {
	Get(resource, id string) (Record, bool, error)
	List(resource string, q Query) ([]Record, error)
	Insert(resource string, r Record) error
}
