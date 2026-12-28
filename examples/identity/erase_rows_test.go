// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestTheEraseRowsNameEveryResourceThatReachesAUser: the erase of a user takes every record with an edge path to it, each judged by its own
// table, so the paragraph "The rows." of the README names every resource whose table reaches `users` by its foreign keys, followed through
// the example's migrations (TestTheExampleMigrationsHaveNoDrift keeps them equal to the schemas, the module's Private tables included). A
// resource left out keeps its user for ever.
func TestTheEraseRowsNameEveryResourceThatReachesAUser(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rows, ok := strings.Cut(string(readme), "**The rows.**")
	if !ok {
		t.Fatal(`README.md has no paragraph "**The rows.**"`)
	}
	rows, _, _ = strings.Cut(rows, "\n\n")

	files, err := filepath.Glob("z0/migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("migrations: %v %v", files, err)
	}
	table := regexp.MustCompile(`(?m)^(?:CREATE|ALTER) TABLE "([a-z0-9_]+)"`)
	ref := regexp.MustCompile(`REFERENCES "([a-z0-9_]+)"`)
	edges := map[string][]string{} // a table to the tables it names
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range strings.Split(string(b), ";") {
			if m := table.FindStringSubmatch(stmt); m != nil {
				for _, r := range ref.FindAllStringSubmatch(stmt, -1) {
					edges[m[1]] = append(edges[m[1]], r[1])
				}
			}
		}
	}
	reaches := map[string]bool{"users": true}
	for grew := true; grew; {
		grew = false
		for from, to := range edges {
			for _, x := range to {
				if reaches[x] && !reaches[from] {
					reaches[from], grew = true, true
				}
			}
		}
	}

	id, err := users("http://localhost:8080", "")
	if err != nil {
		t.Fatal(err)
	}
	ops, err := z0.Operations(append([]z0.Interface{Note{}}, id.Resources()...))
	if err != nil {
		t.Fatal(err)
	}
	name := map[string]string{} // a resource's table (its plural) to its name; a Private resource, which has no operation, is named as its table
	for _, o := range ops {
		if o.Resource != "" {
			name[strings.Split(o.Path, "/")[1]] = o.Resource
		}
	}
	if len(reaches) < 10 {
		t.Fatalf("%d tables reach users, want the module's: %v", len(reaches), reaches)
	}
	for tb := range reaches {
		n := name[tb]
		if n == "" {
			n = tb
		}
		if !strings.Contains(rows, "`"+n+"`") {
			t.Errorf("the README's rows paragraph does not name %s (table %s), which reaches users", n, tb)
		}
	}
}
