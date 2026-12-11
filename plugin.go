// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
)

// Plugin is what a plugin brings to an app, given to [WithPlugin] (Experimental). Fields may be added: build it with field names. A field
// left empty brings nothing. Each of the others is the argument of one option a module used to be given, with the option's rules and the texts
// of its faults.
type Plugin struct {
	// Name is the plugin's: the Name of its handler, so the rules of [Handler].Name hold, and `z0` is refused. It is also the first word of
	// every key of Settings.
	Name string
	// Schemas are the plugin's resources. They join the app's list, after the app's own and before core's, so the app lists only its own. An
	// app type that embeds one of them (a User that embeds the plugin's) replaces it.
	Schemas []Interface
	// Seed is the first permission tables of the plugin, as [WithSeed] takes them.
	Seed []byte
	// Handler is the plugin's handler, as [WithHandler] takes it; its Name is Name. A plugin that needs no handler leaves it empty: the
	// plugin is then only the authority of its Name.
	Handler Handler
	// Settings are the plugin's settings, as [WithSettings] takes them; every key begins with Name and a dot.
	Settings []AnySetting
	// SettingsResource is the resource that holds the settings' overrides, as [WithSettingsResource] takes it.
	SettingsResource string
	// LoginMethods are the amr values the plugin's tokens carry, as [WithLoginMethods] takes them.
	LoginMethods []string
	// Public is served at PublicPaths, as [WithPublic] says; PublicAuthorization and CrossOrigin are the paths [WithPublicAuthorization]
	// and [WithCrossOrigin] take.
	Public              http.Handler
	PublicPaths         []string
	PublicAuthorization []string
	CrossOrigin         []string
	// Bearer wraps the routes the plugin serves behind the token, as [WithMiddleware] does.
	Bearer func(http.Handler) http.Handler
	// Docs is the OpenAPI fragment of the routes the plugin serves, as [WithDocs] takes it.
	Docs []byte
	// Pages, PagesPrefix and Session are the arguments of [WithPages].
	Pages       func(api http.Handler) http.Handler
	PagesPrefix string
	Session     Session
	// OwnerKey and OwnerResolve are the arguments of [WithOwnerLookup]; the handler is the plugin's own.
	OwnerKey     func(owner string) (string, error)
	OwnerResolve func(tx Tx, key string) (id string, err error)
	// Storage holds the files, as [WithStorage] takes it.
	Storage Storage
	// Start runs at the start of the app, as [WithStart] says.
	Start func(ctx context.Context) error
}

// WithPlugin adds a plugin to the app (Experimental). It registers the plugin's Handler under its Name as [Plugin].Handler says and returns it
// too: the handle of [AsHandler], to keep in the package that writes as the plugin. A plugin is the one way for a module to give an app
// its resources, routes, settings and handler; the app writes z0.Run(schema.All, x.Plugin()).
func WithPlugin(p Plugin) (Handler, Option) {
	p.Handler.Name = p.Name
	h, register := registerHandler(p.Handler, false)
	return h, func(c *config) {
		register(c)
		c.pluginSchemas = append(c.pluginSchemas, p.Schemas...)
		for _, s := range p.Settings {
			if s == nil || reflect.ValueOf(s).IsNil() { // settingsFault says it
				continue
			}
			if key := s.decl().key; !strings.HasPrefix(key, p.Name+".") {
				c.pluginErrs = errors.Join(c.pluginErrs, fmt.Errorf("WithPlugin %q: the setting %q must begin with %q", p.Name, key, p.Name+"."))
			}
		}
		opts := []Option{WithSeed(p.Seed), plugSettings(p.Settings...), plugLoginMethods(p.LoginMethods...), plugPublicAuthorization(p.PublicAuthorization...), plugCrossOrigin(p.CrossOrigin...)}
		if p.Public != nil || len(p.PublicPaths) > 0 {
			opts = append(opts, plugPublic(p.Public, p.PublicPaths...))
		}
		if p.Bearer != nil {
			opts = append(opts, WithMiddleware(p.Bearer))
		}
		if p.Docs != nil {
			opts = append(opts, plugDocs(p.Docs))
		}
		if p.Pages != nil || p.PagesPrefix != "" {
			opts = append(opts, plugPages(p.PagesPrefix, p.Pages, p.Session))
		}
		if p.SettingsResource != "" {
			opts = append(opts, plugSettingsResource(p.SettingsResource))
		}
		if p.OwnerKey != nil || p.OwnerResolve != nil {
			opts = append(opts, plugOwnerLookup(h, p.OwnerKey, p.OwnerResolve))
		}
		if p.Storage != nil {
			opts = append(opts, plugStorage(p.Storage))
		}
		if p.Start != nil {
			opts = append(opts, plugStart(p.Start))
		}
		for _, o := range opts {
			o(c)
		}
	}
}

// resources is [resources] of the app's schemas joined with those of the plugins: the app's, then the plugins' in the order given, then core's.
// A plugin's schema is left out when a type of the app embeds it (identity's User that an app extends): the app's type is the resource.
func (c config) resources(app []Interface) ([]model.Resource, error) {
	all := slices.Clone(app)
	for _, s := range c.pluginSchemas {
		if !slices.ContainsFunc(app, func(a Interface) bool { return embeds(reflect.TypeOf(a), reflect.TypeOf(s), map[reflect.Type]bool{}) }) {
			all = append(all, s)
		}
	}
	return resources(all)
}

// embeds says whether struct type a has t as an embedded field, at any depth.
func embeds(a, t reflect.Type, seen map[reflect.Type]bool) bool {
	for a != nil && a.Kind() == reflect.Pointer {
		a = a.Elem()
	}
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if a == nil || a.Kind() != reflect.Struct || seen[a] {
		return false
	}
	seen[a] = true
	for i := range a.NumField() {
		if f := a.Field(i); f.Anonymous && (indirect(f.Type) == t || embeds(f.Type, t, seen)) {
			return true
		}
	}
	return false
}

// indirect is t, or the type a pointer t points to.
func indirect(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}
