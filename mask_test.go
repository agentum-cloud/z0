// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// The permission tables of maskSeed judge Notice and Mailing, the target of its edge.
type Notice struct{ Schema }

func (Notice) Fields() []Field {
	return []Field{String("title").MaxLen(20), String("note").MaxLen(20).Default("")}
}
func (Notice) Edges() []Edge { return []Edge{To("mailing", Mailing{}).Optional()} }

// Scopes declares settings:reveal, the scope a token holds to see a masked field (mask_query_test).
func (Notice) Scopes() []string { return []string{"settings:reveal"} }

const (
	personCreates = `{"key":"person-creates","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	memoReaders   = `{"key":"readers","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":["title"]}}`
	openNotes     = `{"key":"open-notes","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"title","eq":"open"}]},"then":{"effect":"allow","fields":["title","note","mailing_id"]}}`
)

// maskSeed is a table of memo of rows, and a table of mailing that lets a person create and read every field.
func maskSeed(rows ...string) []byte {
	table := func(name, res string, rows ...string) string {
		return `{"name":"` + name + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
			`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
	}
	return []byte(`[` + table("notices", "notice", rows...) + `,` + table("mailings", "mailing", personCreates,
		`{"key":"read","when":{"all":[{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`) + `]`)
}

// maskApp serves Notice and Mailing under the tables of rows; newNotice creates a memo of title as a person, with a mailing.
func maskApp(t *testing.T, rows ...string) *authFixture {
	t.Helper()
	return newAuth(t, kindVerifier, []Interface{Notice{}, Mailing{}}, WithSeed(maskSeed(rows...)), WithAnonymous())
}

func (f *authFixture) newNotice(t *testing.T, title string) string {
	t.Helper()
	w := f.send(t, "/mailings", `{"title":"m"}`, bearerOf("person")...)
	var m struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &m); w.Code != 201 || err != nil {
		t.Fatalf("mailing: %d %s", w.Code, w.Body)
	}
	w = f.send(t, "/notices", `{"title":"`+title+`","note":"secret","mailing_id":"`+m.ID+`"}`, bearerOf("person")...)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil || rec.ID == "" {
		t.Fatalf("memo: %d %s", w.Code, w.Body)
	}
	return rec.ID
}

// fieldsOf is which of names the JSON object body holds.
func fieldsOf(t *testing.T, body []byte, names ...string) map[string]bool {
	t.Helper()
	var o map[string]any
	if err := json.Unmarshal(body, &o); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	out := map[string]bool{}
	for _, n := range names {
		_, out[n] = o[n]
	}
	return out
}

var maskNames = []string{"title", "note", "mailing_id", "created_by", "updated_by"}

// A get shows the union of the fields of the allow rows true on the record (draft §6): readers gives title only; on a record titled open,
// open-notes adds note and the edge. A masked field is absent from the body, never null.
func TestMaskGet(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, memoReaders, openNotes)
	closed, open := f.newNotice(t, "closed"), f.newNotice(t, "open")
	for id, want := range map[string]map[string]bool{
		closed: {"title": true},
		open:   {"title": true, "note": true, "mailing_id": true},
	} {
		w := f.do("GET", "/notices/"+id, bearerOf("person")...)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		for n, has := range fieldsOf(t, w.Body.Bytes(), maskNames...) {
			if has != want[n] {
				t.Errorf("%s: %s shown %v, want %v: %s", id, n, has, want[n], w.Body)
			}
		}
	}
}

// A list shows of each record exactly what a get of it shows.
func TestMaskListIsGet(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, memoReaders, openNotes)
	f.newNotice(t, "closed")
	f.newNotice(t, "open")
	w := f.do("GET", "/notices", bearerOf("person")...)
	var l struct{ Items []json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &l); w.Code != 200 || err != nil || len(l.Items) != 2 {
		t.Fatalf("%d %v %s", w.Code, err, w.Body)
	}
	notes := 0
	for _, item := range l.Items {
		var rec struct{ ID string }
		_ = json.Unmarshal(item, &rec)
		g := f.do("GET", "/notices/"+rec.ID, bearerOf("person")...)
		got, want := fieldsOf(t, item, maskNames...), fieldsOf(t, g.Body.Bytes(), maskNames...)
		for _, n := range maskNames {
			if got[n] != want[n] {
				t.Errorf("%s: %s in the list %v, in the get %v", rec.ID, n, got[n], want[n])
			}
		}
		if got["note"] {
			notes++
		}
	}
	if notes != 1 { // the open record only
		t.Errorf("the list shows the note of %d records, want 1: %s", notes, w.Body)
	}
}

// A masked edge expands nothing; the same edge where it is shown expands its target.
func TestMaskExpand(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, memoReaders, openNotes)
	closed, open := f.newNotice(t, "closed"), f.newNotice(t, "open")
	for id, want := range map[string]bool{closed: false, open: true} {
		w := f.do("GET", "/notices/"+id+"?expand=mailing", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
		if got := strings.Contains(w.Body.String(), `"_embedded":{"mailing":{`); w.Code != 200 || got != want {
			t.Errorf("%s: %d, the mailing expanded %v, want %v: %s", id, w.Code, got, want, w.Body)
		}
	}
}

// A visitor admitted by a row that lists fields sees the stamps only when the row names them.
func TestMaskVisitorStamps(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		fields string
		want   bool
	}{{`["title"]`, false}, {`["title","created_by","updated_by"]`, true}} {
		visitors := `{"key":"visitors","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":` + c.fields + `}}`
		f := maskApp(t, personCreates, visitors)
		id := f.newNotice(t, "closed")
		w := f.do("GET", "/notices/"+id)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", c.fields, w.Code, w.Body)
		}
		got := fieldsOf(t, w.Body.Bytes(), "created_by", "updated_by", "note")
		if got["created_by"] != c.want || got["updated_by"] != c.want || got["note"] {
			t.Errorf("%s: %v, want the stamps %v and no note: %s", c.fields, got, c.want, w.Body)
		}
	}
}

// The answer of a write shows what a get of the record shows: the create's answer of a memo has no note unless a get rule gives it.
func TestMaskWriteAnswer(t *testing.T) {
	t.Parallel()
	f := maskApp(t, personCreates, memoReaders)
	w := f.send(t, "/notices", `{"title":"closed","note":"secret"}`, bearerOf("person")...)
	if got := fieldsOf(t, w.Body.Bytes(), "title", "note"); w.Code != 201 || !got["title"] || got["note"] {
		t.Errorf("%d %v: %s", w.Code, got, w.Body)
	}
}

// The controls of a get are probed on the masked record, as a list's: a row that offers the update on a hidden note must not tell the
// note by its control. The note is "secret" on both records; it is shown on the open one only, so only that one offers the update.
func TestMaskGetControlsReadTheMaskedRecord(t *testing.T) {
	t.Parallel()
	edits := `{"key":"secret-edits","when":{"all":[{"field":"$request.action","in":["update","patch"]},{"field":"note","eq":"secret"}]},"then":{"effect":"allow"}}`
	f := maskApp(t, personCreates, memoReaders, openNotes, edits)
	closed, open := f.newNotice(t, "closed"), f.newNotice(t, "open")
	for id, want := range map[string]bool{closed: false, open: true} {
		w := f.do("GET", "/notices/"+id, append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
		var d struct {
			Controls map[string]any `json:"_controls"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil {
			t.Fatalf("%s: %d %s", id, w.Code, w.Body)
		}
		_, got := d.Controls["update"]
		if got != want {
			t.Errorf("%s: the update offered %v, want %v: %v", id, got, want, d.Controls)
		}
	}
}

// Keyring is a row of a Redacted value, judged by the Q4 row of S27: a get or a list of a redacted record by a token without settings:reveal
// is denied.
type Keyring struct{ Schema }

func (Keyring) Fields() []Field {
	return []Field{String("value").MaxLen(20), Bool("redacted").Default(true)}
}

// Scopes declares settings:reveal, the name the q4 row reads.
func (Keyring) Scopes() []string { return []string{"settings:reveal"} }

const q4 = `{"key":"redacted-needs-reveal","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"redacted","eq":true},{"field":"$request.scopes","lacks":"settings:reveal"}]},"then":{"effect":"deny"}}`

// The answer of an update of a Redacted record to a token without settings:reveal has no value: the record is outside its get scope
// (verdict-157-lean #1).
func TestMaskUpdateAnswerOfARedactedRecord(t *testing.T) {
	t.Parallel()
	rows := []string{q4, `{"key":"person-writes","when":{"all":[{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`}
	seed := `[{"name":"keyrings","resource":"keyring","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
		`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`
	verify := func(_ context.Context, tok string) (Principal, error) {
		p := Principal{Actor: "u-" + tok, Kind: KindPerson, Scopes: []string{"keyrings:read", "keyrings:create", "keyrings:update"}, Audience: bothAud}
		if tok == "reveal" {
			p.Scopes = append(p.Scopes, "settings:reveal")
		}
		return p, nil
	}
	f := newAuth(t, verify, []Interface{Keyring{}}, WithSeed([]byte(seed)))
	w := f.send(t, "/keyrings", `{"value":"s3cret","redacted":true}`, bearerOf("reveal")...)
	var rec struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != 201 || err != nil || !strings.Contains(w.Body.String(), "s3cret") {
		t.Fatalf("create with reveal: %d %s", w.Code, w.Body)
	}
	req := httptest.NewRequest("PUT", "/keyrings/"+rec.ID, strings.NewReader(`{"value":"s3cret2","redacted":true}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("Authorization", "Bearer plain")
	u := httptest.NewRecorder()
	f.app.ServeHTTP(u, req)
	if got := fieldsOf(t, u.Body.Bytes(), "value", "redacted"); u.Code != 200 || got["value"] || strings.Contains(u.Body.String(), "s3cret") {
		t.Errorf("the update answer to a token without reveal: %d %v %s", u.Code, got, u.Body)
	}
}
