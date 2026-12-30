// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"os"
	"path"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/agentum-cloud/z0"
)

func session() z0.Session {
	return z0.Session{
		Cookie: "__Host-z0_session",
		Verify: func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken },
		Login:  "/login",
	}
}

func asValue(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The shape of the page config is pinned twice: this file is read by the TypeScript side too (web/src/config.test.ts, `satisfies UIConfig`),
// so a field one side adds or drops fails a gate on the other. Here the file is read into the Go types, refusing a member they do not have,
// and written back: it must be the same document.
func TestTheGoConfigIsTheGoldenFile(t *testing.T) {
	t.Parallel()
	golden, err := os.ReadFile("testdata/config.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var c config
	dec := json.NewDecoder(bytes.NewReader(golden))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("the golden config has a member the Go side does not: %v", err)
	}
	again, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asValue(t, again), asValue(t, golden)) {
		t.Fatalf("the Go side writes a different document from the golden file:\n%s\n%s", again, golden)
	}
}

func TestAnApplicationThatDeclaresNothingGetsOneEntryPerResourceAndNeverANull(t *testing.T) {
	t.Parallel()
	u, err := New([]z0.Interface{UITheme{}, ownRow{}, moduleRow{}}, WithSession(session()), WithSystem(moduleRow{}))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := marshalConfig(u.config)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(doc, []byte("null")) || bytes.Contains(doc, []byte("logout")) {
		t.Fatalf("the config holds a null, or a logout nobody gave: %s", doc)
	}
	var c config
	if err := json.Unmarshal(doc, &c); err != nil {
		t.Fatal(err)
	}
	want := resourceConfig{Link: linkConfig{Path: "/own_rows", Label: "Own rows", One: "own row"}, Columns: []string{}, Groups: []groupConfig{}, Lines: []linesConfig{}, Widgets: map[string]string{}}
	if c.Version != 1 || c.Prefix != "/app" || c.API != "/app/api" || !reflect.DeepEqual(c.Resources, map[string]resourceConfig{"own_row": want}) || c.Empty {
		t.Fatalf("the config is %s", doc)
	}
	if u, err := New([]z0.Interface{UITheme{}}, WithSession(session())); err != nil || !u.config.Empty {
		t.Errorf("an application with no resource of its own is not said to be empty: %v", err)
	}
	// Include every preloaded module alongside the entry and stylesheet.
	var assets []string
	for url := range u.bundle.paths {
		if ext := path.Ext(url); ext == ".js" || ext == ".css" {
			if !strings.Contains(u.bundle.page, `"`+url+`"`) {
				t.Errorf("the embedded page does not name %q", url)
			}
			assets = append(assets, url)
		}
	}
	slices.Sort(assets)
	if !slices.Contains(assets, u.bundle.entry) || !slices.ContainsFunc(assets, func(s string) bool { return path.Ext(s) == ".css" }) || !slices.Equal(c.Assets, assets) {
		t.Fatalf("the assets are %v, want the entry, its modules and stylesheet %v", c.Assets, assets)
	}
}

// What an application declares (a label, a title, a group) is text of any kind: whatever it holds, the config stays one JSON value inside its
// element and the page has no second element, comment or line terminator from it.
func TestAHostileStringInTheConfigStaysDataInItsElement(t *testing.T) {
	t.Parallel()
	u, err := New([]z0.Interface{UITheme{}}, WithSession(session()))
	if err != nil {
		t.Fatal(err)
	}
	hostile := "</script><script>alert(1)</script><!-- &amp;     <img onerror=x>"
	c := newConfig("/app")
	c.Labels = map[string]string{hostile: hostile}
	c.Pages = []pageConfig{{Path: "/x", Title: hostile}}
	u.config = c
	rec := httptest.NewRecorder()
	u.serve(rec, httptest.NewRequest("GET", "/app", nil), nil, nil, nil)
	body := rec.Body.String()
	start := strings.Index(body, slotOpen)
	if start < 0 {
		t.Fatalf("no config element:\n%s", body)
	}
	start += strings.IndexByte(body[start:], '>') + 1
	end := strings.Index(body[start:], slotClose)
	if end < 0 {
		t.Fatalf("the config element is not closed:\n%s", body)
	}
	inside := body[start : start+end]
	if strings.ContainsAny(inside, "<>&  ") {
		t.Errorf("the config holds a character that can end or open markup: %q", inside)
	}
	var got config
	if err := json.Unmarshal([]byte(inside), &got); err != nil {
		t.Fatalf("the config is not one JSON value: %v\n%s", err, inside)
	}
	if got.Labels[hostile] != hostile || got.Pages[0].Title != hostile {
		t.Errorf("the strings did not come back as written: %+v", got)
	}
	if n := strings.Count(body, slotClose); n != strings.Count(u.page.before+u.page.after, slotClose) {
		t.Errorf("the page holds %d closing script tags, the template %d", n, strings.Count(u.page.before+u.page.after, slotClose))
	}
}

func TestNewRefusesWhatCannotWork(t *testing.T) {
	t.Parallel()
	schemas := []z0.Interface{UITheme{}}
	cases := []struct {
		name    string
		schemas []z0.Interface
		opts    []Option
		want    string
	}{
		{"no session", schemas, nil, "WithSession is required"},
		{"a session without a login", schemas, []Option{WithSession(z0.Session{Cookie: "__Host-s", Verify: session().Verify})}, "WithSession is required"},
		{"a prefix that is not clean", schemas, []Option{WithSession(session()), WithPrefix("/app/")}, "must be a clean path"},
		{"a prefix of a query", schemas, []Option{WithSession(session()), WithPrefix("/a?b")}, "must be a clean path"},
		{"a prefix with a space", schemas, []Option{WithSession(session()), WithPrefix("/my app")}, "must be a clean path"},
		{"a prefix with a quote", schemas, []Option{WithSession(session()), WithPrefix(`/a"b`)}, "must be a clean path"},
		{"a prefix with a tag", schemas, []Option{WithSession(session()), WithPrefix("/a<b")}, "must be a clean path"},
		{"a prefix with a control byte", schemas, []Option{WithSession(session()), WithPrefix("/a\x00b")}, "must be a clean path"},
		{"a prefix with a newline", schemas, []Option{WithSession(session()), WithPrefix("/a\nb")}, "must be a clean path"},
		{"a prefix that is not ASCII", schemas, []Option{WithSession(session()), WithPrefix("/ứng-dụng")}, "must be a clean path"},
		{"a prefix with a backslash", schemas, []Option{WithSession(session()), WithPrefix(`/a\b`)}, "must be a clean path"},
		{"a prefix with an empty segment", schemas, []Option{WithSession(session()), WithPrefix("/a//b")}, "must be a clean path"},
		{"a prefix with a dot segment", schemas, []Option{WithSession(session()), WithPrefix("/a/../b")}, "must be a clean path"},
		{"the prefix is the place of the files", schemas, []Option{WithSession(session()), WithPrefix(assetsPrefix)}, "where the files of the bundle are served"},
		{"the prefix is under the place of the files", schemas, []Option{WithSession(session()), WithPrefix(assetsPrefix + "/x")}, "where the files of the bundle are served"},
		{"a nil schema", []z0.Interface{UITheme{}, nil}, []Option{WithSession(session())}, "schemas[1] is nil"},
		{"a schema twice", []z0.Interface{UITheme{}, UITheme{}}, []Option{WithSession(session())}, `two schemas are the resource "ui_theme"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u, err := New(c.schemas, c.opts...)
			if err == nil || u != nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("New = %v, %v; want an error with %q", u, err, c.want)
			}
		})
	}
}

// A prefix is the same text in the config and in the URL the browser asks: slash-separated segments of RFC 3986 pchar, with no escape.
func TestNewTakesAPrefixOfPlainSegments(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"/app", "/console", "/a/b", "/my-app_v1.0~x", "/a:b@c", "/a+b,c;d=e", "/(a)!$&'*"} {
		u, err := New([]z0.Interface{UITheme{}}, WithSession(session()), WithPrefix(p))
		if err != nil || u.prefix != p {
			t.Errorf("New with the prefix %q = %v", p, err)
		}
	}
}

// The same list is read by the TypeScript side (web/src/config.test.ts, for `prefix` and `logout`): what one side takes the other takes, and
// what one side refuses the other refuses.
func TestCleanPrefixAgreesWithTheSharedListOfPaths(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/paths.json")
	if err != nil {
		t.Fatal(err)
	}
	var list struct{ Clean, Refused []string }
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Clean) == 0 || len(list.Refused) == 0 {
		t.Fatalf("the shared list is empty: %+v", list)
	}
	for _, p := range list.Clean {
		if !cleanPrefix(p) {
			t.Errorf("cleanPrefix refused %q", p)
		}
	}
	for _, p := range list.Refused {
		if cleanPrefix(p) {
			t.Errorf("cleanPrefix accepted %q", p)
		}
	}
}

func TestNewNamesEveryFault(t *testing.T) {
	t.Parallel()
	_, err := New([]z0.Interface{nil}, WithPrefix("/"))
	for _, want := range []string{"WithSession is required", "must be a clean path", "schemas[0] is nil"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("New: %v; want it to name %q", err, want)
		}
	}
}

func TestABundleIsReadFromItsManifestAndNothingElseIsServed(t *testing.T) {
	t.Parallel()
	page := []byte(`<html lang="__Z0_LANG__"><script nonce="__Z0_NONCE__"></script><script type="application/json" id="z0-ui">{}</script></html>`)
	good := fstest.MapFS{
		"manifest.json": {Data: []byte(`{"index.html":{"file":"a-1.js","css":["a-1.css"],"assets":["f-1.woff2"],"isEntry":true},"x.ts":{"file":"x-1.js"}}`)},
		"index.html":    {Data: page},
		"a-1.js":        {Data: []byte("1")}, "a-1.css": {Data: []byte("2")}, "f-1.woff2": {Data: []byte("3")}, "x-1.js": {Data: []byte("4")},
		"left-over.js": {Data: []byte("5")}, "assets/a.js": {Data: []byte("6")},
	}
	b, err := loadBundle(good)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"/app-assets/a-1.js": "a-1.js", "/app-assets/a-1.css": "a-1.css", "/app-assets/f-1.woff2": "f-1.woff2", "/app-assets/x-1.js": "x-1.js"}
	if !reflect.DeepEqual(b.paths, want) || b.entry != "/app-assets/a-1.js" {
		t.Fatalf("paths = %v, the entry %q", b.paths, b.entry)
	}

	with := func(name string, f *fstest.MapFile) fstest.MapFS {
		m := fstest.MapFS{}
		for k, v := range good {
			m[k] = v
		}
		if f == nil {
			delete(m, name)
		} else {
			m[name] = f
		}
		return m
	}
	// the notices file is there, so only the rule that a manifest may not name it can refuse this bundle
	naming := with("manifest.json", &fstest.MapFile{Data: []byte(`{"e":{"file":"a-1.js","isEntry":true,"assets":["` + noticesName + `"]}}`)})
	naming[noticesName] = &fstest.MapFile{Data: []byte("licences")}
	bad := map[string]fstest.MapFS{
		"no manifest":            with("manifest.json", nil),
		"a manifest of nothing":  with("manifest.json", &fstest.MapFile{Data: []byte(`{}`)}),
		"a manifest of no JSON":  with("manifest.json", &fstest.MapFile{Data: []byte(`nope`)}),
		"a manifest of no entry": with("manifest.json", &fstest.MapFile{Data: []byte(`{"index.html":{"file":"a-1.js"}}`)}),
		"an entry of no script":  with("manifest.json", &fstest.MapFile{Data: []byte(`{"index.html":{"file":"a-1.css","isEntry":true}}`)}),
		"two entries":            with("manifest.json", &fstest.MapFile{Data: []byte(`{"a":{"file":"a-1.js","isEntry":true},"b":{"file":"x-1.js","isEntry":true}}`)}),
		"a file that is missing": with("a-1.css", nil),
		"a file in a folder":     with("manifest.json", &fstest.MapFile{Data: []byte(`{"e":{"file":"assets/a.js","isEntry":true}}`)}),
		"a file that climbs":     with("manifest.json", &fstest.MapFile{Data: []byte(`{"e":{"file":"../a.js","isEntry":true}}`)}),
		"the page as a file":     with("manifest.json", &fstest.MapFile{Data: []byte(`{"e":{"file":"a-1.js","isEntry":true,"assets":["index.html"]}}`)}),
		"the manifest as a file": with("manifest.json", &fstest.MapFile{Data: []byte(`{"e":{"file":"a-1.js","isEntry":true,"assets":["manifest.json"]}}`)}),
		"the notices as a file":  naming,
	}
	withNotices, err := loadBundle(with(noticesName, &fstest.MapFile{Data: []byte("licences")}))
	if err != nil || !withNotices.notices || !reflect.DeepEqual(withNotices.paths, want) {
		t.Errorf("a bundle with the notices: %+v, %v", withNotices, err)
	}
	if b.notices {
		t.Error("a bundle without the notices file serves them")
	}
	for name, fsys := range bad {
		if b, err := loadBundle(fsys); err == nil {
			t.Errorf("%s: loadBundle accepted it: %v", name, b.paths)
		}
	}
}

func TestThePageIsCutAtTheEmptyConfigAndMustHoldTheMarks(t *testing.T) {
	t.Parallel()
	const slot = `<script type="application/json" id="z0-ui" nonce="__Z0_NONCE__">{}</script>`
	const html = `<html lang="__Z0_LANG__" class="__Z0_MODE__"><meta content="__Z0_SCHEME__">`
	p, err := newPageTemplate(html + slot + `</html>`)
	if err != nil || p.before != html+`<script type="application/json" id="z0-ui" nonce="__Z0_NONCE__">` || p.after != `</script></html>` {
		t.Fatalf("the cut is %q, %q, %v", p.before, p.after, err)
	}
	if _, err := p.withLinks("<link>"); err == nil {
		t.Error("a page with no head to put the links in was accepted")
	}
	for name, html := range map[string]string{
		"nothing":             "",
		"no element":          html + `<i nonce="__Z0_NONCE__"></i></html>`,
		"not empty":           html + `<script type="application/json" id="z0-ui" nonce="__Z0_NONCE__">{"a":1}</script></html>`,
		"not closed":          html + `<script type="application/json" id="z0-ui" nonce="__Z0_NONCE__">{}`,
		"no nonce mark":       html + `<script type="application/json" id="z0-ui">{}</script></html>`,
		"no language mark":    strings.Replace(html, langMark, "en", 1) + slot + `</html>`,
		"no mode mark":        strings.Replace(html, modeMark, "", 1) + slot + `</html>`,
		"no scheme mark":      strings.Replace(html, schemeMark, "light", 1) + slot + `</html>`,
		"the tag is not shut": html + `<i nonce="__Z0_NONCE__"></i><script type="application/json" id="z0-ui"`,
	} {
		if _, err := newPageTemplate(html); err == nil {
			t.Errorf("%s: the page was accepted", name)
		}
	}
}

// The documents a page leads to are of the z0 that the program was built with: a tag, a commit, or none for a checkout.
func TestTheReleaseOfAProgram(t *testing.T) {
	t.Parallel()
	const z0s = "github.com/agentum-cloud/z0"
	for want, m := range map[string]*debug.Module{
		"v0.9.0":       {Path: z0s, Version: "v0.9.0"},
		"v0.10.0-rc.1": {Path: z0s, Version: "v0.10.0-rc.1"},
		"d12755b36a3e": {Path: z0s, Version: "v0.9.1-0.20261228031102-d12755b36a3e"},
	} {
		if got := releaseOf(&debug.BuildInfo{Deps: []*debug.Module{{Path: z0s + "/contrib/ui", Version: "v0.1.0"}, m}}); got != want {
			t.Errorf("%s: %q, want %q", m.Version, got, want)
		}
	}
	for _, m := range []*debug.Module{{Path: z0s, Version: "v0.9.0", Replace: &debug.Module{Path: "../.."}}, {Path: z0s, Version: "(devel)"}, {Path: z0s, Version: "v0.9.0+dirty"}, {Path: z0s + "/contrib/audit", Version: "v0.9.0"}} {
		if got := releaseOf(&debug.BuildInfo{Deps: []*debug.Module{m}}); got != "" {
			t.Errorf("%+v: %q, want none", m, got)
		}
	}
}

// Person acts, and Clerk is a type of an application that embeds it.
type Person struct{ z0.Schema }

func (Person) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(10)} }
func (Person) Actor() bool        { return true }

type Clerk struct{ Person }

// What the module of the sign-in declares is known by the package of whoever acts, also where the application embeds the type. What the program itself declares is
// its own, and without somebody who acts there is no such module.
func TestTheResourcesOfTheSignInAreKnownByTheirPackage(t *testing.T) {
	t.Parallel()
	const here = "github.com/agentum-cloud/z0/contrib/ui"
	for name, c := range map[string]struct {
		program string
		schemas []z0.Interface
		want    []string
	}{
		"another program":             {"example.com/shop", []z0.Interface{Person{}, ownRow{}}, []string{"own_row", "person"}},
		"by a pointer":                {"example.com/shop", []z0.Interface{&Person{}, &ownRow{}}, []string{"own_row", "person"}},
		"a type that embeds":          {"example.com/shop", []z0.Interface{Clerk{}, ownRow{}}, []string{"clerk", "own_row"}},
		"a name that only begins so":  {here[:len(here)-1], []z0.Interface{Person{}}, []string{"person"}},
		"nobody who acts":             {"example.com/shop", []z0.Interface{ownRow{}}, nil},
		"the program itself":          {here, []z0.Interface{Person{}, ownRow{}}, nil},
		"a package of the program":    {"github.com/agentum-cloud/z0", []z0.Interface{Person{}, ownRow{}}, nil},
		"a program nobody knows":      {"", []z0.Interface{Person{}, ownRow{}}, nil},
		"a program of files, no more": {"command-line-arguments", []z0.Interface{Person{}, ownRow{}}, nil},
	} {
		if got := slices.Sorted(maps.Keys(signInOf(c.schemas, c.program))); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
