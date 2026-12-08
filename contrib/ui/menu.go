// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/agentum-cloud/z0"
)

// menuEntry is one place the default menu may offer: the link, the group it sits in ("" for the default menu, which declares none) and the
// resource the viewer must be allowed to list for it to be shown.
type menuEntry struct {
	resource string
	group    string
	link     linkConfig
}

// menuEntries is every entry the application's default menu may hold, one for each resource that has a list route, in the order of the
// paths. The link is the path of the list under the prefix and the title is the Comment of the resource, else its plural made readable. It
// holds no viewer: who sees which entry is [UI.menus].
func menuEntries(ops []z0.Operation) []menuEntry {
	var entries []menuEntry
	for _, op := range ops {
		if op.Op != z0.OpList || op.Resource == "" || strings.Count(op.Path, "/") != 1 || strings.ContainsAny(op.Path, "{}") {
			continue // a list of a part of a record is not a place of its own
		}
		title := op.Description
		if title == "" {
			title = readable(strings.TrimPrefix(op.Path, "/"))
		}
		entries = append(entries, menuEntry{resource: op.Resource, link: linkConfig{Path: op.Path, Label: title}})
	}
	return entries
}

// readable makes a plural a person can read in a menu: "purchase_orders" is "Purchase orders".
func readable(plural string) string {
	s := strings.ReplaceAll(plural, "_", " ")
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// menus is the menu of the person who asked: the entries whose resource the rules let them list, in groups. Each resource is asked once for
// the request. A request with no principal (a page is never reached without one) and a question that cannot be answered show nothing; a
// question that fails for a reason other than a refusal (the database, a cancelled context) is logged, with the name of the resource only.
func (u *UI) menus(r *http.Request) []menuConfig {
	p, ok := z0.PrincipalFrom(r.Context())
	if !ok {
		return []menuConfig{}
	}
	return u.menusAs(r.Context(), p, z0.Allowed)
}

// menusAs is [UI.menus] for p, with the question to ask ([z0.Allowed]) given.
func (u *UI) menusAs(ctx context.Context, p z0.Principal, ask func(context.Context, z0.Request, z0.Principal) error) []menuConfig {
	menus := []menuConfig{}
	may := map[string]bool{}
	for _, e := range u.entries {
		allowed, asked := may[e.resource]
		if !asked {
			err := ask(ctx, z0.Request{Resource: e.resource, Op: z0.OpList}, p)
			if err != nil && !errors.Is(err, z0.ErrForbidden) {
				slog.WarnContext(ctx, "ui: the menu could not ask whether a resource may be listed, so its entry is left out", "resource", e.resource)
			}
			allowed = err == nil
			may[e.resource] = allowed
		}
		if !allowed {
			continue
		}
		i := slices.IndexFunc(menus, func(m menuConfig) bool { return m.Group == e.group })
		if i < 0 {
			menus = append(menus, menuConfig{Group: e.group, Links: []linkConfig{}})
			i = len(menus) - 1
		}
		menus[i].Links = append(menus[i].Links, e.link)
	}
	return menus
}
