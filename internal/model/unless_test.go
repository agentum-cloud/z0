// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

func TestUnlessKeepsARecordOnlyWhenTheDenyIsDefinitelyFalse(t *testing.T) {
	d := treeApp()
	me, a := CondEq("created_by", "me"), CondEq("team", "a")
	for name, c := range map[string]struct {
		cond Cond
		rec  Record
		keep bool
	}{
		"a deny on created_by drops mine":              {CondUnless(CondAll(), me), Record{"created_by": "me"}, false},
		"and keeps another's":                          {CondUnless(CondAll(), me), Record{"created_by": "you"}, true},
		"a NULL created_by is denied":                  {CondUnless(CondAll(), me), Record{"created_by": nil}, false},
		"a missing key is denied":                      {CondUnless(CondAll(), me), Record{}, false},
		"an OR deny, both false, keeps":                {CondUnless(CondAll(), CondAny(me, a)), Record{"created_by": "you", "team": "b"}, true},
		"an OR deny, one NULL and one false, denies":   {CondUnless(CondAll(), CondAny(me, a)), Record{"created_by": "you"}, false},
		"an OR deny, one true and one NULL, denies":    {CondUnless(CondAll(), CondAny(me, a)), Record{"team": "a"}, false},
		"an OR deny, the first true, denies":           {CondUnless(CondAll(), CondAny(me, a)), Record{"created_by": "me", "team": "b"}, false},
		"an AND deny, one false and one NULL, keeps":   {CondUnless(CondAll(), CondAll(me, a)), Record{"created_by": "you"}, true},
		"an AND deny, one true and one NULL, denies":   {CondUnless(CondAll(), CondAll(me, a)), Record{"created_by": "me"}, false},
		"the allow side must hold":                     {CondUnless(a, me), Record{"created_by": "you", "team": "b"}, false},
		"the allow side on a NULL matches nothing":     {CondUnless(a, me), Record{"created_by": "you"}, false},
		"an allow that holds and a deny that does not": {CondUnless(a, me), Record{"created_by": "you", "team": "a"}, true},
		"an empty deny Any denies nothing, NULL too":   {CondUnless(CondAll(), CondAny()), Record{}, true},
		"an empty deny All denies everything":          {CondUnless(CondAll(), CondAll()), Record{"created_by": "you"}, false},
		"an empty In in a deny is false, NULL too":     {CondUnless(CondAll(), CondIn("team")), Record{}, true},
		"an Unless inside an Any, allow side":          {CondAny(CondUnless(a, me), CondEq("team", "b")), Record{"team": "a", "created_by": "you"}, true},
		"an Unless on the allow side of an Unless":     {CondUnless(CondUnless(a, me), CondEq("team", "b")), Record{"team": "a", "created_by": "you"}, true},
	} {
		fs, err := d.Scope([]Cond{c.cond})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := Matches(nil, fs, c.rec); err != nil || got != c.keep {
			t.Errorf("%s: kept %v (%v), want %v", name, got, err, c.keep)
		}
	}
}

func TestUnlessRefusesAnExistsOrAnUnlessOnTheDenySideAndCountsBothSides(t *testing.T) {
	d := treeApp()
	a, b := CondEq("team", "a"), CondEq("team", "b")
	many := func(n int) []Cond { return slicesOf(n, a) }
	for name, c := range map[string]struct {
		cond  Cond
		fails string
	}{
		"an Exists in the allow side":        {CondUnless(CondExists("share", "doc_id"), a), ""},
		"an Exists in a deny":                {CondUnless(a, CondExists("share", "doc_id")), "deny side"},
		"an Exists deep in a deny":           {CondUnless(a, CondAny(b, CondAll(CondExists("share", "doc_id")))), "deny side"},
		"an Unless in a deny":                {CondUnless(a, CondUnless(a, b)), "deny side"},
		"an Unless deep in a deny":           {CondUnless(a, CondAny(CondUnless(a, b))), "deny side"},
		"an Unless in the allow of a deny":   {CondUnless(a, CondAll(a, CondUnless(a, b))), "deny side"},
		"the side is left after the deny":    {CondAll(CondUnless(a, b), CondExists("share", "doc_id")), ""},
		"nodes at the bound, in the deny":    {CondUnless(a, CondAny(many(MaxScopeNodes-3)...)), ""},
		"nodes over the bound, in the deny":  {CondUnless(a, CondAny(many(MaxScopeNodes-2)...)), "more than"},
		"nodes over the bound, in the allow": {CondUnless(CondAny(many(MaxScopeNodes-2)...), a), "more than"},
		"depth: the Unless is a level":       {CondUnless(nest(MaxScopeDepth), a), "deeper"},
		"depth in a deny":                    {CondUnless(a, nest(MaxScopeDepth)), "deeper"},
		"depth at the bound":                 {CondUnless(nest(MaxScopeDepth-1), nest(MaxScopeDepth-1)), ""},
		"a name that is no field, in a deny": {CondUnless(a, CondEq("nope", 1)), "not a field"},
		"exists over the bound counts allow": {CondUnless(CondAny(slicesOf(MaxScopeExists+1, CondExists("share", "doc_id"))...), a), "Exists"},
	} {
		_, err := d.Scope([]Cond{c.cond})
		switch {
		case c.fails == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.fails != "" && (err == nil || !strings.Contains(err.Error(), c.fails)):
			t.Errorf("%s: error %v, want one with %q", name, err, c.fails)
		}
	}
}
