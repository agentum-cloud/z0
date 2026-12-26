// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// gzipped is text in gzip, as small as it gets.
func gzipped(text []byte) ([]byte, error) {
	var b bytes.Buffer
	z, err := gzip.NewWriterLevel(&b, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := z.Write(text); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// packs says that the file name is sent in gzip to who reads it: a script or a stylesheet. A font and an image are packed already.
func packs(name string) bool {
	return slices.Contains([]string{".js", ".mjs", ".css"}, strings.ToLower(path.Ext(name)))
}

// text is a file in both its forms; packed is nil where gzip would make it no smaller.
type text struct{ plain, packed []byte }

func newText(plain []byte) (text, error) {
	packed, err := gzipped(plain)
	if err != nil {
		return text{}, err
	}
	if len(packed) >= len(plain) {
		packed = nil
	}
	return text{plain, packed}, nil
}

// textsOf is the scripts and the stylesheets among the files of fsys that paths names, by their names.
func textsOf(fsys fs.FS, paths map[string]string) (map[string]text, error) {
	texts := map[string]text{}
	for _, name := range paths {
		if !packs(name) {
			continue
		}
		plain, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		if texts[name], err = newText(plain); err != nil {
			return nil, err
		}
	}
	return texts, nil
}

// takesGzip says that the client of r reads gzip (RFC 9110, 12.5.3): it names gzip, or `*` and not gzip, with no weight of 0.
func takesGzip(r *http.Request) bool {
	all := false
	for _, line := range r.Header.Values("Accept-Encoding") {
		for one := range strings.SplitSeq(line, ",") {
			name, weight, _ := strings.Cut(one, ";")
			takes := true
			if q, value, ok := strings.Cut(weight, "="); ok && strings.EqualFold(strings.TrimSpace(q), "q") {
				w, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				takes = err == nil && w > 0
			}
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "gzip", "x-gzip":
				return takes
			case "*":
				all = takes
			}
		}
	}
	return all
}

// serve answers r with t, in gzip when the client reads it. It says Vary either way: a cache in between never gives the one to a client that asked for the
// other. name gives the Content-Type where the caller has set none.
func (t text) serve(w http.ResponseWriter, r *http.Request, name string) {
	w.Header().Add("Vary", "Accept-Encoding")
	body := t.plain
	if t.packed != nil && takesGzip(r) {
		body = t.packed
		w.Header().Set("Content-Encoding", "gzip")
		if r.Header.Get("If-Match") == "" && r.Header.Get("If-Unmodified-Since") == "" { // (else the answer may be a 412, which has no body)
			w.Header().Set("Content-Length", strconv.Itoa(len(body))) // the standard library leaves it out beside a Content-Encoding
		}
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}
