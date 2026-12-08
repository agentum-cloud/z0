// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"crypto/rand"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// mintSeed is a seed whose api_key table has rows (before an allow-all row) and whose note table allows everything.
func mintSeed(inputs, rows string) []z0.Option {
	allow := `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
	table := func(name, inputs, rows string) string {
		return `{"name":"` + name + `","resource":"` + name + `","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],` +
			`"default":{"effect":"deny"},"inputs":[` + inputs + `],"rows":[` + rows + `]}}`
	}
	if rows != "" {
		rows += ","
	}
	return []z0.Option{z0.WithSeed([]byte(`[` + table("api_key", inputs, rows+allow) + `,` + table("note", "", allow) + `,` + table("user", "", personPatchesUser+","+personCreatesUser) + `]`))}
}

// The mint is a create of api_key judged by its table: a deny row refuses it with that row; the digest is in api_keys.digest and never
// in the answer (the key is).
func TestMintIsJudgedByTheTable(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, mintSeed("", `{"key":"no-service","when":{"field":"kind","eq":"service"},"then":{"effect":"deny"}}`))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	out := r.mint(t, acc, keyBody("agent"), 201)
	if _, ok := out["digest"]; ok {
		t.Errorf("the answer holds the digest: %v", out)
	}
	if c, _, _ := r.do(t, "GET", "/notes", s(out, "key"), ""); c != 200 {
		t.Errorf("the key reads: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE digest ~ '^[0-9a-f]{64}$' AND status = 'active' AND kind = 'agent'`); n != 1 {
		t.Errorf("active keys of the kind agent with a digest: %d", n)
	}
	if c, got, _ := r.do(t, "POST", "/auth/keys", acc, keyBody("service")); c != 403 || got["row"] != "no-service" {
		t.Errorf("a key the row denies: %d %v", c, got)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d keys", n)
	}
}

// Under an allow-all table the limits Go keeps (plan §2.2) still refuse, and a scope refusal carries the RFC 9728 challenge.
func TestMintLimitsUnderAnAllowAllTable(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, mintSeed("", ""))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	key := s(r.mint(t, acc, keyBody("agent", "notes:read", "identity:keys"), 201), "key")
	r.mint(t, acc, keyBody("person"), 400) // never a person
	r.mint(t, key, keyBody("agent"), 403)  // a key never makes a key
	for _, p := range []struct {
		kind z0.Kind
		via  string
	}{{z0.KindPerson, "an-agent"}, {z0.KindAgent, ""}} { // through an agent; a minter of another kind
		r.edit.Store(func(q z0.Principal) z0.Principal { q.Kind, q.Via = p.kind, p.via; return q })
		r.mint(t, acc, keyBody("service"), 403)
	}
	r.edit.Store(func(q z0.Principal) z0.Principal { return q })
	r.mint(t, acc, `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`/other"]}`, 403) // an audience the token lacks
	_, _ = r.pool.Exec(t.Context(), `UPDATE identity.token SET scopes = '{identity:keys,notes:read}' WHERE kind = 'access'`)
	for scope, body := range map[string]string{"notes:write": keyBody("agent", "notes:write")} {
		c, got, hdr := r.do(t, "POST", "/auth/keys", acc, body)
		if c != 403 || got["code"] != "insufficient_scope" || !strings.Contains(hdr.Get("WWW-Authenticate"), `scope="`+scope+`"`) ||
			!strings.Contains(hdr.Get("WWW-Authenticate"), "resource_metadata=") {
			t.Errorf("a wider key: %d %v %v", c, got, hdr)
		}
	}
	_, _ = r.pool.Exec(t.Context(), `UPDATE identity.token SET scopes = '{notes:read}' WHERE kind = 'access'`)
	if c, got, hdr := r.do(t, "POST", "/auth/keys", acc, keyBody("agent")); c != 403 || got["code"] != "insufficient_scope" ||
		!strings.Contains(hdr.Get("WWW-Authenticate"), `scope="identity:keys"`) || !strings.Contains(hdr.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Errorf("no identity:keys: %d %v %v", c, got, hdr)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys`); n != 1 {
		t.Errorf("%d keys", n)
	}
}

// The tables of the README (testdata/tables.json) start; under them a fresh login of a person mints keys up to key-limit, the next one is
// refused by that row, and the person lists their connected applications.
func TestTheTablesOfTheREADME(t *testing.T) {
	t.Parallel()
	tables, err := os.ReadFile("testdata/tables.json")
	if err != nil {
		t.Fatal(err)
	}
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil,
		[]z0.Option{z0.WithDecisionTables(nil, "notes:read", "notes:write", "identity:keys"), z0.WithSeed(tables)}, identity.WithKeyEncryptionKey(kek))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	for range 100 {
		r.mint(t, acc, keyBody("agent"), 201)
	}
	if c, out, _ := r.do(t, "POST", "/auth/keys", acc, keyBody("agent")); c != 403 || out["row"] != "key-limit" {
		t.Errorf("a 101st key: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "GET", "/auth/apps", acc, ""); c != 200 {
		t.Errorf("the connected applications: %d %v", c, out)
	}
}

// The key-limit row counts the live keys in the write's own transaction: two mints at the limit minus one, exactly one succeeds.
func TestMintKeyLimitRowUnderConcurrency(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, nil, nil, mintSeed(`{"name":"live","value":{"count":{"resource":"api_key","where":{"field":"actor","eq":{"ref":"$record.actor"}}}}}`,
		`{"key":"key-limit","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$input.live","gte":2}]},"then":{"effect":"deny"}}`))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	r.mint(t, acc, keyBody("agent"), 201)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	rows := make([]any, 2)
	for i := range codes {
		wg.Go(func() {
			var out map[string]any
			codes[i], out, _ = r.do(t, "POST", "/auth/keys", acc, keyBody("agent"))
			rows[i] = out["row"]
		})
	}
	wg.Wait()
	if codes[0]+codes[1] != 201+403 || rows[0] != "key-limit" && rows[1] != "key-limit" || r.count(t, `SELECT count(*) FROM api_keys`) != 2 {
		t.Errorf("two mints at the limit minus one: %v %v", codes, rows)
	}
}
