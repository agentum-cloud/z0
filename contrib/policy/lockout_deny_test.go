// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/lifecycle"
)

// A document whose meta rows let a principal present confirm a setting but whose deny rows refuse every such principal is a lock-out: the
// deny rows are read for the listed moves, as the engine reads them when it judges one.
func TestCheckRunDenyRowsThatRefuseEveryCandidateConfirmerAreALockOut(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Setting{}}, WithScopes("settings:reveal", "settings:read", "settings:update"))
	if err != nil {
		t.Fatal(err)
	}
	_, b := expandDoc(t, prov("settings-approval", map[string]any{"resource": "setting"}), prov("person-only", nil))
	withMeta := func(drop bool) Document {
		return edit(t, b, func(m map[string]any) {
			var rows any
			if err := json.Unmarshal([]byte(metaSettingsOne), &rows); err != nil {
				t.Fatal(err)
			}
			m["meta"] = rows
			delete(m, "templates")
			if drop {
				for _, tb := range m["tables"].([]any) {
					tb := tb.(map[string]any)
					var keep []any
					for _, r := range tb["rows"].([]any) {
						if r := r.(map[string]any); r["effect"] != "deny" || r["key"] == "hide" {
							keep = append(keep, r)
						}
					}
					tb["rows"] = keep
				}
			}
		})
	}
	agent := lifecycle.Present{Actor: "bot", Kind: z0.KindAgent}
	viaAnn := lifecycle.Present{Actor: "ann", Via: "bot", Kind: z0.KindPerson}
	for name, c := range map[string]struct {
		people []lifecycle.Present
		drop   bool
		want   []string
	}{
		"only an agent and a person through an agent are present": {[]lifecycle.Present{agent, viaAnn}, false, []string{"lock_out"}},
		"a person who acts for themselves is present":             {[]lifecycle.Present{agent, person("bob")}, false, nil},
		"the two rows are taken out":                              {[]lifecycle.Present{agent, viaAnn}, true, nil},
		"nobody present":                                          {nil, false, nil},
	} {
		got := denyLockOut(cat, withMeta(c.drop), c.people)
		if !reflect.DeepEqual(codesOf(got), c.want) || (len(got) == 1 && (got[0].Severity != sevRefuses || got[0].Resource != "setting")) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The shipped templates still seed: z0/settings-approval with the meta rows of z0/person-only leaves a person who acts for themselves to confirm,
// so the lock-out that reads deny rows finds nothing.
func TestCheckRunTheShippedSettingsTemplatesAreNoLockOut(t *testing.T) {
	cat, err := NewCatalogue([]z0.Interface{Setting{}}, WithScopes("settings:reveal", "settings:read", "settings:update"))
	if err != nil {
		t.Fatal(err)
	}
	for _, meta := range []string{"person-only", "four-eyes", "policy-admin"} {
		d, _ := expandDoc(t, prov("settings-approval", map[string]any{"resource": "setting"}), prov(meta, map[string]any{"admins": []any{"ann", "bob"}}))
		people := []lifecycle.Present{person("ann"), person("bob"), {Actor: "bot", Kind: z0.KindAgent}, {Actor: "ann", Via: "bot", Kind: z0.KindPerson}}
		if fs := denyLockOut(cat, d, people); fs != nil {
			t.Errorf("%s: %v", meta, fs)
		}
	}
}
