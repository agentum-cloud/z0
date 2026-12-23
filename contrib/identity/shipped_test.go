// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The shipped rows: the one source of the rows every test app of this package is built on. They are the rows testdata/tables.json holds (the
// README's example, started by a test), the module's own seed (identitySeed: session, invitation, login_identity) and the table of mail of
// testdata/mail.json (examples/identity/seed.json's). A test never writes a table of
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
var shipped = sync.OnceValue(func() map[string]shippedEntry { return parseSeed(readFile("testdata/tables.json")) })

// seeded are the other shipped tables whose rows the tests read: the module's own seed (identitySeed: session, invitation, login_identity) and the
// table of mail of testdata/mail.json, the one examples/identity/seed.json ships (docs/identity.md "The rows the module needs": an app that lists
// the mail plugin writes it; contrib/mail ships no rows). The copy is held to the example's by TestTheTestdataCopiesAreTheExamples.
var seeded = sync.OnceValue(func() map[string]shippedEntry {
	out := parseSeed(identitySeed)
	mail, ok := parseSeed(readFile("testdata/mail.json"))["mail"]
	if !ok {
		panic("identity: testdata/mail.json has no table of mail")
	}
	out["mail"] = mail
	return out
})

// The copies of the example's tables in testdata are the example's, member for member: the table of mail of testdata/mail.json is
// examples/identity/seed.json's, the table of oauth_client of testdata/example_oauth_client.json (the rows a registrant meets, which differ from
// testdata/tables.json's on purpose) is examples/identity/testdata/seed.json's. The example is outside this module: a copy of the module alone (a
// module zip) has no example to compare with, and the test says it compared nothing.
func TestTheTestdataCopiesAreTheExamples(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ copy, example, resource string }{
		{"testdata/mail.json", "examples/identity/seed.json", "mail"},
		{"testdata/example_oauth_client.json", "examples/identity/testdata/seed.json", "oauth_client"},
	} {
		example, err := os.ReadFile("../../" + c.example)
		if errors.Is(err, fs.ErrNotExist) {
			t.Logf("%s is not here (the module outside its repository): compared nothing with %s", c.example, c.copy)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		entries := func(b []byte) (out []any) {
			var file []map[string]any
			if err := json.Unmarshal(b, &file); err != nil {
				t.Fatal(err)
			}
			for _, e := range file {
				if e["resource"] == c.resource {
					out = append(out, e)
				}
			}
			return out
		}
		got, want := entries(readFile(c.copy)), entries(example)
		if len(want) != 1 || !reflect.DeepEqual(got, want) {
			t.Errorf("the table of %s of %s differs from %s's:\n got %v\nwant %v", c.resource, c.copy, c.example, got, want)
			continue
		}
		t.Logf("compared the entry of %s of %s with %s's: equal", c.resource, c.copy, c.example)
	}
}

// shippedTable is the shipped table of res: testdata/tables.json's, else the module's own seed's or the example's table of mail.
func shippedTable(res string) (shippedEntry, bool) {
	if e, ok := shipped()[res]; ok {
		return e, true
	}
	e, ok := seeded()[res]
	return e, ok
}

func readFile(name string) []byte {
	b, err := os.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return b
}

// parseSeed is the tables of a seed (a JSON array of entries) by resource; an entry with no table (a flow) is skipped.
func parseSeed(b []byte) map[string]shippedEntry {
	var file []struct {
		Name, Resource string
		Table          map[string]json.RawMessage
	}
	if err := json.Unmarshal(b, &file); err != nil {
		panic(err)
	}
	out := map[string]shippedEntry{}
	for _, e := range file {
		if e.Table == nil {
			continue
		}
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
}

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
	e, ok := shippedTable(res)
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
	e, _ := shippedTable(res)
	for _, r := range e.rows {
		if r.Key == key {
			return r.JSON
		}
	}
	panic("identity: no shipped row " + key + " of " + res)
}

// ShippedInputs are the inputs of the shipped table of res, the JSON texts of the members of its array joined by commas (rowsTable's inputs).
func ShippedInputs(res string) string {
	var buf bytes.Buffer
	e, _ := shippedTable(res)
	if err := json.Compact(&buf, e.header["inputs"]); err != nil {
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

// ShippedSeed is the seed of an app of m: the shipped table of each resource m declares that testdata/tables.json has one for, but those in omit
// (an app that ships none of them), their rows changed by the edits in edit (the key is the resource: the start of an app given a table that lacks
// a row the module needs), then the entries extra of the test's own resources (a note). A nil m is a provider's app, which declares every resource
// testdata/tables.json has a table for. The tables the rig starts on are ShippedSeed(m, nil, nil, noteTable).
func ShippedSeed(m *Identity, omit []string, edit map[string][]func([]Row) []Row, extra ...string) string {
	declared := map[string]bool{}
	if m != nil {
		for _, r := range m.Resources() {
			declared[z0.ResourceName(r)] = true
		}
	}
	var entries []string
	for _, res := range ShippedResources() {
		if (m == nil || declared[res]) && !slices.Contains(omit, res) {
			entries = append(entries, ShippedEntry(res, edit[res]...))
		}
	}
	return "[" + strings.Join(append(entries, extra...), ",") + "]"
}

// ModuleSigns is the shipped row module-signs (the module's own writes of the signing keys) admitting the module to actions only, the quoted names
// joined by commas: the test of a table that admits it to fewer actions than the shipped row.
func ModuleSigns(actions string) string {
	row, all := ShippedRow("signing_key", "module-signs"), "["+moduleKeysActions+"]"
	if !strings.Contains(row, all) {
		panic("identity: the shipped row module-signs does not admit " + all)
	}
	return strings.Replace(row, all, "["+actions+"]", 1)
}

// IdentitySeed is the module's own seed (the plugin's: session, invitation, login_identity).
func IdentitySeed() []byte { return identitySeed }
