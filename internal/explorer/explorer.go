// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package explorer serves the explorer: one page that reads z0 Hypermedia and draws what a document says.
package explorer

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"net/http"
	"regexp"
)

// The explorer is one page that reads z0 Hypermedia and draws what a document says:
// its links, fields and controls, and runs a control. It holds no name of any resource.
//
//go:embed explorer.html
var pageHTML []byte

var inlineBlocks = map[string]*regexp.Regexp{
	"script": regexp.MustCompile(`(?s)<script>(.*?)</script>`),
	"style":  regexp.MustCompile(`(?s)<style>(.*?)</style>`),
}

// pageCSP lets the page run its own script and use its own style and nothing else:
// no other script, no frame, no form post, and requests only to its own origin. The
// hashes are of the blocks in the page, so changing the page keeps them right.
var pageCSP = func() string {
	hash := map[string]string{}
	for kind, re := range inlineBlocks {
		for _, m := range re.FindAllSubmatch(pageHTML, -1) {
			sum := sha256.Sum256(m[1])
			hash[kind] = "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		}
	}
	return "default-src 'none'; script-src " + hash["script"] + "; style-src " + hash["style"] +
		"; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}()

// authMarker tells the page that the service needs a bearer token (WithAuth): the page shows its token field only then. The server
// adds it, outside the script and style blocks, so the hashes of the CSP stay right.
const authMarker = "<meta name=\"z0-auth\" content=\"bearer\">\n"

var authHTML = bytes.Replace(pageHTML, []byte("<head>\n"), []byte("<head>\n"+authMarker), 1)

// Page serves the page; the root mounts it, unless the app gives z0.WithoutExplorer.
func Page(w http.ResponseWriter, _ *http.Request) { serve(w, pageHTML) }

// AuthPage serves the page of a service with WithAuth: the same page and the marker that shows its token field.
func AuthPage(w http.ResponseWriter, _ *http.Request) { serve(w, authHTML) }

func serve(w http.ResponseWriter, page []byte) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", pageCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-cache")
	_, _ = w.Write(page)
}
