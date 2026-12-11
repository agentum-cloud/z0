// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package settings stores the overrides of the settings an administrator edits (see docs/settings.md): one resource, Setting, that
// core reads live (z0.WithSettingsResource), and SettingApproval, the records of who approved a proposal. They are ordinary resources, so
// REST, hypermedia, MCP, the Rule, versions and the outbox come with them; the module holds Hooks and no SQL. Who reads a Redacted value
// is a row of the policy on the field redacted, which core stamps at the start and the Hook at each write (docs/settings.md).
package settings

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0"
)

// The scopes the Hook asks of a write: the scope its declaration names (updateScope when it names none) and, for a Redacted key, revealScope.
// Who may read, and who may confirm or reject, is the rows of the permission table of `setting`: with none the resource is closed.
const (
	revealScope = "settings:reveal"
	updateScope = "settings:update"
)

// Setting is the override of one key. value is the override IN FORCE (what core reads when status is active). A client writes value, or
// proposes (proposal set with proposed_value, or proposal reset) and confirms or rejects; a proposal never touches value, and a new one
// replaces the pending one. Which keys may be written directly, and how many approvals a confirm needs, is the rows of the policy. Reset
// is a DELETE of the row, or a proposal to reset, never a write of the default.
type Setting struct{ z0.Schema }

// Scopes declares settings:reveal, the scope a read of a redacted row needs, which no operation of the resource names: a row of the policy may test it.
func (Setting) Scopes() []string { return []string{revealScope} }

// Fields lists the fields of an override; status and who proposed are kept by the Hook, never by a client.
func (Setting) Fields() []z0.Field {
	return []z0.Field{
		z0.String("key").MaxLen(165).Unique().Immutable().Filter().Comment("The setting's key, module.area.name, with an optional @qualifier."),
		z0.String("value").MaxLen(4096).Optional().Comment("The JSON text of the override in force. A proposal leaves it; a confirm writes the proposed value."),
		z0.Enum("status").Values("active", "inactive").Default("inactive").HookSet().Filter().Comment("active: value is in force. Kept by the module."),
		z0.Enum("proposal").Values("none", "set", "reset", "rejected").Default("none").Comment("set or reset: a proposal yet to be confirmed or rejected. Move it to none to confirm, to rejected to reject."),
		z0.String("proposed_value").MaxLen(4096).Optional().Comment("The JSON text a pending proposal would put in force."),
		z0.String("proposed_by").MaxLen(255).Optional().HookSet().Comment("Who proposed it. Kept by the module."),
		z0.String("proposed_via").MaxLen(255).Optional().HookSet().Comment("The agent that proposed it for them. Kept by the module."),
		z0.String("base").MaxLen(165).Optional().HookSet().Filter().Comment("The key without its qualifier. Kept by the module: who sees a row follows the declaration of this key now."),
		z0.Bool("redacted").Default(true).HookSet().Comment("Whether the key is Redacted (or not declared) now: stamped by core at each start and by the module at each write, never by a client. A policy's reveal row reads it."),
	}
}

// Actions are the two ends of a pending proposal: confirm (it applies) and reject (it goes).
func (Setting) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("confirm").Sets("proposal", "none").From("set", "reset").HighImpact(),
		z0.Act("reject").Sets("proposal", "rejected").From("set", "reset"),
	}
}

// Plugin is what an app gives z0.Run, z0.Run(schema.All, settings.Plugin()): the resource [Setting], which core reads as the store of the
// overrides. It keeps no handle: the module writes nothing as itself. A [SettingApproval] stays the app's to declare.
func Plugin() z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "settings", Schemas: []z0.Interface{Setting{}}, SettingsResource: "settings"})
	return o
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// orNil is how an Optional text field holds nothing.
func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Hook checks every value against the declaration of its key now (a refusal is a 422; a write without the scopes is the 403 of errLacks)
// and keeps what the client cannot set: status and who proposed. A confirm writes the pending proposal, never a value of the body. It asks
// the scopes of the write itself, so those do not depend on which Rule the app runs; everything else of who may write, propose, confirm or
// reject, and of how many approvals that takes, is the rows of the policy.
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

// write is the Hook of a create, an update and a patch: it derives status and who proposed from the old record and the client's intent,
// never from what the client put in those fields.
func write(ctx context.Context, req z0.Request, rec map[string]any) error {
	old := req.Old
	key, p := str(rec, "key"), principal(ctx)
	rec["base"], _, _ = strings.Cut(key, "@")
	clear := func(proposal string) {
		rec["proposal"], rec["proposed_value"], rec["proposed_by"], rec["proposed_via"] = proposal, nil, nil, nil
	}
	keep := func() { // what a write that changes nothing of the value leaves as it was (status and who proposed are HookSet: no body moves them)
		if old == nil {
			clear("none")
			return
		}
		rec["proposal"], rec["proposed_value"] = old["proposal"], old["proposed_value"]
	}
	pend := func(proposal string, value any) {
		rec["value"] = old["value"]
		rec["proposal"], rec["proposed_value"], rec["proposed_by"], rec["proposed_via"] = proposal, value, orNil(p.Actor), orNil(p.Via)
	}
	pending := str(old, "proposal") == "set" || str(old, "proposal") == "reset"
	want := str(rec, "proposal")
	switch {
	case pending && want == "none": // confirm: writes the stored proposal, held to the bounds of now; a value in the body is ignored
		if str(rec, "proposed_value") != str(old, "proposed_value") {
			return errors.New("proposal_replaced: the proposal this confirm names is not the pending one")
		}
		rec["value"], rec["status"] = nil, "inactive"
		if str(old, "proposal") == "set" {
			if err := z0.CheckSetting(ctx, key, json.RawMessage(str(old, "proposed_value"))); err != nil {
				return err
			}
			rec["value"], rec["status"] = old["proposed_value"], "active"
		}
		clear("none")
	case pending && want == "rejected":
		rec["value"] = old["value"]
		keep()
		clear("rejected")
	case want == "reset" && str(old, "proposal") != "reset":
		if str(old, "status") != "active" {
			return errors.New("nothing_to_reset: no override is in force")
		}
		pend("reset", nil)
	case want == "set" && (str(old, "proposal") != "set" || str(rec, "proposed_value") != str(old, "proposed_value")):
		v := str(rec, "proposed_value")
		if err := z0.CheckSetting(ctx, key, json.RawMessage(v)); err != nil {
			return err
		}
		pend("set", v)
	case str(rec, "value") != str(old, "value") || old == nil: // a direct set; a pending proposal stays as it is
		if err := z0.CheckSetting(ctx, key, json.RawMessage(str(rec, "value"))); err != nil {
			return err
		}
		v := rec["value"]
		keep()
		rec["value"], rec["status"] = v, "active"
		if !pending {
			clear("none")
		}
	default:
		keep()
	}
	return nil
}

func principal(ctx context.Context) z0.Principal { p, _ := z0.PrincipalFrom(ctx); return p }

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
