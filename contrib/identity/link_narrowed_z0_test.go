// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
)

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

// W5-OD with W5-M: a login narrowed to the scope of change_password alone changes the password (204), and the notice is one row of mail in the
// same Do: the writes of the Do (the user, the notice) ask no scope of the token, the rows judge them.
func TestANarrowedLoginChangesThePasswordAndTheNoticeIsOneRow(t *testing.T) {
	t.Parallel()
	r := newMailRig(t, func(context.Context, mail.Message) error { return nil })
	id, tk := r.user(t, "ann@example.com")
	r.exec(t, `UPDATE identity.token SET scopes = ARRAY['users:change_password'] WHERE actor = $1`, id)
	if c, out, _ := r.do(t, "POST", "/auth/password", s(tk, "access_token"), `{"current":"correct horse battery","new":"a brand new password"}`); c != 204 {
		t.Fatalf("the change of a narrowed login: %d %v", c, out)
	}
	var n int
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM mails WHERE purpose = $1`, identity.PurposePasswordChanged).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d password_changed mail rows, want 1 (%v)", n, err)
	}
}
