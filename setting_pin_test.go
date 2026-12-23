// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
)

// Z0_SETTINGS pins a value for the life of the process: read as pinned (Get, Committed, the document), refused as a write (CheckSetting;
// the Hook of contrib/settings has its own test), never stored, and released by the next start that does not carry it. A bad key or a bad
// value refuses the start with exit 2.
func TestThePinHoldsAndLetsGo(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Tuned{}}
	stored := withSource(map[string]string{"t.api.max_page": "7", "t.api.mode": `"b"`})
	a, ts := postgresAppEnv(t, envOf("Z0_SETTINGS", `{"t.api.max_page": 3}`), schemas, plugSettings(sMax, sTag), stored)
	ctx := a.carry(t.Context())
	if got := sMax.Get(ctx); got != 3 {
		t.Errorf("Get of a pinned key answers %d, want the pin 3 over the stored 7", got)
	}
	if got, err := sMax.Committed(ctx); got != 3 || err != nil {
		t.Errorf("Committed of a pinned key answers %d, %v, want the pin 3", got, err)
	}
	if got := sTag.Get(ctx); got != "b" {
		t.Errorf("a key that is not pinned answers %q, want the stored b", got)
	}
	if c, b := send(t, "POST", ts.URL+"/tuneds", `{}`, ""); c != 201 || !strings.Contains(b, `"tag":"3"`) {
		t.Errorf("a request reads the pin: %d %s", c, b)
	}
	_, b := send(t, "GET", ts.URL+"/openapi.json", "", "")
	var doc struct {
		S map[string]map[string]any `json:"x-z0-settings"`
	}
	if err := json.Unmarshal([]byte(b), &doc); err != nil || doc.S["t.api.max_page"]["pinned"] != true {
		t.Errorf("the document does not mark the pin: %v %v", err, doc.S["t.api.max_page"])
	}
	if _, has := doc.S["t.api.mode"]["pinned"]; has {
		t.Error("the document marks a key that is not pinned")
	}
	if strings.Contains(b, `"pinned":3`) {
		t.Error("the document holds the pinned value")
	}
	for _, key := range []string{"t.api.max_page", "t.api.max_page@tenant"} {
		if err := CheckSetting(ctx, key, json.RawMessage("7")); err == nil || !strings.Contains(err.Error(), "pinned") {
			t.Errorf("CheckSetting of %s: %v, want a refusal that says pinned", key, err)
		}
	}
	if err := CheckSetting(ctx, "t.api.mode", json.RawMessage(`"a"`)); err != nil {
		t.Errorf("CheckSetting of a key that is not pinned: %v", err)
	}
	if info, ok := LookupSetting(ctx, "t.api.max_page@tenant"); !ok || !info.Pinned {
		t.Errorf("LookupSetting: %+v %v, want Pinned", info, ok)
	}
	if info, _ := LookupSetting(ctx, "t.api.mode"); info.Pinned {
		t.Error("LookupSetting marks a key that is not pinned")
	}

	// the next start, without the pin, lets it go: nothing was stored
	b2, _ := postgresAppEnv(t, envOf(), schemas, plugSettings(sMax, sTag), stored)
	ctx = b2.carry(t.Context())
	if got := sMax.Get(ctx); got != 7 {
		t.Errorf("after the pin is gone Get answers %d, want the stored 7", got)
	}
	if err := CheckSetting(ctx, "t.api.max_page", json.RawMessage("7")); err != nil {
		t.Errorf("after the pin is gone CheckSetting: %v", err)
	}
}

func TestABadPinRefusesTheStart(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Tuned{}}
	for name, tc := range map[string]struct{ env, want string }{
		"a key nobody declares":     {`{"t.api.nope": 1}`, "is no setting"},
		"a qualified key":           {`{"t.api.max_page@a": 5}`, "is no setting"},
		"a value over Max":          {`{"t.api.max_page": 101}`, "at most 100"},
		"a value of the wrong type": {`{"t.api.max_page": "x"}`, "an integer"},
		"a null":                    {`{"t.api.max_page": null}`, "must not be null"},
		"a value outside OneOf":     {`{"t.api.mode": "c"}`, "one of"},
		"not an object":             {`[1]`, "Z0_SETTINGS"},
		"not JSON":                  {`{`, "Z0_SETTINGS"},
	} {
		opts := append(allowAllSeed(schemas), plugSettings(sMax, sTag))
		a, err := newEnv(envOf("Z0_SETTINGS", tc.env), schemas, append([]Option{pgStore(t, schemas, opts...)}, opts...)...)
		if err == nil {
			a.Close()
		}
		if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var o, e syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), pgtest.Patience)
	defer cancel()
	code := run(ctx, []string{"serve"}, pgEnv(t, schemas, "Z0_SETTINGS", `{"t.api.max_page": 0}`), strings.NewReader(""), &o, &e, schemas, append(allowAllSeed(schemas), plugSettings(sMax))...)
	if code != 2 || !strings.Contains(e.String(), "at least 1") {
		t.Errorf("serve: exit %d: %s", code, e.String())
	}
}
