// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
)

func digestsOf(t *testing.T) map[string]string {
	t.Helper()
	raw, err := templateFS.ReadFile("templates/digests.json")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// templateFile is the file of a template at a version: the shipped one, or the one kept in templates/previous.
func templateFile(name string, version int) string {
	if shipped()[name].Version == version {
		return "templates/" + strings.TrimPrefix(name, "z0/") + ".json"
	}
	return fmt.Sprintf("templates/previous/%s@%d.json", strings.ReplaceAll(name, "/", "-"), version)
}

// digestOf is the digest of a template file as its meaning: its words (every "title" and "description" at any depth) are left out, so a change
// of words alone keeps the version and the digest, and anything else changes both.
func digestOf(b []byte) string {
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		panic(err)
	}
	var strip func(any)
	strip = func(x any) {
		switch x := x.(type) {
		case map[string]any:
			delete(x, "title")
			delete(x, "description")
			for _, e := range x {
				strip(e)
			}
		case []any:
			for _, e := range x {
				strip(e)
			}
		}
	}
	strip(v)
	out, _ := json.Marshal(v) // the keys are sorted
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:])
}

func TestTemplateDigestsAreTrue(t *testing.T) {
	want := digestsOf(t)
	if len(want) != len(shipped())+len(superseded()) {
		t.Fatalf("digests.json has %d entries, the release ships %d templates and keeps %d older versions", len(want), len(shipped()), len(superseded()))
	}
	check := func(key string, tp template) {
		b, err := templateFS.ReadFile(templateFile(tp.Name, tp.Version))
		if err != nil {
			t.Fatal(err)
		}
		if got := digestOf(b); want[key] != got {
			t.Errorf("%s: digests.json says %q, the file is %s: a changed template is a new version (the old file moves to templates/previous), and the digest follows", key, want[key], got)
		}
	}
	for name, tp := range shipped() {
		check(fmt.Sprintf("%s@%d", name, tp.Version), tp)
	}
	for key, tp := range superseded() {
		check(key, tp)
	}
}

// A document names template@version for as long as it lives, so a release keeps every version it ever shipped: testdata/shipped_templates.json
// is that list (a copy of digests.json that no edit of the templates touches), and it only grows. A version dropped, or changed under its
// number, fails here; a template or version added to digests.json fails here until it is listed too.
func TestEveryTemplateVersionEverShippedStaysResolvable(t *testing.T) {
	raw, err := os.ReadFile("testdata/shipped_templates.json")
	if err != nil {
		t.Fatal(err)
	}
	var ever map[string]string
	if err := json.Unmarshal(raw, &ever); err != nil {
		t.Fatal(err)
	}
	digests := digestsOf(t)
	for key, digest := range ever {
		name, v, _ := strings.Cut(key, "@")
		var version int
		if _, err := fmt.Sscan(v, &version); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if _, ok := lookup(name, version); !ok {
			t.Errorf("%s was shipped and this release does not resolve it: keep its file in templates/previous", key)
		}
		if digests[key] != digest {
			t.Errorf("%s: a release shipped %s, digests.json says %q: a shipped version never changes", key, digest, digests[key])
		}
	}
	for _, key := range slices.Sorted(maps.Keys(digests)) {
		if _, ok := ever[key]; !ok {
			t.Errorf("%s is new in digests.json: add it, with its digest, to testdata/shipped_templates.json", key)
		}
	}
}

// The directory of the older versions holds only files that name their own version, and no file is lost to a typo in its name.
func TestSupersededTemplateFilesAreNamedByTheirVersion(t *testing.T) {
	files, err := templateFS.ReadDir("templates/previous")
	if err != nil || len(files) != len(superseded()) {
		t.Fatalf("%d files, %d versions: %v", len(files), len(superseded()), err)
	}
	for _, e := range files {
		if path.Ext(e.Name()) != ".json" {
			t.Errorf("%s", e.Name())
		}
	}
}

// A document stored by the previous release (the first of an app, written when z0/settings-approval and z0/person-only were at version 1)
// still parses and is read by the engine; a new save or seed of the old version is refused, and the message names the current version.
func TestAStoredDocumentOfAnOlderTemplateVersionStillParsesAndANewOneIsRefused(t *testing.T) {
	old, err := os.ReadFile("testdata/seed-settings-approval-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDocument(old)
	if err != nil {
		t.Fatalf("a document stored by the previous release: %v", err)
	}
	if len(d.Templates) != 2 || d.Templates[1].Version != 1 {
		t.Fatalf("templates: %v", d.Templates)
	}
	if _, err := expandAll(d.Templates); err != nil {
		t.Errorf("the provenance of the old version expands again: %v", err)
	}
	err = staleTemplates(d.Templates)
	if err == nil || !strings.Contains(err.Error(), "at version 2 in this release, not 1") {
		t.Fatalf("a new save of version 1: %v", err)
	}
	if _, err := Expand(d.Templates); err == nil || !strings.Contains(err.Error(), "at version") {
		t.Errorf("Expand of a version that is no longer current: %v", err)
	}
	if _, ok := lookup("z0/settings-approval", 3); ok {
		t.Error("a version this release never shipped resolves")
	}
	if nine := strings.Replace(string(old), `"version": 1`, `"version": 9`, 1); nine == string(old) {
		t.Fatal("the fixture has no version 1")
	} else if _, err := ParseDocument([]byte(nine)); err == nil {
		t.Error("a version this release never shipped parses")
	}
}
