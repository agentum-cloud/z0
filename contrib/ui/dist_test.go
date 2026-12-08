// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// sourceHash is the hash web/scripts/source-hash.mjs writes to dist.hash: the SHA-256 of one line per file read by the build, in the order of
// the paths, `<path relative to web, with />` NUL `<SHA-256 of the file in hex>` newline. A file or folder whose name starts with a dot is
// not read.
func sourceHash(t *testing.T) string {
	t.Helper()
	files := []string{"index.html", "package.json", "pnpm-lock.yaml", "tsconfig.json", "vite.config.ts"}
	err := filepath.WalkDir(filepath.Join("web", "src"), func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case strings.HasPrefix(d.Name(), "."):
			if d.IsDir() {
				return filepath.SkipDir
			}
		case !d.IsDir():
			rel, err := filepath.Rel("web", name)
			files = append(files, filepath.ToSlash(rel))
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	all := sha256.New()
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join("web", filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fmt.Fprintf(all, "%s\x00%x\n", f, sha256.Sum256(b))
	}
	return fmt.Sprintf("%x\n", all.Sum(nil))
}

// The Go gate has no Node: this is how a stale dist/ fails it. dist/ is the build of web/ (pnpm run build writes it and dist.hash after it,
// `bin/check --web` builds again and compares both); the hash of the sources it was built from is committed, and a source, the lockfile or a
// build setting that changed without a new build fails here, on any machine.
func TestTheBundleIsTheBuildOfTheSources(t *testing.T) {
	want, err := os.ReadFile("dist.hash")
	if err != nil {
		t.Fatal(err)
	}
	if got := sourceHash(t); got != string(want) {
		t.Fatalf("dist.hash is %q, the sources of web/ hash to %q: run `pnpm run build` in contrib/ui/web and commit dist/ and dist.hash", strings.TrimSpace(string(want)), strings.TrimSpace(got))
	}
}
