// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

var vault = model.Resource{
	Name:   "vault",
	Plural: "vaults",
	Fields: []model.Field{
		{Name: "label", Type: model.String, MaxLength: 100},
		{Name: "pin", Type: model.String, MaxLength: 100, Secret: true, Optional: true},
	},
}

func vaultServer(t *testing.T, store model.Store) http.Handler {
	t.Helper()
	h, err := Handler([]model.Resource{vault}, store)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func storedKey(t *testing.T, store model.Store, key string) model.KeyRecord {
	t.Helper()
	var kr model.KeyRecord
	var found bool
	if err := store.Do(context.Background(), func(tx model.Tx) (err error) {
		kr, found, err = tx.LoadKey(model.ViaSep, key, time.Now().Add(-time.Hour))
		return
	}); err != nil || !found {
		t.Fatalf("key %q: found %v, %v", key, found, err)
	}
	return kr
}

// oldFingerprint is the fingerprint of the first format: the SHA-256 of the method, the path and the whole body.
func oldFingerprint(method, path, body string) []byte {
	h := sha256.New()
	h.Write([]byte(method + " " + path + "\n" + body))
	return h.Sum(nil)
}

func TestNoStoredFingerprintIsAHashOfASecretValue(t *testing.T) {
	store := testdb.NewStore(t, vault)
	h := vaultServer(t, store)
	if w := keyed(h, "POST", "/vaults", `{"label":"a","pin":"1234"}`, "k"); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	fp := storedKey(t, store, "k").Fingerprint
	plain := oldFingerprint("POST", "/vaults", `{"label":"a","pin":"1234"}`)
	if bytes.Equal(fp, plain) || bytes.Contains(fp, plain) {
		t.Errorf("the stored fingerprint is the SHA-256 of a body that holds a Secret: %x", fp)
	}
}

func TestAReplayWithAnotherSecretValueIsAReplay(t *testing.T) {
	store := testdb.NewStore(t, vault)
	h := vaultServer(t, store)
	first := keyed(h, "POST", "/vaults", `{"label":"a","pin":"1234"}`, "k")
	for name, body := range map[string]string{
		"the same":      `{"label":"a","pin":"1234"}`,
		"another pin":   `{"label":"a","pin":"9999"}`,
		"another order": `{"pin":"9999","label":"a"}`,
	} {
		w := keyed(h, "POST", "/vaults", body, "k")
		if w.Code != 201 || w.Header().Get("Idempotent-Replayed") != "true" || w.Body.String() != first.Body.String() {
			t.Errorf("%s: %d replayed=%q %s", name, w.Code, w.Header().Get("Idempotent-Replayed"), w.Body)
		}
	}
	// a Secret that is sent or not is another request, and so is any other member
	for name, body := range map[string]string{
		"another label": `{"label":"b","pin":"1234"}`,
		"no pin":        `{"label":"a"}`,
	} {
		if w := keyed(h, "POST", "/vaults", body, "k"); w.Code != 422 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestABatchReplayWithAnotherSecretValueIsAReplayToo(t *testing.T) {
	h := vaultServer(t, testdb.NewStore(t, vault))
	op := func(label, pin string) string {
		return `{"operations":[{"resource":"vaults","op":"create","body":{"label":"` + label + `","pin":"` + pin + `"}}]}`
	}
	first := keyed(h, "POST", "/batch", op("a", "1234"), "b")
	if first.Code != 200 {
		t.Fatalf("%d %s", first.Code, first.Body)
	}
	if w := keyed(h, "POST", "/batch", op("a", "9999"), "b"); w.Code != 200 || w.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("another pin: %d replayed=%q %s", w.Code, w.Header().Get("Idempotent-Replayed"), w.Body)
	}
	if w := keyed(h, "POST", "/batch", op("b", "1234"), "b"); w.Code != 422 {
		t.Errorf("another label: %d %s", w.Code, w.Body)
	}
}

// A row stored by the first format (a bare SHA-256 of the whole body) still replays its answer until the key is forgotten, and a
// body that differs is still refused.
func TestARowOfTheFirstFormatStillReplays(t *testing.T) {
	store := testdb.NewStore(t, vault)
	h := vaultServer(t, store)
	first := keyed(h, "POST", "/vaults", `{"label":"a","pin":"1234"}`, "k")
	kr := storedKey(t, store, "k")
	ctx := context.Background()
	if _, err := PurgeKeys(ctx, store, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	kr.Fingerprint = oldFingerprint("POST", "/vaults", `{"label":"a","pin":"1234"}`)
	if err := store.Do(ctx, func(tx model.Tx) error { return tx.SaveKey(kr, time.Now().Add(-KeyTTL)) }); err != nil {
		t.Fatal(err)
	}
	if w := keyed(h, "POST", "/vaults", `{"pin":"1234","label":"a"}`, "k"); w.Code != 201 || w.Header().Get("Idempotent-Replayed") != "true" || w.Body.String() != first.Body.String() {
		t.Errorf("the same body: %d replayed=%q %s", w.Code, w.Header().Get("Idempotent-Replayed"), w.Body)
	}
	for name, body := range map[string]string{
		"another label": `{"label":"b","pin":"1234"}`,
		"another pin":   `{"label":"a","pin":"9999"}`, // the old format covers the value: until it expires it refuses
	} {
		if w := keyed(h, "POST", "/vaults", body, "k"); w.Code != 422 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	var p page
	unmarshal(t, do(h, "GET", "/vaults", "").Body.Bytes(), &p)
	if len(p.Items) != 1 {
		t.Errorf("%d records, want 1", len(p.Items))
	}
}

// Two app instances on one database accept each other's replay: the fingerprint needs no key of the process.
func TestTwoInstancesAcceptEachOthersReplay(t *testing.T) {
	store := testdb.NewStore(t, vault)
	a, b := vaultServer(t, store), vaultServer(t, store)
	first := keyed(a, "POST", "/vaults", `{"label":"a","pin":"1234"}`, "k")
	w := keyed(b, "POST", "/vaults", `{"label":"a","pin":"1234"}`, "k")
	if w.Code != 201 || w.Header().Get("Idempotent-Replayed") != "true" || w.Body.String() != first.Body.String() {
		t.Errorf("%d replayed=%q %s", w.Code, w.Header().Get("Idempotent-Replayed"), w.Body)
	}
}

// safe has a move whose Input is a Secret field: the members of a move are fields of the resource, so a PIN in a move body is cut
// from the fingerprint like one in a create.
var safe = model.Resource{
	Name:   "safe",
	Plural: "safes",
	Fields: []model.Field{
		{Name: "state", Type: model.String, Enum: []string{"closed", "open"}, Default: "closed"},
		{Name: "pin", Type: model.String, MaxLength: 100, Secret: true, Optional: true},
	},
	Moves: []model.Move{{Name: "unlock", Field: "state", To: "open", From: []string{"closed"}, Input: []string{"pin"}}},
}

func TestAMoveWhoseInputIsASecretKeepsNoHashOfIt(t *testing.T) {
	store := testdb.NewStore(t, safe)
	h, err := Handler([]model.Resource{safe}, store)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		ID string `json:"id"`
	}
	unmarshal(t, do(h, "POST", "/safes", `{}`).Body.Bytes(), &rec)
	path := "/safes/" + rec.ID + "/unlock"
	move := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"1"`)
		req.Header.Set("Idempotency-Key", "m")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	first := move(`{"pin":"1234"}`)
	if first.Code != 200 {
		t.Fatalf("%d %s", first.Code, first.Body)
	}
	fp := storedKey(t, store, "m").Fingerprint
	plain := oldFingerprint("POST", path, `{"pin":"1234"}`)
	if bytes.Equal(fp, plain) || bytes.Contains(fp, plain) {
		t.Errorf("the stored fingerprint is the SHA-256 of a move body that holds a Secret: %x", fp)
	}
	if w := move(`{"pin":"9999"}`); w.Code != 200 || w.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("another pin: %d replayed=%q %s", w.Code, w.Header().Get("Idempotent-Replayed"), w.Body)
	}
}
