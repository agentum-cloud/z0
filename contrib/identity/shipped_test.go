// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/agentum-cloud/z0"
)

// The shipped rows: the one source of the rows every test app of this package is built on. They are the rows testdata/tables.json holds (the
// README's example, started by a test) and the module's own seed (identitySeed: session, invitation, login_identity). A test never writes a table of
// the module by hand: it reads the shipped one, derived through Shipped, and a table narrower than the shipped one is put in force through the API of
// the app (setTable) over the one rig. The functions are exported for the external tests (export_test.go's way).

// Row is one row of a permission table as a test edits it: its key and its JSON text.
type Row struct{ Key, JSON string }

// shippedEntry is one table of testdata/tables.json: the members of the table but its rows, and the rows.
type shippedEntry struct {
	resource string
	header   map[string]json.RawMessage
	rows     []Row
}

// shipped reads testdata/tables.json once: the tests run in the directory of the package.
var shipped = sync.OnceValue(func() map[string]shippedEntry {
	b, err := os.ReadFile("testdata/tables.json")
	if err != nil {
		panic(err)
	}
	var file []struct {
		Name, Resource string
		Table          map[string]json.RawMessage
	}
	if err := json.Unmarshal(b, &file); err != nil {
		panic(err)
	}
	out := map[string]shippedEntry{}
	for _, e := range file {
		var rows []json.RawMessage
		if err := json.Unmarshal(e.Table["rows"], &rows); err != nil {
			panic(err)
		}
		entry := shippedEntry{resource: e.Resource, header: map[string]json.RawMessage{}}
		for k, v := range e.Table {
			if k != "rows" {
				entry.header[k] = v
			}
		}
		for _, r := range rows {
			var k struct{ Key string }
			if err := json.Unmarshal(r, &k); err != nil {
				panic(err)
			}
			var buf bytes.Buffer
			if err := json.Compact(&buf, r); err != nil {
				panic(err)
			}
			entry.rows = append(entry.rows, Row{k.Key, buf.String()})
		}
		out[e.Resource] = entry
	}
	return out
})

// ShippedResources are the resources testdata/tables.json has a table for.
func ShippedResources() []string {
	var out []string
	for r := range shipped() {
		out = append(out, r)
	}
	slices.Sort(out)
	return out
}

// Shipped is the shipped table of res (the JSON of its permission table), its rows changed by the edits in order. A resource with no shipped table
// is a fault of the test.
func Shipped(res string, edit ...func([]Row) []Row) string {
	e, ok := shipped()[res]
	if !ok {
		panic("identity: no shipped table of " + res)
	}
	rows := slices.Clone(e.rows)
	for _, f := range edit {
		rows = f(rows)
	}
	texts := make([]string, len(rows))
	for i, r := range rows {
		texts[i] = r.JSON
	}
	members := []string{}
	for k, v := range e.header {
		members = append(members, fmt.Sprintf("%q:%s", k, v))
	}
	slices.Sort(members)
	return "{" + strings.Join(append(members, `"rows":[`+strings.Join(texts, ",")+`]`), ",") + "}"
}

// ShippedEntry is the seed entry of the shipped table of res, edited as Shipped says.
func ShippedEntry(res string, edit ...func([]Row) []Row) string {
	return `{"name":"` + res + `","resource":"` + res + `","table":` + Shipped(res, edit...) + `}`
}

// ShippedRow is the shipped row of res with this key (its JSON text), for a test that puts it in a table of its own.
func ShippedRow(res, key string) string {
	for _, r := range shipped()[res].rows {
		if r.Key == key {
			return r.JSON
		}
	}
	panic("identity: no shipped row " + key + " of " + res)
}

// ShippedInputs are the inputs of the shipped table of res, the JSON texts of the members of its array joined by commas (rowsTable's inputs).
func ShippedInputs(res string) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, shipped()[res].header["inputs"]); err != nil {
		panic(err)
	}
	return strings.TrimSuffix(strings.TrimPrefix(buf.String(), "["), "]")
}

// Keep keeps the rows of these keys, in the shipped order.
func Keep(keys ...string) func([]Row) []Row {
	return func(rows []Row) []Row {
		for _, k := range keys {
			if !slices.ContainsFunc(rows, func(r Row) bool { return r.Key == k }) {
				panic("identity: no shipped row " + k)
			}
		}
		return slices.DeleteFunc(rows, func(r Row) bool { return !slices.Contains(keys, r.Key) })
	}
}

// Drop drops the rows of these keys.
func Drop(keys ...string) func([]Row) []Row {
	return func(rows []Row) []Row {
		for _, k := range keys {
			if !slices.ContainsFunc(rows, func(r Row) bool { return r.Key == k }) {
				panic("identity: no shipped row " + k)
			}
		}
		return slices.DeleteFunc(rows, func(r Row) bool { return slices.Contains(keys, r.Key) })
	}
}

// Before puts rows of the test (JSON texts) ahead of the shipped ones.
func Before(rows ...string) func([]Row) []Row {
	return func(have []Row) []Row { return append(own(rows), have...) }
}

// After puts rows of the test (JSON texts) behind the shipped ones.
func After(rows ...string) func([]Row) []Row {
	return func(have []Row) []Row { return append(have, own(rows)...) }
}

// Replace puts the row of the test (a JSON text) in place of the shipped row of key.
func Replace(key, row string) func([]Row) []Row {
	return func(rows []Row) []Row {
		i := slices.IndexFunc(rows, func(r Row) bool { return r.Key == key })
		if i < 0 {
			panic("identity: no shipped row " + key)
		}
		rows[i] = own([]string{row})[0]
		return rows
	}
}

// Rows puts the rows of the test (JSON texts) in place of every shipped row: a table whose rows are the test's subject (what the start or a
// write needs), under the shipped table's header.
func Rows(rows ...string) func([]Row) []Row {
	return func([]Row) []Row { return own(rows) }
}

// own is the rows of texts, each one row or several joined by commas.
func own(texts []string) []Row {
	var out []Row
	for _, t := range texts {
		var rows []json.RawMessage
		if err := json.Unmarshal([]byte("["+t+"]"), &rows); err != nil {
			panic(err)
		}
		for _, r := range rows {
			var k struct{ Key string }
			if err := json.Unmarshal(r, &k); err != nil {
				panic(err)
			}
			out = append(out, Row{k.Key, string(r)})
		}
	}
	return out
}

// ShippedAll is the seed of every shipped table (a provider's app declares each resource testdata/tables.json has a table for), the tables in
// edit changed (the key is the resource).
func ShippedAll(edit map[string][]func([]Row) []Row) string {
	var entries []string
	for _, res := range ShippedResources() {
		entries = append(entries, ShippedEntry(res, edit[res]...))
	}
	return "[" + strings.Join(entries, ",") + "]"
}

// ShippedSeedJSON is the seed of an app of m: the shipped table of each resource m declares that testdata/tables.json has one for, and the entries
// of the test's own resources (extra: the table of a resource of the test, a note). The tables the rig starts on are exactly this; a test of the
// start of an app with a table that lacks a row edits the shipped one (ShippedSeedEdited).
func ShippedSeedJSON(m *Module, extra ...string) string { return ShippedSeedEdited(m, nil, extra...) }

// ShippedSeedEdited is ShippedSeedJSON with the rows of the tables in edit changed (the key is the resource): the start of an app that is given a
// table without a row the module needs.
func ShippedSeedEdited(m *Module, edit map[string][]func([]Row) []Row, extra ...string) string {
	return ShippedSeedOmitting(m, nil, edit, extra...)
}

// ShippedSeedOmitting is ShippedSeedEdited with no table of the resources omit: the app that ships none of them.
func ShippedSeedOmitting(m *Module, omit []string, edit map[string][]func([]Row) []Row, extra ...string) string {
	have := map[string]bool{}
	for _, r := range m.Resources() {
		have[z0.ResourceName(r)] = true
	}
	var entries []string
	for _, res := range ShippedResources() {
		if have[res] && !slices.Contains(omit, res) {
			entries = append(entries, ShippedEntry(res, edit[res]...))
		}
	}
	return "[" + strings.Join(append(entries, extra...), ",") + "]"
}

// ShippedSeed is ShippedSeedJSON as the option of an app.
func ShippedSeed(m *Module, extra ...string) z0.Option {
	return z0.WithSeed([]byte(ShippedSeedJSON(m, extra...)))
}

// IdentitySeed is the module's own seed (the plugin's: session, invitation, login_identity).
func IdentitySeed() []byte { return identitySeed }
