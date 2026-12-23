// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// The key of POST /auth/keys is the Digest field of core: the answer has it once, and api_keys keeps the lowercase hex of its SHA-256 and
// the first ten characters as the hint.
func TestAMintedKeyIsStoredAsItsDigest(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	c, out, h := r.do(t, "POST", "/api_keys", acc, mintBodyOf("agent"))
	if c != 201 {
		t.Fatalf("mint: %d %v", c, out)
	}
	if h.Get("Cache-Control") != "no-store" || h.Get("Pragma") != "no-cache" { // RFC 6749 5.1: an answer with a credential is not stored
		t.Errorf("the answer that holds the key is cacheable: Cache-Control %q, Pragma %q", h.Get("Cache-Control"), h.Get("Pragma"))
	}
	key := s(out, "digest") // core shows the key once, in the member of its Digest field
	if !regexp.MustCompile(`^z0k_[A-Za-z0-9_-]{43}$`).MatchString(key) {
		t.Fatalf("the key has not the shape of the docs: %q", key)
	}
	sum := sha256.Sum256([]byte(key))
	var digest, prefix, status string
	if err := r.pool.QueryRow(context.Background(), `SELECT digest, prefix, status FROM api_keys WHERE id = $1`, s(out, "id")).Scan(&digest, &prefix, &status); err != nil {
		t.Fatal(err)
	}
	if digest != hex.EncodeToString(sum[:]) || prefix != key[:10] || status != "active" || s(out, "prefix") != key[:10] || s(out, "status") != "active" {
		t.Errorf("stored digest %q prefix %q status %q, answer %v", digest, prefix, status, out)
	}
	if c, _, _ := r.do(t, "GET", "/notes", key, ""); c != 200 {
		t.Errorf("the key reads: %d", c)
	}
	// a read of the key, by id or by the list, holds neither the key nor its digest
	for _, path := range []string{"/api_keys/" + s(out, "id"), "/api_keys"} {
		if _, got, _ := r.do(t, "GET", path, acc, ""); strings.Contains(toJSON(got), key) || strings.Contains(toJSON(got), digest) {
			t.Errorf("GET %s shows the key or its digest: %v", path, got)
		}
	}
	// minted_by_token is no Secret: it holds the id of the minter's token row only in the write, and the trigger empties it, so no answer, row
	// or event holds the id (an id is no credential either: a token is found by the digest of its value)
	var tokenID string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM token WHERE digest = $1`, hexOf(acc)).Scan(&tokenID); err != nil {
		t.Fatal(err)
	}
	if out["minted_by_token"] != "" || strings.Contains(toJSON(out), tokenID) {
		t.Errorf("the answer of the mint holds the token: %v", out)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE minted_by_token <> ''`); n != 0 {
		t.Errorf("%d keys keep the id of a token", n)
	}
	if n := r.count(t, `SELECT count(*) FROM z0_outbox WHERE strpos(z0_outbox::text, '`+tokenID+`') > 0`); n != 0 {
		t.Errorf("%d events hold the id of the minter's token", n)
	}
}

// A key an app's table does not let the person activate stays pending: no key in the answer, no digest in the row, and nothing a client
// presents authenticates it, whatever the row holds; the person's activate (once a row allows it) gives the key once, and it works.
func TestAPendingKeyNeverAuthenticates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newAppRig(t, nil, nil, nil)
	narrow(t, r.srv.URL, mintTable()) // no person-activates
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	out := r.mint(t, acc, mintBodyOf("agent"), 201)
	id := s(out, "id")
	if _, ok := out["key"]; ok || out["status"] != "pending" {
		t.Fatalf("the answer of a key the table does not let the person activate: %v", out)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+id+`' AND status = 'pending' AND digest IS NULL`); n != 1 {
		t.Fatalf("the pending key holds a digest: %d", n)
	}
	// a digest set under it (an app's own SQL) does not make it a key: the status is the lookup's own condition
	known := "z0k_" + strings.Repeat("A", 43)
	sum := sha256.Sum256([]byte(known))
	if _, err := r.pool.Exec(ctx, `UPDATE api_keys SET digest = $1 WHERE id = $2`, hex.EncodeToString(sum[:]), id); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Verify(ctx, known); err == nil {
		t.Error("a pending key with a digest verifies")
	}
	if c, _, _ := r.do(t, "GET", "/notes", known, ""); c != 401 {
		t.Errorf("a pending key reads: %d", c)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE api_keys SET status = 'active' WHERE id = $1`, id); err != nil { // the control: the status is what held it back
		t.Fatal(err)
	}
	if _, err := r.m.Verify(ctx, known); err != nil {
		t.Errorf("the control (the same row, active) does not verify: %v", err)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE api_keys SET status = 'pending', digest = NULL WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	// the activate: refused while no row allows it; allowed, it answers the key once and the key works
	_, _, h := r.do(t, "GET", "/api_keys/"+id, acc, "")
	if c, o, _ := r.do(t, "POST", "/api_keys/"+id+"/activate", acc, "{}", "If-Match", h.Get("ETag")); c != 403 {
		t.Fatalf("the activate with no row that allows it: %d %v", c, o)
	}
	setTable(t, r.srv.URL, "api_key", rowsTable("", ownKeyReads, ownKeyWrites, personMints, personActivates, moduleEndsKeys))
	c, got, _ := r.do(t, "POST", "/api_keys/"+id+"/activate", acc, "{}", "If-Match", h.Get("ETag"))
	key := s(got, "digest")
	if c != 200 || key == "" {
		t.Fatalf("the activate by the person: %d %v", c, got)
	}
	if c, _, _ := r.do(t, "GET", "/notes", key, ""); c != 200 {
		t.Errorf("the key of the activate reads: %d", c)
	}
	if n := r.count(t, `SELECT count(*) FROM api_keys WHERE id = '`+id+`' AND status = 'active' AND digest = '`+hexOf(key)+`'`); n != 1 {
		t.Errorf("the row after the activate does not hold the digest of the key: %d", n)
	}
	// a second activate refuses and gives no second key
	_, _, h = r.do(t, "GET", "/api_keys/"+id, acc, "")
	if c, o, _ := r.do(t, "POST", "/api_keys/"+id+"/activate", acc, "{}", "If-Match", h.Get("ETag")); c < 400 || s(o, "digest") != "" {
		t.Errorf("a second activate: %d %v", c, o)
	}
}

// RFC 6749 10.4 and MCP-auth-sec-4: a login's access and refresh tokens are stored as the SHA-256 of their value: each has its row by that
// digest, and no column of any token row holds the value.
func TestATokenIsStoredAsItsDigest_Spec_RFC6749_10_4(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	_, tk := r.user(t, "ann@example.com")
	for _, name := range []string{"access_token", "refresh_token"} {
		tok := s(tk, name) // a prefix and base64url: nothing to quote
		if n := r.count(t, `SELECT count(*) FROM token WHERE digest = '`+hexOf(tok)+`'`); n != 1 {
			t.Errorf("%s: %d rows by its digest, want 1", name, n)
		}
		if n := r.count(t, `SELECT count(*) FROM token t WHERE strpos(t::text, '`+tok+`') > 0`); n != 0 {
			t.Errorf("%s: %d token rows hold the value", name, n)
		}
	}
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func hexOf(key string) string { sum := sha256.Sum256([]byte(key)); return hex.EncodeToString(sum[:]) }
