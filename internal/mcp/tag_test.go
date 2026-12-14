// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp_test

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	z0mcp "github.com/agentum-cloud/z0/internal/mcp"
)

// TestTheControlNamesOfTheRunTagExist: every control name the description of run lists is a control of a document of a
// running service (the entry, a collection, a record, a deleted record), so a stale word of the tag fails here.
func TestTheControlNamesOfTheRunTagExist(t *testing.T) {
	t.Parallel()
	f, _ := reflect.TypeFor[z0mcp.RunIn]().FieldByName("Control")
	tag := f.Tag.Get("jsonschema")
	list := regexp.MustCompile(`in that document: ([a-z, ]+);`).FindStringSubmatch(tag)
	entry := regexp.MustCompile(`has ([a-z]+),`).FindStringSubmatch(tag)
	if list == nil || entry == nil {
		t.Fatalf("the tag has changed its shape: %q", tag)
	}
	want := append(strings.Split(list[1], ", "), entry[1])

	a := start(t, startApp(t, "", newPostgres(t)), "")
	have := map[string]bool{}
	note := func(d map[string]any) {
		for name := range controls(d) {
			have[name] = true
		}
	}
	doc := a.open("").Document
	note(doc)
	var tickets string
	for _, it := range doc["_links"].(map[string]any)["item"].([]any) {
		if m := it.(map[string]any); m["name"] == "ticket" {
			tickets = m["href"].(string)
		}
	}
	col := a.open(tickets)
	note(col.Document)
	rec, isErr := a.run(tickets, "create", bodyFor(col.Document["_fields"].([]any), "tag"), nil)
	if isErr {
		t.Fatalf("create: %v", rec.Document)
	}
	note(rec.Document)
	self := hrefOf(rec.Document, "self")
	if r, isErr := a.run(self, "delete", nil, rec.ETag); isErr {
		t.Fatalf("delete: %v", r.Document)
	}
	note(a.open(self).Document)

	for _, name := range want {
		if !have[name] {
			t.Errorf("the run tag names the control %q, no document shows it (shown: %v)", name, have)
		}
	}
}
