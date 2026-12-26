// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// distFiles is the build of web/ (pnpm run build writes it, and dist.hash with it; TestTheBundleIsTheBuildOfTheSources fails when the sources
// have moved on without a new build).
//
//go:embed dist
var distFiles embed.FS

// assetsPrefix is where the files of the bundle are served: outside the page prefix, as one public tail route (/app-assets/{file...}), because
// the page prefix carries the session cookie and the files need none; the bundle answers a path it does not list with 404. It is the `base` of web/vite.config.ts.
const assetsPrefix = "/app-assets"

// noticesName is the file of the licences of the code the bundle ships (web/scripts/notices.mjs writes it into the build). It is served at a
// stable path, not under a hashed name, so that a person can find it, and so it is not cached as immutable.
const (
	noticesName = "THIRD-PARTY-NOTICES.txt"
	noticesPath = assetsPrefix + "/" + noticesName
)

// bundle is a built web app: the page (index.html) and the files it names, which the manifest of the build lists.
type bundle struct {
	fsys    fs.FS
	page    string                          // index.html, with its placeholders; "" when the build has none
	entry   string                          // the URL path of the script that starts the app
	paths   map[string]string               // the URL path of each file served by its hashed name, to its name in fsys
	notices bool                            // fsys has the notices file, served at noticesPath
	texts   func() (map[string]text, error) // the scripts and the stylesheets by their names in fsys, read and packed at the first call (New) and kept
}

// embedded is the bundle this module ships. It is read and packed once for a program, however many interfaces are made of it, and is never changed.
var embedded = sync.OnceValues(defaultBundle)

// defaultBundle reads the one this module ships.
func defaultBundle() (*bundle, error) {
	dist, err := fs.Sub(distFiles, "dist")
	if err != nil {
		return nil, err
	}
	b, err := loadBundle(dist)
	if err == nil && !b.notices {
		err = errors.New("ui: the bundle has no " + noticesName + ": the licences of the code it ships must go with it")
	}
	return b, err
}

// sourceMap is the comment with which a script or a stylesheet names its source map, or holds it: on a line of its own, or as the last thing of the file. It is
// a net for the usual mistake, a build with its source maps on, and not for whoever hides one.
var sourceMap = regexp.MustCompile(`(?:^|\n)\s*/[/*][#@]\s*sourceMappingURL=|/[/*][#@]\s*sourceMappingURL=\S+\s*(?:\*/)?\s*$`)

// markup are the endings of what a browser draws as a page of its own, "" among them: a file with none is read for what it looks like.
var markup = []string{"", ".htm", ".html", ".shtml", ".xht", ".xhtml", ".xml"}

// appBundle is the build of the application ([Bundle]) in page, the index.html of the embedded one. The page is this module's whatever is built: a build
// gives the files it loads and no markup, so no script of another origin and none without the nonce can come with one, and no mark can be missing.
func appBundle(fsys fs.FS, page string) (*bundle, error) {
	if fsys == nil {
		return nil, errors.New("the file system is nil")
	}
	b, err := loadBundle(fsys)
	if err != nil {
		return nil, err
	}
	if b.page != "" {
		return nil, errors.New("the bundle has an index.html, and the page is z0's own: build it with the preset of @agentum-cloud/z0-ui/vite, which writes none")
	}
	if !b.notices {
		return nil, errors.New("the bundle has no " + noticesName + ", which the preset of @agentum-cloud/z0-ui/vite writes: the licences of the code it ships must go with it")
	}
	if found, _ := fs.Glob(fsys, "*.map"); len(found) > 0 {
		return nil, fmt.Errorf("the bundle has the source map %q, which holds your sources and the paths of the machine that built it: build with none", found[0])
	}
	var styles []string
	for _, p := range slices.Sorted(maps.Keys(b.paths)) {
		name := b.paths[p]
		ext := strings.ToLower(path.Ext(name))
		if slices.Contains(markup, ext) {
			return nil, fmt.Errorf("the bundle has the file %q, which a browser would open as a page, without the policy of z0's own: a build gives scripts, styles, fonts and images", name)
		}
		if !slices.Contains([]string{".js", ".mjs", ".css"}, ext) {
			continue
		}
		text, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		if sourceMap.Match(text) {
			return nil, fmt.Errorf("%q of the bundle names or holds a source map, with the paths of the machine that built it: build with none", name)
		}
		if strings.HasSuffix(name, ".css") {
			styles = append(styles, p)
		}
	}
	b.page, err = withFiles(page, b.entry, styles)
	return b, err
}

// withFiles is page with the entry and the stylesheets of another build in the place of its own, which are the lines that name a file of the bundle.
func withFiles(page, entry string, styles []string) (string, error) {
	href := func(p string) string { return html.EscapeString((&url.URL{Path: p}).EscapedPath()) }
	var out strings.Builder
	placed := false
	for line := range strings.Lines(page) {
		if !strings.Contains(line, `"`+assetsPrefix+"/") {
			out.WriteString(line)
			continue
		}
		if placed {
			continue
		}
		placed = true
		fmt.Fprintf(&out, "    <script type=\"module\" crossorigin src=\"%s\" nonce=\"%s\"></script>\n", href(entry), nonceMark)
		for _, p := range styles {
			fmt.Fprintf(&out, "    <link rel=\"stylesheet\" crossorigin href=\"%s\" nonce=\"%s\">\n", href(p), nonceMark)
		}
	}
	if !placed {
		return "", errors.New("ui: the index.html of the embedded bundle names no file")
	}
	return out.String(), nil
}

// loadBundle reads the manifest of a Vite build (manifest.json, flat: no folder) and checks that it has one entry and that every file it names is there, a
// file and no link that may lead out of the folder. The files served are those of the manifest, never the folder: a file the build left lying about is not
// public.
func loadBundle(fsys fs.FS) (*bundle, error) {
	raw, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		return nil, fmt.Errorf("ui: the bundle has no manifest.json at its top (of an embed.FS, give the folder of the build: fs.Sub): %w", err)
	}
	var manifest map[string]struct {
		File    string   `json:"file"`
		IsEntry bool     `json:"isEntry"`
		CSS     []string `json:"css"`
		Assets  []string `json:"assets"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil || len(manifest) == 0 {
		return nil, errors.New("ui: the manifest.json of the bundle is not a Vite manifest with at least one entry")
	}
	page, err := fs.ReadFile(fsys, "index.html")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("ui: the index.html of the bundle cannot be read: %w", err)
	}
	b := &bundle{fsys: fsys, page: string(page), paths: map[string]string{}}
	for key, entry := range manifest {
		for _, name := range append(append([]string{entry.File}, entry.CSS...), entry.Assets...) {
			if !fs.ValidPath(name) || path.Base(name) != name || name == "index.html" || name == "manifest.json" || name == noticesName {
				return nil, fmt.Errorf("ui: the manifest names %q (entry %q): a file of the bundle is a plain name, flat, and not index.html, manifest.json or "+noticesName, name, key)
			}
			if info, err := fs.Lstat(fsys, name); err != nil || !info.Mode().IsRegular() {
				return nil, fmt.Errorf("ui: the manifest names %q (entry %q) and the bundle has no such file", name, key)
			}
			b.paths[assetsPrefix+"/"+name] = name
		}
		if entry.IsEntry {
			if b.entry != "" || !strings.HasSuffix(entry.File, ".js") {
				return nil, fmt.Errorf("ui: the manifest has the entry %q beside another, or it is no script: a bundle has one script that starts it", key)
			}
			b.entry = assetsPrefix + "/" + entry.File
		}
	}
	if b.entry == "" {
		return nil, errors.New("ui: the manifest of the bundle has no entry (isEntry): nothing would start the page")
	}
	if info, err := fs.Lstat(fsys, noticesName); err == nil && info.Mode().IsRegular() {
		b.notices = true
	}
	b.texts = sync.OnceValues(func() (map[string]text, error) { return textsOf(fsys, b.paths) })
	return b, nil
}

// latinFont is what the path of the font of the interface begins with in every build, before the hash of its content: the letters of most languages, the one
// file of a font that every page needs (web/src/index.css).
const latinFont = assetsPrefix + "/inter-latin-wght-normal-"

// font is the path of that file, or empty: a build of the application may have none.
func (b *bundle) font() string {
	for _, p := range slices.Sorted(maps.Keys(b.paths)) {
		if strings.HasPrefix(p, latinFont) && strings.HasSuffix(p, ".woff2") {
			return p
		}
	}
	return ""
}

// ServeHTTP serves one file of the bundle at its exact path, a script and a stylesheet in gzip to who reads it. The names are content hashes, so a file never
// changes under its name, and no answer needs an ETag.
func (b *bundle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, ok := b.paths[r.URL.Path]
	cache, kind := "public, max-age=31536000, immutable", ""
	if b.notices && r.URL.Path == noticesPath { // a stable name: its content moves with the lockfile, so it is not immutable
		name, ok, cache, kind = noticesName, true, "public, max-age=3600", "text/plain; charset=utf-8"
	}
	switch {
	case !ok:
		http.NotFound(w, r)
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	default:
		w.Header().Set("Cache-Control", cache)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasSuffix(name, ".woff2") { // the standard library does not know the type by its name
			kind = "font/woff2"
		}
		if kind == "" && mime.TypeByExtension(path.Ext(name)) == "" {
			kind = "application/octet-stream" // else the type is guessed from what is in it, and may be a page
		}
		if kind != "" {
			w.Header().Set("Content-Type", kind)
		}
		texts, err := b.texts()
		if err != nil { // (New has read them, and refused what cannot be read)
			http.Error(w, "the file cannot be read", http.StatusInternalServerError)
			return
		}
		if t, ok := texts[name]; ok {
			t.serve(w, r, name)
			return
		}
		http.ServeFileFS(w, r, b.fsys, name)
	}
}
