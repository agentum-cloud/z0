// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// notACall is every URL a non-test Go file may hold, by host (the host or a name under it) or by the whole URL, each with its reason:
// none is a place z0 reaches by itself. The hosts z0 does call (OIDC discovery, client metadata, back-channel logout, mail, S3, flow
// call targets) come from the app's code, settings or rows, never from a literal (docs/evaluating.md, "Telemetry").
var notACall = map[string]string{
	"localhost":   "loopback: an example's audience and callbacks, and the address printed at start",
	"127.0.0.1":   "loopback: an example agent's callback",
	"%s":          "a format verb: the listener's own address, printed at start",
	"z0.local":    "the host name of the in-process MCP client, never dialled",
	"example.com": "reserved for documentation (RFC 2606): the examples of an error message",
	"test":        "reserved (RFC 6761): the audience and issuer of a test harness",
	"invalid":     "reserved (RFC 6761): an issuer that cannot resolve, for an example's trial login",
	"http://schemas.openid.net/pape/policies/2007/06/multi-factor": "an OpenID identifier (the acr value of MFA), compared, never fetched",
	"http://schemas.openid.net/event/backchannel-logout":           "an OpenID identifier (the event of a logout token), compared, never fetched",
}

var urlIn = regexp.MustCompile(`https?://([^/:"'\s?#\\]+)[^"'\s\\]*`)

// TestNoTelemetry: no string literal of a non-test Go file of any module (the root, contrib, examples, internal/z0vet) is a URL outside
// notACall, so z0 has no address of its own to call; and every entry of notACall is still used, so the list does not rot. A URL built
// at run time from parts is not a literal, and the scan cannot see it.
func TestNoTelemetry(t *testing.T) {
	t.Parallel()
	used := map[string]bool{}
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && slices.Contains([]string{".git", "testdata", "node_modules"}, d.Name()) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
				for _, m := range urlIn.FindAllStringSubmatch(str(l), -1) {
					if k := allowedURL(m[0], m[1]); k != "" {
						used[k] = true
					} else {
						t.Errorf("%s: the URL %s is not in notACall: a literal address is a call home unless its reason is listed", filepath.ToSlash(path), m[0])
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range slices.Sorted(maps.Keys(notACall)) {
		if !used[k] {
			t.Errorf("notACall lists %q, which no Go file holds any more: remove it", k)
		}
	}
}

// allowedURL is the key of notACall that allows url (whose host is host), or "".
func allowedURL(url, host string) string {
	if _, ok := notACall[url]; ok {
		return url
	}
	for k := range notACall {
		if host == k || strings.HasSuffix(host, "."+k) {
			return k
		}
	}
	return ""
}
