// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
)

// DELETE /apps/{id} is one z0.Do as the person: the engine's delete of the grant (the Hook, the rows of oauth_grant, the outbox row of the
// delete) and the trigger that revokes its tokens commit together.

// grantEvents is a handler of the resource oauth_grant: it selects every write and keeps the request its Match was given.
type grantEvents struct {
	mu   sync.Mutex
	reqs []z0.Request
}

// withHandler is the Option of z0.WithPlugin of a plugin that is h alone, for a test that has no use for the Handler it returns.
func withHandler(h z0.Handler) z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: h.Name, Handler: h})
	return o
}

// withSettingsResource is the Option of a plugin that names the resource that holds the settings' overrides.
func withSettingsResource(name string) z0.Option {
	_, o := z0.WithPlugin(z0.Plugin{Name: "rows", SettingsResource: name})
	return o
}

func (g *grantEvents) option() z0.Option {
	return withHandler(z0.Handler{Name: "grants", Resources: []string{"oauth_grant"},
		Func: func(context.Context, http.Handler, z0.Event) error { return nil },
		Match: func(_ context.Context, r z0.Request) []string {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.reqs = append(g.reqs, r)
			return []string{"heard"}
		}})

}

// The delete of a grant leaves ONE outbox row (op delete, the person, the version the delete made) in the transaction that ends its tokens, and the
// row points at the stored grant, whose revoked_at the trigger set (generated_read_back: nothing is told of a record that is not the stored one).
func TestDeleteAppLeavesTheOutboxRowOfTheDeleteAndEndsTheTokensTogether(t *testing.T) {
	t.Parallel()
	ev := &grantEvents{}
	l := newLeavingOn(t, append(ownSeed(noteTable, tableOf("oauth_grant", "", ownGrants, moduleEndsGrants)), ev.option()))
	gid, access, refresh := l.grant(t, l.ann)
	if c, _, _ := l.r.do(t, "DELETE", "/auth/apps/"+gid, l.annTok, ""); c != 204 {
		t.Fatalf("DELETE /apps: %d", c)
	}
	rows := `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_grant' AND op = 'delete' AND record_id = '` + gid + `' AND actor = '` + l.ann + `' AND handler = 'grants' AND tags = ARRAY['heard']`
	if n := l.r.count(t, rows); n != 1 {
		t.Errorf("%d outbox rows of the delete (op delete, the person), want 1", n)
	}
	if n := l.r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_grant'`); n != 1 {
		t.Errorf("%d outbox rows of oauth_grant, want only the one of the delete", n)
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 401 || l.live(t, gid) != 0 {
		t.Errorf("the grant is deleted and its tokens live: %d, %d live", c, l.live(t, gid))
	}
	if c, out := l.refresh(t, refresh); c != 400 || out["error"] != "invalid_grant" {
		t.Errorf("the refresh token: %d %v", c, out)
	}
	ev.mu.Lock()
	defer ev.mu.Unlock()
	var del *z0.Request
	for i := range ev.reqs {
		if ev.reqs[i].Op == z0.OpDelete {
			del = &ev.reqs[i]
		}
	}
	switch {
	case del == nil:
		t.Fatal("the handler was not asked about the delete")
	case del.Actor != l.ann || del.Kind != z0.KindPerson:
		t.Errorf("the delete is the person's own: actor %q kind %q", del.Actor, del.Kind)
	case del.Old["id"] != gid:
		t.Errorf("the handler was asked about %v, want the grant %s", del.Old["id"], gid)
	}
	// the row points at the stored grant at the version the delete made, which holds what the trigger set (a delete's request has no New)
	if n := l.r.count(t, `SELECT count(*) FROM z0_outbox o JOIN oauth_grants g ON g.id = o.record_id WHERE o.op = 'delete' AND o.version = g.version AND g.revoked_at IS NOT NULL AND g.deleted_at IS NOT NULL`); n != 1 {
		t.Errorf("%d outbox rows at the stored version of an ended grant, want 1", n)
	}
}

// A deny row refuses the delete in the transaction: 403, the grant and its tokens stand, no outbox row (a person's own act, judged as every
// request is). Another person's id and an unknown one are the 404 they were, whatever the rows say.
func TestDeleteAppRefusedByARowEndsNothingAndAnotherPersonsIdIsStill404(t *testing.T) {
	t.Parallel()
	ev := &grantEvents{}
	deny := `{"key":"no-end","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"deny"}}` // the person's (the handler ends it for them, kind person), not the module's own (kind unknown)
	l := newLeavingOn(t, append(ownSeed(noteTable, tableOf("oauth_grant", "", deny, ownGrants, moduleEndsGrants)), ev.option()))
	gid, access, _ := l.grant(t, l.ann)
	if c, _, _ := l.r.do(t, "DELETE", "/auth/apps/"+gid, l.annTok, ""); c != 403 {
		t.Errorf("a deny row: %d, want 403", c)
	}
	if n := l.r.count(t, `SELECT count(*) FROM oauth_grants WHERE id = '`+gid+`' AND revoked_at IS NULL AND deleted_at IS NULL`); n != 1 || l.live(t, gid) != 2 {
		t.Errorf("a refused delete ended something: %d grants live, %d tokens", n, l.live(t, gid))
	}
	if c, _, _ := l.r.do(t, "GET", "/notes", access, ""); c != 200 {
		t.Errorf("the token of the refused delete: %d", c)
	}
	if n := l.r.count(t, `SELECT count(*) FROM z0_outbox WHERE resource = 'oauth_grant'`); n != 0 {
		t.Errorf("%d outbox rows after a refusal", n)
	}
	bobs, _, _ := l.grant(t, l.bob)
	for name, id := range map[string]string{"another person's": bobs, "unknown": "00000000-0000-4000-8000-000000000001"} {
		if c, _, _ := l.r.do(t, "DELETE", "/auth/apps/"+id, l.annTok, ""); c != 404 {
			t.Errorf("%s id: %d, want 404", name, c)
		}
	}
}
