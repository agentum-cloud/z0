// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui"
)

// built is a small build of the kind the preset of the npm package writes, with the files of more over it; a nil one takes a file away.
func built(more map[string][]byte) fstest.MapFS {
	files := fstest.MapFS{
		"manifest.json":           {Data: []byte(`{"main-1a.js":{"file":"main-1a.js","isEntry":true,"css":["style-2b.css"],"assets":["inter-3c.woff2"]},"later-4d.js":{"file":"later-4d.js"}}`)},
		"main-1a.js":              {Data: []byte("start()\n")},
		"later-4d.js":             {Data: []byte("later()\n")},
		"style-2b.css":            {Data: []byte("body{}\n")},
		"inter-3c.woff2":          {Data: []byte("font")},
		"THIRD-PARTY-NOTICES.txt": {Data: []byte("licences")},
	}
	for name, data := range more {
		if data == nil {
			delete(files, name)
		} else {
			files[name] = &fstest.MapFile{Data: data}
		}
	}
	return files
}

type menuPage struct{ Path, Title string }

// A page is in the config and first in the menu of whoever the rules allow what it needs. For anybody else its address answers 403 with the shell of any
// other address, and neither its path nor its title is in anything they are sent.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAPageIsForWhoeverHasItsNeed(t *testing.T) {
	s := newMenuSite(t, ui.Bundle(built(nil)),
		ui.Page("/billing/open", "Unpaid by customer", ui.Need("invoice_row", z0.OpList)),
		ui.Page("/intake", "Take a memo", ui.Need("memo_row", z0.OpCreate)),
		ui.Page("/desk", "Memos and orders", ui.Need("memo_row", z0.OpList), ui.Need("order_row", z0.OpCreate)),
		ui.Page("/nobody", "A note may be made by nobody", ui.Need("note_row", z0.OpCreate)),
	)
	pages := map[string]string{"/billing/open": "Unpaid by customer", "/intake": "Take a memo", "/desk": "Memos and orders", "/nobody": "A note may be made by nobody"}
	// the accountant's token holds the scopes of the lists alone, so they make nothing though the row allows it
	for who, has := range map[string][]string{"accountant": {"/billing/open"}, "clerk": {"/intake", "/desk"}} {
		body, doc := s.page(who)
		var config []menuPage
		if err := json.Unmarshal(doc["pages"], &config); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, p := range config {
			names = append(names, p.Path)
			if p.Title != pages[p.Path] {
				t.Errorf("the page %s is called %q", p.Path, p.Title)
			}
		}
		own, _ := s.menu(who)
		if !slices.Equal(names, has) || !slices.Equal(paths(own)[:len(has)], has) || own[0].Label != pages[has[0]] {
			t.Errorf("the pages of the %s are %v and their menu %v; want %v, first in the menu", who, names, own, has)
		}
		for path, title := range pages {
			a := s.do("GET", "/app"+path, "__Host-z0_session="+who, navigation)
			mine := slices.Contains(has, path)
			if want := map[bool]int{true: 200, false: 403}[mine]; a.status != want || !strings.Contains(a.body, `id="z0-ui"`) {
				t.Errorf("GET /app%s as the %s = %d; want %d with the shell", path, who, a.status, want)
			}
			if strings.Contains(a.body, `"refused":true`) == mine {
				t.Errorf("GET /app%s as the %s: the config says that it is refused: %t", path, who, mine)
			}
			if !mine && (strings.Contains(a.body, title) || strings.Contains(a.body, path) || strings.Contains(body, title) || strings.Contains(body, path)) {
				t.Errorf("what the %s is sent names the page %s, which is not theirs", who, path)
			}
		}
	}
	// what the page would read is refused by the API, whatever the page is
	if a := s.do("GET", "/app/api/invoice_rows", "__Host-z0_session=clerk", fetch); a.status != 403 {
		t.Errorf("the clerk lists the invoices: %d", a.status)
	}
	if a := s.do("GET", "/app/desk", "", navigation); a.status != 303 {
		t.Errorf("a page with no session = %d; want the login", a.status)
	}
	// an address that is no page is a screen of the router, as it always was
	if a := s.do("GET", "/app/desk/x", "__Host-z0_session=clerk", navigation); a.status != 200 {
		t.Errorf("an address under a page = %d; want 200", a.status)
	}
}

func TestAPageWithoutANeedStopsTheStart(t *testing.T) {
	t.Parallel()
	session := ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: verify, Login: "/login"})
	list := ui.Need("order_row", z0.OpList)
	for name, c := range map[string]struct {
		opts []ui.Option
		want string
	}{
		"no need":                     {[]ui.Option{ui.Page("/board", "Board")}, `"/board" has no Need`},
		"a resource nobody declared":  {[]ui.Option{ui.Page("/board", "Board", ui.Need("orders", z0.OpList))}, `"orders", which is no resource`},
		"an operation there is not":   {[]ui.Option{ui.Page("/board", "Board", ui.Need("order_row", "approve"))}, `"approve" of "order_row", which has no such operation`},
		"an operation on one record":  {[]ui.Option{ui.Page("/board", "Board", ui.Need("order_row", z0.OpPatch))}, "is asked about one record"},
		"one bad need of two":         {[]ui.Option{ui.Page("/board", "Board", list, ui.Need("nothing", z0.OpList))}, `"nothing", which is no resource`},
		"no title":                    {[]ui.Option{ui.Page("/board", " ", list)}, "has no title"},
		"a path that is not clean":    {[]ui.Option{ui.Page("board", "Board", list)}, "has no clean path"},
		"a path of another host":      {[]ui.Option{ui.Page("//evil.example", "Board", list)}, "has no clean path"},
		"the list of a resource":      {[]ui.Option{ui.Page("/order_rows", "Board", list)}, "is at or under the list /order_rows"},
		"a record of a resource":      {[]ui.Option{ui.Page("/order_rows/board", "Board", list)}, "is at or under the list /order_rows"},
		"a list of core":              {[]ui.Option{ui.Page("/decisions", "Rules", list)}, "is at or under the list /decisions"},
		"the API":                     {[]ui.Option{ui.Page("/api/board", "Board", list)}, "is at a path of this module's own"},
		"the stylesheet of the theme": {[]ui.Option{ui.Page("/theme.css", "Board", list)}, "is at a path of this module's own"},
		"the icon of the tab":         {[]ui.Option{ui.Page("/icon.svg", "Board", list)}, "is at a path of this module's own"},
		"twice":                       {[]ui.Option{ui.Page("/board", "Board", list), ui.Page("/board", "Again", list)}, "is given twice"},
	} {
		u, err := ui.New([]z0.Interface{OrderRow{}}, append(c.opts, session, ui.Bundle(built(nil)))...)
		if err == nil || u != nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: New = %v, %v; want an error with %q", name, u != nil, err, c.want)
		}
	}
	if _, err := ui.New([]z0.Interface{OrderRow{}}, session, ui.Page("/board", "Board", list)); err == nil || !strings.Contains(err.Error(), "ui.Bundle") {
		t.Errorf("a page and no bundle that has it: %v", err)
	}
	if _, err := ui.New([]z0.Interface{OrderRow{}}, session, ui.Bundle(built(nil)), ui.Page("/board", "Board", list), ui.Page("/board/late", "Late", list)); err != nil {
		t.Errorf("two pages, one under the other: %v", err)
	}
}

func TestABundleIsCheckedAtTheStart(t *testing.T) {
	t.Parallel()
	start := func(files fs.FS) error {
		_, err := ui.New([]z0.Interface{ui.UITheme{}}, ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: verify, Login: "/login"}), ui.Bundle(files))
		return err
	}
	if err := start(built(nil)); err != nil {
		t.Fatal(err)
	}
	if err := start(built(map[string][]byte{"later-4d.js": []byte("const mark = '//# sourceMappingURL='\nlater()\n")})); err != nil {
		t.Errorf("a script that knows the words of a source map and has none: %v", err)
	}
	// the folder over the build, as an embed.FS has it
	above := fstest.MapFS{}
	for name, file := range built(nil) {
		above["dist/"+name] = file
	}
	// a link in the folder to a file that is outside
	linked := t.TempDir()
	for name, file := range built(map[string][]byte{"main-1a.js": nil}) {
		if err := os.WriteFile(filepath.Join(linked, name), file.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret.js")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(linked, "main-1a.js")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	chunk := func(name, text string) fs.FS {
		return built(map[string][]byte{name: []byte(text), "manifest.json": []byte(`{"main":{"file":"main-1a.js","isEntry":true},"more":{"file":"` + name + `"}}`)})
	}
	manifest := func(text string) fs.FS { return built(map[string][]byte{"manifest.json": []byte(text)}) }
	for name, c := range map[string]struct {
		files fs.FS
		want  string
	}{
		"nil":                                   {nil, "is nil"},
		"nothing":                               {fstest.MapFS{}, "fs.Sub"},
		"the folder over it":                    {above, "fs.Sub"},
		"no entry":                              {manifest(`{"main-1a.js":{"file":"main-1a.js"}}`), "no entry"},
		"an entry that is not there":            {built(map[string][]byte{"main-1a.js": nil}), "no such file"},
		"a file that is not there":              {built(map[string][]byte{"inter-3c.woff2": nil}), "no such file"},
		"a script of another origin":            {manifest(`{"x":{"file":"https://evil.example/x.js","isEntry":true}}`), "plain name"},
		"a file outside":                        {manifest(`{"x":{"file":"../x.js","isEntry":true}}`), "plain name"},
		"a link that leads outside":             {os.DirFS(linked), "no such file"},
		"a page of its own":                     {built(map[string][]byte{"index.html": []byte(`<script src="https://evil.example/x.js"></script>`)}), "the page is z0's own"},
		"a source map":                          {built(map[string][]byte{"main-1a.js.map": []byte(`{"sources":["/Users/ann/shop/src/main.tsx"]}`)}), "source map"},
		"a script that names a source map":      {built(map[string][]byte{"main-1a.js": []byte("start()\n//# sourceMappingURL=main-1a.js.map\n")}), "source map"},
		"a script that holds one":               {built(map[string][]byte{"later-4d.js": []byte("later()\n//# sourceMappingURL=data:application/json;base64,e30=")}), "source map"},
		"a stylesheet that names a source map":  {built(map[string][]byte{"style-2b.css": []byte("body{}\n/*# sourceMappingURL=style.css.map */")}), "source map"},
		"a script that ends in one":             {built(map[string][]byte{"later-4d.js": []byte("later() //# sourceMappingURL=later-4d.js.map\n")}), "source map"},
		"a stylesheet that ends in one":         {built(map[string][]byte{"style-2b.css": []byte("body{} /*# sourceMappingURL=style.css.map */\n")}), "source map"},
		"a module that names a source map":      {chunk("x-1.mjs", "later()\n//# sourceMappingURL=x-1.mjs.map\n"), "source map"},
		"a page among the files":                {chunk("help-1.html", "<script>alert(1)</script>"), "would open as a page"},
		"a page in capitals":                    {chunk("help-1.XHTML", "<html/>"), "would open as a page"},
		"a file with no ending":                 {chunk("help", "<html></html>"), "would open as a page"},
		"no licences of the code that it ships": {built(map[string][]byte{"THIRD-PARTY-NOTICES.txt": nil}), "THIRD-PARTY-NOTICES.txt"},
	} {
		if err := start(c.files); err == nil || !strings.Contains(err.Error(), "ui.New: Bundle") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error of the Bundle with %q", name, err, c.want)
		}
	}
}

// The page of an application's own build is the one of this module, with the files of the build in it: the same policy, the nonce on each script and link,
// the config, the theme last. The files are served as the embedded ones are, and those of the embedded bundle are not.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheBundleOfAnApplicationIsServedInThePageOfThisModule(t *testing.T) {
	embedded := newSite(t).do("GET", "/app", signedIn, navigation)
	s := newSite(t, ui.Bundle(built(map[string][]byte{"left-over.js": []byte("nobody named this"), "thing-5e.unheard": []byte("<html><script>alert(1)</script></html>"),
		"manifest.json": []byte(`{"main":{"file":"main-1a.js","isEntry":true,"css":["style-2b.css"],"assets":["inter-3c.woff2","thing-5e.unheard"]},"later":{"file":"later-4d.js"}}`)})))
	if a := s.do("GET", "/app-assets/thing-5e.unheard", ""); a.status != 200 || a.header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("a file of a kind nobody knows = %d %q; want one that no browser draws", a.status, a.header.Get("Content-Type"))
	}
	a := s.do("GET", "/app", signedIn, navigation)
	if a.status != 200 {
		t.Fatalf("GET /app = %d", a.status)
	}
	csp, nonce := policy(t, a.header)
	want, other := policy(t, embedded.header)
	if csp != strings.ReplaceAll(want, other, nonce) {
		t.Errorf("the policy is\n%s\nwant that of the embedded bundle\n%s", csp, want)
	}
	// The embedded build can preload more modules than this application.
	// Count the bootstrap script, nonce metadata, config and this page's own assets.
	wantNonces := 3 + len(filesIn.FindAllString(a.body, -1))
	if strings.Contains(a.body, "__Z0_") || strings.Count(a.body, `nonce="`+nonce+`"`) != wantNonces || strings.Count(a.body, `nonce="`) != wantNonces {
		t.Errorf("a mark is left, or not each script and link has the nonce:\n%s", a.body)
	}
	named := []string{}
	for _, f := range filesIn.FindAllStringSubmatch(a.body, -1) {
		named = append(named, f[1])
	}
	if !slices.Equal(named, []string{"/app-assets/main-1a.js", "/app-assets/style-2b.css"}) || strings.Index(a.body, "/app/theme.css") < strings.Index(a.body, "style-2b.css") {
		t.Errorf("the page loads %v; want the entry and the stylesheet, and the theme after them:\n%s", named, a.body)
	}
	if configIn.FindStringSubmatch(a.body) == nil {
		t.Error("the page has no config")
	}
	files := map[string]int{"main-1a.js": 200, "later-4d.js": 200, "style-2b.css": 200, "inter-3c.woff2": 200, "THIRD-PARTY-NOTICES.txt": 200, "left-over.js": 404, "manifest.json": 404}
	for _, f := range filesIn.FindAllStringSubmatch(embedded.body, -1) {
		files[strings.TrimPrefix(f[1], "/app-assets/")] = 404
	}
	for name, status := range files {
		if got := s.do("GET", "/app-assets/"+name, ""); got.status != status {
			t.Errorf("GET /app-assets/%s = %d; want %d", name, got.status, status)
		}
	}
}

// The lists of a plugin are not known to New: a page at one is no page, for whoever has its need too, and the list is where it was. The log names both, once.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAPageAtTheListOfAPluginGivesWayToTheList(t *testing.T) {
	var log strings.Builder
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	schemas := []z0.Interface{OrderRow{}, InvoiceRow{}, NoteRow{}} // the app has the memos too, as a plugin's
	u, err := ui.New(schemas, ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: menuVerify, Login: "/login"}), ui.Bundle(built(nil)), ui.InEveryMenu("memo_row"),
		ui.Page("/memo_rows", "My memos", ui.Need("order_row", z0.OpList)), ui.Page("/ui_themes/mine", "My theme", ui.Need("invoice_row", z0.OpList)), ui.Page("/board", "Board", ui.Need("order_row", z0.OpList)))
	if err != nil {
		t.Fatal(err)
	}
	s := serveMenuSite(t, u)
	for range 2 {
		for _, who := range []string{"clerk", "accountant"} {
			body, doc := s.page(who)
			if string(doc["pages"]) != `[{"path":"/board","title":"Board"}]` || strings.Contains(body, "My memos") || strings.Contains(body, "My theme") {
				t.Errorf("the pages of the %s are %s", who, doc["pages"])
			}
			if _, system := s.menu(who); !slices.Contains(paths(system), "/memo_rows") {
				t.Errorf("the system of the %s is %v; want the memos in it", who, system)
			}
			for _, path := range []string{"/memo_rows", "/ui_themes/mine"} {
				if a := s.do("GET", "/app"+path, "__Host-z0_session="+who, navigation); a.status != 200 || strings.Contains(a.body, `"refused"`) {
					t.Errorf("GET /app%s as the %s = %d; want the screen of the list", path, who, a.status)
				}
			}
		}
	}
	for _, want := range []string{"page=/memo_rows list=/memo_rows resource=memo_row", "page=/ui_themes/mine list=/ui_themes resource=ui_theme"} {
		if n := strings.Count(log.String(), want); n != 1 {
			t.Errorf("the log says %q %d times; want once:\n%s", want, n, log.String())
		}
	}
}
