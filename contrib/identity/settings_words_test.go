// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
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

// declared is each setting with its default, and its lowest and highest value: what an app has that stores nothing, and how far an administrator may go. A
// change of a line is a change for every app that runs.
const declared = `identity.signup.open false
identity.token.access_ttl 1h0m0s 1m0s 24h0m0s
identity.token.idle_ttl 720h0m0s 1h0m0s 8760h0m0s
identity.token.absolute_ttl 2160h0m0s 1h0m0s 26280h0m0s
identity.token.reuse_grace 10s 0s 1m0s
identity.token.public_access_ttl 5m0s 1m0s 24h0m0s
identity.token.public_idle_ttl 168h0m0s 1h0m0s 8760h0m0s
identity.token.public_absolute_ttl 720h0m0s 1h0m0s 26280h0m0s
identity.signing_key.jwks_max_age 10m0s 0s 24h0m0s
identity.signing_key.retired_window 24h0m0s 1m0s 720h0m0s
identity.signing_key.rotate_every 0s 0s 87600h0m0s
identity.throttle.attempts 5 1 1000
identity.throttle.window 15m0s 1m0s 24h0m0s
identity.revoke.rate 100 1 100000
identity.token.ip_rate 1000 10 100000
identity.mfa.max_failures 10 1 100
identity.proof.max_age 5m0s 1m0s 1h0m0s
identity.login.allow_unverified false
identity.otp.ttl 10m0s 1m0s 1h0m0s
identity.otp.attempts 3 1 10
identity.otp.digits 8 6 10
identity.otp.send_rate 5 1 100
identity.password.min_length 8 8 64
identity.mfa.login_ttl 5m0s 1m0s 30m0s
identity.mfa.login_max_failures 5 1 10
identity.mfa.confirm_ttl 10m0s 1m0s 1h0m0s
identity.api_key.max_ttl 2160h0m0s 0s 87600h0m0s
identity.invitation.ttl 168h0m0s 1h0m0s 2160h0m0s
identity.provider.code_ttl 1m0s 10s 10m0s
identity.provider.request_ttl 10m0s 1m0s 1h0m0s
identity.browser.idle_ttl 2h0m0s 1m0s 720h0m0s
identity.browser.absolute_ttl 8h0m0s 1m0s 2160h0m0s
identity.provider.id_token_ttl 10m0s 1m0s 1h0m0s
identity.client.secret_overlap 1h0m0s 0s 720h0m0s
identity.provider.authorize_rate 120 1 100000
identity.registration.enabled false
identity.client_metadata.enabled false
identity.registration.rate 10 1 10000
identity.registration.max_clients 10000 1 10000000
identity.client_metadata.fetch_rate 30 1 10000
identity.client_metadata.max_documents 10000 1 10000000
identity.client_metadata.max_per_ip 100 1 10000000
identity.client_metadata.reserved_slots 2 1 7
identity.registration.max_per_ip 100 1 10000000
identity.registration.unused_ttl 168h0m0s 1h0m0s 8760h0m0s
identity.client_metadata.min_ttl 5m0s 10s 1h0m0s
identity.client_metadata.max_ttl 24h0m0s 1m0s 168h0m0s
identity.client_metadata.stale_ttl 1h0m0s 1m0s 24h0m0s
`

func TestTheSettingsAreDeclaredSo(t *testing.T) {
	t.Parallel()
	o, err := newOptions(nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := newKeySettings(o)
	var got strings.Builder
	for _, group := range [][]z0.AnySetting{newAccountSettings(Config{}, o).all()[:1], newLifetimes(o).all(), {keys.maxAge, keys.retired, keys.rotate}, newThrottleSettings().all(),
		newAccountSettings(Config{Issuer: "https://id.example.com"}, o).all(), newProviderSettings().all(), newRegistrationSettings().all()} {
		for _, s := range group {
			switch s := s.(type) {
			case *z0.Setting[bool]:
				fmt.Fprintln(&got, s.Key, s.Default)
			case *z0.Setting[int]:
				fmt.Fprintln(&got, s.Key, s.Default, s.Min, s.Max)
			case *z0.Setting[time.Duration]:
				fmt.Fprintln(&got, s.Key, s.Default, s.Min, s.Max)
			}
		}
	}
	want := strings.Split(declared, "\n")
	for i, line := range strings.Split(got.String(), "\n") {
		if i >= len(want) || line != want[i] {
			t.Errorf("declared %q, want %q", line, want[min(i, len(want)-1)])
		}
	}
	if n := strings.Count(got.String(), "\n"); n != len(want)-1 {
		t.Errorf("%d settings, want %d", n, len(want)-1)
	}
}
