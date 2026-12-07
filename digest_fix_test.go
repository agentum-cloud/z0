// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// ForgingKey is a Key whose Hook, when forge is set, writes the digest and the hint on every update and patch (the engine owns both).
type ForgingKey struct{ Schema }

var forge struct {
	sync.Mutex
	on          bool
	token, hint any
}

func (ForgingKey) Fields() []Field {
	return []Field{String("name"), String("token").Digest("p_"), String("hint").HintOf("token", 6)}
}
func (ForgingKey) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		forge.Lock()
		defer forge.Unlock()
		if forge.on && (req.Op == OpPatch || req.Op == OpUpdate) {
			rec["token"], rec["hint"] = forge.token, forge.hint
		}
		return nil
	}
}

func setForge(token, hint any) {
	forge.Lock()
	forge.on, forge.token, forge.hint = true, token, hint
	forge.Unlock()
}

func stopForge() {
	forge.Lock()
	forge.on = false
	forge.Unlock()
}

var mergePatch = []string{"Content-Type", "application/merge-patch+json"}

// Go-must (diff review 1): the engine owns the digest and the hint on EVERY write: what a Hook leaves in them on a patch or a replace is
// put back as stored. A forged digest on a pending key does not authenticate; a cleared one does not make an active key pending again.
func TestAHookCannotForgeOrClearTheDigestOnAnUpdate(t *testing.T) {
	digestAppOf(t, []Interface{ForgingKey{}}, func(t *testing.T, u string, store model.Store) {
		t.Cleanup(stopForge)
		agent := asHeader("agent", "bot", "")
		for _, op := range []string{"PATCH", "PUT"} {
			// a pending key: the Hook forges a digest and a hint
			_, body := send(t, "POST", u+"/forging_keys", `{"name":"a"}`, "", agent...)
			pending := decode(t, body)["id"].(string)
			setForge(model.DigestHex("p_known"), "p_know")
			h := append(append([]string{}, person...), "If-Match", `"1"`)
			payload := `{"name":"b"}`
			if op == "PATCH" {
				h = append(h, mergePatch...)
			}
			if c, got := send(t, op, u+"/forging_keys/"+pending, payload, "", h...); c != 200 {
				t.Fatalf("%s of a pending key: %d %s", op, c, got)
			}
			stopForge()
			for _, r := range storedRows(t, store, "forging_key") {
				if r["id"] == pending && (r["token"] != nil || r["hint"] != nil) {
					t.Errorf("%s: a Hook put a digest %v or a hint %v on a pending key", op, r["token"], r["hint"])
				}
			}

			// an active key: the Hook clears both; the key stays active and a second activate shows no second value
			_, body = send(t, "POST", u+"/forging_keys", `{"name":"c"}`, "", person...)
			made := decode(t, body)
			active, val := made["id"].(string), made["token"].(string)
			setForge(nil, nil)
			if c, got := send(t, op, u+"/forging_keys/"+active, payload, "", h...); c != 200 {
				t.Fatalf("%s of an active key: %d %s", op, c, got)
			}
			stopForge()
			for _, r := range storedRows(t, store, "forging_key") {
				if r["id"] == active && (r["token"] != model.DigestHex(val) || r["hint"] != val[:6]) {
					t.Errorf("%s: a Hook changed the digest %v or hint %v of an active key", op, r["token"], r["hint"])
				}
			}
			c, got := send(t, "POST", u+"/forging_keys/"+active+"/activate", "", "", append(person, "If-Match", `"2"`)...)
			if c == 200 || strings.Contains(got, `"token"`) {
				t.Errorf("%s: a second activate of the key a Hook cleared: %d %s, want a refusal with no value", op, c, got)
			}
		}
	})
}

// The tables of these schemas let every request through (see digest_test.go).
func init() {
	for _, s := range []Interface{ForgingKey{}} {
		rowsOf[reflect.TypeOf(s)] = `[` + allowRow + `]`
	}
}
