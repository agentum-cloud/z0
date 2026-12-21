// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/agentum-cloud/z0"
)

const (
	writes   = `"in":["create","update","patch","delete","restore"]`
	readRow  = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`
	statusOn = `{"key":"by-status","when":{"all":[{"field":"$request.action",` + writes + `},{"field":"status","eq":"%s"}]},"then":{"effect":"allow"}}`
)

// A row on status answers the same in the Hook's early question and in the rule: both see status as the Hook sets it (active on a create of a
// value, unchanged on a patch of the same value), so a row that admits only an active override admits the create, and one that admits only an
// inactive one refuses it.
func TestARowOnStatusSeesWhatTheHookSets(t *testing.T) {
	t.Parallel()
	ann := "ann" + fullScopes
	active := scoped(t, table(readRow, fmt.Sprintf(statusOn, "active")), rate)
	id := str(active.must(201, ann, "POST", "/settings", `{"key":"shop.api.rate","value":"7"}`), "id")
	active.must(200, ann, "PATCH", "/settings/"+id, `{"value":"8"}`)
	active.must(200, ann, "PATCH", "/settings/"+id, `{"value":"8"}`) // the same value: status stays as stored, active
	inactive := scoped(t, table(readRow, fmt.Sprintf(statusOn, "inactive")), rate)
	inactive.must(403, ann, "POST", "/settings", `{"key":"shop.api.rate","value":"7"}`)
}

// A write a handler makes is judged by the rule with the handler's mark: a row that admits only the handler lets its write commit, and the same
// row refuses a person.
func TestARowThatAdmitsOnlyTheHandlerLetsItsWriteCommit(t *testing.T) {
	t.Parallel()
	hd, opt := z0.WithPlugin(z0.Plugin{Name: "mover"})
	opts := append(table(readRow, `{"key":"mover","when":{"all":[{"field":"$request.handler","eq":"mover"},{"field":"$request.action","in":["create"]}]},"then":{"effect":"allow"}}`), opt)
	app, err := z0.New([]z0.Interface{}, append(opts, newPG(t).opt(t), kek, withSettings(rate), z0.WithAuth(aud, verifyScopes, "https://idp.test"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	h := hi{t, ts.URL}
	h.must(403, "ann"+fullScopes, "POST", "/settings", `{"key":"shop.api.rate","value":"7"}`)
	err = z0.Do(app.Context(t.Context()), z0.AsHandler(hd), func(tx z0.Tx) error {
		_, err := tx.Create("setting", map[string]any{"key": "shop.api.rate", "value": "7"})
		return err
	})
	if err != nil {
		t.Fatalf("the handler's write: %v", err)
	}
}
