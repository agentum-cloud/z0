package z0

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
)

// Filter is one condition of a list: the field, a comparison and a value in its
// Record form (a string, a json.Number or a bool). A NULL never matches.
type Filter struct {
	Field string
	Type  Type
	Op    string // "eq", "gt", "gte", "lt" or "lte"
	Value any
}

// Position is where a page ended: the sort value and the id of its last record.
type Position struct {
	Value any
	ID    string
}

// Query is what a Store needs to find one page of a list. The order is
// (SortField, id), both ascending or both descending, so it is total and a page
// can continue after a Position even when the record there changed or was deleted.
type Query struct {
	Filters        []Filter
	SortField      string // created_at, updated_at, or a field with Sort
	SortType       Type
	Desc           bool
	After          *Position // nil for the first page
	Limit          int
	IncludeDeleted bool
}

// The cursor of a page is a token that holds where the page ended and which
// sort it belongs to. ponytail: it does not bind the filters, a cursor used with
// other filters just continues from that position.
type cursorToken struct {
	K string `json:"k"`
	D bool   `json:"d,omitempty"`
	V any    `json:"v"`
	I string `json:"i"`
}

func encodeCursor(key string, desc bool, last Record) string {
	b, _ := json.Marshal(cursorToken{key, desc, last[key], last["id"].(string)})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s, key string, t Type, desc bool) (*Position, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	var c cursorToken
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		err = dec.Decode(&c)
	}
	if _, ok := parseUUID(c.I); err != nil || !ok || c.V == nil || !types[t].check(c.V) {
		return nil, errors.New("cursor is not valid")
	}
	if c.K != key || c.D != desc {
		return nil, errors.New("cursor was made for another sort")
	}
	return &Position{c.V, c.I}, nil
}
