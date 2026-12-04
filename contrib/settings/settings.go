// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package settings stores the overrides of the settings an administrator edits (see docs/settings.md): one resource, Setting, that
// core reads live (z0.WithSettingsResource). It is an ordinary resource, so REST, hypermedia, MCP, the Rule, versions and the
// outbox come with it; it holds a Hook and a Rule and no SQL.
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
// Who may read, and who may confirm or reject, is the rows of the policy (contrib/policy): with no rule the resource is closed.
const (
	revealScope = "settings:reveal"
	updateScope = "settings:update"
)

// Setting is the override of one key. value is the override IN FORCE (what core reads when status is active); a change of a high-impact
// key never touches it: it is a proposal beside it (proposal, proposed_value, proposed_by) that a person confirms or rejects, and a
// new proposal replaces the pending one. Reset is a DELETE of the row, or a proposal to reset for a high-impact key, never a write of
// the default.
type Setting struct{ z0.Schema }

// Fields lists the fields of an override; status, proposal and who proposed are kept by the Hook, never by a client.
func (Setting) Fields() []z0.Field {
	return []z0.Field{
		z0.String("key").MaxLen(165).Unique().Immutable().Filter().Comment("The setting's key, module.area.name, with an optional @qualifier."),
		z0.String("value").MaxLen(4096).Optional().Comment("The JSON text of the override in force. A write of a high-impact key leaves it; it proposes."),
		z0.Enum("status").Values("active", "inactive").Default("inactive").Filter().Comment("active: value is in force. Kept by the module."),
		z0.Enum("proposal").Values("none", "set", "reset", "rejected").Default("none").Comment("set or reset: a person has yet to confirm or reject it. Move it to none to confirm, to rejected to reject."),
		z0.String("proposed_value").MaxLen(4096).Optional().Comment("The JSON text a pending proposal would put in force: a confirm carries it."),
		z0.String("proposed_by").MaxLen(255).Optional().Comment("Who proposed it. Kept by the module."),
		z0.String("proposed_via").MaxLen(255).Optional().Comment("The agent that proposed it for them. Kept by the module."),
		z0.String("proposers").MaxLen(4096).Optional().Comment("The JSON list of everyone who proposed since the last confirm, reject or clear, and of the agents that proposed for them. Kept by the module."),
		z0.String("base").MaxLen(165).Optional().Filter().Comment("The key without its qualifier. Kept by the module: who sees a row follows the declaration of this key now."),
		z0.Bool("redacted").Default(true).Comment("Whether the key is Redacted (or not declared) as of the last write of the row. Kept by the module, never by a client: a policy engine's reveal row reads it."),
	}
}

// Moves are the two ends of a pending proposal: a person confirms (it applies) or rejects (it goes).
func (Setting) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("confirm", "proposal", "none").From("set", "reset").HighImpact(),
		z0.MoveTo("reject", "proposal", "rejected").From("set", "reset"),
	}
}

// Options is what an app gives z0.Run next to the schema: core reads the resource "settings" as the store of the overrides.
func Options() []z0.Option {
	return []z0.Option{z0.WithSettingsResource("settings")}
}

// readOnly are the keys of the startup tier: read at the start from the process, never stored.
var readOnly = []string{"z0.http.", "z0.db."}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// orNil is how an Optional text field holds nothing.
func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Hook checks every value against the declaration of its key now (a refusal is a 422; a write without the scopes is the 403 of errLacks) and keeps what the client cannot set: status,
// the proposal and who made it. A write of a high-impact key proposes; a move out of the proposal applies or drops it. It asks the
// scopes of the write itself, so none of this depends on which Rule the app runs. Who may confirm or reject is judged by the meta rows
// of the policy (contrib/policy); with no policy engine judging them a confirm and a reject are refused whoever the rules admit, so a
// proposal stays a proposal (fail closed).
func (Setting) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		key := str(rec, "key")
		if lacks(ctx, key) { // one answer whatever the key and the value, and whichever Rule the app runs: no refusal may name the bounds of a Redacted key
			return errLacks()
		}
		if slices.ContainsFunc(readOnly, func(p string) bool { return strings.HasPrefix(key, p) }) {
			return fmt.Errorf("read_only: %q is read from the process at the start and cannot be stored", key)
		}
		info, known := z0.LookupSetting(ctx, key)
		if req.Op != z0.OpDelete {
			rec["redacted"] = info.Redacted || !known // fail closed: an undeclared key is hidden like a Redacted one
		}
		high, governed, err := z0.HighImpactIn(ctx, req.Resource, key) // governed: the policy engine judges the moves of this resource
		if err != nil {
			return err
		}
		if governed { // a policy engine rules this resource: its document may add high-impact keys, never lower what the declaration says
			info.HighImpact = info.HighImpact || high
		}
		if !known && req.Op != z0.OpDelete && req.Op != z0.OpRestore { // a stale override of a key this release no longer declares may be deleted
			return z0.CheckSetting(ctx, key, nil) // the refusal of an unknown key, with its text
		}
		switch req.Op {
		case z0.OpDelete: // a reset of a key in force: a person confirms it
			if info.HighImpact && str(rec, "status") == "active" {
				return errors.New("proposal_required: reset a high-impact setting by a PATCH of proposal to reset, which a person confirms")
			}
			return nil
		case z0.OpRestore: // an override comes back: held to the bounds of this release
			if str(rec, "status") != "active" {
				return nil
			}
			if !known || info.HighImpact {
				return errors.New("proposal_required: a high-impact override is brought back by a proposal, not a restore")
			}
			return z0.CheckSetting(ctx, key, json.RawMessage(str(rec, "value")))
		}
		if verb := map[string]string{"none": "confirm", "rejected": "reject"}[str(rec, "proposal")]; verb != "" && !governed && (str(req.Old, "proposal") == "set" || str(req.Old, "proposal") == "reset") {
			return fmt.Errorf("%s_refused: with no policy engine judging it nobody may %s a change: install contrib/policy and seed rows for the settings", verb, verb)
		}
		return propose(ctx, req, rec, info)
	}
}

// propose is the Hook of a create, an update and a patch: it derives status, proposal and who proposed from the old record and the
// client's intent, never from what the client put in those fields.
func propose(ctx context.Context, req z0.Request, rec map[string]any, info z0.SettingInfo) error {
	old := req.Old
	key, p := str(rec, "key"), principal(ctx)
	clear := func(proposal string) {
		rec["proposal"], rec["proposed_value"], rec["proposed_by"], rec["proposed_via"], rec["proposers"] = proposal, nil, nil, nil, nil
	}
	keep := func() { // what a write that changes nothing of the value leaves as it was
		for _, f := range []string{"status", "proposed_by", "proposed_via", "proposers"} {
			rec[f] = old[f]
		}
		if old == nil {
			rec["status"], rec["proposal"] = "inactive", "none"
		}
	}
	rec["base"], _, _ = strings.Cut(key, "@")
	pending := str(old, "proposal") == "set" || str(old, "proposal") == "reset"
	want := str(rec, "proposal")
	pend := func(proposal, value string) {
		rec["value"], rec["status"] = old["value"], cmp.Or(str(old, "status"), "inactive")
		rec["proposal"], rec["proposed_value"], rec["proposed_by"], rec["proposed_via"] = proposal, orNil(value), orNil(p.Actor), orNil(p.Via)
		b, _ := json.Marshal(slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(append(proposersOf(old), ids(p)...)))), func(s string) bool { return s == "" })) // a replaced proposal keeps the earlier proposers
		rec["proposers"] = string(b)
	}
	switch {
	case pending && want == "none": // confirm: applies exactly the proposal the client names, held to the bounds of now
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
		if old == nil || str(old, "status") != "active" {
			return errors.New("nothing_to_reset: no override is in force")
		}
		if info.HighImpact {
			pend("reset", "")
			return nil
		}
		rec["value"], rec["status"] = nil, "inactive"
		clear("none")
	case old == nil || str(rec, "value") != str(old, "value"): // a set
		v := str(rec, "value")
		if err := z0.CheckSetting(ctx, key, json.RawMessage(v)); err != nil {
			return err
		}
		if info.HighImpact {
			pend("set", v)
			return nil
		}
		rec["status"] = "active"
		clear("none")
	default:
		keep()
		rec["proposal"], rec["proposed_value"] = old["proposal"], old["proposed_value"]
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

// ids are the identities of a principal: the person and the agent acting for them.
func ids(p z0.Principal) []string {
	return slices.DeleteFunc([]string{p.Actor, p.Via}, func(s string) bool { return s == "" })
}

// proposersOf is everyone who proposed to the pending proposal of m: the JSON list of proposers and, always, the person and the agent of
// the last proposal (the single-proposer columns are authoritative, the list only adds). A list that cannot be read adds nothing.
func proposersOf(m map[string]any) []string {
	var out []string
	_ = json.Unmarshal([]byte(str(m, "proposers")), &out)
	return append(out, str(m, "proposed_by"), str(m, "proposed_via"))
}

// ReadGuard is what a reader without the reveal scope may read, whatever rules the app or the policy gives it: only the rows of the keys this
// release declares and does not mark Redacted, as it declares them now (never the copy stored in a row, which an older release stamped). A
// caller with no principal reads nothing. It narrows the rules and allows nothing of its own: who may read the settings is the rows.
func (Setting) ReadGuard() z0.Rule {
	return func(ctx context.Context, _ z0.Reader, _ z0.Request) (z0.Decision, error) {
		p, ok := z0.PrincipalFrom(ctx)
		if !ok {
			return z0.Deny(), nil
		}
		if slices.Contains(p.Scopes, revealScope) {
			return z0.Allow(), nil
		}
		f, err := visible(ctx)
		if err != nil {
			return z0.Decision{}, err
		}
		return z0.Allow(f), nil
	}
}

// maxOpen is what the 64 conditions of a scope leave for the open keys: the Any node and a margin.
const maxOpen = 60

// visible is the scope of a reader without the reveal scope: the rows of the keys this release declares and does not mark Redacted, now.
// A key it no longer declares is hidden (fail closed). A row is found by its base key, so a qualified row follows its key.
func visible(ctx context.Context) (z0.Filter, error) {
	var keys []z0.Filter
	for _, d := range z0.DeclaredSettings(ctx) {
		if !d.Redacted {
			keys = append(keys, z0.Eq("base", d.Key)) // In is for ids, refs and enums only
		}
	}
	// ponytail: a scope holds 64 conditions, so a reader without reveal is served only while the release declares at most 60 open
	// settings; more fails closed. Upgrade: a core scope that takes In on a String field.
	if len(keys) > maxOpen {
		return z0.Filter{}, fmt.Errorf("settings: %d open settings are more than a scope of a reader without %s holds (%d)", len(keys), revealScope, maxOpen)
	}
	return z0.Any(keys...), nil
}
