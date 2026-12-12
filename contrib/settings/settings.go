// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package settings stores the overrides of the settings an administrator edits (see docs/settings.md): one resource, Setting, that
// core reads live (z0.WithSettingsResource). It is an ordinary resource, so REST, hypermedia, MCP, the Rule, versions and the outbox come
// with it; the module holds a Hook and no SQL. Who may write a key, and whether a change of it needs an approval_request, are rows of the
// policy (docs/policy.md, "Approvals"); who reads a Redacted value is a row on the field redacted, which core stamps at the start and the
// Hook at each write (docs/settings.md).
package settings

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// The scopes the Hook asks of a write: the scope its declaration names (updateScope when it names none) and, for a Redacted key, revealScope.
// Who may read and write is the rows of the permission table of `setting`: with none the resource is closed.
const (
	revealScope = "settings:reveal"
	updateScope = "settings:update"
)

// Setting is the override of one key. value is the override IN FORCE (what core reads when status is active). A client writes value; which
// keys may be written without an approved approval_request, and how many votes one takes, is the rows of the policy. Reset is a DELETE of
// the row, never a write of the default.
type Setting struct{ z0.Schema }

// Scopes declares settings:reveal, the scope a read of a redacted row needs, which no operation of the resource names: a row of the policy may test it.
func (Setting) Scopes() []string { return []string{revealScope} }

// Fields lists the fields of an override; status is kept by the Hook, never by a client.
func (Setting) Fields() []z0.Field {
	return []z0.Field{
		z0.String("key").MaxLen(165).Unique().Immutable().Filter().Comment("The setting's key, module.area.name, with an optional @qualifier."),
		z0.String("value").MaxLen(4096).Optional().Comment("The JSON text of the override in force."),
		z0.Enum("status").Values("active", "inactive").Default("inactive").HookSet().Filter().Comment("active: value is in force. Kept by the module."),
		z0.String("base").MaxLen(165).Optional().HookSet().Filter().Comment("The key without its qualifier. Kept by the module: who sees a row follows the declaration of this key now."),
		z0.Bool("redacted").Default(true).HookSet().Comment("Whether the key is Redacted (or not declared) now: stamped by core at each start and by the module at each write, never by a client. A policy's reveal row reads it."),
	}
}

// Plugin is what an app gives z0.Run, z0.Run(schema.All, settings.Plugin()): the resource [Setting], which core reads as the store of the
// overrides. It keeps no handle: the module writes nothing as itself.
func Plugin() z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "settings", Schemas: []z0.Interface{Setting{}}, SettingsResource: "settings"})
	return o
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// Hook checks every value against the declaration of its key now (a refusal is a 422; a write without the scopes is the 403 of errLacks)
// and keeps what the client cannot set: status. It asks the scopes of the write itself, so those do not depend on which Rule the app runs;
// everything else of who may write, and whether that takes an approved approval_request, is the rows of the policy.
func (Setting) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		key := str(rec, "key")
		if lacks(ctx, key) { // one answer whatever the key and the value, and whichever Rule the app runs: no refusal may name the bounds of a Redacted key
			return errLacks()
		}
		if z0.IsStartupSetting(key) {
			return fmt.Errorf("read_only: %q is read from the process at the start and cannot be stored", key)
		}
		info, known := z0.LookupSetting(ctx, key)
		if info.Pinned { // the deploy fixed it (Z0_SETTINGS): no write of its row, a delete or a reset included
			return fmt.Errorf("read_only: %q is pinned by the deploy and cannot be changed", key)
		}
		if req.Op != z0.OpDelete {
			rec["redacted"] = info.Redacted || !known // fail closed: an undeclared key is hidden like a Redacted one
		}
		switch {
		case req.Op == z0.OpDelete: // a reset; a stale override of a key this release no longer declares may be deleted too
			return nil
		case req.Op == z0.OpRestore: // an override comes back: held to the bounds of this release
			if str(rec, "status") != "active" {
				return nil
			}
			return z0.CheckSetting(ctx, key, json.RawMessage(str(rec, "value")))
		case !known:
			return z0.CheckSetting(ctx, key, nil) // the refusal of an unknown key, with its text
		}
		return write(ctx, req, rec)
	}
}

// write is the Hook of a create, an update and a patch: a value that differs from the stored one is checked against the declaration of its
// key now and put in force; one that does not leaves status as it was (status is HookSet: no body moves it). The reset is a DELETE.
func write(ctx context.Context, req z0.Request, rec map[string]any) error {
	key := str(rec, "key")
	rec["base"], _, _ = strings.Cut(key, "@")
	if req.Old != nil && str(rec, "value") == str(req.Old, "value") {
		return nil
	}
	if err := z0.CheckSetting(ctx, key, json.RawMessage(str(rec, "value"))); err != nil {
		return err
	}
	rec["status"] = "active"
	return nil
}

// need are the scopes a write of key asks for: the one its declaration names, and the reveal scope for a Redacted key and an undeclared
// one (fail closed). The Hook asks this list of every write.
func need(ctx context.Context, key string) []string {
	info, known := z0.LookupSetting(ctx, key)
	n := []string{cmp.Or(info.Scope, updateScope)}
	if info.Redacted || !known {
		n = append(n, revealScope)
	}
	return n
}

// errLacks is the one refusal of a caller who lacks a scope the write needs: the 403 with the challenge, naming the same two scopes for every
// key and value (naming the reveal scope only for a Redacted key would tell the caller which keys are Redacted).
func errLacks() error { return z0.InsufficientScope(updateScope, revealScope) }

// lacks is whether the caller cannot write key: no principal, or a scope of need missing.
func lacks(ctx context.Context, key string) bool {
	p, ok := z0.PrincipalFrom(ctx)
	return !ok || slices.ContainsFunc(need(ctx, key), func(s string) bool { return !slices.Contains(p.Scopes, s) })
}
