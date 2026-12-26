// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// productionPackages is "name@version" for each package the production dependencies of web/pnpm-lock.yaml (lockfileVersion 9) reach: the
// `dependencies` of the root importer, then the `dependencies` and `optionalDependencies` of each snapshot they name, to the end. A
// dependency that is a package of the workspace (`link:<folder>`) is ours and is not listed; the `dependencies` of its importer are. It reads
// the layout pnpm writes (two-space indents) and fails on anything else, so a lockfile it does not understand is not a pass.
func productionPackages(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("web/pnpm-lock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	unquote := func(s string) string { return strings.Trim(strings.TrimSpace(s), `'"`) }
	// "key:" or "key: value" at an indent, split into key and value
	entry := regexp.MustCompile(`^( *)('[^']+'|"[^"]+"|[^\s:'"][^:]*?):(?: (.*))?$`)

	var (
		importers = map[string][]string{} // folder of an importer ("." is the root) to "name@version" of its dependencies
		snapshots = map[string][]string{} // snapshot key to the snapshots its dependencies name
		section   string                  // the top-level key
		importer  string                  // the importer being read
		current   string                  // the snapshot being read
		block     string                  // "dependencies" and the like, at the indent under an importer or a snapshot
		pending   string                  // the dependency of the importer whose version is on the next lines
	)
	for _, line := range strings.Split(string(raw), "\n") {
		m := entry.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		indent, key, value := len(m[1]), unquote(m[2]), strings.TrimSpace(m[3])
		switch {
		case indent == 0:
			section, importer, current, block = key, "", "", ""
		case section == "importers" && indent == 2:
			importer, block = key, ""
		case section == "importers" && indent == 4:
			block = key
		case section == "importers" && block == "dependencies" && indent == 6:
			pending = key
		case section == "importers" && block == "dependencies" && indent == 8 && key == "version" && pending != "":
			importers[importer], pending = append(importers[importer], pending+"@"+unquote(value)), ""
		case section == "snapshots" && indent == 2:
			current, block = key, ""
			snapshots[current] = nil
		case section == "snapshots" && indent == 4:
			block = key
		case section == "snapshots" && indent == 6 && (block == "dependencies" || block == "optionalDependencies"):
			snapshots[current] = append(snapshots[current], key+"@"+unquote(value))
		}
	}
	if len(importers["."]) == 0 || len(snapshots) == 0 {
		t.Fatalf("read %d production dependencies and %d snapshots from pnpm-lock.yaml: the layout is not the one this test reads", len(importers["."]), len(snapshots))
	}
	seen := map[string]bool{}
	var walk func(key string)
	walk = func(key string) {
		if _, folder, ok := strings.Cut(key, "@link:"); ok {
			deps, ok := importers[folder]
			if !ok {
				t.Fatalf("pnpm-lock.yaml has no importer with dependencies for %q", key)
			}
			for _, d := range deps {
				walk(d)
			}
			return
		}
		if seen[key] {
			return
		}
		seen[key] = true
		deps, ok := snapshots[key]
		if !ok {
			t.Fatalf("pnpm-lock.yaml has no snapshot %q", key)
		}
		for _, d := range deps {
			walk(d)
		}
	}
	for _, r := range importers["."] {
		walk(r)
	}
	var names []string
	for key := range seen {
		base, _, _ := strings.Cut(key, "(") // the peers a snapshot was resolved with are not part of the version
		names = append(names, base)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// The bundle ships the code of its production packages, and the licences of the code must go with it: the file lists each package of the
// lockfile's production closure, with the text of its licence, and nothing else.
func TestTheNoticesListEveryProductionPackageOfTheLockfile(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("dist/" + noticesName)
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	blocks := strings.Split(string(raw), "\n"+strings.Repeat("=", 80)+"\n")[1:]
	for _, block := range blocks {
		head, text, ok := strings.Cut(block, "\n"+strings.Repeat("-", 80)+"\n")
		m := regexp.MustCompile(`^Package: (\S+)\nLicense: (\S+)\n`).FindStringSubmatch(head + "\n")
		if m == nil || !ok || len(strings.TrimSpace(text)) < 100 {
			t.Errorf("a block of the notices has no package, licence or text:\n%.300s", block)
			continue
		}
		if !strings.Contains(strings.ToLower(text), "permission") && !strings.Contains(strings.ToLower(text), "licen") {
			t.Errorf("the text of %s is not a licence:\n%.300s", m[1], text)
		}
		listed = append(listed, m[1])
	}
	slices.Sort(listed)
	want := append(productionPackages(t), "shadcn/ui@new-york-v4", "inter@5.3.0") // the two that are copies in web/src, not packages of the lockfile
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Fatalf("the notices list %d packages, the production closure of pnpm-lock.yaml has %d: run `pnpm run build` in contrib/ui/web\nlisted but not in the lockfile: %v\nin the lockfile but not listed: %v",
			len(listed), len(want), minus(listed, want), minus(want, listed))
	}
	for _, name := range []string{"react@", "react-dom@", "@radix-ui/react-popover@", "lucide-react@", "tailwind-merge@"} {
		if !slices.ContainsFunc(listed, func(p string) bool { return strings.HasPrefix(p, name) }) {
			t.Errorf("the notices do not list %s*: a package the bundle certainly ships", name)
		}
	}
}

// The drawings of the icons lie in this module, and reach a page with whatever bundle it has: their licence lies beside them, and is in the notices that are served.
func TestTheLicenceOfTheIconsIsInTheNotices(t *testing.T) {
	t.Parallel()
	licence, err := os.ReadFile("lucide/LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	notices, err := os.ReadFile("dist/" + noticesName)
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.TrimSpace(string(licence)); !strings.HasPrefix(text, "ISC License") || !strings.Contains(string(notices), text) {
		t.Error("the notices do not hold the licence of the icons: run `node scripts/icons.mjs` and `pnpm run build` in contrib/ui/web")
	}
}

func minus(a, b []string) []string {
	var out []string
	for _, s := range a {
		if !slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}
