// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A Folder is read by its owner, by anyone when it is public, and by whoever holds a Share of it; a Share with write also changes it.
type Folder struct{ Schema }

func (Folder) Fields() []Field {
	return []Field{String("name").MaxLen(30), String("owner").MaxLen(20).Filter(), Bool("public").Default(false).Filter()}
}

type Share struct{ Schema }

func (Share) Fields() []Field {
	return []Field{String("user").MaxLen(20).Filter(), Bool("write").Default(false).Filter()}
}
func (Share) Edges() []Edge { return []Edge{To("folder", Folder{})} }

// folderInputs count the shares of the folder judged that the actor holds, and those that let them write.
const folderInputs = `[{"name":"shared","value":{"count":{"resource":"share","where":{"all":[{"field":"folder_id","eq":{"ref":"$record.id"}},` +
	`{"field":"user","eq":{"ref":"$actor.id"}}]}}}},` +
	`{"name":"writable","value":{"count":{"resource":"share","where":{"all":[{"field":"folder_id","eq":{"ref":"$record.id"}},` +
	`{"field":"user","eq":{"ref":"$actor.id"}},{"field":"write","eq":true}]}}}}]`

// folderRows: a person creates a folder of their own, changes one that is theirs or write-shared with them, and reads one that is theirs,
// public or shared with them (a restore reads).
const folderRows = `[{"key":"creates","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},` +
	`{"field":"owner","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` +
	`{"key":"changes","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["update","patch","delete"]},` +
	`{"any":[{"field":"owner","eq":{"ref":"$actor.id"}},{"field":"$input.writable","gte":1}]}]},"then":{"effect":"allow"}},` +
	`{"key":"reads","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","in":["get","list","restore"]},` +
	`{"any":[{"field":"owner","eq":{"ref":"$actor.id"}},{"field":"public","eq":true},{"field":"$input.shared","gte":1}]}]},"then":{"effect":"allow"}}]`

// shareRows: a share is written by a person and never read (an aggregate reads it raw).
const shareRows = `[{"key":"written","when":{"all":[{"field":"$actor.present","eq":true},` +
	`{"field":"$request.action","in":["create","update","patch","delete","restore"]}]},"then":{"effect":"allow"}}]`

func treeServer(t *testing.T) (do func(user, method, path, body string, hdr ...string) (int, string), url string) {
	t.Helper()
	a, err := New([]Interface{Folder{}, Share{}}, append(seedInputsTables(inputsTable{Folder{}, folderInputs, folderRows}, inputsTable{Share{}, "[]", shareRows}), InMemory(), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return func(user, method, path, body string, hdr ...string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}, ts.URL
}

// The scope of a rule that says "mine, or public, or shared with me" is the same on the resource path, in POST /batch and in the
// MCP tools: a read-shared folder is seen and not changed, a write-shared one is changed, a private one is not found.
func TestAnyAndExistsScopeEverySurface(t *testing.T) {
	t.Parallel()
	do, url := treeServer(t)
	id := func(body string) string {
		c, b := do("bob", "POST", "/folders", body)
		if c != 201 {
			t.Fatalf("create %s: %d %s", body, c, b)
		}
		return idOf(t, b)
	}
	pub, priv := id(`{"name":"pub","owner":"bob","public":true}`), id(`{"name":"priv","owner":"bob"}`)
	ro, rw := id(`{"name":"ro","owner":"bob"}`), id(`{"name":"rw","owner":"bob"}`)
	for _, s := range []string{`{"user":"alice","folder_id":"` + ro + `"}`, `{"user":"alice","folder_id":"` + rw + `","write":true}`} {
		if c, b := do("bob", "POST", "/shares", s); c != 201 {
			t.Fatalf("share %s: %d %s", s, c, b)
		}
	}
	_, list := do("alice", "GET", "/folders", "")
	for name, want := range map[string]bool{pub: true, ro: true, rw: true, priv: false} {
		if strings.Contains(list, name) != want {
			t.Errorf("alice lists %s: %v, want %v", name, !want, want)
		}
	}
	if c, _ := do("alice", "GET", "/folders/"+priv, ""); c != 404 {
		t.Errorf("a private folder: %d, want 404", c)
	}
	// /batch: the rule is asked of each item with its own Old and New
	batch := `{"operations":[{"resource":"folders","op":"patch","id":"` + rw + `","if_match":1,"body":{"name":"rw2"}}]}`
	if c, b := do("alice", "POST", "/batch", batch); c != 200 {
		t.Errorf("batch patch of a write-shared folder: %d %s", c, b)
	}
	batch = `{"operations":[{"resource":"folders","op":"patch","id":"` + ro + `","if_match":1,"body":{"name":"ro2"}}]}`
	if c, b := do("alice", "POST", "/batch", batch); c != 403 {
		t.Errorf("batch patch of a read-shared folder: %d %s, want 403", c, b)
	}
	// MCP: a document offers the controls the scope allows now
	cs := mcpSessionAs(t, url+"/mcp", "alice")
	folders := hrefOf(t, cs, "/folders")
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + ro}); isErr || !strings.Contains(text, `"ro"`) || strings.Contains(text, `"patch"`) {
		t.Errorf("mcp open of a read-shared folder: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + rw}); isErr || !strings.Contains(text, `"patch"`) {
		t.Errorf("mcp open of a write-shared folder: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + priv}); !isErr && strings.Contains(text, `"priv"`) {
		t.Errorf("mcp open of a private folder: %s", text)
	}
}
