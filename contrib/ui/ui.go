// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/language"

	"github.com/agentum-cloud/z0"
)

// defaultPrefix is where the pages are served unless [WithPrefix] says another.
const defaultPrefix = "/app"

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
	entries []menuEntry // what the default menu may offer; the rules say which of them a person sees

	langs   []language.Tag // the languages the page may be in; the first is the default
	matcher language.Matcher
}

// Option changes how [New] makes the interface.
type Option func(*UI)

// WithSession says how a browser proves who it is under the prefix (required): the cookie, the [z0.Verifier] that admits it and the path of
// the login that a browser with no session is sent to. See the Pages of [z0.Plugin]; the login is a public [z0.Route] the application serves (an
// identity module gives the session, and the login, that go with it).
func WithSession(s z0.Session) Option { return func(u *UI) { u.session = s } }

// WithPrefix sets the path the pages are served under, "/app" by default: a clean path that starts with "/" and does not end with one.
func WithPrefix(prefix string) Option { return func(u *UI) { u.prefix = prefix } }

// WithLogout gives the shell a link to sign out: href is a path of this application (a clean path of the characters of the prefix, so no
// scheme and no host) that a plain GET opens, such as the end-session page of an identity module, which asks the person before it ends the
// session. There is none by default and the shell then shows no link; the shell never sends a request of its own to sign out.
func WithLogout(href string) Option { return func(u *UI) { u.logout = href } }

// New makes the interface of the application whose resources are schemas (the list given to z0.New or z0.Run). It checks what it is given and
// reads the embedded bundle, and does nothing else: no file is read from the disk, nothing is opened, no request is made. It fails, naming
// each fault, for a missing session, a prefix that is not a clean path, a prefix that meets the place of the files of the bundle, a nil
// schema and two schemas of one name. Whether the prefix meets a resource or a path of z0 is for z0.New to refuse, as it does for the PagesPrefix of any [z0.Plugin].
func New(schemas []z0.Interface, opts ...Option) (*UI, error) {
	u := &UI{prefix: defaultPrefix}
	u.setLanguages(defaultLanguage)
	for _, o := range opts {
		o(u)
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
	if u.logout != "" && !cleanPrefix(u.logout) {
		errs = append(errs, fmt.Errorf("ui.New: the logout %q must be a clean path of segments of letters, digits and -._~!$&'()*+,;=:@ (no escape), start with / and not end with one, and not be /", u.logout))
	}
	names := make([]string, 0, len(schemas))
	for i, s := range schemas {
		if s == nil {
			errs = append(errs, fmt.Errorf("ui.New: schemas[%d] is nil", i))
			continue
		}
		name := z0.ResourceName(s)
		if slices.Contains(names, name) {
			errs = append(errs, fmt.Errorf("ui.New: two schemas are the resource %q", name))
		}
		names = append(names, name)
	}
	b, err := defaultBundle()
	if err == nil {
		u.bundle = b
		u.page, err = newPageTemplate(b.page)
	}
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	ops, err := z0.Operations(schemas)
	if err != nil {
		return nil, err
	}
	u.entries = menuEntries(ops)
	u.config = newConfig(u.prefix, slices.Sorted(maps.Keys(u.bundle.paths)), names)
	u.config.Logout = u.logout
	return u, nil
}

// Plugin is what the application gives z0.Run next to its schemas, z0.Run(schema.All, u.Plugin()): the pages at the prefix, served as the
// people of the session (Plugin.Pages) and the files of the bundle as one public tail route. It keeps no handle: the UI writes nothing as
// itself.
func (u *UI) Plugin() z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "ui", Pages: u.pages, PagesPrefix: u.prefix, Session: u.session, Routes: []z0.Route{{
		Method: http.MethodGet, Path: assetsPrefix + "/{file...}", ID: "get_ui_asset", Summary: "A file of the web app: a hashed asset, or the licences of the code it ships", Public: true, Handler: u.bundle}}})
	return o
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
