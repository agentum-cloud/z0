// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Stash is a record its owner alone may use (18.13: the rows read the stored field).
type Stash struct{ Schema }

// stashID is the typed id an app may keep for a stash.
type stashID string

func (Stash) Fields() []Field { return []Field{String("owner").MaxLen(20)} }

func init() { rowsOf[reflect.TypeOf(Stash{})] = ownRows("owner") }

// storedWorld is an app over PostgreSQL whose token is the actor's id, and what a test needs to make records and to ask about them.
type storedWorld struct {
	t   *testing.T
	app *App
}

func newStoredWorld(t *testing.T, schemas ...Interface) storedWorld {
	t.Helper()
	asToken := func(_ context.Context, tok string) (Principal, error) {
		return Principal{Actor: tok, Kind: KindPerson, Audience: bothAud, Claims: map[string]any{"token_kind": "person"}}, nil
	}
	return storedWorld{t, newAuth(t, asToken, schemas).app}
}

// call is a request of the actor tok; it answers the status, the id of the record in the body and its ETag.
func (w storedWorld) call(tok, method, path, body, match string) (int, string, string) {
	w.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host, req.Header = "localhost", http.Header{"Authorization": {"Bearer " + tok}, "Content-Type": {"application/json"}}
	if method == "PATCH" {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	if match != "" {
		req.Header.Set("If-Match", match)
	}
	rec := httptest.NewRecorder()
	w.app.ServeHTTP(rec, req)
	var out struct{ ID string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out.ID, rec.Header().Get("ETag")
}

// do is a request that must answer want, with the If-Match of the record as it is now when path names one.
func (w storedWorld) do(tok, method, path, body string, want int) string {
	w.t.Helper()
	match := ""
	if method == "PATCH" || method == "DELETE" || strings.HasSuffix(path, "/restore") {
		_, _, match = w.call(tok, "GET", strings.TrimSuffix(path, "/restore"), "", "")
	}
	code, id, _ := w.call(tok, method, path, body, match)
	if code != want {
		w.t.Fatalf("%s %s by %s: %d, want %d", method, path, tok, code, want)
	}
	return id
}

// ask is z0.Allowed of req for the person actor.
func (w storedWorld) ask(actor string, req Request) error {
	w.t.Helper()
	err := Allowed(w.app.carry(w.t.Context()), req, Principal{Actor: actor, Kind: KindPerson})
	if err != nil && !errors.Is(err, ErrForbidden) {
		w.t.Fatalf("%s asks %+v: %v", actor, req, err)
	}
	return err
}

func (w storedWorld) expect(name, actor string, req Request, yes bool) {
	w.t.Helper()
	if err := w.ask(actor, req); (err == nil) != yes {
		w.t.Errorf("%s: %v, want yes=%v", name, err, yes)
	}
}

// Allowed judges the record the store holds, once: Old (and a masked or stale copy of it, which a flow's step passes) says only which record.
func TestAllowedJudgesTheStoredRecordNotTheGivenOld(t *testing.T) {
	t.Parallel()
	w := newStoredWorld(t, Stash{})
	mine, bobs := w.do("ann", "POST", "/stashes", `{"owner":"ann"}`, 201), w.do("bob", "POST", "/stashes", `{"owner":"bob"}`, 201)
	raw, ok := model.UUIDBytes(bobs)
	if !ok {
		t.Fatalf("%s is no id", bobs)
	}
	bobBytes := [16]byte(raw)
	old := func(id, owner string) map[string]any { return map[string]any{"id": id, "owner": owner} }
	for _, c := range []struct {
		name, actor string
		req         Request
		yes         bool
	}{
		{"get, stored ann's, claimed bob's, by ann", "ann", Request{Op: OpGet, Old: old(mine, "bob")}, true},
		{"get, stored ann's, claimed bob's, by bob", "bob", Request{Op: OpGet, Old: old(mine, "bob")}, false},
		{"get, stored ann's, the field masked out of Old", "ann", Request{Op: OpGet, Old: map[string]any{"id": mine}}, true},
		{"get, stored bob's, claimed ann's, by ann", "ann", Request{Op: OpGet, Old: old(bobs, "ann")}, false},
		{"delete, stored ann's, claimed bob's, by ann", "ann", Request{Op: OpDelete, Old: old(mine, "bob")}, true},
		{"update, stored ann's, claimed bob's, by ann", "ann", Request{Op: OpUpdate, Old: old(mine, "bob"), New: map[string]any{"owner": "ann"}}, true},
		{"update, stored ann's, leaving ann", "ann", Request{Op: OpUpdate, Old: old(mine, "ann"), New: map[string]any{"owner": "bob"}}, false},
		{"update, stored bob's, claimed ann's, by ann", "ann", Request{Op: OpUpdate, Old: old(bobs, "ann"), New: map[string]any{"owner": "ann"}}, false},
		// a patch is the stored record with New laid over it: what Old and New hide of the record is unchanged (a flow's step asks with the masked read)
		{"patch, stored ann's, Old and New hold the id only", "ann", Request{Op: OpPatch, Old: map[string]any{"id": mine}, New: map[string]any{"id": mine}}, true},
		{"patch, stored ann's, the patch leaves ann", "ann", Request{Op: OpPatch, Old: map[string]any{"id": mine}, New: map[string]any{"id": mine, "owner": "bob"}}, false},
		{"patch, stored bob's, Old and New hold the id only, by ann", "ann", Request{Op: OpPatch, Old: map[string]any{"id": bobs}, New: map[string]any{"id": bobs}}, false},
		// an id that is not text names no stored record: the question is refused, never judged on the Old it carries
		{"get, bob's id as a named string type, Old says ann's", "ann", Request{Op: OpGet, Old: map[string]any{"id": stashID(bobs), "owner": "ann"}}, false},
		{"get, bob's id as 16 bytes, Old says ann's", "ann", Request{Op: OpGet, Old: map[string]any{"id": bobBytes, "owner": "ann"}}, false},
		{"get, ann's id as a named string type, by ann", "ann", Request{Op: OpGet, Old: map[string]any{"id": stashID(mine), "owner": "ann"}}, false},
	} {
		c.req.Resource = "stash"
		w.expect(c.name, c.actor, c.req, c.yes)
	}
}

// A deleted record is refused unless a restore or a get that sets IncludeDeleted asks; then it is judged as stored, as the list of the
// deleted ones answers.
func TestAllowedOfADeletedRecordWithIncludeDeletedJudgesIt(t *testing.T) {
	t.Parallel()
	w := newStoredWorld(t, Stash{})
	id := w.do("ann", "POST", "/stashes", `{"owner":"ann"}`, 201)
	w.do("ann", "DELETE", "/stashes/"+id, "", 204)
	claimed := map[string]any{"id": id, "owner": "bob"}
	for _, c := range []struct {
		name, actor string
		req         Request
		yes         bool
	}{
		{"get", "ann", Request{Op: OpGet, Old: claimed}, false},
		{"get with the deleted ones, by ann", "ann", Request{Op: OpGet, IncludeDeleted: true, Old: claimed}, true},
		{"get with the deleted ones, by bob", "bob", Request{Op: OpGet, IncludeDeleted: true, Old: claimed}, false},
		{"update", "ann", Request{Op: OpUpdate, Old: claimed, New: map[string]any{"owner": "ann"}}, false},
		{"restore, by ann", "ann", Request{Op: OpRestore, Old: claimed}, true},
		{"restore, by bob", "bob", Request{Op: OpRestore, Old: claimed}, false},
	} {
		c.req.Resource = "stash"
		w.expect(c.name, c.actor, c.req, c.yes)
	}
}

// A stored record's writers are the stored ones, whatever the question says: Alice wrote a part of the folio, so she may not approve it,
// though the question names no writer or other ones.
func TestAllowedWithStaleWritersJudgesTheStoredWriters(t *testing.T) {
	t.Parallel()
	w := newStoredWorld(t, Folio{}, FolioLine{})
	f := w.do("carol", "POST", "/folios", `{"title":"t"}`, 201)
	w.do("carol", "PATCH", "/folios/"+f, `{"status":"submitted"}`, 200)
	w.do("alice", "PATCH", "/folios/"+f, `{"title":"u"}`, 200)
	submitted := map[string]any{"id": f, "status": "submitted"}
	approved := map[string]any{"id": f, "status": "approved"}
	for _, c := range []struct {
		name, actor string
		writers     []Author
		yes         bool
	}{
		{"alice, no writers named", "alice", nil, false},
		{"alice, the writers omit her", "alice", []Author{{Actor: "carol"}}, false},
		{"carol, the writers name dan only", "carol", []Author{{Actor: "dan"}}, false},
		{"dan wrote nothing, the question says he did", "dan", []Author{{Actor: "dan"}}, true},
		{"dan, no writers named", "dan", nil, true},
	} {
		w.expect(c.name, c.actor, Request{Resource: "folio", Op: OpPatch, Old: submitted, New: approved, Writers: c.writers}, c.yes)
	}
}

// An Unstored resource has no record to read: a get with IncludeDeleted and a restore are judged on the record given (no read of a table
// that is not there).
func TestAllowedOfAnUnstoredResourceReadsNoTable(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Lobby{}, Mailing{}}, WithSeed(lobbySeed(allowRow)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	old := map[string]any{"id": "6f1c2c1e-9c0b-4a8e-9a43-0d6b3f7a1b2c", "title": "x"}
	for _, req := range []Request{{Op: OpGet, IncludeDeleted: true, Old: old}, {Op: OpRestore, Old: old}, {Op: OpDelete, Old: old}} {
		req.Resource = "lobby"
		if err := Allowed(a.carry(t.Context()), req, Principal{Actor: "ann", Kind: KindPerson}); err != nil {
			t.Errorf("%s: %v", req.Op, err)
		}
	}
}

// The question's new record of a patch is the one the real write makes: the caller's system keys stripped, version one more, updated_* of the
// asked writer. A row on a stamp of the new record answers the question as it answers the real PATCH (18.13 delta M2).
func TestAllowedOfAPatchJudgesTheNewRecordTheWriteMakes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, cond string
		sent       map[string]any // the caller's New; the real PATCH sends the note alone, as the real write strips the rest
		yes        bool
	}{
		{"version below 2", `{"field":"$new.version","lt":2}`, nil, false},
		{"version as the old one", `{"field":"$new.version","eq":{"ref":"$old.version"}}`, nil, false},
		{"updated_at as the old one", `{"field":"$new.updated_at","eq":{"ref":"$old.updated_at"}}`, nil, false},
		{"version is 2", `{"field":"$new.version","eq":2}`, nil, true},
		{"version is 2, the caller sends version 1", `{"field":"$new.version","eq":2}`, map[string]any{"version": 1}, true},
		{"version is 1, the caller sends version 1", `{"field":"$new.version","eq":1}`, map[string]any{"version": 1}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a, ts := postgresAppWith(t, nil, []Interface{Wslip{}}, wSeed(wRow("read", "allow", readA, ""), wRow("edit", "allow", patchA, "", c.cond)))
			id := newWslip(t, ts, wBody)
			_, h, _ := hdo(t, "GET", ts.URL+"/wslips/"+id, "")
			note := map[string]any{"note": "m"}
			maps.Copy(note, c.sent)
			err := Allowed(a.carry(t.Context()), Request{Resource: "wslip", Op: OpPatch, Old: map[string]any{"id": id}, New: note}, Principal{Actor: "ann", Kind: KindPerson})
			real, _, out := hdo(t, "PATCH", ts.URL+"/wslips/"+id, `{"note":"m"}`, "Content-Type", "application/merge-patch+json", "If-Match", h.Get("ETag"))
			if (err == nil) != c.yes || (real == 200) != c.yes || !c.yes && real != 403 {
				t.Errorf("Allowed: %v, real PATCH: %d %.80s; want yes=%v from both", err, real, out, c.yes)
			}
		})
	}
}
