// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The words of each setting are read by an administrator on the settings page: a few sentences, and no route, no standard, no key of another setting
// and no name of the code or of the protocol, which stand in docs/identity.md.
func TestTheSettingsSpeakToAnAdministrator(t *testing.T) {
	t.Parallel()
	jargon := regexp.MustCompile(`[ (]/[a-z]|\bRFC\b|\bNIST\b|\bidentity\.|\bz0\b|\b(?:POST|GET|JWKS|JWT|TOTP|PKCE|TTL|URL|IPv[46]|JSON|OAuth|OpenID|CIMD|MCP)\b|_|\b(?:token|client|grant|nonce|iat|issuer)s?\b|[a-z][A-Z]`)
	seen := 0
	for _, file := range []string{"settings.go", "settings_account.go", "provider.go", "signing.go", "cimd.go", "invitation.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 3 {
				return true
			}
			fn, ok := call.Fun.(*ast.Ident)
			if !ok || fn.Name != "dur" && fn.Name != "num" && fn.Name != "on" {
				return true
			}
			var key, doc string
			for i, to := range []*string{&key, &doc} {
				lit, ok := call.Args[i].(*ast.BasicLit)
				if !ok {
					t.Fatalf("%s: a setting whose key or words are no literal", file)
				}
				*to, _ = strconv.Unquote(lit.Value)
			}
			seen++
			if bad := jargon.FindString(doc); bad != "" {
				t.Errorf("%s says %q: %s", key, bad, doc)
			}
			if n := len(strings.Fields(doc)); n < 8 || n > 75 || !strings.HasSuffix(doc, ".") {
				t.Errorf("%s has %d words: %s", key, n, doc)
			}
			return true
		})
	}
	if seen != 48 {
		t.Errorf("%d settings read, want 48: does this test still find them?", seen)
	}
}
