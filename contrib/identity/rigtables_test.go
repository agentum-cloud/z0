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

// The tables of the rig: the one source of the rows most test apps of this package run on. They are an application's OWN tables, which take the place of the
// module's: those testdata/tables.json holds (an administrator named by id, a key that changes keys, a table of oauth_client by which that administrator
// writes a client), the table of mail of testdata/mail.json, and where the file has none the module's own (identitySeed: session, invitation, login_identity,
// passkey). What the module ships is tables.go, and its tests are in tables_z0_test.go. A test never writes a table of the module by hand: it reads the
// rig's, derived through RigTable, and a narrower one is put in force through the API of the app (setTable) over the one rig. The functions are exported
// for the external tests (export_test.go's way).

// Row is one row of a permission table as a test edits it: its key and its JSON text.
type Row struct{ Key, JSON string }

// rigEntry is one table of testdata/tables.json: the members of the table but its rows, and the rows.
type rigEntry struct {
	resource string
	header   map[string]json.RawMessage
	rows     []Row
}

// rigTables reads testdata/tables.json once: the tests run in the directory of the package.
var rigTables = sync.OnceValue(func() map[string]rigEntry { return parseSeed(readFile("testdata/tables.json")) })

// seeded are the other tables of the rig whose rows the tests read: the module's own seed (identitySeed: session, invitation, login_identity) and the
// table of mail of testdata/mail.json, one an application of v0.7.0 wrote, which takes the place of the mail plugin's own.
var seeded = sync.OnceValue(func() map[string]rigEntry {
	out := parseSeed(identitySeed)
	mail, ok := parseSeed(readFile("testdata/mail.json"))["mail"]
	if !ok {
		panic("identity: testdata/mail.json has no table of mail")
	}
	out["mail"] = mail
	return out
})

// The copy of the example's table in testdata is the example's, member for member: the table of oauth_client of testdata/example_oauth_client.json (the rows a registrant meets, which differ from
// testdata/tables.json's on purpose) is examples/identity/testdata/provider.json's. The example is outside this module: a copy of the module alone (a
// module zip) has no example to compare with, and the test says it compared nothing.
func TestTheTestdataCopiesAreTheExamples(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ copy, example, resource string }{
		{"testdata/example_oauth_client.json", "examples/identity/testdata/provider.json", "oauth_client"},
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

// rigTable is the rig's table of res: testdata/tables.json's, else the module's own seed's or the example's table of mail.
func rigTable(res string) (rigEntry, bool) {
	if e, ok := rigTables()[res]; ok {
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
func parseSeed(b []byte) map[string]rigEntry {
	var file []struct {
		Name, Resource string
		Table          map[string]json.RawMessage
	}
	if err := json.Unmarshal(b, &file); err != nil {
		panic(err)
	}
	out := map[string]rigEntry{}
	for _, e := range file {
		if e.Table == nil {
			continue
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(e.Table["rows"], &rows); err != nil {
			panic(err)
		}
		entry := rigEntry{resource: e.Resource, header: map[string]json.RawMessage{}}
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

// RigResources are the resources testdata/tables.json has a table for.
func RigResources() []string {
	var out []string
	for r := range rigTables() {
		out = append(out, r)
	}
	slices.Sort(out)
	return out
}

// ShippedWith returns one whole table for a test of a different last row.
func ShippedWith(resource, row string) string {
	entry := map[string]string{"user": userTable(), "oauth_client": clientTable(), "invitation": inviteSeed}[resource]
	var entries []map[string]any

	if err := json.Unmarshal([]byte("["+entry+"]"), &entries); err != nil {
		panic(err)
	}
	table := entries[0]["table"].(map[string]any)
	var rows []any
	if err := json.Unmarshal([]byte("["+row+"]"), &rows); err != nil {
		panic(err)
	}
	table["rows"] = append(table["rows"].([]any), rows...)
	b, err := json.Marshal(entries[0])
	if err != nil {
		panic(err)
	}
	return string(b)
}

// RigTable is the rig's table of res (the JSON of its permission table), its rows changed by the edits in order. A resource with no table of the rig
// is a fault of the test.
func RigTable(res string, edit ...func([]Row) []Row) string {
	e, ok := rigTable(res)
	if !ok {
		panic("identity: no table of the rig of " + res)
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

// RigEntry is the seed entry of the rig's table of res, edited as RigTable says.
func RigEntry(res string, edit ...func([]Row) []Row) string {
	return `{"name":"` + res + `","resource":"` + res + `","table":` + RigTable(res, edit...) + `}`
}

// RigRow is the rig's row of res with this key (its JSON text), for a test that puts it in a table of its own.
func RigRow(res, key string) string {
	e, _ := rigTable(res)
	for _, r := range e.rows {
		if r.Key == key {
			return r.JSON
		}
	}
	panic("identity: no row of the rig " + key + " of " + res)
}

// RigInputs are the inputs of the rig's table of res, the JSON texts of the members of its array joined by commas (rowsTable's inputs).
func RigInputs(res string) string {
	var buf bytes.Buffer
	e, _ := rigTable(res)
	if err := json.Compact(&buf, e.header["inputs"]); err != nil {
		panic(err)
	}
	return strings.TrimSuffix(strings.TrimPrefix(buf.String(), "["), "]")
}

// Keep keeps the rows of these keys, in the rig's order.
func Keep(keys ...string) func([]Row) []Row {
	return func(rows []Row) []Row {
		for _, k := range keys {
			if !slices.ContainsFunc(rows, func(r Row) bool { return r.Key == k }) {
				panic("identity: no row of the rig " + k)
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
				panic("identity: no row of the rig " + k)
			}
		}
		return slices.DeleteFunc(rows, func(r Row) bool { return slices.Contains(keys, r.Key) })
	}
}

// Before puts rows of the test (JSON texts) ahead of the rig's.
func Before(rows ...string) func([]Row) []Row {
	return func(have []Row) []Row { return append(own(rows), have...) }
}

// After puts rows of the test (JSON texts) behind the rig's.
func After(rows ...string) func([]Row) []Row {
	return func(have []Row) []Row { return append(have, own(rows)...) }
}

// Replace puts the row of the test (a JSON text) in place of the rig's row of key.
func Replace(key, row string) func([]Row) []Row {
	return func(rows []Row) []Row {
		i := slices.IndexFunc(rows, func(r Row) bool { return r.Key == key })
		if i < 0 {
			panic("identity: no row of the rig " + key)
		}
		rows[i] = own([]string{row})[0]
		return rows
	}
}

// Rows puts the rows of the test (JSON texts) in place of every row of the rig's: a table whose rows are the test's subject (what the start or a
// write needs), under the rig's table's header.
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

// RigSeed is the seed of an app of m: the rig's table of each resource m declares that testdata/tables.json has one for, their rows changed by the edits in edit (the key is the resource: the start of an app given a table that lacks
// a row the module needs), then the entries extra of the test's own resources (a note). A nil m is a provider's app, which declares every resource
// testdata/tables.json has a table for. The tables the rig starts on are RigSeed(m, nil, noteTable).
func RigSeed(m *Identity, edit map[string][]func([]Row) []Row, extra ...string) string {
	declared := map[string]bool{}
	if m != nil {
		for _, r := range m.Resources() {
			declared[z0.ResourceName(r)] = true
		}
	}
	var entries []string
	for _, res := range RigResources() {
		if m == nil || declared[res] {
			entries = append(entries, RigEntry(res, edit[res]...))
		}
	}
	return "[" + strings.Join(append(entries, extra...), ",") + "]"
}

// ModuleSigns is the rig's row module-signs (the module's own writes of the signing keys) admitting the module to actions only, the quoted names
// joined by commas: the test of a table that admits it to fewer actions than the rig's row.
func ModuleSigns(actions string) string {
	row, all := RigRow("signing_key", "module-signs"), "["+moduleKeysActions+"]"
	if !strings.Contains(row, all) {
		panic("identity: the rig's row module-signs does not admit " + all)
	}
	return strings.Replace(row, all, "["+actions+"]", 1)
}

// IdentitySeed is the module's own seed (the plugin's: session, invitation, login_identity).
func IdentitySeed() []byte { return identitySeed }

// The condition of a direct sign-in is an allow row's conjunct: in a deny row it would refuse the person themselves and let the application through (Lean
// Intersects.direct_differs_off_polarity). The rows that have it are named here.
func TestTheDirectRowsOfTheModuleAllow(t *testing.T) {
	t.Parallel()
	m := &Identity{cfg: Config{Issuer: "https://id.example.com"}}
	var sites []string
	for res, e := range parseSeed(m.seed()) {
		for _, r := range e.rows {
			if !strings.Contains(r.JSON, `$actor.via`) {
				continue
			}
			if !strings.Contains(r.JSON, direct) && r.Key != "identity-writes-agent-grant" || // (the module's own write for the person: it carries no token)
				!strings.Contains(r.JSON, `"then":{"effect":"allow"`) {
				t.Errorf("the row %s of %s holds another form of the direct sign-in, or refuses by it: %s", r.Key, res, r.JSON)
			}
			sites = append(sites, res+" "+r.Key)
		}
	}
	slices.Sort(sites)
	want := []string{"api_key login-changes-own", "api_key person-activates", "api_key person-mints", "invitation owner-invites", "oauth_client owners-change-addresses", "oauth_client owners-change-clients", "oauth_client owners-make-clients", "oauth_client people-find-assistants",
		"oauth_grant identity-writes-agent-grant", "oauth_grant own-grants-end", "user owners-enable", "user owners-offboard"}
	if !slices.Equal(sites, want) {
		t.Errorf("the rows that ask for a direct sign-in: %v, want %v", sites, want)
	}
}
