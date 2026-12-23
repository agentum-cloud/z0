// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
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
// the paths, `<path relative to root, with />` NUL `<SHA-256 of the file in hex>` newline. The files are index.html, package.json,
// pnpm-lock.yaml, pnpm-workspace.yaml, tsconfig.json, vite.config.ts, any .env* file of root, package.json and tsconfig.json of packages/sdk
// and every file under src and packages/sdk/src. A file with no NUL byte is read with its line ends as LF; a file or folder under those two
// whose name starts with a dot is not read; a symbolic link is an error (the build and this walk would not read it alike).
func sourceHash(root string) (string, error) {
	files := []string{"index.html", "package.json", "packages/sdk/package.json", "packages/sdk/tsconfig.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "tsconfig.json", "vite.config.ts"}
	top, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, e := range top {
		if strings.HasPrefix(e.Name(), ".env") && !e.IsDir() {
			files = append(files, e.Name())
		}
	}
	source := func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case strings.HasPrefix(d.Name(), "."):
			if d.IsDir() {
				return filepath.SkipDir
			}
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s is a symbolic link", name)
		case !d.IsDir():
			rel, err := filepath.Rel(root, name)
			files = append(files, filepath.ToSlash(rel))
			return err
		}
		return nil
	}
	for _, dir := range []string{"src", "packages/sdk/src"} {
		if err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(dir)), source); err != nil {
			return "", err
		}
	}
	sort.Strings(files)
	all := sha256.New()
	for _, f := range files {
		name := filepath.Join(root, filepath.FromSlash(f))
		if info, err := os.Lstat(name); err != nil {
			return "", err
		} else if info.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("%s is a symbolic link", f)
		}
		b, err := os.ReadFile(name)
		if err != nil {
			return "", err
		}
		if !bytes.Contains(b, []byte{0}) {
			b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		}
		_, _ = fmt.Fprintf(all, "%s\x00%x\n", f, sha256.Sum256(b))
	}
	return fmt.Sprintf("%x\n", all.Sum(nil)), nil
}

// The Go gate has no Node: this is how a stale dist/ fails it. dist/ is the build of web/ (pnpm run build writes it and dist.hash after it,
// `bin/check --web` builds again and compares both); the hash of the sources it was built from is committed, and a source, the lockfile or a
// build setting that changed without a new build fails here, on any machine.
func TestTheBundleIsTheBuildOfTheSources(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("dist.hash")
	if err != nil {
		t.Fatal(err)
	}
	got, err := sourceHash("web")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("dist.hash is %q, the sources of web/ hash to %q: run `pnpm run build` in contrib/ui/web and commit dist/ and dist.hash", strings.TrimSpace(string(want)), strings.TrimSpace(got))
	}
}

// distSums is what web/scripts/source-hash.mjs writes to dist.sums: the SHA-256 of each file of the bundle, `<hex>  <path>` newline, in the
// order of the paths, with no name that starts with . or _ (go:embed leaves those out).
func distSums(fsys fs.FS) (string, error) {
	var lines []string
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case name != "." && (strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_")):
			if d.IsDir() {
				return fs.SkipDir
			}
		case !d.IsDir():
			b, err := fs.ReadFile(fsys, name)
			lines = append(lines, fmt.Sprintf("%x  %s\n", sha256.Sum256(b), name))
			return err
		}
		return nil
	})
	sort.Slice(lines, func(i, j int) bool { return lines[i][66:] < lines[j][66:] })
	return strings.Join(lines, ""), err
}

// dist.hash binds the sources and not the files of dist: this binds the files. The bundle this module embeds is what the build wrote, byte
// for byte; a dist edited by hand, or built from packages other than the lockfile's, fails here with no Node.
func TestTheEmbeddedBundleIsTheFilesTheBuildWrote(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("dist.sums")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := fs.Sub(distFiles, "dist")
	if err != nil {
		t.Fatal(err)
	}
	got, err := distSums(sub)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("dist.sums is\n%sthe embedded bundle hashes to\n%s: run `pnpm run build` in contrib/ui/web and commit dist/ and dist.sums", want, got)
	}
	if strings.Count(got, "\n") < 3 || !strings.Contains(got, "  index.html\n") || !strings.Contains(got, "  manifest.json\n") {
		t.Errorf("the bundle holds too little: %s", got)
	}
}

// webTree writes the files a build reads, with the content of extra over them, into a folder of its own, and returns it.
func webTree(t *testing.T, extra map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"index.html": "<html>\n</html>\n", "package.json": "{}\n", "pnpm-lock.yaml": "a: 1\n", "pnpm-workspace.yaml": "b: 2\n",
		"tsconfig.json": "{}\n", "vite.config.ts": "export default {}\n", "src/a.ts": "export const a = 1\n",
		"packages/sdk/package.json": "{}\n", "packages/sdk/tsconfig.json": "{}\n", "packages/sdk/src/index.ts": "export const s = 1\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func hashOf(t *testing.T, root string) string {
	t.Helper()
	h, err := sourceHash(root)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// A checkout on a machine that writes CRLF (core.autocrlf) must hash like one that writes LF; a binary file is read as it is.
func TestTheHashOfTheSourcesIsTheSameForLFAndCRLFCheckouts(t *testing.T) {
	t.Parallel()
	lf := webTree(t, map[string]string{"src/b.ts": "x\ny\n", "src/f.bin": "a\x00b\ny\n"})
	crlf := webTree(t, map[string]string{
		"index.html": "<html>\r\n</html>\r\n", "package.json": "{}\r\n", "pnpm-lock.yaml": "a: 1\r\n", "pnpm-workspace.yaml": "b: 2\r\n",
		"tsconfig.json": "{}\r\n", "vite.config.ts": "export default {}\r\n", "src/a.ts": "export const a = 1\r\n", "src/b.ts": "x\r\ny\r\n", "src/f.bin": "a\x00b\ny\n",
		"packages/sdk/package.json": "{}\r\n", "packages/sdk/tsconfig.json": "{}\r\n", "packages/sdk/src/index.ts": "export const s = 1\r\n",
	})
	if a, b := hashOf(t, lf), hashOf(t, crlf); a != b {
		t.Errorf("the hash of the LF sources is %s, of the CRLF sources %s", strings.TrimSpace(a), strings.TrimSpace(b))
	}
	binary := webTree(t, map[string]string{"src/b.ts": "x\ny\n", "src/f.bin": "a\x00b\r\ny\n"})
	if a, b := hashOf(t, lf), hashOf(t, binary); a == b {
		t.Error("a change of a line end in a binary file does not change the hash")
	}
}

// What the build reads is in the hash, and what it does not read is not.
func TestTheHashOfTheSourcesHoldsWhatTheBuildReads(t *testing.T) {
	t.Parallel()
	base := hashOf(t, webTree(t, nil))
	for name, extra := range map[string]map[string]string{
		"an .env.production file": {".env.production": "X=1\n"},
		"an .env file":            {".env": "X=1\n"},
		"the workspace file":      {"pnpm-workspace.yaml": "b: 3\n"},
		"the lockfile":            {"pnpm-lock.yaml": "a: 2\n"},
		"a source":                {"src/a.ts": "export const a = 2\n"},
		"a new source":            {"src/sub/c.ts": "export const c = 1\n"},
		"a source of the SDK":     {"packages/sdk/src/index.ts": "export const s = 2\n"},
		"a new source of the SDK": {"packages/sdk/src/sub/c.ts": "export const c = 1\n"},
		"the manifest of the SDK": {"packages/sdk/package.json": "{ }\n"},
		"the tsconfig of the SDK": {"packages/sdk/tsconfig.json": "{ }\n"},
	} {
		if hashOf(t, webTree(t, extra)) == base {
			t.Errorf("%s is not in the hash", name)
		}
	}
	for name, extra := range map[string]map[string]string{
		"a dotfile under src":             {"src/.hidden.ts": "x\n"},
		"a dot folder under src":          {"src/.cache/x.ts": "x\n"},
		"the readme":                      {"README.md": "x\n"},
		"a script of the package":         {"scripts/x.mjs": "x\n"},
		"a folder that starts .env":       {".envs/x": "x\n"},
		"the readme of the SDK":           {"packages/sdk/README.md": "x\n"},
		"the built package of the SDK":    {"packages/sdk/lib/index.js": "x\n"},
		"an installed package of the SDK": {"packages/sdk/node_modules/x/index.js": "x\n"},
	} {
		if hashOf(t, webTree(t, extra)) != base {
			t.Errorf("%s is in the hash", name)
		}
	}
}

// The Node walk skips a symbolic link and a Go walk would read through it: both refuse one (scripts/repro.sh tries the Node side).
func TestASymbolicLinkInTheSourcesIsRefused(t *testing.T) {
	t.Parallel()
	for name, link := range map[string]string{"src/link.ts": "src/a.ts", "packages/sdk/src/link.ts": "src/a.ts", "package.json": "tsconfig.json", ".env": "tsconfig.json"} {
		root := webTree(t, nil)
		path := filepath.Join(root, filepath.FromSlash(name))
		_ = os.Remove(path)
		if err := os.Symlink(filepath.Join(root, filepath.FromSlash(link)), path); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
		if _, err := sourceHash(root); err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Errorf("a link at %s: sourceHash = %v; want a symbolic link error", name, err)
		}
	}
}
