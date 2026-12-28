// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package settings stores the overrides of the settings an administrator edits (see docs/settings.md): one resource, Setting, that
// core reads live (z0.Plugin.SettingsResource). It is an ordinary resource, so REST, hypermedia, MCP, the Rule, versions and the outbox come
// with it; the module holds a Hook and no SQL. Who may write a key, and whether a change of it needs an approval_request, are rows of the
// policy (docs/policy.md, "Approvals"); who writes which key is a row on the field base and who reads a Redacted value is a row on the
// field redacted, which core stamps at the start and the Hook at each write (docs/settings.md).
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// The statuses of an override. Core reads and writes active and out_of_bounds; inactive is the Default alone, which the Hook always replaces.
const (
	statusActive      = "active"
	statusInactive    = "inactive"
	statusOutOfBounds = "out_of_bounds"
)

// Setting is the override of one key. value is the override IN FORCE (what core reads when status is active). A client writes value; which
// keys may be written without an approved approval_request, and how many votes one takes, is the rows of the policy. Reset is a DELETE of
// the row, never a write of the default.
type Setting struct{ z0.Schema }

// Fields lists the fields of an override; status is kept by the Hook, never by a client.
func (Setting) Fields() []z0.Field {
	return []z0.Field{
		z0.String("key").MaxLen(165).Unique().Immutable().Filter().Comment("The setting's key, module.area.name, with an optional @qualifier."),
		z0.String("value").MaxLen(4096).Optional().Comment("The JSON text of the override in force."),
		z0.Enum("status").Values(statusActive, statusInactive, statusOutOfBounds).Default(statusInactive).HookSet().Filter().Comment("active: value is in force; out_of_bounds: the declaration of the key now refuses value, or no longer declares the key, so the default is in force. Kept by the module and by core at each start."),
		z0.String("base").MaxLen(165).Optional().HookSet().Filter().Comment("The key without its qualifier. Kept by the module: who sees a row follows the declaration of this key now."),
		z0.Bool("redacted").Default(true).HookSet().Comment("Whether the key is Redacted (or not declared) now: stamped by core at each start and by the module at each write, never by a client. A policy's reveal row reads it."),
	}
}

// firstTable is the first permission table of the resource: the owners read the settings and change them, and nobody else does either. An
// owner changes it in the running application.
//   - owners-read: a program of an owner's may look too. A Redacted value is shown to nobody until a row of the application says to whom.
//   - owners-change: an owner in person, for a setting can open the sign-up or shorten a login; no key and no agent of theirs. The two keys that erase data
//     for good are left out: such a change is for two people (examples/settings-approval).
const firstTable = `[{"name":"setting","resource":"setting","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[
	{"key":"owners-read","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$actor.owner","eq":true},{"field":"redacted","eq":false}]},"then":{"effect":"allow"}},
	{"key":"owners-change","when":{"all":[{"field":"$request.action","in":["create","patch","delete"]},{"field":"$actor.owner","eq":true},{"field":"redacted","eq":false},
		{"field":"base","not_in":["z0.data.keep_for","z0.data.erase_after"]},{"field":"$request.kind","eq":"person"},
		{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","oauth"]}]},"then":{"effect":"allow"}}]}}]`

// Plugin is what an app gives z0.Run, z0.Run(schema.All, settings.Plugin()): the resource [Setting], which core reads as the store of the
// overrides, with its first permission table. It keeps no handle: its handler writes nothing as itself.
func Plugin() z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "settings", Schemas: []z0.Interface{Setting{}}, Rules: platform.Of([]byte(firstTable)), SettingsResource: "settings"})
	return o
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// Hook asks the rows about a create, an update and a patch first, and refuses as they do (z0.ErrAsRule): a caller the rows refuse learns
// nothing of the key, whatever the key, the value or the bounds (it asks with the record as the rule will see it, status as the Hook sets it;
// a write of a handler is judged by the rule alone, with the handler's mark). Only then does it check every value against the declaration of its key now
// (a refusal is a 422) and keep what the client cannot set: status. The scopes of a write are the Catalogue's, which core asks for the
// operation; who may write which key, and who reads a Redacted value, and whether a change takes an approved approval_request, are rows of
// the policy.
func (Setting) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		key := str(rec, "key")
		info, known := z0.LookupSetting(ctx, key)
		if req.Op != z0.OpDelete {
			rec["base"], _, _ = strings.Cut(key, "@")
			rec["redacted"] = info.Redacted || !known // fail closed: an undeclared key is hidden like a Redacted one
		}
		// A handler's own write is asked by the rule alone, with its mark: Allowed's question is never a handler's, so it would refuse a row
		// that admits only the handler. Nobody is there to be kept from learning the key.
		if (req.Op == z0.OpCreate || req.Op == z0.OpUpdate || req.Op == z0.OpPatch) && req.Handler == "" {
			p, ok := z0.PrincipalFrom(ctx)
			if !ok { // an app without WithAuth
				p = z0.Principal{Actor: req.Actor, Kind: req.Kind, Via: req.Via}
			}
			ask := maps.Clone(rec) // the rule meets the record as the Hook leaves it: status as write sets it
			if moves(req, rec) {
				ask["status"] = statusActive
			}
			if err := z0.Allowed(ctx, z0.Request{Resource: req.Resource, Op: req.Op, Action: req.Action, Old: req.Old, New: ask, At: req.At}, p); errors.Is(err, z0.ErrForbidden) {
				return z0.ErrAsRule
			} else if err != nil {
				return err
			}
		}
		if info.Pinned { // the deploy fixed it (Z0_SETTINGS): no write of its row, a delete or a reset included
			return fmt.Errorf("read_only: %q is pinned by the deploy and cannot be changed", key)
		}
		switch {
		case req.Op == z0.OpDelete: // a reset; a stale override of a key this release no longer declares may be deleted too
			if !known {
				return nil
			}
			return z0.CheckSetting(ctx, key, nil) // a reset is held to the rules between settings (retention windows) alone
		case req.Op == z0.OpRestore: // an override comes back: held to the bounds of this release and the rules between settings, as a write is
			// An out_of_bounds row too: the poll holds it to each instance's bounds, so it comes back in force wherever they take it. A
			// restore's hook only refuses, so the row keeps its status until the next start stamps it.
			if s := str(rec, "status"); s != statusActive && s != statusOutOfBounds {
				return nil
			}
			return z0.CheckSetting(ctx, key, json.RawMessage(str(rec, "value")))
		case !known:
			return z0.CheckSetting(ctx, key, nil) // the refusal of an unknown key, with its text
		}
		return write(ctx, req, rec)
	}
}

// moves says a write puts a value in force: a create, or a value that differs from the stored one (write sets status "active" then).
func moves(req z0.Request, rec map[string]any) bool {
	return req.Old == nil || str(rec, "value") != str(req.Old, "value")
}

// write is the Hook of a create, an update and a patch: a value that differs from the stored one is checked against the declaration of its
// key now and put in force; one that does not leaves status as it was (status is HookSet: no body moves it). The reset is a DELETE.
func write(ctx context.Context, req z0.Request, rec map[string]any) error {
	key := str(rec, "key")
	if !moves(req, rec) {
		return nil
	}
	if err := z0.CheckSetting(ctx, key, json.RawMessage(str(rec, "value"))); err != nil {
		return err
	}
	rec["status"] = statusActive
	return nil
}
