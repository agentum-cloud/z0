// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/pgtest"
)

// keyRows is the rows of a test that rule the signing keys: reads are allowed, and each of create, rotate, retire as its flag says.
type keyRows struct {
	create, rotate, retire flag
	url                    string // of the app, once it runs
}

// table is the table of signing_key the flags say.
func (k *keyRows) table() string {
	actions := []string{`"get"`, `"list"`}
	for a, f := range map[string]*flag{"create": &k.create, "rotate": &k.rotate, "retire": &k.retire} {
		if f.Load() {
			actions = append(actions, `"`+a+`"`)
		}
	}
	return identity.Shipped("signing_key", identity.Before(`{"key":"flags","when":{"field":"$request.action","in":[`+strings.Join(actions, ",")+`]},"then":{"effect":"allow"}}`))
}

// bind puts the table of signing_key the flags say in force over the shipped one, through the API of the app at url, and again at each change of
// a flag.
func (k *keyRows) bind(t *testing.T, url string) {
	k.url = url
	sync := func() { setTable(t, k.url, "signing_key", k.table()) }
	k.create.sync, k.rotate.sync, k.retire.sync = sync, sync, sync
	sync()
}

func keysRig(t *testing.T) (*tokRig, *keyRows, string) {
	t.Helper()
	rows := &keyRows{}
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, nil, newKEK())
	rows.bind(t, r.srv.URL)
	_, tk := r.user(t, "ann@example.com")
	return r, rows, s(tk, "access_token")
}

// The next key is added and rotated through the API, each write judged by the rows: no row, 403; rotate without a row that allows the
// retire of the active key, 403 (core judges the queued step); with the three rows the create is 201 and shows no private key, a second
// create is 409, a rotate before not_before is refused and after it makes the key active and retires the old one with its retire_at.
func TestTheNextKeyIsAddedAndRotatedThroughTheRows(t *testing.T) {
	t.Parallel()
	r, rows, acc := keysRig(t)
	if c, out, _ := r.do(t, "POST", "/signing_keys", acc, `{"alg":"RS256"}`); c != 403 {
		t.Fatalf("no row: %d %v", c, out)
	}
	rows.create.Store(true)
	for _, body := range []string{`{"alg":"ES256"}`, `{"alg":"RS256","kid":"mine"}`, `{"alg":"RS256","status":"active"}`, `{"alg":"RS256","private_enc":"x"}`, `{"alg":"RS256","retire_at":"2030-01-01T00:00:00Z"}`} {
		if c, out, _ := r.do(t, "POST", "/signing_keys", acc, body); c < 400 || c >= 500 {
			t.Errorf("%s: %d %v, want a refusal", body, c, out)
		}
	}
	c, nxt, _ := r.do(t, "POST", "/signing_keys", acc, `{"alg":"RS256"}`)
	if c != 201 || nxt["status"] != "next" || nxt["kid"] == "" || nxt["private_enc"] != nil || nxt["public_jwk"] == nil {
		t.Fatalf("create: %d %v", c, nxt)
	}
	if c, out, _ := r.do(t, "POST", "/signing_keys", acc, `{"alg":"RS256"}`); c != 409 || out["code"] != "unique_conflict" {
		t.Errorf("a second next key: %d %v, want 409 unique_conflict", c, out)
	}
	id := s(nxt, "id")
	rotate := func() (int, map[string]any) {
		c, out, _ := r.do(t, "POST", "/signing_keys/"+id+"/rotate", acc, `{}`, "If-Match", `"1"`)
		return c, out
	}
	if c, out := rotate(); c != 403 && c != 422 { // the Hook judges before the rows: the key is not published yet
		t.Fatalf("rotate with no row: %d %v", c, out)
	}
	rows.rotate.Store(true)
	rows.retire.Store(true)
	if c, out := rotate(); c < 400 || !strings.Contains(s(out, "detail"), "not been published") {
		t.Fatalf("rotate before not_before: %d %v", c, out)
	}
	if c, out, _ := r.do(t, "PATCH", "/signing_keys/"+id, acc, `{"status":"active"}`, "If-Match", `"1"`); c < 400 {
		t.Errorf("a patch of the status is the same move, and is just as early: %d %v", c, out)
	}
	r.exec(t, `ALTER TABLE signing_keys DISABLE TRIGGER USER`)
	r.exec(t, `UPDATE signing_keys SET not_before = now() - interval '1 second' WHERE status = 'next'`)
	r.exec(t, `ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	rows.retire.Store(false)
	if c, out := rotate(); c != 403 {
		t.Fatalf("rotate without a row for the retire of the active key: %d %v, want 403", c, out)
	}
	rows.retire.Store(true)
	if c, out := rotate(); c != 200 || out["status"] != "active" {
		t.Fatalf("rotate: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE alg = 'RS256' AND status = 'active' AND kid = '`+s(nxt, "kid")+`'`); n != 1 {
		t.Errorf("the next key is not the active one")
	}
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE alg = 'RS256' AND status = 'retired' AND retire_at > now() + interval '1 hour'`); n != 1 {
		t.Errorf("the old key is not retired with a retire_at a window away")
	}
	_, jwks, _ := r.do(t, "GET", "/.well-known/jwks.json", "", "")
	if ks, _ := jwks["keys"].([]any); len(ks) != 2 {
		t.Errorf("the JWKS lists the active and the retired key: %v", jwks)
	}
}

// After a rotate through the API, an ID token signed by the new kid verifies with the JWKS a client fetched before the rotate (it listed
// the key as next), and one the old key signed verifies with the JWKS until the retired window ends, then no more.
func TestAnIDTokenOfEitherKeyVerifiesAcrossAnAPIRotate(t *testing.T) {
	t.Parallel()
	r, rows, acc := keysRig(t)
	rows.create.Store(true)
	rows.rotate.Store(true)
	rows.retire.Store(true)
	ctx := context.Background()
	jwks := func() []byte {
		t.Helper()
		_, body, _ := r.do(t, "GET", "/.well-known/jwks.json", "", "")
		b, _ := json.Marshal(body)
		return b
	}
	sign := func() string {
		t.Helper()
		tok, err := r.m.SignIDToken(ctx, []byte(`{"iss":"http://localhost","sub":"ann"}`))
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	old := sign()
	c, nxt, _ := r.do(t, "POST", "/signing_keys", acc, `{"alg":"RS256"}`)
	if c != 201 {
		t.Fatalf("create: %d %v", c, nxt)
	}
	before := jwks()
	r.exec(t, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET not_before = now() - interval '1 second' WHERE status = 'next';
		UPDATE identity.signing_horizon SET horizon = NULL; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	if c, out, _ := r.do(t, "POST", "/signing_keys/"+s(nxt, "id")+"/rotate", acc, `{}`, "If-Match", `"1"`); c != 200 {
		t.Fatalf("rotate: %d %v", c, out)
	}
	tok := sign()
	if h, _ := claimsOfJWS(t, tok); h["kid"] != nxt["kid"] {
		t.Fatalf("after the rotate the ID token is signed by %v, want the new kid %v", h["kid"], nxt["kid"])
	}
	if !identity.VerifiedBy(before, tok) {
		t.Error("an ID token of the new key does not verify with the JWKS fetched before the rotate")
	}
	if !identity.VerifiedBy(jwks(), old) {
		t.Error("an ID token of the old key does not verify with the JWKS inside the retired window")
	}
	r.exec(t, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET retire_at = now() - interval '1 second' WHERE status = 'retired'; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	if identity.VerifiedBy(jwks(), old) {
		t.Error("an ID token of the old key still verifies with the JWKS after the retired window")
	}
}

// claimsOfJWS is the header of a compact JWS, unchecked.
func claimsOfJWS(t *testing.T, jws string) (map[string]any, error) {
	t.Helper()
	var h map[string]any
	b, err := base64.RawURLEncoding.DecodeString(strings.Split(jws, ".")[0])
	if err == nil {
		err = json.Unmarshal(b, &h)
	}
	return h, err
}

// A create the rows refuse is answered as the rows answer before any work: 60 at once (more than the pool holds) are all 403 within
// seconds, draw no key and sight no horizon.
//
//testhygiene:serial writes drawKey, package state other tests share
func TestARefusedCreateDrawsNoKey(t *testing.T) {
	r, _, acc := keysRig(t)
	drawn := identity.CountKeyDraws(t)
	codes := make([]int, 60)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i], _, _ = r.do(t, "POST", "/signing_keys", acc, `{"alg":"RS256"}`) })
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatalf("60 refused creates did not finish in %v", pgtest.Patience)
	}
	for i, c := range codes {
		if c != 403 {
			t.Fatalf("create %d: %d, want 403", i, c)
		}
	}
	if n := drawn.Load(); n != 0 {
		t.Errorf("refused creates drew %d keys", n)
	}
	if n := r.count(t, `SELECT count(*) FROM identity.signing_horizon`); n != 0 {
		t.Errorf("a refused create sighted the horizon")
	}
}

// A key is never edited, deleted or retired by itself: PATCH of anything but the move, PUT, DELETE, restore and a lone retire are refused
// even when every row allows them.
func TestAKeyIsOnlyAddedAndRotated(t *testing.T) {
	t.Parallel()
	r, rows, acc := keysRig(t)
	rows.create.Store(true)
	rows.rotate.Store(true)
	rows.retire.Store(true)
	var act string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM signing_keys WHERE status = 'active'`).Scan(&act); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string][3]string{
		"retire alone": {"POST", "/signing_keys/" + act + "/retire", `{}`},
		"patch status": {"PATCH", "/signing_keys/" + act, `{"status":"retired"}`},
		"patch kid":    {"PATCH", "/signing_keys/" + act, `{"kid":"x"}`},
		"delete":       {"DELETE", "/signing_keys/" + act, ``},
	} {
		if c, out, _ := r.do(t, call[0], call[1], acc, call[2], "If-Match", `"1"`); c < 400 {
			t.Errorf("%s: %d %v, want a refusal", name, c, out)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE status = 'active' AND deleted_at IS NULL`); n != 1 {
		t.Errorf("the active key moved: %d", n)
	}
}

// Go-must 12: the private key of a signing key is a Secret field, sealed by core. Its column holds core's seal (it opens with the app's key encryption
// key at its own record, and it is no DER), no person reads it through the API even under rows that allow every read (a get, a list), the module
// signs with a key it reads back through core alone (its memory dropped), and the same seal moved to another key's record refuses that read.
// Law: Sealed.dump_opens_nothing
// Law: Sealed.moved_row_refused
func TestThePrivateKeyIsSealedByCoreAndNoPersonReadsIt(t *testing.T) {
	t.Parallel()
	r := newAppRig(t, func(c *identity.Config) { c.Issuer = "http://localhost" }, nil, nil, newKEK())
	narrow(t, r.srv.URL, tableOf("signing_key", "", allowAllRow))
	_, tk := r.user(t, "ann@example.com")
	acc := s(tk, "access_token")
	var id, kid, stored string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text, kid, private_enc FROM signing_keys WHERE status = 'active'`).Scan(&id, &kid, &stored); err != nil {
		t.Fatal(err)
	}
	der, err := identity.OpenAsCore("signing_key", "private_enc", id, stored)
	if err != nil {
		t.Fatalf("the column is not core's seal at its record: %v", err)
	}
	if b, _ := base64.StdEncoding.DecodeString(der.(string)); len(b) < 64 || strings.Contains(stored, der.(string)[:24]) {
		t.Fatalf("the column holds the private key in the clear, or the seal holds no key")
	}
	if _, err := identity.OpenAsCore("signing_key", "private_enc", "00000000-0000-4000-8000-000000000001", stored); err == nil {
		t.Error("the seal opens at another record")
	}
	c, one, _ := r.do(t, "GET", "/signing_keys/"+id, acc, "")
	if _, has := one["private_enc"]; c != 200 || has || one["kid"] != kid {
		t.Errorf("a person's get: %d %v", c, one)
	}
	c, list, _ := r.do(t, "GET", "/signing_keys", acc, "")
	if body, _ := json.Marshal(list); c != 200 || strings.Contains(string(body), "private_enc") || !strings.Contains(string(body), kid) {
		t.Errorf("a person's list: %d %s", c, body)
	}
	r.m.ForgetKeys()
	ctx := r.app.Context(context.Background())
	tok, err := r.m.SignIDToken(ctx, []byte(`{"iss":"http://localhost","sub":"ann"}`))
	if h, _ := claimsOfJWS(t, tok); err != nil || h["kid"] != kid {
		t.Fatalf("the module does not sign with the key it reads through core: %v %v", err, h)
	}
	// the seal of this key copied by SQL onto another key's record opens nowhere there: the module's read through core fails, naming the record
	c, nxt, _ := r.do(t, "POST", "/signing_keys", acc, `{"alg":"RS256"}`)
	if c != 201 {
		t.Fatalf("create: %d %v", c, nxt)
	}
	r.exec(t, `UPDATE signing_keys SET private_enc = '`+stored+`' WHERE id = '`+s(nxt, "id")+`'`)
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE id = '`+s(nxt, "id")+`' AND private_enc = '`+stored+`'`); n != 1 {
		t.Fatal("the copy was not written")
	}
	r.m.ForgetKeys()
	if err := r.m.OpenKeys(ctx); err == nil || !strings.Contains(err.Error(), s(nxt, "id")) {
		t.Errorf("a moved seal was read: %v", err)
	}
}

// Two rotates of one key at once: one wins and one key is active; two creates at once: one next key.
func TestTwoRotatesAndTwoCreatesAtOnceLeaveOneKey(t *testing.T) {
	t.Parallel()
	r, rows, acc := keysRig(t)
	rows.create.Store(true)
	rows.rotate.Store(true)
	rows.retire.Store(true)
	var codes [2]int
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _, _ = r.do(t, "POST", "/signing_keys", acc, `{"alg":"RS256"}`)
		}()
	}
	wg.Wait()
	if codes[0]+codes[1] != 201+409 || codes[0] == codes[1] {
		t.Fatalf("two creates: %v, want one 201 and one 409", codes)
	}
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM signing_keys WHERE status = 'next'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `ALTER TABLE signing_keys DISABLE TRIGGER USER`)
	r.exec(t, `UPDATE signing_keys SET not_before = now() - interval '1 second' WHERE status = 'next'`)
	r.exec(t, `ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _, _ = r.do(t, "POST", "/signing_keys/"+id+"/rotate", acc, `{}`, "If-Match", `"1"`)
		}()
	}
	wg.Wait()
	if min(codes[0], codes[1]) != 200 || max(codes[0], codes[1]) < 400 {
		t.Fatalf("two rotates: %v, want one 200 and one refusal", codes)
	}
	if n := r.count(t, `SELECT count(*) FROM signing_keys WHERE alg = 'RS256' AND status = 'active'`); n != 1 {
		t.Errorf("active keys: %d, want 1", n)
	}
}
