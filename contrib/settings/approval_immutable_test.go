// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/settings"
)

// allowBoth is a table that admits every request, for the setting and for its approval.
const allowBoth = `[{"name":"allow-setting","resource":"setting","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],
"default":{"effect":"deny"},"rows":[{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}},
{"name":"allow-setting-approval","resource":"setting_approval","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],
"default":{"effect":"deny"},"rows":[{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}}]`

// 18.27a F5: a Do cannot restore a withdrawn (deleted) SettingApproval, nor change a live one: the resource is Immutable, so the engine
// refuses it for the module's own writes as no route allows it. A delete still withdraws.
func TestADoCannotRestoreAWithdrawnSettingApproval(t *testing.T) {
	db := newPG(t)
	app, err := z0.New([]z0.Interface{settings.Setting{}, settings.SettingApproval{}},
		append(settings.Options(), db.opt, z0.WithSeed([]byte(allowBoth)), z0.WithSettings(maxPage), z0.WithAuth(aud, verifyHI, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ctx, as := app.Context(t.Context()), z0.As(z0.Principal{Actor: "ann", Kind: z0.KindPerson, Scopes: append(slices.Clone(writeScopes), "settings:reveal",
		"setting_approvals:read", "setting_approvals:create", "setting_approvals:update", "setting_approvals:delete", "setting_approvals:restore")})
	var id string
	if err := z0.Do(ctx, as, func(tx z0.Tx) error {
		s, err := tx.Create("setting", map[string]any{"key": "shop.api.max_page", "value": "7"})
		if err != nil {
			return err
		}
		a, err := tx.Create("setting_approval", map[string]any{"setting_id": s["id"], "record_version": 1})
		if err != nil {
			return err
		}
		id, _ = a["id"].(string)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	refused := func(name string, fn func(z0.Tx) error) {
		t.Helper()
		if err := z0.Do(ctx, as, fn); err == nil || !strings.Contains(err.Error(), "Immutable") {
			t.Errorf("%s: the Do answered %v, want an error that says Immutable", name, err)
		}
	}
	refused("a patch of a live approval", func(tx z0.Tx) error {
		_, err := tx.Patch("setting_approval", id, map[string]any{"reason": "x"})
		return err
	})
	if err := z0.Do(ctx, as, func(tx z0.Tx) error { _, err := tx.Delete("setting_approval", id); return err }); err != nil {
		t.Fatalf("the withdrawal: %v", err)
	}
	refused("the restore of a withdrawn approval", func(tx z0.Tx) error {
		_, err := tx.Restore("setting_approval", id)
		return err
	})
}
