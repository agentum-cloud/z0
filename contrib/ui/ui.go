// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"

	"golang.org/x/text/language"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// defaultPrefix is where the pages are served unless [WithPrefix] says another.
const defaultPrefix = "/app"

// defaultBreakpoint is the width under which the menu is a sheet, unless [WithBreakpoint] says another: a tablet held upright has the sidebar.
const defaultBreakpoint = 768

// defaultLanguage is the language of the text the bundle ships: the page is in it unless the person asks for another the application
// supplies.
var defaultLanguage = language.English

// UI is the app interface of an application: the page at its prefix, the API for it, and the files of the bundle. Make it with [New] and give
// z0 what [UI.Options] returns.
type UI struct {
	prefix  string
	session z0.Session
	bundle  *bundle
	page    pageTemplate
	config  config // the page config every request starts from; a request adds the menu of its person to a copy
	logout  string
	account string
	name    string      // what the application is called, at the top of the menu and in the title of the tab
	narrow  int         // the breakpoint: narrower than this many CSS pixels the menu is a sheet
	entries []menuEntry // the application's own places in the menu; the rules say which of them a person sees
	themes  bool
	base    UITheme // the theme the application gave its schemas (its own tokens and fonts); the zero value when it gave none
	system  []z0.Interface
	added   []page // the pages the application adds, in the order given
	files   fs.FS  // the application's own build, when built
	built   bool
	said    declared          // what the application says of its screens, before it is checked
	own     []string          // the application's own resources: those of the schemas that are not the system's
	hidden  []string          // the resources that are left out of the menu
	icons   map[string]string // the icon of each resource that has one, by its name
	drawn   map[string]string // the drawing of each icon that is named

	styled atomic.Pointer[text] // the last stylesheet of a theme that went out in gzip: nearly everybody has the same, so it is packed once

	langs   []language.Tag // the languages the page may be in; the first is the default
	matcher language.Matcher
}

// Option changes how [New] makes the interface.
type Option func(*UI)

// WithThemes adds [UITheme] and [UIAppearance] with their first permission tables.
// For a base of your own, include the value returned by [NewTheme] in the schemas
// of [New]. With no option the plugin declares neither resource.
func WithThemes() Option { return func(u *UI) { u.themes = true } }

// WithSession says how a browser proves who it is under the prefix (required): the cookie, the [z0.Verifier] that admits it and the path of
// the login that a browser with no session is sent to. See the Pages of [z0.Plugin]; the login is a public [z0.Route] the application serves (an
// identity module gives the session, and the login, that go with it).
func WithSession(s z0.Session) Option { return func(u *UI) { u.session = s } }

// WithPrefix sets the path the pages are served under, "/app" by default: a clean path that starts with "/" and does not end with one.
func WithPrefix(prefix string) Option { return func(u *UI) { u.prefix = prefix } }

// WithLogout gives the menu of the person "Sign out": href is a path of this application (a clean path of the characters of the prefix, so no
// scheme and no host) that takes a POST, such as /end_session of contrib/identity. The press sends a plain form there with no field, and the path
// ends the session: the person has said what they want, so it need not ask again. It answers with a page, or leads to one of this application: the
// policy of the page (form-action) may stop a form that is led on to another origin. It has no token to check, so whoever serves it refuses a POST of another
// origin, as z0 does for every [z0.Route] with neither CrossSite nor CrossOrigin. There is none by default, and the menu then has no "Sign out".
func WithLogout(href string) Option { return func(u *UI) { u.logout = href } }

// WithAccount gives the menu of the person the link "Your account": href is a path of this application, as [WithLogout] takes one, that a plain GET
// opens, such as /account of contrib/identity, where a person changes their password and sees where they are signed in. There is none by default.
func WithAccount(href string) Option { return func(u *UI) { u.account = href } }

// WithName sets what the application is called: the shell shows it at the top of the menu and in the title of the tab. Without it the name is
// the last word of the path of the Go module of the program, made readable ("github.com/acme/purchase-orders" is "Purchase orders"), and "z0"
// for a program built from files with no module.
func WithName(name string) Option { return func(u *UI) { u.name = name } }

// WithBreakpoint sets the width, in CSS pixels, under which the menu is a sheet that a button opens instead of a sidebar: 768 by default. It is
// read by the page when it runs, so another value needs no new bundle.
func WithBreakpoint(px int) Option { return func(u *UI) { u.narrow = px } }

// WithSystem says which of the schemas given to [New] stand in the group "System" of the menu, the last, and not with the application's own: a
// module's resource that New has to be given, because an edge of an own resource names it (the user an employee is).
func WithSystem(schemas ...z0.Interface) Option {
	return func(u *UI) { u.system = append(u.system, schemas...) }
}

// New makes the interface of the application whose own resources are schemas (schema.All): they come first in the menu, in the groups of [Menu], and every
// other resource of the app (core's decisions and flows, a module's users) is in the group "System", the last, with those [WithSystem] names. schemas hold
// the target of each of their edges. It checks what it is given and
// reads the bundle, the embedded one or that of [Bundle], and does nothing else: nothing is opened, no request is made. It fails, naming
// each fault, for a missing session, a prefix that is not a clean path, a prefix that meets the place of the files of the bundle, an empty
// name, a breakpoint that is not positive, a nil schema, two schemas of one name, a schema of WithSystem that is not one of schemas, a [Page] or a [Bundle]
// that cannot work, and a name in a [Resource], a [Menu], a [Submenu] or an icon that is none, with the nearest one there is. Whether the prefix meets a resource
// or a path of z0 is for z0.New to refuse, as it does for the PagesPrefix of any [z0.Plugin].
func New(schemas []z0.Interface, opts ...Option) (*UI, error) {
	u := &UI{prefix: defaultPrefix, name: defaultName(), narrow: defaultBreakpoint, icons: map[string]string{}}
	u.setLanguages(defaultLanguage)
	for _, o := range opts {
		o(u)
	}
	if u.themes {
		for _, th := range []z0.Interface{UITheme{}, UIAppearance{}} {
			if !slices.ContainsFunc(schemas, func(s z0.Interface) bool { return s != nil && reflect.TypeOf(s) == reflect.TypeOf(th) }) {
				schemas = append(slices.Clip(schemas), th)
			}
		}
	}
	var errs []error
	if u.session.Cookie == "" || u.session.Verify == nil || u.session.Login == "" {
		errs = append(errs, errors.New("ui.New: WithSession is required, with a Cookie, a Verify and a Login"))
	}
	if !cleanPrefix(u.prefix) {
		errs = append(errs, fmt.Errorf("ui.New: the prefix %q must be a clean path of segments of letters, digits and -._~!$&'()*+,;=:@ (no escape), start with / and not end with one, and not be /", u.prefix))
	} else if u.prefix == assetsPrefix || strings.HasPrefix(u.prefix, assetsPrefix+"/") || strings.HasPrefix(assetsPrefix, u.prefix+"/") {
		errs = append(errs, fmt.Errorf("ui.New: the prefix %q is equal to, under or over %q, where the files of the bundle are served", u.prefix, assetsPrefix))
	}
	for _, way := range [][2]string{{"logout", u.logout}, {"account", u.account}} {
		if way[1] != "" && !cleanPrefix(way[1]) {
			errs = append(errs, fmt.Errorf("ui.New: the %s %q must be a clean path of segments of letters, digits and -._~!$&'()*+,;=:@ (no escape), start with / and not end with one, and not be /", way[0], way[1]))
		}
	}
	if strings.TrimSpace(u.name) == "" {
		errs = append(errs, errors.New("ui.New: the name of the application is empty"))
	}
	if u.narrow <= 0 {
		errs = append(errs, fmt.Errorf("ui.New: the breakpoint is %d: it is a width in CSS pixels, over 0", u.narrow))
	}
	names := make([]string, 0, len(schemas))
	for i, s := range schemas {
		if s == nil {
			errs = append(errs, fmt.Errorf("ui.New: schemas[%d] is nil", i))
			continue
		}
		if t, ok := s.(UITheme); ok {
			u.base = t
		}
		name := z0.ResourceName(s)
		if slices.Contains(names, name) {
			errs = append(errs, fmt.Errorf("ui.New: two schemas are the resource %q", name))
		}
		names = append(names, name)
	}
	u.own = slices.DeleteFunc(slices.Clone(names), func(name string) bool { _, ours := ownTitles[name]; return ours })
	for i, s := range u.system {
		if s == nil || !slices.Contains(names, z0.ResourceName(s)) {
			errs = append(errs, fmt.Errorf("ui.New: WithSystem: %T (number %d) is not one of the schemas New was given", s, i+1))
			continue
		}
		u.own = slices.DeleteFunc(u.own, func(name string) bool { return name == z0.ResourceName(s) })
	}
	b, err := embedded()
	if err == nil && u.built {
		if b, err = appBundle(u.files, b.page); err != nil {
			err = fmt.Errorf("ui.New: Bundle: %w", err)
		}
	}
	if err == nil {
		u.bundle = b
		u.page, err = newPageTemplate(b.page)
		if err == nil {
			u.page, err = u.page.withLinks(u.links())
		}
	}
	if err != nil {
		errs = append(errs, err)
	}
	u.config = newConfig(u.prefix)
	if !slices.Contains(schemas, nil) { // a nil one is a fault already, and has no operations
		ops, err := z0.Operations(schemas)
		if err != nil {
			errs = append(errs, err)
		} else {
			errs = append(errs, u.declare(ops, names)...)
			errs = append(errs, u.draw()...)
			errs = append(errs, u.checkPages(ops)...)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	// the config names the scripts and styles the page loads; a font is served (public) and read by the stylesheet, not named by the page
	u.config.Assets = slices.DeleteFunc(slices.Sorted(maps.Keys(u.bundle.paths)), func(p string) bool { return !strings.HasSuffix(p, ".js") && !strings.HasSuffix(p, ".css") })
	u.config.Empty = len(u.own) == 0
	if b, ok := debug.ReadBuildInfo(); ok {
		u.config.Release = releaseOf(b)
		for name := range signInOf(schemas, b.Main.Path) {
			if c, listed := u.config.Resources[name]; listed {
				c.Link.SignIn = true
				u.config.Resources[name] = c
			}
		}
	}
	u.config.Name, u.config.Breakpoint, u.config.Logout, u.config.Account = u.name, u.narrow, u.logout, u.account
	if cleanPrefix(u.session.Login) {
		u.config.Login = u.session.Login
	}
	return u, nil
}

// Plugin is what the application gives z0.Run next to its schemas, z0.Run(schema.All, u.Plugin()): the pages at the prefix, served as the
// people of the session (Plugin.Pages) and the files of the bundle as one public tail route. It keeps no handle: the UI writes nothing as
// itself.
func (u *UI) Plugin() z0.Option {
	public := func() *serverConfig { return nil }
	p := z0.Plugin{Name: "ui", Bind: func(h z0.Host) error {
		public = serverOf(h)
		return nil
	}, Pages: func(api http.Handler) http.Handler {
		return u.pagesWith(api, func() *serverConfig { return public() })
	}, PagesPrefix: u.prefix, Session: u.session, Routes: []z0.Route{{
		Method: http.MethodGet, Path: assetsPrefix + "/{file...}", ID: "get_ui_asset", Summary: "A file of the web app: a hashed asset, or the licences of the code it ships", Public: true, Handler: u.bundle}}}
	if u.themes {
		p.Schemas = []z0.Interface{u.base, UIAppearance{}}
		p.Rules = platform.Of(seed)
	}
	p.Schemas = append(p.Schemas, z0.MCPActivity{})
	_, o := z0.WithPlugin(p)
	return o
}

// defaultName is the name of an application that gives none: the last word of the path of the Go module of this program.
func defaultName() string {
	if b, ok := debug.ReadBuildInfo(); ok {
		return moduleName(b.Main.Path)
	}
	return moduleName("")
}

// commit is the end of a version that is no tag.
var commit = regexp.MustCompile(`[.-]\d{14}-([0-9a-f]{12})$`)

// releaseOf is the name that the repository of z0 has for the z0 a program was built with: the tag, or the commit; "" for a checkout.
func releaseOf(b *debug.BuildInfo) string {
	for _, m := range b.Deps {
		if m.Path != "github.com/agentum-cloud/z0" || m.Replace != nil || !strings.HasPrefix(m.Version, "v") || strings.Contains(m.Version, "+") {
			continue
		}
		if c := commit.FindStringSubmatch(m.Version); c != nil {
			return c[1]
		}
		return m.Version
	}
	return ""
}

// signInOf are those of schemas that the module which signs people in declares, by the names of their resources: the types of the package that has the type of
// whoever acts (contrib/identity, where that is its User or a type of the application that embeds it). The program's own module is none, and neither is anything in
// a program whose module nobody knows.
func signInOf(schemas []z0.Interface, program string) map[string]bool {
	if program == "" || program == "command-line-arguments" {
		return nil
	}
	home := func(s z0.Interface) string {
		t := reflect.TypeOf(s)
		for {
			if t.Kind() == reflect.Pointer {
				t = t.Elem()
			}
			if t.Kind() != reflect.Struct || t.NumField() == 0 || !t.Field(0).Anonymous || t.Field(0).Type == reflect.TypeFor[z0.Schema]() {
				return strings.TrimSuffix(t.PkgPath(), "_test") // (the external tests of a package are its own)
			}
			t = t.Field(0).Type
		}
	}
	modules := map[string]bool{}
	for _, s := range schemas {
		at := home(s)
		if a, acts := s.(interface{ Actor() bool }); acts && a.Actor() && at != "main" && at != program && !strings.HasPrefix(at, program+"/") {
			modules[at] = true
		}
	}
	names := map[string]bool{}
	for _, s := range schemas {
		if modules[home(s)] {
			names[z0.ResourceName(s)] = true
		}
	}
	return names
}

// majorVersion is the last element of the path of a module at v2 or later, which is no word of its name.
var majorVersion = regexp.MustCompile(`/v[0-9]+$`)

// moduleName is the last word of a module path, made readable; "z0" for a program with no module ("" and what `go run file.go` writes).
func moduleName(module string) string {
	if module == "" || module == "command-line-arguments" {
		return "z0"
	}
	return readable(strings.ReplaceAll(path.Base(majorVersion.ReplaceAllString(module, "")), "-", "_"))
}

// setLanguages sets the languages the page may be in, the first being the default; the language of a request is the best match of its
// Accept-Language with them.
func (u *UI) setLanguages(tags ...language.Tag) {
	u.langs, u.matcher = tags, language.NewMatcher(tags)
}

// language is the language of the page for r: the best of the supported languages for its Accept-Language, the default for none or for a
// header that is not one.
func (u *UI) language(r *http.Request) string {
	tags, _, err := language.ParseAcceptLanguage(r.Header.Get("Accept-Language"))
	if err != nil || len(tags) == 0 {
		return u.langs[0].String()
	}
	_, i, _ := u.matcher.Match(tags...)
	return u.langs[i].String()
}

// cleanPrefix says p is a path that starts with "/", is not "/", does not end with "/", is clean and is made of segments of the characters of
// RFC 3986 pchar with no escape: the prefix z0.Plugin.PagesPrefix takes, and the same text in the config and in the URL the browser asks.
func cleanPrefix(p string) bool {
	if !strings.HasPrefix(p, "/") || p == "/" || strings.HasSuffix(p, "/") || path.Clean(p) != p {
		return false
	}
	return !strings.ContainsFunc(p, func(r rune) bool { return r != '/' && !pchar(r) })
}

// pchar says r is an unreserved or sub-delimiter character of RFC 3986, or ":" or "@" (a "%" escape is not one: a prefix has none).
func pchar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r < 0x80 && strings.ContainsRune("-._~!$&'()*+,;=:@", r)
}
