// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// 18.58 phase 1: z0.Plugin and WithPlugin. Every test runs the command ddl, which needs no database: it reads the declarations and the
// options as New does.

// ddlOf is the ddl command over schemas and opts: its exit code, its output and its error text.
func ddlOf(schemas []Interface, opts ...Option) (code int, out, errText string) {
	var o, e syncBuffer
	code = run(context.Background(), []string{"ddl"}, envOf(), nil, &o, &e, schemas, opts...)
	return code, o.String(), e.String()
}

// The handle WithPlugin returns writes as the plugin: it names it and carries the mark an app accepts. A name that is empty, twice, `z0`, in
// upper case or under the prefix z0_ is exit 2; a name with an underline is the handler's own rule, which a plugin keeps.
func TestAPluginIsOneHandler(t *testing.T) {
	t.Parallel()
	h, o := WithPlugin(Plugin{Name: "mod", Handler: Handler{Name: "ignored"}})
	if h.Name != "mod" || h.mark == nil || h.mark.Name != "mod" {
		t.Errorf("the handle of the plugin mod: name %q, mark %v, want mod", h.Name, h.mark)
	}
	if c := newConfig([]Option{o}); len(c.marks) != 3 || c.marks[0].Name != "mod" { // the plugin's, then core's z0_flow and z0_retention
		t.Errorf("the marks of an app with the plugin mod: %d", len(c.marks))
	}
	plug := func(name string) Option { _, o := WithPlugin(Plugin{Name: name}); return o }
	for name, opts := range map[string][]Option{
		"empty":     {plug("")},
		"twice":     {plug("mod"), plug("mod")},
		"z0":        {plug("z0")},
		"z0 prefix": {plug("z0_x")},
		"upper":     {plug("Ab")},
	} {
		if code, _, e := ddlOf([]Interface{Scrap{}}, opts...); code != 2 || !strings.Contains(e, "WithHandler") {
			t.Errorf("%s: ddl exits %d: %q, want 2", name, code, e)
		}
	}
	if code, _, e := ddlOf([]Interface{Scrap{}}, plug("a_b")); code != 0 {
		t.Errorf("the name a_b: ddl exits %d: %q, want 0 (the handler's own rule)", code, e)
	}
	// a plugin with no Func has no outbox: the ddl is the app's own
	_, plain, _ := ddlOf([]Interface{Scrap{}})
	if _, with, _ := ddlOf([]Interface{Scrap{}}, plug("mod")); with != plain {
		t.Error("a plugin with no Func changed the ddl: it must make no z0_outbox")
	}
}

// A plugin's schemas join the app's: after them, before core's; an app type that embeds a plugin's type, or is the same type, replaces it; any
// other clash is today's error.
func TestAPluginsSchemasJoinTheApps(t *testing.T) {
	t.Parallel()
	_, o := WithPlugin(Plugin{Name: "mod", Schemas: []Interface{Tidbit{}}})
	rs, err := newConfig([]Option{o}).resources([]Interface{Scrap{}})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rs {
		names = append(names, r.Name)
	}
	if i, j, k := slices.Index(names, "scrap"), slices.Index(names, "tidbit"), slices.Index(names, "outbox_message"); i != 0 || j != 1 || k != 2 { // core's own: the outbox's, then the decisions
		t.Errorf("the resources %v: want the app's, the plugin's, core's", names)
	}
	if code, out, e := ddlOf([]Interface{Scrap{}}, o); code != 0 || !strings.Contains(out, `"tidbits"`) {
		t.Errorf("a plugin's schema served unlisted: exit %d %q", code, e)
	}

	type base = Tidbit
	type Tidbit struct{ base } // the app's own Tidbit embeds the plugin's: the plugin's is dropped, the app's is served once
	code, out, e := ddlOf([]Interface{Tidbit{}}, o)
	if code != 0 || strings.Count(out, `CREATE TABLE "tidbits"`) != 1 {
		t.Errorf("an app type that embeds the plugin's: exit %d, %d tables, %q", code, strings.Count(out, `CREATE TABLE "tidbits"`), e)
	}
	code, out, e = ddlOf([]Interface{base{}}, o)
	if code != 0 || strings.Count(out, `CREATE TABLE "tidbits"`) != 1 { // the same type: the app's list replaces the plugin's, no second declaration (G7 review M1)
		t.Errorf("the same type listed by the app and by the plugin: exit %d, %d tables, %q, want the one resource", code, strings.Count(out, `CREATE TABLE "tidbits"`), e)
	}
}

// The settings of a plugin are under its name: a key is `<Name>.area.name`; core's keys are not the plugin's and an app's own go through no plugin.
func TestAPluginSettingIsUnderItsName(t *testing.T) {
	t.Parallel()
	mine := &Setting[int]{Key: "mod.api.max", Default: 5, Min: 1, Max: 9}
	foreign := &Setting[int]{Key: "other.api.max", Default: 5, Min: 1, Max: 9}
	plug := func(ss ...AnySetting) Option { _, o := WithPlugin(Plugin{Name: "mod", Settings: ss}); return o }
	if code, _, e := ddlOf([]Interface{Scrap{}}, plug(mine)); code != 0 {
		t.Errorf("a key under the plugin's name: exit %d %q", code, e)
	}
	code, _, e := ddlOf([]Interface{Scrap{}}, plug(mine, foreign))
	if code != 2 || !strings.Contains(e, "other.api.max") || !strings.Contains(e, `"mod"`) {
		t.Errorf("a key under another name: exit %d %q, want 2 naming the key and the plugin", code, e)
	}
}

// A plugin field that would be ignored is refused at New, exit 2 (18.58 F1, F4): half an owner pair, a Session with no Pages, a second Storage.
func TestAPluginFieldThatWouldBeIgnoredIsRefused(t *testing.T) {
	t.Parallel()
	verify := func(context.Context, string) (Principal, error) { return Principal{}, ErrInvalidToken }
	key := func(o string) (string, error) { return o, nil }
	resolve := func(Tx, string) (string, error) { return "", nil }
	st := func() Plugin { return Plugin{Name: "st", Storage: &fakeStorage{}} }
	second := st()
	second.Name = "st2"
	for name, tc := range map[string]struct {
		opts []Option
		want string
	}{
		"OwnerKey alone":           {[]Option{plugOpt(Plugin{Name: "mod", OwnerKey: key})}, "OwnerKey and OwnerResolve"},
		"OwnerResolve alone":       {[]Option{plugOpt(Plugin{Name: "mod", OwnerResolve: resolve})}, "OwnerKey and OwnerResolve"},
		"Session.Verify, no Pages": {[]Option{plugOpt(Plugin{Name: "mod", Session: Session{Verify: verify}})}, "Session is given with no Pages"},
		"Session.Cookie, no Pages": {[]Option{plugOpt(Plugin{Name: "mod", Session: Session{Cookie: "__Host-s"}})}, "Session is given with no Pages"},
		"Session.Login, no Pages":  {[]Option{plugOpt(Plugin{Name: "mod", Session: Session{Login: "/login"}})}, "Session is given with no Pages"},
		"a second Storage":         {[]Option{plugOpt(st()), plugOpt(second)}, "Storage"},
	} {
		if code, _, e := ddlOf([]Interface{Scrap{}}, tc.opts...); code != 2 || !strings.Contains(e, tc.want) {
			t.Errorf("%s: ddl exits %d: %q, want 2 naming %q", name, code, e, tc.want)
		}
	}
	if code, _, e := ddlOf([]Interface{Scrap{}}, plugOpt(Plugin{Name: "mod", OwnerKey: key, OwnerResolve: resolve}), plugOpt(st())); code != 0 {
		t.Errorf("the pair, and one Storage: exit %d %q, want 0", code, e)
	}
}

// plugOpt is the Option of WithPlugin.
func plugOpt(p Plugin) Option { _, o := WithPlugin(p); return o }

// fakeStorage is a Storage that keeps nothing.
type fakeStorage struct{ Storage }
