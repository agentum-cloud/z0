// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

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
