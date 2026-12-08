// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// 15.7 S18, the laws of Z0laws StepUp (L3) on the table's answer: a refusal `forbidden` of a token with a non-empty amr is asked again,
// one fact changed at a time (amr `pwd otp mfa`, then age 0, then both); the first that allows names the 401 challenge.
func TestStepUpReask(t *testing.T) {
	cat := AppOf([]model.Resource{{Name: "item", Plural: "items", Fields: []model.Field{{Name: "title", Type: model.String, Optional: true}}}})
	table := func(rows string) *Plan {
		t.Helper()
		p := PlanOf(cat, "item", []byte(`{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[`+rows+`]}`))
		if p.Closed != "" {
			t.Fatal(p.Closed)
		}
		return p
	}
	allowAll := `{"key":"all","then":{"effect":"allow"}}`
	needMFA := table(`{"key":"mfa","when":{"field":"$request.amr","lacks":"mfa"},"then":{"effect":"deny"}},` + allowAll)
	needFresh := table(`{"key":"fresh","when":{"field":"$request.auth_age","lte":300},"then":{"effect":"allow"}}`)
	needBoth := table(`{"key":"both","when":{"all":[{"field":"$request.auth_age","lte":300},{"field":"$request.amr","has":"mfa"}]},"then":{"effect":"allow"}}`)
	never := table(`{"key":"no","when":{"field":"$request.action","eq":"list"},"then":{"effect":"allow"}}`)
	now := time.Now()
	req := model.Request{Resource: "item", Op: model.OpList, Actor: "ana", Kind: "person", At: now}
	get := req
	get.Op = model.OpGet
	in := source{decision: "items", version: "v1"}
	old := now.Add(-time.Hour)
	pwd := Credential{AMR: []string{"pwd"}, AuthTime: old}
	why := func(p *Plan, r model.Request, cr Credential) *model.Why {
		t.Helper()
		d, err := p.answer(nil, in, r, cr, false)
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := model.ScopeOf(d); ok {
			return nil
		}
		return model.WhyOf(d)
	}
	// challenge_iff_lift: the challenge names what lifts the refusal, and only a lift gives one
	for name, c := range map[string]struct {
		p      *Plan
		acr    string
		maxAge int
	}{
		"amr lacks mfa": {needMFA, mfaACR, -1},
		"too old":       {needFresh, "", 0},
		"both":          {needBoth, mfaACR, 0},
	} {
		w := why(c.p, get, pwd)
		if w == nil || !w.StepUp || w.AcrValues != c.acr || w.MaxAge != c.maxAge || w.Code != model.CodeRefused {
			t.Errorf("%s: want the challenge acr %q max_age %d, got %+v", name, c.acr, c.maxAge, w)
		}
	}
	if w := why(never, get, pwd); w == nil || w.StepUp {
		t.Errorf("a refusal no login lifts: want a plain 403, got %+v", w)
	}
	// challenge_lifts: the login the challenge asks for, nothing else changed, is allowed (no loop)
	up := Credential{AMR: stepped, AuthTime: now}
	for name, p := range map[string]*Plan{"mfa": needMFA, "fresh": needFresh, "both": needBoth} {
		if w := why(p, get, up); w != nil {
			t.Errorf("%s: the stepped-up login is refused: %+v", name, w)
		}
	}
	// no_amr_no_challenge: a key (amr NULL) and client_credentials (amr empty) get the plain 403
	for name, cr := range map[string]Credential{"key": {}, "client_credentials": {AMR: []string{}}} {
		if w := why(needFresh, get, cr); w == nil || w.StepUp {
			t.Errorf("%s: want a plain 403, got %+v", name, w)
		}
	}
	// undetermined never challenges: a deny row NULL for this login (a key's amr) is undetermined, and so stays
	if w := why(needMFA, get, Credential{}); w == nil || w.StepUp || w.Code != model.CodeUndetermined {
		t.Errorf("undetermined: want no challenge, got %+v", w)
	}
	// reask_pure: the challenge replaces the 403 only: the row and the code are the plain answer's
	if w := why(needMFA, get, pwd); w == nil || w.Row != "mfa" || w.Decision != "items" || w.Version != "v1" {
		t.Errorf("the challenge changed the refusal: %+v", w)
	}
}
