// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// clockDirs are the packages whose code runs for a request: they take the instant of the request from model.AtFrom, so a write,
// a rule, a hook and an Idempotency-Key window of one request (and of its rerun after a serialization failure) read one clock.
var clockDirs = []string{"internal/engine", "internal/rest", "internal/model"}

// clockAllowed lists the only reads of the clock in the non-test code of clockDirs, as "file: function", with the reason. Code that
// measures a duration or sets a deadline, and the background loops (the purge of keys in serve.go, the outbox runner, the latency
// of internal/mcp), are outside clockDirs and keep their own clocks. time.Since and time.Until are not matched: they measure a
// duration, and none is bound to a request.
var clockAllowed = map[string]string{
	"internal/model/system.go: WithAt": "the one place that takes the instant of a request, once, in the handler",
	"internal/rest/upload.go: upload":  "the deadlines of the connection of an upload: a duration of the socket, bound to no record",
	"internal/rest/upload.go: Read":    "the read deadline of the connection, moved before every read of an upload",
	"internal/model/system.go: AtFrom": "the fallback for code that runs outside a request, which carries no instant",
}

// clockReads returns every use of time.Now in the non-test Go files of clockDirs under root, as "file: function".
func clockReads(t *testing.T, root string) []string {
	t.Helper()
	var reads []string
	for _, dir := range clockDirs {
		files, err := filepath.Glob(filepath.Join(root, dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(root, file)
			rel = filepath.ToSlash(rel)
			for _, imp := range f.Imports { // an alias or a dot import would hide time.Now from the match below
				if imp.Path.Value == `"time"` && imp.Name != nil && imp.Name.Name != "_" {
					reads = append(reads, rel+": import time as "+imp.Name.Name)
				}
			}
			for _, d := range f.Decls { // a package-level var (var now = time.Now) is a read too
				where := "(package)"
				if fn, ok := d.(*ast.FuncDecl); ok {
					where = fn.Name.Name
				}
				ast.Inspect(d, func(n ast.Node) bool {
					if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Now" {
						if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" {
							reads = append(reads, rel+": "+where)
						}
					}
					return true
				})
			}
		}
	}
	return reads
}

// Everything bound to a request reads its instant from model.AtFrom; a time.Now elsewhere in these packages is a second clock.
func TestRequestCodeReadsOneClock(t *testing.T) {
	for _, r := range clockReads(t, "../..") {
		if _, ok := clockAllowed[r]; !ok {
			t.Errorf("%s reads time.Now: take the instant of the request from model.AtFrom(ctx), or list it in clockAllowed with its reason", r)
		}
	}
}

// The test above fails on a file that reads the clock outside the list.
func TestClockTestSeesAForbiddenRead(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "rest")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package rest\n\nimport \"time\"\n\nfunc stamp() time.Time { return time.Now() }\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := clockReads(t, root); len(got) != 1 || got[0] != "internal/rest/x.go: stamp" {
		t.Errorf("reads = %q, want the one in stamp", got)
	}
}
