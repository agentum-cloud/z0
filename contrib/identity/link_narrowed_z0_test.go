// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import "testing"

// W5-OD (Replay.override_do_is_inner): the Do of the override link is the row's own operation, so a login narrowed to the scopes of start_link and
// link (and no other, none of login_identities:create) links: 201 and the login_identity row; the rows of the table judge the create.
func TestANarrowedLoginLinksWithTheScopeOfTheLinkAlone(t *testing.T) {
	t.Parallel()
	r := newTokRig(t)
	d, _ := linkWorld(r)
	id, tk := r.user(t, "ann@example.com")
	r.exec(t, `UPDATE identity.token SET scopes = ARRAY['users:start_link', 'users:link'] WHERE actor = $1`, id)
	r.linked(t, d, id, s(tk, "access_token"), "s1") // 201 and a link_id, or it fails
	if n := r.liveLinks(t, id); n != 1 {
		t.Errorf("%d login_identity rows after the link of a narrowed login, want 1", n)
	}
}
