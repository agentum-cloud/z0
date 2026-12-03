// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"maps"
	"testing"

	"github.com/agentum-cloud/z0"
)

var allActions = []string{"read", "get", "list", "create", "update", "patch", "delete", "restore"}

func sys(name string) Field { return Field{Name: name, Kind: "string", System: true} }

// The clients rows: a person or an agent registers a client whose ceiling is agent or service and serves their own; a service, a request
// with no sign-in and another owner's client get nothing; a trusted client or one with a person ceiling is not changed by its owner.
func TestTemplateTheClientsRowsServeTheOwner(t *testing.T) {
	cat := tplCatalogue()
	f := func(n, k string) Field { return Field{Name: n, Kind: k} }
	cat["oauth_client"] = Resource{Name: "oauth_client", Actions: allActions, Fields: map[string]Field{
		"created_by": sys("created_by"), "id": {Name: "id", Kind: "ref", System: true}, "owner": f("owner", "string"),
		"kind_ceiling": {Name: "kind_ceiling", Kind: "string", Enum: []string{"person", "agent", "service"}}, "trusted": f("trusted", "bool"), "name": f("name", "string"),
		"redirect_uris": f("redirect_uris", "string"), "allowed_scopes": f("allowed_scopes", "string"),
		"token_endpoint_auth_method": f("token_endpoint_auth_method", "string"), "pkce_required": f("pkce_required", "bool"), "secret": f("secret", "string")}}
	d, _ := expandDoc(t, prov("clients", nil), prov("person-only", nil))
	own := map[string]any{"owner": "ann", "kind_ceiling": "agent", "trusted": false, "name": "a"}
	with := func(kv ...any) map[string]any {
		n := maps.Clone(own)
		for i := 0; i < len(kv); i += 2 {
			n[kv[i].(string)] = kv[i+1]
		}
		return n
	}
	for name, c := range map[string]struct {
		op      z0.Op
		kind    z0.Kind
		actor   string
		rec, nw map[string]any
		want    bool
	}{
		"a person registers an agent client":        {z0.OpCreate, z0.KindPerson, "ann", own, own, true},
		"an agent registers a service client":       {z0.OpCreate, z0.KindAgent, "ann", with("kind_ceiling", "service"), nil, true},
		"a person registers a person-ceiling":       {z0.OpCreate, z0.KindPerson, "ann", with("kind_ceiling", "person"), nil, false},
		"a service registers":                       {z0.OpCreate, z0.KindService, "svc", own, nil, false},
		"no sign-in registers":                      {z0.OpCreate, "", "", own, nil, false},
		"the owner gets":                            {z0.OpGet, z0.KindPerson, "ann", own, nil, true},
		"the owner lists, a trusted one too":        {z0.OpList, z0.KindPerson, "ann", with("trusted", true), nil, true},
		"another owner gets":                        {z0.OpGet, z0.KindPerson, "bob", own, nil, false},
		"the owner renames":                         {z0.OpPatch, z0.KindPerson, "ann", own, with("name", "b"), true},
		"an agent owner renames":                    {z0.OpPatch, z0.KindAgent, "ann", own, with("name", "b"), true},
		"another owner renames":                     {z0.OpPatch, z0.KindPerson, "bob", own, with("name", "b"), false},
		"a service owner renames":                   {z0.OpPatch, z0.KindService, "ann", own, with("name", "b"), false},
		"the owner changes the owner":               {z0.OpPatch, z0.KindPerson, "ann", own, with("owner", "bob"), false},
		"the owner changes a trusted client":        {z0.OpPatch, z0.KindPerson, "ann", with("trusted", true), with("trusted", true, "name", "b"), false},
		"the owner changes a person-ceiling client": {z0.OpPatch, z0.KindPerson, "ann", with("kind_ceiling", "person"), with("kind_ceiling", "person", "name", "b"), false},
		"the owner deletes":                         {z0.OpDelete, z0.KindPerson, "ann", own, nil, true},
		"another owner deletes":                     {z0.OpDelete, z0.KindPerson, "bob", own, nil, false},
		"the owner restores":                        {z0.OpRestore, z0.KindPerson, "ann", own, nil, false},
	} {
		req := z0.Request{Resource: "oauth_client", Op: c.op, Actor: c.actor, Kind: c.kind, Old: c.rec, New: c.nw}
		if got := evalTpl(t, d, cat, req, Credential{Held: c.actor != "", Kind: "access"}, c.rec); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// The consent rows: a person consents for themselves, an agent for itself; never for another user, never a service or a request with no
// sign-in, never a change of a grant (the provider writes it). A person lists, reads and ends their own grants (the connected applications),
// never another's, and no agent, service or request with no sign-in does.
func TestTemplateTheConsentRowsGiveTheGrantToTheSessionUserOnly(t *testing.T) {
	cat := tplCatalogue()
	cat["oauth_grant"] = Resource{Name: "oauth_grant", Actions: allActions, Fields: map[string]Field{
		"created_by": sys("created_by"), "id": {Name: "id", Kind: "ref", System: true}, "actor": {Name: "actor", Kind: "string"}}}
	d, _ := expandDoc(t, prov("consent", nil), prov("person-only", nil))
	for name, c := range map[string]struct {
		op    z0.Op
		kind  z0.Kind
		actor string
		giver string
		want  bool
	}{
		"a person for themselves":  {z0.OpCreate, z0.KindPerson, "ann", "ann", true},
		"an agent for itself":      {z0.OpCreate, z0.KindAgent, "ann", "ann", true},
		"a person for another":     {z0.OpCreate, z0.KindPerson, "ann", "bob", false},
		"an agent for another":     {z0.OpCreate, z0.KindAgent, "ann", "bob", false},
		"a service":                {z0.OpCreate, z0.KindService, "svc", "svc", false},
		"the system":               {z0.OpCreate, z0.KindSystem, "sys", "sys", false},
		"no sign-in":               {z0.OpCreate, "", "", "", false},
		"a person ends their own":  {z0.OpDelete, z0.KindPerson, "ann", "ann", true},
		"a person ends another's":  {z0.OpDelete, z0.KindPerson, "ann", "bob", false},
		"an agent ends its own":    {z0.OpDelete, z0.KindAgent, "ann", "ann", false},
		"a service ends its own":   {z0.OpDelete, z0.KindService, "svc", "svc", false},
		"no sign-in ends":          {z0.OpDelete, "", "", "ann", false},
		"a person lists their own": {z0.OpList, z0.KindPerson, "ann", "ann", true},
		"a person gets their own":  {z0.OpGet, z0.KindPerson, "ann", "ann", true},
		"a person gets another's":  {z0.OpGet, z0.KindPerson, "ann", "bob", false},
		"an agent lists":           {z0.OpList, z0.KindAgent, "ann", "ann", false},
		"a service gets":           {z0.OpGet, z0.KindService, "svc", "svc", false},
		"a person updates":         {z0.OpUpdate, z0.KindPerson, "ann", "ann", false},
		"a person patches":         {z0.OpPatch, z0.KindPerson, "ann", "ann", false},
		"a person restores":        {z0.OpRestore, z0.KindPerson, "ann", "ann", false},
	} {
		req := z0.Request{Resource: "oauth_grant", Op: c.op, Actor: c.actor, Kind: c.kind}
		if got := evalTpl(t, d, cat, req, Credential{Held: c.actor != "", Kind: "session"}, map[string]any{"actor": c.giver}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
