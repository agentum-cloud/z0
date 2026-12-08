// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
)

// distFiles is the build of web/ (pnpm run build writes it, and dist.hash with it; TestTheBundleIsTheBuildOfTheSources fails when the sources
// have moved on without a new build).
//
//go:embed dist
var distFiles embed.FS

// assetsPrefix is where the files of the bundle are served: outside the page prefix, as exact [z0.WithPublic] paths, because the page prefix
// carries the session cookie and the files need none. It is the `base` of web/vite.config.ts.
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
	page    string            // index.html, with its placeholders
	paths   map[string]string // the URL path of each file served by its hashed name, to its name in fsys
	notices bool              // fsys has the notices file, served at noticesPath
}

// served is every URL path the bundle answers, sorted: its files and the notices.
func (b *bundle) served() []string {
	all := slices.Sorted(maps.Keys(b.paths))
	if b.notices {
		all = append(all, noticesPath)
	}
	return all
}

// defaultBundle is the one this module ships.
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

// loadBundle reads the manifest of a Vite build (manifest.json, flat: no folder) and checks that every file it names is there. The files
// served are those of the manifest, never the folder: a file the build left lying about is not public.
func loadBundle(fsys fs.FS) (*bundle, error) {
	raw, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		return nil, fmt.Errorf("ui: the bundle has no manifest.json: %w", err)
	}
	var manifest map[string]struct {
		File   string   `json:"file"`
		CSS    []string `json:"css"`
		Assets []string `json:"assets"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil || len(manifest) == 0 {
		return nil, errors.New("ui: the manifest.json of the bundle is not a Vite manifest with at least one entry")
	}
	page, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return nil, fmt.Errorf("ui: the bundle has no index.html: %w", err)
	}
	b := &bundle{fsys: fsys, page: string(page), paths: map[string]string{}}
	for key, entry := range manifest {
		for _, name := range append(append([]string{entry.File}, entry.CSS...), entry.Assets...) {
			if !fs.ValidPath(name) || path.Base(name) != name || name == "index.html" || name == "manifest.json" || name == noticesName {
				return nil, fmt.Errorf("ui: the manifest names %q (entry %q): a file of the bundle is a plain name, flat, and not index.html, manifest.json or "+noticesName, name, key)
			}
			if info, err := fs.Stat(fsys, name); err != nil || !info.Mode().IsRegular() {
				return nil, fmt.Errorf("ui: the manifest names %q (entry %q) and the bundle has no such file", name, key)
			}
			b.paths[assetsPrefix+"/"+name] = name
		}
	}
	if info, err := fs.Stat(fsys, noticesName); err == nil && info.Mode().IsRegular() {
		b.notices = true
	}
	return b, nil
}

// ServeHTTP serves one file of the bundle at its exact path. The names are content hashes, so a file never changes under its name.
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
		if kind != "" {
			w.Header().Set("Content-Type", kind)
		}
		http.ServeFileFS(w, r, b.fsys, name)
	}
}
