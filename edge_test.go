// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- edge ----

type Customer struct{ Schema }

func (Customer) Fields() []Field { return []Field{String("name").MaxLen(100)} }

type Invoice struct{ Schema }

func (Invoice) Fields() []Field { return []Field{Int("total")} }
func (Invoice) Edges() []Edge {
	return []Edge{To("customer", Customer{}), To("payer", Customer{}).Ref("paid_invoices").Optional().Unique()}
}

func TestEdgesBecomeRefFieldsAndLinks(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Customer{}, Invoice{}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range rs[1].Fields {
		got = append(got, f.Name+":"+f.Type.String()+">"+f.Target)
	}
	if want := "total:int> customer_id:ref>customer payer_id:ref>customer"; strings.Join(got, " ") != want {
		t.Errorf("the fields of an invoice: %v, want %s", got, want)
	}
	if in := rs[0].Inbound; len(in) != 2 || in[0].Name != "invoices" || in[1].Name != "paid_invoices" || in[1].Field != "payer_id" {
		t.Errorf("the links back of a customer: %v", in)
	}
	if f := rs[1].Fields[2]; !f.Optional || !f.Unique {
		t.Errorf("Optional and Unique of an edge were lost: %+v", f)
	}
}

type Clash struct{ Schema }

func (Clash) Fields() []Field { return []Field{String("customer_id")} }
func (Clash) Edges() []Edge   { return []Edge{To("customer", Customer{}), To("", Customer{}), nil} }

type Lonely struct{ Schema }

func (Lonely) Fields() []Field { return []Field{String("a")} }
func (Lonely) Edges() []Edge   { return []Edge{To("customer", Customer{})} }

func TestEdgeErrorsNameTheEdge(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{Customer{}, Clash{}})
	for _, want := range []string{"customer_id", "an edge needs a name", "edge 2 is nil", "edge_test.go"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q in %v", want, err)
		}
	}
	if _, err := resources([]Interface{Lonely{}}); err == nil || !strings.Contains(err.Error(), `target "customer" is not a declared resource`) {
		t.Errorf("an edge to a resource that is not listed: %v", err)
	}
}

type CascadeParent struct{ Schema }

func (CascadeParent) Fields() []Field { return []Field{String("name").MaxLen(50)} }

type CascadeChild struct{ Schema }

func (CascadeChild) Fields() []Field { return []Field{String("name").MaxLen(50)} }
func (CascadeChild) Edges() []Edge   { return []Edge{To("parent", CascadeParent{}).Cascade()} }

type RestrictChild struct{ Schema }

func (RestrictChild) Fields() []Field { return []Field{Int("n")} }
func (RestrictChild) Edges() []Edge   { return []Edge{To("parent", CascadeParent{})} }

type Tagged struct{ Schema }

func (Tagged) Fields() []Field {
	return []Field{String("billing_id").MaxLen(20).NotEdge().Comment("The id of the invoice at the accountant's: not an edge, a system of theirs.")}
}

type Unexplained struct{ Schema }

func (Unexplained) Fields() []Field { return []Field{String("billing_id").MaxLen(20).NotEdge()} }

// Cascade() is the declaration of the edge that reaches the resource that holds the key; restrict (no Cascade) is the default.
func TestCascadeIsDeclaredOnTheEdgeAndRestrictIsTheDefault(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{CascadeParent{}, CascadeChild{}, RestrictChild{}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, in := range rs[0].Inbound {
		got[in.From] = in.Cascade
	}
	if len(got) != 2 || !got["cascade_child"] || got["restrict_child"] {
		t.Errorf("Cascade of the edges that name the parent: %v, want cascade_child true and restrict_child false", got)
	}
}

// NotEdge needs its Comment: a name that ends like an edge's and says nothing is the case the gate of the repository exists to refuse.
func TestNotEdgeNeedsAComment(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Tagged{}})
	if err != nil || !rs[0].Fields[0].NotEdge {
		t.Fatalf("a NotEdge field with a Comment: %v", err)
	}
	if _, err := resources([]Interface{Unexplained{}}); err == nil || !strings.Contains(err.Error(), "NotEdge needs a Comment") {
		t.Errorf("a NotEdge field with no Comment: %v", err)
	}
}

// ---- immutable ----

// A Contract's number is set by the create and never changed; Immutable twice and with a Default is fine.
type Contract struct{ Schema }

func (Contract) Fields() []Field {
	return []Field{String("number").MaxLen(20).Immutable().Immutable(), String("kind").MaxLen(20).Default("std").Immutable(), String("note").MaxLen(50).Optional()}
}

// The engine holds the field in /batch and in the MCP run tool as it does on the resource path: they share it.
func TestAnImmutableFieldIsKeptInBatchAndMCP(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Contract{}}, allowAllSeed([]Interface{Contract{}})...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	c, b := asUser(a, "", "POST", "/contracts", `{"number":"N1"}`)
	if c != 201 || !strings.Contains(b, `"kind":"std"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	id := idOf(t, b)
	if c, b := asUser(a, "", "POST", "/batch", `{"operations":[{"resource":"contracts","op":"patch","id":"`+id+`","if_match":1,"body":{"number":"N2"}}]}`); c != 400 || !strings.Contains(b, `"immutable"`) || !strings.Contains(b, "/number") {
		t.Errorf("batch: %d %s, want 400 immutable on /number", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	href := "/contracts/" + id
	if text, _ := tool(t, cs, "run", map[string]any{"href": href, "control": "patch", "version": 1, "input": map[string]any{"number": "N2"}}); !strings.Contains(text, `"status":400`) || !strings.Contains(text, "immutable") {
		t.Errorf("mcp patch: %s, want 400 immutable", text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "patch", "version": 1, "input": map[string]any{"note": "ok"}}); isErr || !strings.Contains(text, `"note":"ok"`) {
		t.Errorf("mcp patch of another field: %v %s, want it done", isErr, text)
	}
}

// ---- immutable_off_http ----

// A Frozen is an Immutable resource: created and deleted, never changed. A create that names a target has its Hook ask the Writer to patch
// the record of that id, which the resource must refuse as no route would.
type Frozen struct{ Schema }

func (Frozen) Fields() []Field {
	return []Field{String("memo").MaxLen(20).Default(""), String("target").MaxLen(40).Optional()}
}
func (Frozen) Immutable() bool { return true }
func (Frozen) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if target, _ := rec["target"].(string); req.Op == OpCreate && target != "" {
			return WriterFrom(ctx).Patch("frozen", target, map[string]any{"memo": "changed"})
		}
		return nil
	}
}

func init() { rowsOf[reflect.TypeOf(Frozen{})] = "[" + allowRow + "]" }

// An Approver is a resource whose Hook, on a create, asks the Writer to patch a record of Frozen (Immutable: an approval an app declares
// as Immutable is never changed).
type Approver struct{ Schema }

func (Approver) Fields() []Field { return []Field{String("memo").MaxLen(20).Default("")} }
func (Approver) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			return WriterFrom(ctx).Patch("frozen", "9b2f1c3e-0d4a-4f5e-8a6b-7c8d9e0f1a2b", map[string]any{"reason": "x"})
		}
		return nil
	}
}

func init() { rowsOf[reflect.TypeOf(Approver{})] = "[" + allowRow + "]" }

// A Hook's Writer.Patch of a record of an Immutable resource fails, whatever the record: the guard of an Immutable resource comes first.
func TestAHooksWriterCannotPatchAnImmutableRecord(t *testing.T) {
	t.Parallel()
	url := scratch(t)
	schemas := []Interface{Approver{}, Frozen{}}
	exec(t, url, seededDDL(t, schemas))
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	err = Do(a.carry(t.Context()), As(ann), func(tx Tx) error {
		_, err := tx.Create("approver", map[string]any{"memo": "x"})
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "Immutable") {
		t.Errorf("a Hook that patches an Immutable approval: the Do answered %v, want an error that says Immutable", err)
	}
}

// Resource.Immutable holds off HTTP: a Do and a Hook's Writer cannot update, patch, restore or move a record of it either
// (a Go error, no wire code); a delete still passes; the HTTP answers are what they were.
func TestAnImmutableResourceHoldsInADoAndInAHooksWriter(t *testing.T) {
	t.Parallel()
	url := scratch(t)
	schemas := []Interface{Frozen{}}
	exec(t, url, seededDDL(t, schemas))
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, allowAllSeed(schemas)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	ctx := a.carry(t.Context())
	var id, other string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, err := tx.Create("frozen", map[string]any{"memo": "first"})
		if err != nil {
			return err
		}
		id, _ = rec["id"].(string)
		rec, err = tx.Create("frozen", map[string]any{"memo": "second"})
		other, _ = rec["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	refused := func(name string, fn func(Tx) error) {
		t.Helper()
		if err := Do(ctx, As(ann), fn); err == nil || !strings.Contains(err.Error(), "Immutable") {
			t.Errorf("%s: the Do answered %v, want an error that says Immutable", name, err)
		}
	}
	refused("patch", func(tx Tx) error { _, err := tx.Patch("frozen", id, map[string]any{"memo": "x"}); return err })
	refused("update", func(tx Tx) error { _, err := tx.Update("frozen", id, map[string]any{"memo": "x"}); return err })
	refused("a hook's Writer.Patch", func(tx Tx) error {
		_, err := tx.Create("frozen", map[string]any{"memo": "third", "target": other})
		return err
	})
	if err := Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("frozen", id); return err }); err != nil {
		t.Errorf("a delete: %v", err)
	}
	refused("restore", func(tx Tx) error { _, err := tx.Restore("frozen", id); return err })
	if err := Do(ctx, As(ann), func(tx Tx) error {
		rec, ok, err := tx.Get("frozen", other)
		if err == nil && (!ok || rec["memo"] != "second") {
			t.Errorf("the second record is %v (found %v), want it as it was made", rec, ok)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	after(t, ts.Close)
	if c, _, b := saleCall(t, "PATCH", ts.URL+"/frozens/"+other, "", `{"memo":"x"}`); c != 405 {
		t.Errorf("a PATCH over HTTP answered %d %s, want the 405 it always did", c, b)
	}
}

// ---- immutable_resource ----

// An Immutable resource (Frozen) has list, create, get and delete only: a PUT or PATCH of a record answers 405, its
// restore path does not exist (404), a DELETE (the withdrawal) is routed, and no OpenAPI path, catalogue row or operation of Operations offers an update, patch or
// restore of it.
func TestImmutableHasNoChange(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, []Interface{Frozen{}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ts := httptest.NewServer(a)
	defer ts.Close()
	item := ts.URL + "/frozens/9b2f1c3e-0d4a-4f5e-8a6b-7c8d9e0f1a2b"
	for _, m := range []string{"PUT", "PATCH"} {
		if code, b := send(t, m, item, `{}`, ""); code != http.StatusMethodNotAllowed {
			t.Errorf("%s of an approval: %d %s", m, code, b)
		}
	}
	if code, b := send(t, "POST", item+"/restore", `{}`, ""); code != http.StatusNotFound { // no restore path at all
		t.Errorf("restore of an approval: %d %s", code, b)
	}
	if code, b := send(t, "DELETE", item, "", ""); code == http.StatusMethodNotAllowed {
		t.Errorf("DELETE of an approval (its withdrawal): %d %s", code, b)
	}
	res, err := http.Get(ts.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	for _, name := range []string{"create", "delete"} {
		if !strings.Contains(string(spec), `"`+name+`_frozen"`) {
			t.Errorf("the OpenAPI document has no %s of an approval", name)
		}
	}
	for _, name := range []string{"update", "patch", "restore"} {
		if strings.Contains(string(spec), `"`+name+`_frozen"`) {
			t.Errorf("the OpenAPI document has the %s of an approval", name)
		}
	}
	ops, err := Operations([]Interface{Frozen{}})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range ops {
		if o.Resource == "frozen" {
			names = append(names, o.Name)
		}
	}
	if b, _ := json.Marshal(names); string(b) != `["list","create","delete","get","erase"]` {
		t.Errorf("the operations of an approval: %s", b)
	}
}

// ---- join ----

// Post and Topic are joined by PostTopic, a resource of two edges and no field: the many-to-many recipe of docs/schema.md.
type Post struct{ Schema }

func (Post) Fields() []Field { return []Field{String("title").MaxLen(100)} }

type Topic struct{ Schema }

func (Topic) Fields() []Field { return []Field{String("name").MaxLen(100)} }

type PostTopic struct{ Schema }

func (PostTopic) Fields() []Field { return nil }
func (PostTopic) Edges() []Edge {
	return []Edge{To("post", Post{}), To("topic", Topic{}).Immutable()}
}
func (PostTopic) Indexes() []Index { return []Index{Unique("post", "topic")} }

var join = []Interface{Post{}, Topic{}, PostTopic{}}

// sendIf is call with a header.
func sendIf(h http.Handler, method, path, body, ifMatch string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	h.ServeHTTP(w, req)
	return w
}

func TestAJoinResourceOfTwoEdgesAndAUniquePair(t *testing.T) {
	t.Parallel()
	h := handlerFor(t, join)
	id := func(path, body string) string {
		t.Helper()
		w := call(h, "POST", path, body)
		if w.Code != http.StatusCreated {
			t.Fatalf("POST %s: %d %s", path, w.Code, w.Body)
		}
		return idOf(t, w.Body.String())
	}
	p1, p2 := id("/posts", `{"title":"a"}`), id("/posts", `{"title":"b"}`)
	t1, t2 := id("/topics", `{"name":"a"}`), id("/topics", `{"name":"b"}`)
	pair := func(p, t string) string { return `{"post_id":"` + p + `","topic_id":"` + t + `"}` }

	link := id("/post_topics", pair(p1, t1)) // link is a create
	w := call(h, "POST", "/post_topics", pair(p1, t1))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "unique_conflict") || !strings.Contains(w.Body.String(), "post_id and topic_id") {
		t.Errorf("the same pair twice: %d %s, want 409 unique_conflict naming both fields", w.Code, w.Body)
	}
	for _, member := range []string{`"field":"/post_id"`, `"field":"/topic_id"`} { // errors[] names every member of the pair
		if !strings.Contains(w.Body.String(), member) {
			t.Errorf("errors[] lacks %s: %s", member, w.Body)
		}
	}
	id("/post_topics", pair(p1, t2))
	id("/post_topics", pair(p2, t1))

	// the topic of a link never moves: 400 immutable, on a PUT and a PATCH alike
	if w := sendIf(h, "PATCH", "/post_topics/"+link, `{"topic_id":"`+t2+`"}`, `"1.z0"`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"immutable"`) {
		t.Errorf("PATCH that moves an immutable edge: %d %s", w.Code, w.Body)
	}
	if w := sendIf(h, "PUT", "/post_topics/"+link, pair(p1, t2), `"1.z0"`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"immutable"`) {
		t.Errorf("PUT that moves an immutable edge: %d %s", w.Code, w.Body)
	}
	// the post is not immutable, but moving it onto a held pair is 409
	if w := sendIf(h, "PATCH", "/post_topics/"+link, `{"post_id":"`+p2+`"}`, `"1.z0"`); w.Code != http.StatusConflict {
		t.Errorf("PATCH onto a held pair: %d %s, want 409", w.Code, w.Body)
	}

	// unlink is a delete, and the pair is free again
	if w := sendIf(h, "DELETE", "/post_topics/"+link, "", `"1.z0"`); w.Code != http.StatusNoContent && w.Code != http.StatusOK {
		t.Fatalf("unlink: %d %s", w.Code, w.Body)
	}
	id("/post_topics", pair(p1, t1))

	// OpenAPI and the hypermedia fields say the edge is immutable, like any field
	if w := call(h, "GET", "/openapi.json", ""); !strings.Contains(w.Body.String(), "Immutable: set on create") {
		t.Errorf("OpenAPI does not say the edge is immutable: %d", w.Code)
	}
	req := httptest.NewRequest("GET", "/post_topics/"+id("/post_topics", pair(p2, t2)), nil)
	req.Header.Set("Accept", "application/vnd.z0+json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(strings.ReplaceAll(rec.Body.String(), " ", ""), `"immutable":true`) {
		t.Errorf("_fields does not say the edge is immutable: %d %s", rec.Code, rec.Body)
	}
}

func TestTheJoinDDLGolden(t *testing.T) {
	t.Parallel()
	rs, err := resources(join)
	if err != nil {
		t.Fatal(err)
	}
	got, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/post_topic.sql"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("DDL differs from %s; rerun with -update and review the diff", golden)
	}
	if !strings.Contains(got, `CREATE UNIQUE INDEX "post_topics_post_id_topic_id_key" ON "post_topics" ("post_id", "topic_id") WHERE (deleted_at IS NULL)`) {
		t.Errorf("no partial unique index over the pair in\n%s", got)
	}
}

type noEdge struct{ Schema }

func (noEdge) Fields() []Field { return nil }

type emptyTuple struct{ Schema }

func (emptyTuple) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (emptyTuple) Indexes() []Index { return []Index{Unique()} }

type unknownMember struct{ Schema }

func (unknownMember) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (unknownMember) Indexes() []Index { return []Index{Unique("a", "b")} }

type twiceMember struct{ Schema }

func (twiceMember) Fields() []Field  { return []Field{String("a").MaxLen(10)} }
func (twiceMember) Indexes() []Index { return []Index{Unique("a", "a")} }

type textMember struct{ Schema }

func (textMember) Fields() []Field  { return []Field{Text("a")} }
func (textMember) Indexes() []Index { return []Index{Unique("a")} }

type wrongIndexes struct{ Schema }

func (wrongIndexes) Fields() []Field     { return []Field{String("a").MaxLen(10)} }
func (wrongIndexes) Indexes() [][]string { return nil }

type manyMembers struct{ Schema }

func (manyMembers) Fields() []Field { return []Field{String("a").MaxLen(10)} }
func (manyMembers) Indexes() []Index {
	return []Index{Unique(strings.Split(strings.Repeat("a,", 33), ",")[:33]...)}
}

type namedTwice struct{ Schema }

func (namedTwice) Fields() []Field  { return nil }
func (namedTwice) Edges() []Edge    { return []Edge{To("post", Post{})} }
func (namedTwice) Indexes() []Index { return []Index{Unique("post", "post_id")} }

type sameName struct{ Schema }

func (sameName) Fields() []Field {
	return []Field{String("a_b").MaxLen(10).Unique(), String("a").MaxLen(10), String("b").MaxLen(10)}
}
func (sameName) Indexes() []Index { return []Index{Unique("a", "b")} }

type sameNameTuples struct{ Schema }

func (sameNameTuples) Fields() []Field {
	return []Field{String("a").MaxLen(10), String("b_c").MaxLen(10), String("a_b").MaxLen(10), String("c").MaxLen(10)}
}
func (sameNameTuples) Indexes() []Index {
	return []Index{Unique("a_b", "c"), Unique("a", "b_c")}
}

func TestUniqueFaultsAreRefusedAtDeclaration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s    Interface
		want string
	}{
		{noEdge{}, "Fields() returned no field and Edges() no edge"},
		{emptyTuple{}, "needs at least one field or edge"},
		{unknownMember{}, `"b" is neither a field nor an edge`},
		{twiceMember{}, `"a" is named twice`},
		{textMember{}, "cannot be unique"},
		{wrongIndexes{}, "Indexes is "},
		{manyMembers{}, "at most 32 members"},
		{namedTwice{}, `Unique(post, post_id): "post_id" is named twice`}, // the names as written
		{sameName{}, "two unique constraints would both be the index"},
		{sameNameTuples{}, "two unique constraints would both be the index"},
	} {
		if _, err := resources([]Interface{tc.s}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%T: %v, want %q", tc.s, err, tc.want)
		}
	}
}

// ---- part ----

// Folio is a whole with parts: it keeps its writers, and its table refuses to approve it to anyone who wrote it or a line of it.
type Folio struct{ Schema }

func (Folio) Fields() []Field {
	return []Field{String("title").MaxLen(50), Enum("status").Values("draft", "submitted", "approved").Default("draft")}
}
func (Folio) Actions() []Action {
	return []Action{Act("approve").Sets("status", "approved").From("draft", "submitted")}
}
func (Folio) Writers() bool { return true }

// FolioLine is a part of a folio.
type FolioLine struct{ Schema }

func (FolioLine) Fields() []Field { return []Field{Int("price")} }
func (FolioLine) Edges() []Edge   { return []Edge{To("folio", Folio{}).Part()} }

var (
	folioSeenMu sync.Mutex
	folioSeen   []Request
)

// folioSpy keeps what the table of Folio was asked (spyOf).
func folioSpy(_ context.Context, req Request) {
	folioSeenMu.Lock()
	folioSeen = append(folioSeen, req)
	folioSeenMu.Unlock()
}

// folioRows is the first two rows of the strict rule of docs/policy-reference.md (TestTheSamplesOfThePagesPartTheEditFromTheStep has the three): an approval by one of the writers is refused, an agent's write counting as its person's
// (the actor and the agent behind them are each asked of the set of writers), and so is an edit in the request that approves; the rest is allowed.
const folioRows = `[{"key":"four-eyes","when":{"all":[{"field":"$request.action","eq":"approve"},` +
	`{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}]},"then":{"effect":"deny"}},` +
	`{"key":"approved-by-the-step-alone","when":{"all":[{"field":"$request.action","in":["create","update","patch"]},{"field":"$new.status","eq":"approved"},` +
	`{"any":[{"field":"$old.status","eq":null},{"field":"$old.status","ne":"approved"}]}]},"then":{"effect":"deny"}},` + allowRow + `]`

// Draft is a whole that keeps no writers; DraftLine is a part of it.
type Draft struct{ Schema }

func (Draft) Fields() []Field { return []Field{String("title").MaxLen(50)} }

type DraftLine struct{ Schema }

func (DraftLine) Fields() []Field { return []Field{Int("price")} }
func (DraftLine) Edges() []Edge   { return []Edge{To("draft", Draft{}).Part()} }

// asActor makes the actor of a request the header X-Actor, and the agent it acts through the header X-Via.
func asActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("X-Actor"); a != "" {
			r = r.WithContext(model.WithActor(r.Context(), model.Actor{ID: a, Via: strings.ReplaceAll(r.Header.Get("X-Via"), ",", model.ViaSep)})) // a comma is the separator of a chain: a header cannot hold it
		}
		next.ServeHTTP(w, r)
	})
}

// onEachStoreAs is onEachStore with the actor of a request taken from X-Actor.
func onEachStoreAs(t *testing.T, schemas []Interface, f func(t *testing.T, u string, store model.Store, backend string)) {
	u, store := appOver(t, asActor, schemas...)
	f(t, u, store, "postgres")
}

var folioSchemas = []Interface{Folio{}, FolioLine{}}

// as sends a request of actor; it fails the test when the answer is not want, and returns the body.
func as(t *testing.T, u, actor, method, path, body string, want int, h ...string) string {
	t.Helper()
	if strings.HasPrefix(body, "{") && method == "PATCH" {
		h = append(h, "Content-Type", "application/merge-patch+json")
	}
	code, out := send(t, method, u+path, body, "", append([]string{"X-Actor", actor}, h...)...)
	if code != want {
		t.Fatalf("%s %s by %q: %d, want %d: %s", method, path, actor, code, want, out)
	}
	return out
}

func partID(t *testing.T, body string) string {
	t.Helper()
	var r struct{ ID string }
	if err := json.Unmarshal([]byte(body), &r); err != nil || r.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return r.ID
}

func versionOf(t *testing.T, body string) int {
	t.Helper()
	var r struct{ Version int }
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	return r.Version
}

// patchNow is a PATCH of path with the If-Match of the version it has now.
func patchNow(t *testing.T, u, actor, path, body string, want int) {
	t.Helper()
	as(t, u, actor, "PATCH", path, body, want, "If-Match", etag(getVersion(t, u, path)))
}

// actors is the actors of a set of writers, in order, and nothing of the agents they acted through.
func actors(ws []model.Author) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Actor
	}
	return out
}

func etag(v int) string { return fmt.Sprintf(`"%d"`, v) }

// getVersion is the version of the record at path.
func getVersion(t *testing.T, u, path string) int {
	t.Helper()
	return versionOf(t, as(t, u, "", "GET", path, "", 200))
}

// A create, an update, a patch, a delete and a restore of a line bump the folio, and an If-Match of the folio from before is 412.
func TestAPartWriteBumpsTheWholeAndAStaleIfMatchIs412(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		fp := "/folios/" + f
		if v := getVersion(t, u, fp); v != 1 {
			t.Fatalf("a new folio is version %d", v)
		}
		l := partID(t, as(t, u, "alice", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":900}`, 201))
		lp := "/folio_lines/" + l
		step := func(what string, want int) {
			t.Helper()
			if v := getVersion(t, u, fp); v != want {
				t.Fatalf("after %s the folio is version %d, want %d", what, v, want)
			}
		}
		step("a create", 2)
		as(t, u, "alice", "PUT", lp, `{"folio_id":"`+f+`","price":1}`, 200, "If-Match", etag(1))
		step("an update", 3)
		as(t, u, "alice", "PATCH", lp, `{"price":2}`, 200, "If-Match", etag(2))
		step("a patch", 4)
		as(t, u, "alice", "DELETE", lp, "", 204, "If-Match", etag(3))
		step("a delete", 5)
		as(t, u, "alice", "POST", lp+"/restore", "", 200, "If-Match", etag(4))
		step("a restore", 6)

		var folio struct {
			UpdatedBy string `json:"updated_by"`
		}
		_ = json.Unmarshal([]byte(as(t, u, "", "GET", fp, "", 200)), &folio)
		if folio.UpdatedBy != "alice" {
			t.Errorf("the bump leaves updated_by %q, want alice", folio.UpdatedBy)
		}

		// a write that fails changes nothing: a line the check refuses, a stale If-Match of the line, a line of no folio
		as(t, u, "alice", "POST", "/folio_lines", `{"folio_id":"`+f+`"}`, 400)
		as(t, u, "alice", "PATCH", lp, `{"price":5}`, 412, "If-Match", etag(1))
		as(t, u, "alice", "POST", "/folio_lines", `{"folio_id":"00000000-0000-4000-8000-000000000000","price":1}`, 400)
		step("three refused writes", 6)

		// the approval that carries the version of the preview: a line changed after it, so it is stale
		as(t, u, "alice", "PATCH", lp, `{"price":900}`, 200, "If-Match", etag(5))
		as(t, u, "dan", "PATCH", fp, `{"status":"approved"}`, 412, "If-Match", etag(6))
		as(t, u, "dan", "PATCH", fp, `{"status":"approved"}`, 200, "If-Match", etag(7))
	})
}

// A line that moves to another folio bumps both.
func TestAPartThatMovesBumpsBothWholes(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		a := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"a"}`, 201))
		b := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"b"}`, 201))
		l := partID(t, as(t, u, "carol", "POST", "/folio_lines", `{"folio_id":"`+a+`","price":1}`, 201))
		as(t, u, "carol", "PUT", "/folio_lines/"+l, `{"folio_id":"`+b+`","price":1}`, 200, "If-Match", etag(1))
		if va, vb := getVersion(t, u, "/folios/"+a), getVersion(t, u, "/folios/"+b); va != 3 || vb != 2 {
			t.Fatalf("the folio the line left is version %d, want 3, and the one it joined %d, want 2", va, vb)
		}
	})
}

// A /batch bumps the folio once for each write: three lines are three versions, and the folio's own write in the batch counts too.
func TestABatchOfLinesBumpsOncePerWrite(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, store model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		line := `{"resource":"folio_lines","op":"create","body":{"folio_id":"` + f + `","price":%d}}`
		as(t, u, "alice", "POST", "/batch", `{"operations":[`+fmt.Sprintf(line, 1)+`,`+fmt.Sprintf(line, 2)+`,`+fmt.Sprintf(line, 3)+`]}`, 200)
		if v := getVersion(t, u, "/folios/"+f); v != 4 {
			t.Fatalf("the folio is version %d after a batch of three lines, want 4", v)
		}
		if w := actors(model.WritersOf(storedRows(t, store, "folio")[0])); !slices.Equal(w, []string{"carol", "alice"}) {
			t.Fatalf("writers %v", w)
		}
		as(t, u, "alice", "POST", "/batch", `{"operations":[`+fmt.Sprintf(line, 4)+`,{"resource":"folio_lines","op":"create","body":{"folio_id":"`+f+`"}}]}`, 400)
		if v := getVersion(t, u, "/folios/"+f); v != 4 {
			t.Fatalf("a refused batch left the folio at version %d", v)
		}
	})
}

// Carol creates, Alice edits a line, Carol submits: Alice may not approve, Dan may. The rule sees the stored set as Request.Writers,
// the hypermedia probe asks it with the set too, and no answer holds it.
//
//testhygiene:serial writes folioSeen, package state other tests share
func TestTheWritersOfAFolioAndItsLinesAreWhatTheRuleSees(t *testing.T) {
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, store model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		l := partID(t, as(t, u, "carol", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":900}`, 201))
		patchNow(t, u, "alice", "/folio_lines/"+l, `{"price":1}`, 200)
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"submitted"}`, 200)
		writers := func() []string { return actors(model.WritersOf(storedRows(t, store, "folio")[0])) }
		if got := writers(); !slices.Equal(got, []string{"carol", "alice"}) {
			t.Fatalf("writers %v, want carol and alice, once each and in order", got)
		}
		patchNow(t, u, "alice", "/folios/"+f, `{"status":"approved"}`, 403)
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"approved"}`, 403)
		patchNow(t, u, "", "/folios/"+f, `{"title":"anonymous"}`, 200)
		if got := writers(); !slices.Equal(got, []string{"carol", "alice"}) {
			t.Fatalf("an anonymous write changed the writers: %v", got)
		}

		folioSeenMu.Lock()
		folioSeen = nil
		folioSeenMu.Unlock()
		hyper := as(t, u, "dan", "GET", "/folios/"+f, "", 200, "Accept", "application/vnd.z0+json")
		folioSeenMu.Lock()
		probed := slices.ContainsFunc(folioSeen, func(r Request) bool {
			return r.Op == OpPatch && r.Actor == "dan" && slices.Equal(actors(r.Writers), []string{"carol", "alice"}) && r.Old["z0_writers"] == nil
		})
		folioSeenMu.Unlock()
		if !probed {
			t.Errorf("the probe asked no rule with the writers: %v", folioSeen)
		}

		patchNow(t, u, "dan", "/folios/"+f, `{"status":"approved"}`, 200)
		if got := writers(); !slices.Equal(got, []string{"carol", "alice", "dan"}) {
			t.Fatalf("writers %v after the approval", got)
		}
		as(t, u, "eve", "DELETE", "/folio_lines/"+l, "", 204, "If-Match", etag(getVersion(t, u, "/folio_lines/"+l)))
		v := getVersion(t, u, "/folios/"+f)
		as(t, u, "eve", "DELETE", "/folios/"+f, "", 204, "If-Match", etag(v))
		as(t, u, "fay", "POST", "/folios/"+f+"/restore", "", 200, "If-Match", etag(v+1))
		if got := writers(); !slices.Equal(got, []string{"carol", "alice", "dan", "eve", "fay"}) {
			t.Fatalf("a delete and a restore reset or lost the writers: %v", got)
		}

		for what, body := range map[string]string{
			"get":    as(t, u, "", "GET", "/folios/"+f, "", 200),
			"hyper":  hyper,
			"list":   as(t, u, "", "GET", "/folios", "", 200),
			"lines":  as(t, u, "", "GET", "/folio_lines?expand=folio", "", 200, "Accept", "application/vnd.z0+json"),
			"create": as(t, u, "gil", "POST", "/folios", `{"title":"x"}`, 201),
		} {
			if strings.Contains(body, "z0_writers") {
				t.Errorf("the answer of a %s holds the writers: %s", what, body)
			}
		}
		// a client cannot forge the set: its member is ignored, as a system field is
		g := partID(t, as(t, u, "mallory", "POST", "/folios", `{"title":"x","z0_writers":["dan"]}`, 201))
		patchNow(t, u, "mallory", "/folios/"+f, `{"z0_writers":["dan"]}`, 200)
		for _, r := range storedRows(t, store, "folio") {
			want := []string{"mallory"}
			if r["id"] == f {
				want = []string{"carol", "alice", "dan", "eve", "fay", "mallory"}
			}
			if r["id"] == g || r["id"] == f {
				if got := actors(model.WritersOf(r)); !slices.Equal(got, want) {
					t.Errorf("writers %v, want %v", got, want)
				}
			}
		}
	})
}

// A resource that does not ask pays nothing: no column, no key in its rows, and its DDL is what it was.
func TestAResourceThatKeepsNoWritersHasNoColumnAndStillBumps(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Draft{}, DraftLine{}})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range strings.Split(ddl, "CREATE TABLE ")[1:] { // core's decision_version keeps its writers: the others do not
		if !strings.HasPrefix(table, `"decision_versions"`) && strings.Contains(table, "z0_writers") {
			t.Fatalf("a resource that keeps no writers has the column:\n%s", table)
		}
	}
	rs, _ = resources(folioSchemas)
	if ddl, _ = migrate.DDL(rs); !strings.Contains(ddl, `"z0_writers" jsonb`) || strings.Contains(ddl, `"z0_writers" jsonb NOT NULL`) {
		t.Fatalf("the folio has a nullable jsonb column z0_writers:\n%s", ddl)
	}
	onEachStoreAs(t, []Interface{Draft{}, DraftLine{}}, func(t *testing.T, u string, store model.Store, _ string) {
		d := partID(t, as(t, u, "carol", "POST", "/drafts", `{"title":"t"}`, 201))
		as(t, u, "alice", "POST", "/draft_lines", `{"draft_id":"`+d+`","price":1}`, 201)
		if v := getVersion(t, u, "/drafts/"+d); v != 2 {
			t.Fatalf("the draft is version %d, want 2", v)
		}
		if _, has := storedRows(t, store, "draft")[0][model.WritersField]; has {
			t.Fatal("a draft holds writers")
		}
	})
}

// A tree is a resource that is a part of itself: a write of a node bumps its parent and the ancestors above it, and a node with no
// parent bumps nothing.
func TestATreeOfPartsBumpsTheAncestors(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, []Interface{Tree{}}, func(t *testing.T, u string, store model.Store, _ string) {
		root := partID(t, as(t, u, "carol", "POST", "/trees", `{"name":"r"}`, 201))
		child := partID(t, as(t, u, "alice", "POST", "/trees", `{"name":"c","parent_id":"`+root+`"}`, 201))
		as(t, u, "bob", "POST", "/trees", `{"name":"g","parent_id":"`+child+`"}`, 201)
		if r, c := getVersion(t, u, "/trees/"+root), getVersion(t, u, "/trees/"+child); r != 3 || c != 2 {
			t.Fatalf("root at %d (want 3: its create and two descendants), child at %d (want 2)", r, c)
		}
		for _, r := range storedRows(t, store, "tree") {
			if r["id"] == root {
				if got := actors(model.WritersOf(r)); !slices.Equal(got, []string{"carol", "alice", "bob"}) {
					t.Errorf("the root's writers %v", got)
				}
			}
		}
	})
}

// A declaration that cannot work is refused at the start.
func TestAWrongWritersMethodIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := resources([]Interface{Odd{}}); err == nil || !strings.Contains(err.Error(), "Writers() bool") {
		t.Errorf("Writers with another signature: %v", err)
	}
}

type Tree struct{ Schema }

func (Tree) Fields() []Field { return []Field{String("name")} }
func (Tree) Edges() []Edge   { return []Edge{To("parent", Tree{}).Part().Optional()} }
func (Tree) Writers() bool   { return true }

type Odd struct{ Schema }

func (Odd) Fields() []Field { return []Field{String("name")} }
func (Odd) Writers() string { return "yes" }

// Writers of one folio, all writing lines at once: the folio is a hot row. Every write goes through (the retry of the store runs
// while its budget lasts) and the folio ends at one version for each line; the numbers are logged. The count of aborted transactions is
// the database's own and holds every serialization failure, the lines' inserts included, not the parent's alone: it is higher when the
// writers are spread over many folios, so it cannot say what the bump costs; the time can.
//
//testhygiene:serial it measures contention on one row
func TestConcurrentLineWritersOfOneFolio(t *testing.T) {
	dsn := scratch(t)
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	if _, err := pool.Exec(t.Context(), seededDDL(t, folioSchemas)); err != nil {
		t.Fatal(err)
	}
	a, err := New(folioSchemas, append(allowAllSeed(folioSchemas), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	hit := func(actor, method, path, body string) (int, string) { return asUser(a, actor, method, path, body) }
	const writers, each = 8, 25
	run := func(folios int) (time.Duration, int, []string) {
		var ids []string
		for range folios {
			c, b := hit("carol", "POST", "/folios", `{"title":"t"}`)
			if c != 201 {
				t.Fatalf("%d %s", c, b)
			}
			ids = append(ids, partID(t, b))
		}
		before := rollbacks(t, pool)
		var wg sync.WaitGroup
		var mu sync.Mutex
		bad := 0
		start := time.Now()
		for w := range writers {
			wg.Go(func() {
				for range each {
					var c int
					var b string
					for range 5 { // the answer to an exhausted retry budget is 409 "try again" (a loaded machine takes seconds for what takes 1 s): a client does
						if c, b = hit(fmt.Sprintf("w%d", w), "POST", "/folio_lines", fmt.Sprintf(`{"folio_id":"%s","price":1}`, ids[w%folios])); c != http.StatusConflict {
							break
						}
					}
					if c != 201 {
						mu.Lock()
						bad++
						mu.Unlock()
						t.Logf("%d %s", c, b)
					}
				}
			})
		}
		wg.Wait()
		elapsed := time.Since(start)
		if bad > 0 {
			t.Errorf("%d of %d writes failed", bad, writers*each)
		}
		time.Sleep(1500 * time.Millisecond) //testhygiene:ok a backend flushes its statistics at most once a second and the number of aborts to wait for is not known: no condition to poll
		return elapsed, rollbacks(t, pool) - before, ids
	}
	hotT, hotAborts, ids := run(1)
	c, b := hit("", "GET", "/folios/"+ids[0], "")
	if v := versionOf(t, b); c != 200 || v != 1+writers*each {
		t.Errorf("the folio is version %d, want %d", v, 1+writers*each)
	}
	spreadT, spreadAborts, _ := run(writers)
	t.Logf("%d writers x %d lines on ONE folio: %v (%.0f writes/s), %d aborted transactions", writers, each, hotT.Round(time.Millisecond), float64(writers*each)/hotT.Seconds(), hotAborts)
	t.Logf("%d writers x %d lines on %d folios:  %v (%.0f writes/s), %d aborted transactions", writers, each, writers, spreadT.Round(time.Millisecond), float64(writers*each)/spreadT.Seconds(), spreadAborts)
}

// rollbacks is the count of transactions the database of pool has rolled back: the serialization failures are among them.
func rollbacks(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT xact_rollback FROM pg_stat_database WHERE datname = current_database()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Variant is a part of a line, which is a part of a folio: a chain of three.
type Variant struct{ Schema }

func (Variant) Fields() []Field { return []Field{String("name").MaxLen(20)} }
func (Variant) Edges() []Edge   { return []Edge{To("folio_line", FolioLine{}).Part()} }

// A write of a part of a part reaches the whole at the top: the line and the folio are bumped, once, and the actor is among the
// writers of both when both keep them. A line that keeps them too is checked below.
func TestAWriteOfAPartOfAPartBumpsTheWholeChain(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, []Interface{Folio{}, FolioLine{}, Variant{}}, func(t *testing.T, u string, store model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		l := partID(t, as(t, u, "carol", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":900}`, 201))
		if v := getVersion(t, u, "/folios/"+f); v != 2 {
			t.Fatalf("folio %d", v)
		}
		o := partID(t, as(t, u, "alice", "POST", "/variants", `{"folio_line_id":"`+l+`","name":"red"}`, 201))
		op := "/variants/" + o
		check := func(what string, folio, line int) {
			t.Helper()
			if v := getVersion(t, u, "/folios/"+f); v != folio {
				t.Fatalf("after %s the folio is version %d, want %d", what, v, folio)
			}
			if v := getVersion(t, u, "/folio_lines/"+l); v != line {
				t.Fatalf("after %s the line is version %d, want %d", what, v, line)
			}
		}
		check("a create of a variant", 3, 2)
		as(t, u, "alice", "PATCH", op, `{"name":"blue"}`, 200, "If-Match", etag(1))
		check("a patch", 4, 3)
		as(t, u, "alice", "DELETE", op, "", 204, "If-Match", etag(2))
		check("a delete", 5, 4)
		as(t, u, "bob", "POST", op+"/restore", "", 200, "If-Match", etag(3))
		check("a restore", 6, 5)
		// the order's If-Match from before an option changed is stale: an approval cannot pass over it
		as(t, u, "dan", "PATCH", "/folios/"+f, `{"status":"approved"}`, 412, "If-Match", etag(2))
		for _, r := range storedRows(t, store, "folio") {
			if got := actors(model.WritersOf(r)); !slices.Equal(got, []string{"carol", "alice", "bob"}) {
				t.Errorf("the folio's writers %v: the writes of its variants are not in it", got)
			}
		}
	})
}

// An agent acting for a person is recorded apart from the person: the actor is the person, via is the agent; the person writing
// themselves is another element with no via. The rule of the folio sees both through Request.Writers, so it may count the
// person who only instructed the agent, or not.
//
//testhygiene:serial writes folioSeen, package state other tests share
func TestAnAgentActingForAPersonIsRecordedApartFromThem(t *testing.T) {
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, store model.Store, _ string) {
		f := partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		l := partID(t, as(t, u, "alice", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":1}`, 201, "X-Via", "bot"))
		writers := func() []model.Author { return model.WritersOf(storedRows(t, store, "folio")[0]) }
		want := []model.Author{{Actor: "carol"}, {Actor: "alice", Via: "bot"}}
		if got := writers(); !slices.Equal(got, want) {
			t.Fatalf("writers %v, want %v", got, want)
		}
		as(t, u, "alice", "PATCH", "/folio_lines/"+l, `{"price":2}`, 200, "If-Match", etag(1), "X-Via", "bot") // again, the same pair
		if got := writers(); !slices.Equal(got, want) {
			t.Fatalf("the same agent for the same person is one writer: %v", got)
		}
		as(t, u, "alice", "PATCH", "/folio_lines/"+l, `{"price":3}`, 200, "If-Match", etag(2))
		want = append(want, model.Author{Actor: "alice"})
		if got := writers(); !slices.Equal(got, want) {
			t.Fatalf("alice herself is a third writer with no via: %v, want %v", got, want)
		}
		// the rule gets the pair, and a rule that does not count what the person's agent wrote reads the via
		folioSeenMu.Lock()
		folioSeen = nil
		folioSeenMu.Unlock()
		patchNow(t, u, "carol", "/folios/"+f, `{"title":"u"}`, 200)
		folioSeenMu.Lock()
		defer folioSeenMu.Unlock()
		if last := folioSeen[len(folioSeen)-1]; !slices.Equal(last.Writers, want) {
			t.Errorf("the rule saw %v, want %v", last.Writers, want)
		}
	})
}

// The verifier of WithAuth says the agent in Principal.Via: the actor stays the person, and a write records both.
//
//testhygiene:serial writes folioSeen, package state other tests share
func TestAPrincipalThatActsThroughAnAgentIsRecordedWithIt(t *testing.T) {
	verify := func(_ context.Context, token string) (Principal, error) {
		p := Principal{Actor: "alice", Audience: []string{"http://127.0.0.1"}}
		switch token {
		case "agent":
			p.Via = "bot"
		case "forged": // a free claim named via is not an agent
			p.Claims = map[string]any{"via": "evil"}
		}
		return p, nil
	}
	_, ts := postgresApp(t, folioSchemas, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"))
	call := func(token, method, path, body string, want int, h ...string) string {
		t.Helper()
		c, b := send(t, method, ts.URL+path, body, "", append([]string{"Authorization", "Bearer " + token}, h...)...)
		if c != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, c, want, b)
		}
		return b
	}
	f := partID(t, call("person", "POST", "/folios", `{"title":"t"}`, 201))
	folioSeenMu.Lock()
	folioSeen = nil
	folioSeenMu.Unlock()
	call("agent", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":1}`, 201)
	call("person", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":2}`, 201)
	call("forged", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":3}`, 201)
	call("person", "PATCH", "/folios/"+f, `{"title":"u"}`, 200, "If-Match", etag(4), "Content-Type", "application/merge-patch+json")
	folioSeenMu.Lock()
	defer folioSeenMu.Unlock()
	want := []model.Author{{Actor: "alice"}, {Actor: "alice", Via: "bot"}}
	if last := folioSeen[len(folioSeen)-1]; !slices.Equal(last.Writers, want) {
		t.Errorf("the rule saw %v, want %v", last.Writers, want)
	}
}

// An agent name that is not text is refused like an actor that is not: it would fail the statement that stores the writers.
func TestAnAgentThatIsNotTextIsRefused(t *testing.T) {
	t.Parallel()
	a, err := pgNew(t, folioSchemas, allowAllSeed(folioSchemas)...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, via := range []string{"a\x00b", "\xff"} {
		req := httptest.NewRequest("GET", "/folios", nil)
		req.Host = "localhost"
		req.Header.Set("X-Actor", "alice")
		req.Header.Set("X-Via", via)
		w := httptest.NewRecorder()
		asActor(a).ServeHTTP(w, req)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_header") {
			t.Errorf("via %q: %d %s", via, w.Code, w.Body.String())
		}
	}
}

// Ledger2 keeps its writers and has a rule whose scope is a tree (an Any of two statuses, and an Exists over its lines): the tree
// is tested on the stored record and on the one the write leaves, whose writers the write appends in the same UPDATE.
type Ledger2 struct{ Schema }

func (Ledger2) Fields() []Field {
	return []Field{String("title").MaxLen(20), Enum("status").Values("draft", "submitted", "approved").Default("draft")}
}
func (Ledger2) Writers() bool { return true }

func TestAScopeTreeOnAResourceThatKeepsWritersHoldsOnOldAndNew(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, []Interface{Ledger2{}}, func(t *testing.T, u string, store model.Store, _ string) {
		l := partID(t, as(t, u, "carol", "POST", "/ledger2s", `{"title":"t"}`, 201))
		patchNow(t, u, "alice", "/ledger2s/"+l, `{"status":"submitted"}`, 200)
		patchNow(t, u, "bob", "/ledger2s/"+l, `{"status":"approved"}`, 403) // the new record is outside the tree
		if got := actors(model.WritersOf(storedRows(t, store, "ledger2")[0])); !slices.Equal(got, []string{"carol", "alice"}) {
			t.Fatalf("writers %v: a refused write must not leave its writer", got)
		}
	})
}

// The agent an approver acts through is in the check: dan's agent drafts, and ana, through the same agent, may not approve.
func TestTheApproversOwnAgentIsCountedByTheExample(t *testing.T) {
	t.Parallel()
	verify := func(_ context.Context, token string) (Principal, error) {
		actor, via, _ := strings.Cut(token, "-")
		p := Principal{Actor: actor, Audience: []string{"http://127.0.0.1"}}
		if via != "" {
			p.Via = via
		}
		return p, nil
	}
	_, ts := postgresApp(t, folioSchemas, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"))
	call := func(token, method, path, body string, want int, h ...string) string {
		t.Helper()
		c, b := send(t, method, ts.URL+path, body, "", append([]string{"Authorization", "Bearer " + token}, h...)...)
		if c != want {
			t.Fatalf("%s %s by %s: %d, want %d: %s", method, path, token, c, want, b)
		}
		return b
	}
	patch := func(token, path, body string, v, want int) {
		call(token, "PATCH", path, body, want, "If-Match", etag(v), "Content-Type", "application/merge-patch+json")
	}
	f := partID(t, call("dan-bot", "POST", "/folios", `{"title":"t"}`, 201))
	patch("carol", "/folios/"+f, `{"status":"submitted"}`, 1, 200)
	patch("ana-bot", "/folios/"+f, `{"status":"approved"}`, 2, 403) // the writer {dan, bot}: ana's agent is bot
	patch("ana", "/folios/"+f, `{"status":"approved"}`, 2, 200)
}

// The default of the docs is the strict rule: an agent's write is its person's, so the person who had the agent write is a writer and
// another person approves; the person who instructed an agent is refused even when nobody else wrote.
func TestTheStrictRuleOfTheExample(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		agent := func(h ...string) []string { return append([]string{"X-Via", "bot"}, h...) }
		f := partID(t, as(t, u, "ana", "POST", "/folios", `{"title":"t"}`, 201, agent()...))
		as(t, u, "ana", "PATCH", "/folios/"+f, `{"status":"submitted"}`, 200, agent("If-Match", etag(1))...)
		patchNow(t, u, "ana", "/folios/"+f, `{"status":"approved"}`, 403) // her agent drafted it: she is a writer
		patchNow(t, u, "bot", "/folios/"+f, `{"status":"approved"}`, 403) // and the agent does not approve
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"approved"}`, 200)
		// the edit door is shut as well: Carol creates, Ana's agent edits, Carol submits
		f = partID(t, as(t, u, "carol", "POST", "/folios", `{"title":"t"}`, 201))
		as(t, u, "ana", "POST", "/folio_lines", `{"folio_id":"`+f+`","price":9}`, 201, agent()...)
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"submitted"}`, 200)
		patchNow(t, u, "ana", "/folios/"+f, `{"status":"approved"}`, 403)
		patchNow(t, u, "dan", "/folios/"+f, `{"status":"approved"}`, 200)
	})
}

// A run acts through a chain (the agent and the person it acted for): its write makes every id of the chain a writer, so the person who had the
// agent start the flow may not approve what the flow wrote (the set holds `bot` and `ana`, never the one string "bot\x1eana").
func TestTheChainOfARunIsInTheWriters(t *testing.T) {
	t.Parallel()
	onEachStoreAs(t, folioSchemas, func(t *testing.T, u string, _ model.Store, _ string) {
		chain := []string{"X-Via", "bot,ana"}
		f := partID(t, as(t, u, "flow", "POST", "/folios", `{"title":"t"}`, 201, chain...))
		as(t, u, "flow", "PATCH", "/folios/"+f, `{"status":"submitted"}`, 200, append(chain, "If-Match", etag(1))...)
		patchNow(t, u, "ana", "/folios/"+f, `{"status":"approved"}`, 403) // she is in the chain of the flow that wrote it
		patchNow(t, u, "carol", "/folios/"+f, `{"status":"approved"}`, 200)
	})
}

// The statement of docs/policy-reference.md seeds the set of a row written before the resource kept writers, from created_by and
// updated_by: the creator first, the editor next, once each, and no set for a row that has neither. It is the text z0 stores itself.
func TestTheBackfillOfTheDocsSeedsTheWritersOfOldRows(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("docs/policy-reference.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(doc), "```sql\n")
	stmt, _, _ := strings.Cut(rest, "```")
	stmt = strings.ReplaceAll(stmt, "orders", "folios")
	pool, err := pgxpool.New(t.Context(), scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	if _, err := pool.Exec(t.Context(), seededDDL(t, folioSchemas)); err != nil {
		t.Fatal(err)
	}
	a, err := New(folioSchemas, append(allowAllSeed(folioSchemas), WithPool(pool))...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	c, b := asUser(a, "carol", "POST", "/folios", `{"title":"t"}`)
	if c != 201 {
		t.Fatal(c, b)
	}
	f := partID(t, b)
	if c, b = asUser(a, "alice", "PATCH", "/folios/"+f, `{"title":"u"}`, "If-Match", etag(1), "Content-Type", "application/merge-patch+json"); c != 200 {
		t.Fatal(c, b)
	}
	// what z0 itself stores, byte for byte: the statement below writes the same form, and via is there only for a write through an agent
	const own = `[{"actor": "carol"}, {"actor": "alice"}]`
	stored := func() (set string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT coalesce(z0_writers::text, 'NULL') FROM folios WHERE id = $1`, f).Scan(&set); err != nil {
			t.Fatal(err)
		}
		return set
	}
	if set := stored(); set != own {
		t.Errorf("z0 stores the writers %s, want %s", set, own)
	}
	req := httptest.NewRequest("PATCH", "/folios/"+f, strings.NewReader(`{"title":"v"}`))
	for k, v := range map[string]string{"If-Match": etag(2), "Content-Type": "application/merge-patch+json", "X-Actor": "alice", "X-Via": "bot"} {
		req.Header.Set(k, v)
	}
	req.Host = "localhost"
	w := httptest.NewRecorder()
	asActor(a).ServeHTTP(w, req)
	if set, want := stored(), strings.TrimSuffix(own, "]")+`, {"via": "bot", "actor": "alice"}]`; w.Code != 200 || set != want {
		t.Errorf("a write through an agent: %d %s stores %s, want %s", w.Code, w.Body, set, want)
	}
	c, b = asUser(a, "", "POST", "/folios", `{"title":"anonymous"}`)
	if c != 201 {
		t.Fatal(c, b)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE folios SET z0_writers = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), stmt); err != nil {
		t.Fatalf("%v\n%s", err, stmt)
	}
	var none *string
	set := stored()
	if err := pool.QueryRow(t.Context(), `SELECT z0_writers::text FROM folios WHERE created_by IS NULL`).Scan(&none); err != nil {
		t.Fatal(err)
	}
	if set != own || none != nil {
		t.Fatalf("seeded %s, and %v for a row with no writer", set, none)
	}
}

// ---- part_immutable ----

// Locked is an Immutable resource of an app.
type Locked struct{ Schema }

func (Locked) Fields() []Field { return []Field{String("n").MaxLen(10)} }
func (Locked) Immutable() bool { return true }

// LockedLine is a part of a Locked record: every write of it would bump the whole, which is a write of an Immutable record.
type LockedLine struct{ Schema }

func (LockedLine) Fields() []Field { return []Field{Int("price")} }
func (LockedLine) Edges() []Edge   { return []Edge{To("locked", Locked{}).Part()} }

// VersionLine is a part of a version of a decision.
type VersionLine struct{ Schema }

func (VersionLine) Fields() []Field { return []Field{Int("price")} }
func (VersionLine) Edges() []Edge   { return []Edge{To("decision_version", decisionVersion{}).Part()} }

// A Part edge onto an Immutable resource (a version of core, an app's own) is refused at start: the bump of a part's write
// would change a record that is created and deleted, never written.
func TestAPartOfAnImmutableResourceIsRefusedAtStart(t *testing.T) {
	t.Parallel()
	for what, schemas := range map[string][]Interface{
		"a version of core":       {VersionLine{}},
		"an Immutable of the app": {Locked{}, LockedLine{}},
	} {
		_, err := pgNew(t, schemas, allowAllSeed(schemas)...)
		if err == nil || !strings.Contains(err.Error(), "is a Part of") || !strings.Contains(err.Error(), "which is Immutable") {
			t.Errorf("%s: %v, want the Part edge refused as one of an Immutable resource", what, err)
		}
	}
}

// ---- path_depth_write ----

type Dept struct{ Schema }

func (Dept) Fields() []Field { return []Field{String("name").MaxLen(50).Optional()} }
func (Dept) Edges() []Edge   { return []Edge{To("parent", Dept{}).Optional()} }

// A write that sets a self edge past z0.policy.path_depth is a 422 chain_too_deep that names the field and no number (the caller may not
// read the records above the parent: K and a depth would measure them), by POST, PUT and PATCH, and the setting is what the check reads.
func TestAWriteThatPassesThePathDepthIsA422(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Dept{}}, plugSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": "2"}))
	make := func(parent string) (int, string, string) {
		body := `{}`
		if parent != "" {
			body = `{"parent_id":"` + parent + `"}`
		}
		code, b := send(t, "POST", ts.URL+"/depts", body, "")
		var rec struct{ ID string }
		_ = json.Unmarshal([]byte(b), &rec)
		return code, b, rec.ID
	}
	_, _, a := make("")
	_, _, b := make(a)
	c1, _, c := make(b) // two steps below a: exactly K
	if c1 != 201 {
		t.Fatalf("a chain of K steps: %d", c1)
	}
	code, body, _ := make(c)
	var p struct{ Detail string }
	_ = json.Unmarshal([]byte(body), &p)
	if code != 422 || !strings.Contains(body, `"chain_too_deep"`) || strings.ContainsAny(p.Detail, "0123456789") || !strings.Contains(p.Detail, "parent_id") {
		t.Errorf("a create K + 1 steps down: %d %s", code, body)
	}
	_, _, d := make("")
	if code, body := send(t, "PATCH", ts.URL+"/depts/"+d, `{"parent_id":"`+c+`"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); code != 422 || !strings.Contains(body, `"chain_too_deep"`) {
		t.Errorf("a patch under the leaf: %d %s", code, body)
	}
}

// Two moves that are each within K alone and together pass it: both run at SERIALIZABLE, so one of them is retried, sees the other and is
// refused. A chain b0 <- c0 <- c1 <- a0 <- a1 would have a1 four steps down; K is 3.
func TestTwoMovesThatTogetherPassTheDepthAreNotBothKept(t *testing.T) {
	t.Parallel()
	ts := pgServer(t, []Interface{Dept{}}, "3", nil)
	post := func(parent string) string {
		body := `{}`
		if parent != "" {
			body = `{"parent_id":"` + parent + `"}`
		}
		code, b := send(t, "POST", ts.URL+"/depts", body, "")
		var rec struct{ ID string }
		if err := json.Unmarshal([]byte(b), &rec); err != nil || code != 201 {
			t.Fatalf("POST %s: %d %s", body, code, b)
		}
		return rec.ID
	}
	for trial := range 8 {
		b0, c0 := post(""), post("")
		c1 := post(c0)
		a0 := post("")
		post(a0)
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for i, mv := range [][2]string{{a0, c1}, {c0, b0}} { // a0 under c1; c0 under b0
			wg.Add(1)
			go func() {
				defer wg.Done()
				codes[i], _ = send(t, "PATCH", ts.URL+"/depts/"+mv[0], `{"parent_id":"`+mv[1]+`"}`, "", "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
			}()
		}
		wg.Wait()
		if ok := codes[0] == 200 && codes[1] == 422 || codes[0] == 422 && codes[1] == 200; !ok {
			t.Errorf("trial %d: the two moves answered %v, want one 200 and one 422", trial, codes)
		}
	}
}

// pgServer serves schemas on a scratch PostgreSQL database with z0.policy.path_depth set to k; a non-nil tr sees every statement.
func pgServer(t *testing.T, schemas []Interface, k string, tr pgx.QueryTracer) *httptest.Server {
	t.Helper()
	return pgServerAt(t, scratch(t), schemas, k, tr)
}

// pgServerAt is pgServer on the scratch database url, which the test may also write to.
func pgServerAt(t *testing.T, url string, schemas []Interface, k string, tr pgx.QueryTracer) *httptest.Server {
	t.Helper()
	exec(t, url, seededDDL(t, schemas))
	opts := []Option{plugSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": k})}
	if tr != nil {
		cfg, err := postgres.Config(url)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ConnConfig.Tracer = tr
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		after(t, pool.Close) // after the server's cleanup below
		opts = append(opts, WithPool(pool))
	}
	a, err := newEnv(envOf("DATABASE_URL", url), schemas, append(allowAllSeed(schemas), opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return ts
}

// DeptLink is a join resource of depts with the unique pair (child, parent): a link is checked at write.
type DeptLink struct{ Schema }

func (DeptLink) Fields() []Field { return nil }
func (DeptLink) Edges() []Edge {
	return []Edge{To("child", Dept{}), To("parent", Dept{}).Ref("child_links")}
}
func (DeptLink) Indexes() []Index { return []Index{Unique("child", "parent")} }

// Transfer is two edges to one resource with no unique pair, an event: it is not checked at write.
type Transfer struct{ Schema }

func (Transfer) Fields() []Field { return nil }
func (Transfer) Edges() []Edge   { return []Edge{To("from", Dept{}), To("to", Dept{}).Ref("incoming")} }

var linkSchemas = []Interface{Dept{}, DeptLink{}, Transfer{}}

// A link of a join resource that would put a walk over K (2 here) is a 422 chain_too_deep, by the steps above its parent and by the
// height below its child, and a restored link is checked as a new one; a transfers(from, to) with no unique pair is not checked.
func linksPastK(t *testing.T, url string) {
	t.Helper()
	post := func(path, body string) (int, string) {
		code, b := send(t, "POST", url+path, body, "")
		var rec struct{ ID string }
		_ = json.Unmarshal([]byte(b), &rec)
		return code, rec.ID
	}
	f := make([]string, 5)
	for i := range f {
		_, f[i] = post("/depts", `{}`)
	}
	link := func(child, parent string) (int, string) {
		return post("/dept_links", `{"child_id":"`+child+`","parent_id":"`+parent+`"}`)
	}
	if c1, _ := link(f[1], f[0]); c1 != 201 {
		t.Fatalf("a first link: %d", c1)
	}
	c2, l2 := link(f[2], f[1]) // f2 is two steps below f0: exactly K
	if c2 != 201 {
		t.Fatalf("a chain of K steps: %d", c2)
	}
	if code, _ := link(f[3], f[2]); code != 422 {
		t.Errorf("a link K + 1 steps above f3: %d", code)
	}
	if code, _ := link(f[0], f[4]); code != 422 {
		t.Errorf("a link that puts f2 K + 1 steps below f4: %d", code)
	}
	if code, b := send(t, "DELETE", url+"/dept_links/"+l2, "", "", "If-Match", `"1"`); code != 204 {
		t.Fatalf("an unlink: %d %s", code, b)
	}
	if code, _ := link(f[3], f[2]); code != 201 {
		t.Errorf("a link once the chain is cut: %d", code)
	}
	if code, b := send(t, "POST", url+"/dept_links/"+l2+"/restore", "", "", "If-Match", `"2"`); code != 422 || !strings.Contains(b, `"chain_too_deep"`) {
		t.Errorf("a restore that puts f3 K + 1 steps below f0: %d %s", code, b)
	}
	for i := range 4 {
		if code, _ := post("/transfers", `{"from_id":"`+f[i+1]+`","to_id":"`+f[i]+`"}`); code != 201 {
			t.Errorf("transfer %d of a chain past K: %d", i, code)
		}
	}
}

func TestALinkThatPassesThePathDepthIsA422(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, linkSchemas, plugSettings(sMax), withSource(map[string]string{"z0.policy.path_depth": "2"}))
	linksPastK(t, ts.URL)
}

func TestALinkThatPassesThePathDepthIsA422InPostgreSQL(t *testing.T) {
	t.Parallel()
	linksPastK(t, pgServer(t, linkSchemas, "2", nil).URL)
}

// linkReads counts the statements that name dept_links while on is set.
type linkReads struct {
	on atomic.Bool
	n  atomic.Int64
}

func (r *linkReads) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if r.on.Load() && strings.Contains(d.SQL, "dept_links") {
		r.n.Add(1)
	}
	return ctx
}

func (*linkReads) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// the write rides a batch (an announcement and the insert): each statement of it is counted too
func (*linkReads) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (r *linkReads) TraceBatchQuery(ctx context.Context, c *pgx.Conn, d pgx.TraceBatchQueryData) {
	r.TraceQueryStart(ctx, c, pgx.TraceQueryStartData{SQL: d.SQL})
}
func (*linkReads) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// On 5,000 depts and 50,000 random links (K = 64) a link is checked by two level walks, one statement each, that read each link once (the
// Go walk of one List per level ran a statement per level and took 3 to 5 s), and a link under a chain of 64 is still refused. The
// statements that name dept_links are counted, not timed: a count does not move with the load of the machine.
func TestALinkOnADenseGraphIsCheckedFast(t *testing.T) {
	t.Parallel()
	reads := &linkReads{}
	url := scratch(t)
	ts := pgServerAt(t, url, linkSchemas, "64", reads)
	id := func(group, i int) string { return fmt.Sprintf("00000000-0000-4000-%d000-%012d", group, i) }
	ins := `INSERT INTO %s (id, version, created_at, updated_at%s) SELECT %s, 1, now(), now()%s FROM generate_series(%d, %d) i`
	uid := func(group, col string) string {
		return `format('00000000-0000-4000-` + group + `000-%s', lpad((` + col + `)::int::text, 12, '0'))::uuid`
	}
	exec(t, url,
		fmt.Sprintf(ins, "depts", "", uid("8", "i"), "", 1, 5000),
		fmt.Sprintf(ins, "depts", "", uid("9", "i"), "", 0, 64),
		`INSERT INTO dept_links (id, version, created_at, updated_at, child_id, parent_id) SELECT gen_random_uuid(), 1, now(), now(), c, p
		 FROM (SELECT `+uid("8", "(1 + floor(random() * 5000))")+` c, `+uid("8", "(1 + floor(random() * 5000))")+` p
		       FROM generate_series(1, 50000)) l WHERE c <> p ON CONFLICT DO NOTHING`,
		fmt.Sprintf(ins, "dept_links", ", child_id, parent_id", "gen_random_uuid()", ", "+uid("9", "i + 1")+", "+uid("9", "i"), 0, 63),
		`ANALYZE depts, dept_links`)
	link := func(child, parent string) (int, string) {
		return send(t, "POST", ts.URL+"/dept_links", `{"child_id":"`+child+`","parent_id":"`+parent+`"}`, "")
	}
	var code int
	var body string
	reads.on.Store(true)
	for end := time.Now().Add(pgtest.Patience); ; { // on a loaded machine the write may clash with the server's own work until its budget is spent
		reads.n.Store(0) // the statements of one try are counted, not the tries
		if code, body = link(id(8, 1), id(8, 2)); code != 409 || !strings.Contains(body, `"contention"`) || time.Now().After(end) {
			break
		}
	}
	reads.on.Store(false)
	if code != 201 {
		t.Fatalf("a link on the dense graph: %d %s", code, body)
	}
	if n := reads.n.Load(); n != 3 { // the walk up from the parent, the walk down from the child, the insert
		t.Errorf("a link on the dense graph ran %d statements that name dept_links, want 3", n)
	}
	if code, body := link(id(9, 0), id(8, 3)); code != 422 { // c0 has 64 levels below it: 1 + 1 + 64 > 64
		t.Errorf("a link above a chain of K: %d %s", code, body)
	}
	if code, body := link(id(8, 4), id(9, 64)); code != 422 { // 64 levels above c64
		t.Errorf("a link under a chain of K: %d %s", code, body)
	}
}

// ---- ref_options ----

// Four resources for the choices of a Ref filter: a Payable has an edge to each of three kinds of target. A Supplier names its records by
// a Title that is searched, a Depot has a Title that is not, and a Region has none.
type (
	Supplier struct{ Schema }
	Depot    struct{ Schema }
	Region   struct{ Schema }
	Payable  struct{ Schema }
)

func (Supplier) Fields() []Field {
	return []Field{String("name").MaxLen(60).Title().Filter().Search(), String("phone").MaxLen(20).Optional()}
}
func (Depot) Fields() []Field  { return []Field{String("code").MaxLen(20).Title().Filter()} }
func (Region) Fields() []Field { return []Field{String("code").MaxLen(20)} }
func (Payable) Fields() []Field {
	return []Field{Int("total").Filter()}
}
func (Payable) Edges() []Edge {
	return []Edge{To("supplier", Supplier{}), To("depot", Depot{}).Optional(), To("region", Region{}).Optional()}
}

const (
	refReader = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`
	// a reader of a supplier sees its phone and not its name, the Title
	refNoName = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow","fields":["phone"]}}`
)

// refSeed is the tables of the four resources: a person creates and reads all but the suppliers, whose rows are supplierRows.
func refSeed(supplierRows ...string) []byte {
	table := func(name, res string, rows ...string) string {
		return `{"name":"` + name + `","resource":"` + res + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
			`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
	}
	return []byte("[" + table("suppliers", "supplier", supplierRows...) + "," + table("depots", "depot", personCreates, refReader) + "," +
		table("regions", "region", personCreates, refReader) + "," + table("payables", "payable", personCreates, refReader) + "]")
}

// refApp serves the four resources under refSeed(supplierRows...) and returns its URL.
func refApp(t *testing.T, mk appMaker, supplierRows ...string) string {
	t.Helper()
	_, ts := mk(t, []Interface{Supplier{}, Depot{}, Region{}, Payable{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), FixtureTables(refSeed(supplierRows...)))
	return ts.URL
}

// searchOf is the fields of the search control of the list of payables, by name, as a person reads it.
func searchOf(t *testing.T, base string) map[string]map[string]any {
	t.Helper()
	code, _, body := hdo(t, "GET", base+"/payables", "", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
	var doc struct {
		Controls struct {
			Search struct{ Fields []map[string]any }
		} `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil || code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	out := map[string]map[string]any{}
	for _, f := range doc.Controls.Search.Fields {
		out[f["name"].(string)] = f
	}
	return out
}

func optionsOf(fields map[string]map[string]any, name string) any { return fields[name]["options"] }

var (
	supplierPick = map[string]any{"href": "/suppliers", "value": "id", "search": "name_contains"}
	depotPick    = map[string]any{"href": "/depots", "value": "id"} // a Title that is not searched: the picker pages it
	regionPick   = map[string]any{"href": "/regions", "value": "id"}
)

// TestRefFilterSaysWhereItsChoicesAre: the Ref filters of the search control (the edge and its _in list) carry options {href, value}, and
// search, the _contains parameter of the target's Title, only when the target has a Title that declares Search; no other parameter has options.
func TestRefFilterSaysWhereItsChoicesAre(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := searchOf(t, refApp(t, mk, personCreates, refReader))
		for name, want := range map[string]any{
			"supplier_id": supplierPick, "supplier_id_in": supplierPick, "depot_id": depotPick, "depot_id_in": depotPick,
			"region_id": regionPick, "region_id_in": regionPick,
		} {
			if got := optionsOf(f, name); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: options %v, want %v", name, got, want)
			}
		}
		for _, name := range []string{"id_in", "total", "limit", "include_deleted", "created_at_gt"} {
			if f[name] == nil {
				t.Errorf("%s: no such parameter", name)
			} else if _, has := f[name]["options"]; has {
				t.Errorf("%s has options %v", name, f[name]["options"])
			}
		}
	})
}

// TestTheOpenAPISaysWhereTheChoicesOfARefFilterAre: the parameters of the list have, as x-z0-options, what the search control says of the same filter to
// whoever may list every target, whoever reads the document; a parameter that is no edge has none.
func TestTheOpenAPISaysWhereTheChoicesOfARefFilterAre(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		code, _, body := hdo(t, "GET", refApp(t, mk, personCreates)+"/openapi.json", "", bearerOf("person")...) // no row lets a person list a supplier
		var doc struct {
			Paths map[string]map[string]json.RawMessage
		}
		var list struct {
			Parameters []map[string]any
		}
		if err := json.Unmarshal([]byte(body), &doc); err != nil || code != 200 {
			t.Fatalf("%d %v", code, err)
		}
		if err := json.Unmarshal(doc.Paths["/payables"]["get"], &list); err != nil {
			t.Fatal(err)
		}
		got := map[string]any{}
		for _, p := range list.Parameters {
			if o, has := p["x-z0-options"]; has {
				got[p["name"].(string)] = o
			}
		}
		want := map[string]any{"supplier_id": supplierPick, "supplier_id_in": supplierPick, "depot_id": depotPick, "depot_id_in": depotPick, "region_id": regionPick, "region_id_in": regionPick}
		for name, o := range want {
			if !reflect.DeepEqual(got[name], o) {
				t.Errorf("%s: x-z0-options %v, want %v", name, got[name], o)
			}
		}
		if got["total"] != nil || got["limit"] != nil {
			t.Errorf("a parameter that is no edge has choices: %v", got)
		}
	})
}

// TestARefFilterOffersNoChoicesOfATargetThePersonCannotList: the person's rows give no list of the suppliers, so the filters on the supplier
// have no options and name no search (the others keep theirs); and the plain JSON list is as before.
func TestARefFilterOffersNoChoicesOfATargetThePersonCannotList(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := searchOf(t, refApp(t, mk, personCreates)) // no row lets a person get or list a supplier
		for _, name := range []string{"supplier_id", "supplier_id_in"} {
			if got, has := f[name]["options"]; has {
				t.Errorf("%s: options %v for a target the person cannot list", name, got)
			}
			if f[name] == nil {
				t.Errorf("%s: the filter itself is gone", name)
			}
		}
		if got := optionsOf(f, "depot_id"); !reflect.DeepEqual(got, depotPick) {
			t.Errorf("depot_id: options %v, want %v", got, depotPick)
		}
	})
}

// TestARefFilterNamesNoSearchOnAMaskedTitle: the supplier rows list the suppliers and show their phone and not their name, so the choices are
// there and the search by name is not: the Title is hidden on every record.
func TestARefFilterNamesNoSearchOnAMaskedTitle(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := searchOf(t, refApp(t, mk, personCreates, refNoName))
		for _, name := range []string{"supplier_id", "supplier_id_in"} {
			if got, want := optionsOf(f, name), map[string]any{"href": "/suppliers", "value": "id"}; !reflect.DeepEqual(got, want) {
				t.Errorf("%s: options %v, want %v", name, got, want)
			}
		}
	})
}

// TestTheCatalogueOffersTheSearchFieldsOfAPage: the operation that lists a resource carries Query, the fields of its search control, with the
// same options as the hypermedia control (the catalogue has no person: the denied rule is the request's); no other operation has one.
func TestTheCatalogueOffersTheSearchFieldsOfAPage(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Supplier{}, Depot{}, Region{}, Payable{}})
	if err != nil {
		t.Fatal(err)
	}
	pages := 0
	for _, o := range ops {
		if o.Result != ResultPage {
			if len(o.Query) != 0 {
				t.Errorf("%s has a Query", o.ID)
			}
			continue
		}
		if !slices.Contains([]string{"supplier", "depot", "region", "payable"}, o.Resource) { // core's own resources list pages too
			continue
		}
		pages++
		if len(o.Query) == 0 {
			t.Fatalf("%s: a page with no Query", o.ID)
		}
		if o.Resource != "payable" {
			continue
		}
		byName := map[string]FormField{}
		for _, q := range o.Query {
			byName[q.Name] = q
		}
		if q := byName["supplier_id"]; q.Type != "ref" || !reflect.DeepEqual(q.Options, supplierPick) {
			t.Errorf("supplier_id: %+v", q)
		}
		if q := byName["supplier_id_in"]; !q.List || q.MinItems != 1 || q.MaxItems != 200 || !reflect.DeepEqual(q.Options, supplierPick) {
			t.Errorf("supplier_id_in: %+v", q)
		}
		if q := byName["region_id"]; !reflect.DeepEqual(q.Options, regionPick) {
			t.Errorf("region_id: %+v", q)
		}
		if q := byName["limit"]; q.Name == "" || q.Maximum == nil {
			t.Errorf("limit: %+v", q)
		}
	}
	if pages != 4 {
		t.Errorf("%d operations list a page, want 4", pages)
	}
}

// A Unit has a parent that is a Unit: an edge of a resource to itself.
type Unit struct{ Schema }

func (Unit) Fields() []Field { return []Field{String("name").MaxLen(60).Title().Filter().Search()} }
func (Unit) Edges() []Edge   { return []Edge{To("parent", Unit{}).Optional()} }

// TestARefFilterToItsOwnResourceOffersTheListItself: the target is the resource the list is of, so the target's list is that list: the
// options name its href and the search of its title. (A person who cannot list it is refused the page itself.)
func TestARefFilterToItsOwnResourceOffersTheListItself(t *testing.T) {
	t.Parallel()
	seed := func(rows ...string) []byte {
		return []byte(`[{"name":"units","resource":"unit","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},` +
			`{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}]`)
	}
	onPostgres(t, func(t *testing.T, mk appMaker) {
		fieldsOf := func(rows ...string) map[string]map[string]any {
			_, ts := mk(t, []Interface{Unit{}}, WithAuth(authRes, kindVerifier, "https://idp.example.com"), FixtureTables(seed(rows...)))
			code, _, body := hdo(t, "GET", ts.URL+"/units", "", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
			var doc struct {
				Controls struct {
					Search struct{ Fields []map[string]any }
				} `json:"_controls"`
			}
			if err := json.Unmarshal([]byte(body), &doc); err != nil || code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			out := map[string]map[string]any{}
			for _, f := range doc.Controls.Search.Fields {
				out[f["name"].(string)] = f
			}
			return out
		}
		want := map[string]any{"href": "/units", "value": "id", "search": "name_contains"}
		f := fieldsOf(personCreates, refReader)
		for _, name := range []string{"parent_id", "parent_id_in"} {
			if got := optionsOf(f, name); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: options %v, want %v", name, got, want)
			}
		}
	})
}

// The supplier rows of a tenant filter: a person lists and gets only the suppliers whose phone is "open" (the phone stands for the tenant
// of the record), and sees the name of those.
const (
	refNarrow = `{"key":"narrow","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"phone","eq":"open"}]},"then":{"effect":"allow"}}`
	// the name is shown only on the records whose phone is "open"; the phone on all
	refOpenNames = `{"key":"open-names","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"phone","eq":"open"}]},"then":{"effect":"allow","fields":["name","phone"]}}`
)

// refSuppliers creates the suppliers [name, phone] as a person.
func refSuppliers(t *testing.T, base string, rows ...[2]string) {
	t.Helper()
	for _, r := range rows {
		if code, _, out := hdo(t, "POST", base+"/suppliers", `{"name":"`+r[0]+`","phone":"`+r[1]+`"}`, bearerOf("person")...); code != 201 {
			t.Fatalf("create %v: %d %s", r, code, out)
		}
	}
}

// refFound asks the search of a Ref filter as a client that follows its options does: the href and the parameter the control names,
// from the root. It returns the items of the page as the person reads them.
func refFound(t *testing.T, base string, options any, text string) []map[string]any {
	t.Helper()
	o, _ := options.(map[string]any)
	href, _ := o["href"].(string)
	param, _ := o["search"].(string)
	if href == "" || param == "" {
		t.Fatalf("the options name no search: %v", options)
	}
	code, _, body := hdo(t, "GET", base+href+"?"+param+"="+text, "", bearerOf("person")...)
	var page struct{ Items []map[string]any }
	if err := json.Unmarshal([]byte(body), &page); err != nil || code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	return page.Items
}

// TestARefFilterOffersTheListOfATargetTheActorReadsThroughANarrowerRow: the supplier rows let a person list only the suppliers whose phone is
// "open" (a tenant filter, a row condition on the record): the list of the target is one the person may ask, so the choices are offered, and
// search with them: the offer is only an offer, the server finds by the title only the records the person may read. The search made through
// the offered href does not find the other tenant's record, whose title matches.
func TestARefFilterOffersTheListOfATargetTheActorReadsThroughANarrowerRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base := refApp(t, mk, personCreates, refNarrow)
		refSuppliers(t, base, [2]string{"Acme Open", "open"}, [2]string{"Acme Shut", "shut"})
		f := searchOf(t, base)
		for _, name := range []string{"supplier_id", "supplier_id_in"} {
			if got := optionsOf(f, name); !reflect.DeepEqual(got, supplierPick) {
				t.Errorf("%s: options %v, want %v", name, got, supplierPick)
			}
		}
		items := refFound(t, base, optionsOf(f, "supplier_id"), "me")
		if len(items) != 1 || items[0]["name"] != "Acme Open" {
			t.Errorf("the search found %v, want only Acme Open", items)
		}
	})
}

// TestARefFilterKeepsSearchWhereTheTitleIsHiddenOnSomeRecords: the supplier rows list every supplier and show the name only on those whose
// phone is "open" (a mask with a condition on the record): search is offered, and a record that hides its name never matches.
func TestARefFilterKeepsSearchWhereTheTitleIsHiddenOnSomeRecords(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base := refApp(t, mk, personCreates, refNoName, refOpenNames)
		refSuppliers(t, base, [2]string{"Acme Open", "open"}, [2]string{"Acme Shut", "shut"})
		f := searchOf(t, base)
		for _, name := range []string{"supplier_id", "supplier_id_in"} {
			if got := optionsOf(f, name); !reflect.DeepEqual(got, supplierPick) {
				t.Errorf("%s: options %v, want %v", name, got, supplierPick)
			}
		}
		items := refFound(t, base, optionsOf(f, "supplier_id"), "me")
		if len(items) != 1 || items[0]["name"] != "Acme Open" {
			t.Errorf("the search found %v, want only Acme Open", items)
		}
	})
}

// TestTheSearchControlOfAListWithARefFilterIsTheBytesOfTheGolden compares the collection of payables, with one record and the options of
// its three Ref filters, byte for byte with testdata/ref_filter_collection.json (times replaced; -update rewrites it).
func TestTheSearchControlOfAListWithARefFilterIsTheBytesOfTheGolden(t *testing.T) {
	t.Parallel()
	const supplier, payable = "7c9e6679-7425-40de-944b-e07fc1f90ae7", "0b7a3d52-91c8-4f1e-8a34-5d6e2f0c9b11"
	onPostgres(t, func(t *testing.T, mk appMaker) {
		base := refApp(t, mk, personCreates, refReader)
		for _, c := range [][2]string{{"/suppliers", `{"id":"` + supplier + `","name":"Nguyễn Văn An"}`},
			{"/payables", `{"id":"` + payable + `","total":5,"supplier_id":"` + supplier + `"}`}} {
			if code, _, out := hdo(t, "POST", base+c[0], c[1], bearerOf("person")...); code != 201 {
				t.Fatalf("create %s: %d %s", c[0], code, out)
			}
		}
		_, _, got := hdo(t, "GET", base+"/payables", "", append(bearerOf("person"), "Accept", "application/vnd.z0+json")...)
		got = goldenTime.ReplaceAllString(got, "TIME")
		const file = "testdata/ref_filter_collection.json"
		if *update {
			if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if string(want) != got {
			t.Errorf("the collection differs from %s:\n%s", file, got)
		}
	})
}
