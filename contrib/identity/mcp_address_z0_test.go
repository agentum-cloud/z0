// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/netip"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// forwarded is bearer behind a trusted proxy: every request carries the token and the caller's address in X-Forwarded-For.
type forwarded struct{ tok, addr string }

func (f forwarded) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+f.tok)
	r.Header.Set("X-Forwarded-For", f.addr)
	return http.DefaultTransport.RoundTrip(r)
}

// W6-OV M-3: an override run through /mcp carries the caller's address, as its REST route sees it: two callers behind the trusted proxy who
// each try change_password with a wrong current password are counted on their own address key, never on one shared key ("unknown").
func TestMCPCallersAreThrottledOnTheirOwnAddress(t *testing.T) {
	t.Parallel()
	r := buildRig(t, rigSpec{edit: func(c *identity.Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	}})
	ctx := context.Background()
	addrKey := func(addr string) string { // the throttle's key of the address, for the kind of a sensitive change of the password
		h := sha256.Sum256([]byte("password\x00addr\x00" + addr))
		return hex.EncodeToString(h[:])
	}
	for i, addr := range []string{"198.51.100.7", "198.51.100.8"} {
		id, tk := r.user(t, "mcp-addr-"+string(rune('a'+i))+"@example.com")
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx,
			&mcp.StreamableClientTransport{Endpoint: r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: forwarded{s(tk, "access_token"), addr}}}, nil)
		if err != nil {
			t.Fatalf("MCP: %v", err)
		}
		open, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": "/users/" + id}})
		if err != nil || open.IsError || len(open.Content) == 0 {
			t.Fatalf("open the user: %v %v", open, err)
		}
		var doc struct{ ETag string }
		_ = json.Unmarshal([]byte(open.Content[0].(*mcp.TextContent).Text), &doc)
		_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "run", Arguments: map[string]any{"href": "/users/" + id, "control": "change_password", "version": doc.ETag,
			"input": map[string]any{"current": "not the password at all", "new": "another horse battery staple"}}})
		_ = cs.Close()
	}
	for _, addr := range []string{"198.51.100.7", "198.51.100.8"} {
		if n := r.count(t, `SELECT count(*) FROM identity.attempt WHERE key = '`+addrKey(addr)+`'`); n != 1 {
			t.Errorf("the address %s has %d attempts of change_password, want 1", addr, n)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM identity.attempt WHERE key = '`+addrKey("unknown")+`'`); n != 0 {
		t.Errorf("%d attempts of change_password share the key of no address", n)
	}
}
