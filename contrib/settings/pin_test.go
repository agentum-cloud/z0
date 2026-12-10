// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// A key the deploy pins (Z0_SETTINGS) reads as the pin, and the Hook refuses every write of its row: a create, an update, a proposal, a
// reset and a delete. The row stored before the pin is untouched, and comes back with the next start that does not carry the pin.
func TestThePinRefusesEveryWriteOfItsRowAndLetsGo(t *testing.T) {
	pin := func(v string) { t.Setenv("Z0_SETTINGS", v) } //testhygiene:ok the app reads the process environment, as in production
	pin(`{"shop.api.max_page": 3}`)
	db := newPG(t)
	call, get := start(t, db)
	if get() != 3 {
		t.Fatalf("the pin: %d", get())
	}
	if code, body := call("POST", "/settings", `{"key":"shop.api.max_page","value":"7"}`); code != 422 || !strings.Contains(body, "pinned") {
		t.Fatalf("a create of a pinned key: %d %s", code, body)
	}

	pin("")
	call, get = start(t, db)
	if get() != 50 {
		t.Fatalf("nothing was stored: %d", get())
	}
	code, body := call("POST", "/settings", `{"key":"shop.api.max_page","value":"7"}`)
	if code != 201 {
		t.Fatalf("set: %d %s", code, body)
	}
	var rec struct{ ID string }
	_ = json.Unmarshal([]byte(body), &rec)
	waitFor(t, 7, get)

	pin(`{"shop.api.max_page": 3}`)
	call, get = start(t, db)
	if get() != 3 {
		t.Fatalf("the pin over the stored 7: %d", get())
	}
	for name, c := range map[string][3]string{
		"update":  {"PATCH", "/settings/" + rec.ID, `{"value":"9"}`},
		"same":    {"PATCH", "/settings/" + rec.ID, `{"value":"7"}`},
		"propose": {"PATCH", "/settings/" + rec.ID, `{"proposal":"set","proposed_value":"9"}`},
		"reset":   {"PATCH", "/settings/" + rec.ID, `{"proposal":"reset"}`},
		"delete":  {"DELETE", "/settings/" + rec.ID, ``},
		"qualify": {"POST", "/settings", `{"key":"shop.api.max_page@tenant","value":"9"}`},
	} {
		if code, body := call(c[0], c[1], c[2]); code != 422 || !strings.Contains(body, "pinned") {
			t.Errorf("%s of a pinned key: %d %s", name, code, body)
		}
	}
	if get() != 3 {
		t.Fatalf("the pin moved: %d", get())
	}

	pin("")
	call, get = start(t, db)
	if get() != 7 {
		t.Fatalf("the pin is gone, the stored row comes back: %d", get())
	}
	if code, body := call("DELETE", "/settings/"+rec.ID, ``); code != 204 {
		t.Fatalf("a reset once the pin is gone: %d %s", code, body)
	}
	waitFor(t, 50, get)
}

// The pin refuses the confirm of a proposal that was pending before it, and the restore of a row deleted before it; once the pin is gone both
// work (the control: the refusal is the pin's).
func TestAPinRefusesConfirmAndRestoreOfRowsFromBefore(t *testing.T) {
	pin := func(v string) { t.Setenv("Z0_SETTINGS", v) } //testhygiene:ok the app reads the process environment, as in production
	pin("")
	db := newPG(t)
	h := newHIOn(t, db)
	pending := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.rate","value":"20"}`), "id")
	h.must(200, "ann", "PATCH", "/settings/"+pending, `{"proposal":"set","proposed_value":"30"}`)
	gone := str(h.must(201, "ann", "POST", "/settings", `{"key":"shop.api.fixed","value":"7"}`), "id")
	h.must(204, "ann", "DELETE", "/settings/"+gone, ``)

	pin(`{"shop.api.rate": 3, "shop.api.fixed": 4}`)
	h = newHIOn(t, db)
	confirm := func() (int, map[string]any) {
		return h.call("ann", "PATCH", "/settings/"+pending, `{"proposal":"none","proposed_value":"30"}`)
	}
	restore := func() (int, map[string]any) { return h.call("ann", "POST", "/settings/"+gone+"/restore", ``, `"2"`) }
	for name, call := range map[string]func() (int, map[string]any){"confirm": confirm, "restore": restore} {
		if code, m := call(); code != 422 || !strings.Contains(fmt.Sprint(m), "pinned") {
			t.Errorf("%s under the pin: %d %v", name, code, m)
		}
	}

	pin("")
	h = newHIOn(t, db)
	for name, call := range map[string]func() (int, map[string]any){"confirm": confirm, "restore": restore} {
		if code, m := call(); code != 200 {
			t.Errorf("%s once the pin is gone: %d %v", name, code, m)
		}
	}
}
