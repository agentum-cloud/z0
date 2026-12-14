// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

// W5-M delta review DH1, DL1 and DL2: a notice never rolls back the security write it reports when that write tightens security. The count of a
// wrong second-factor code, its lock and the cleanup of a factor reset commit on their own; the notice follows in a Do of its own.

import (
	"strconv"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
)

// noMailRow puts the table of mail of the app in force WITHOUT the row identity-creates-mail: the app lists the plugin and lacks the row the
// module needs, so every create of a mail by the module is refused.
func (r *tokRig) noMailRow(t *testing.T) {
	t.Helper()
	setTable(t, r.srv.URL, "mail", rowsTable("", mailEnds))
}

// A client's Accept-Language never decides whether a wrong code counts: a bidirectional control or a C1 control in it (a header the server takes,
// bytes from 0x80 up) is parsed away to the app's default locale, so the mail row is valid, and the count and the lock commit at the cap, at both
// callers of the judge. The owner is told, with no locale.
func TestACapReachedWithAHostileLocaleStillLocks(t *testing.T) {
	t.Parallel()
	for _, hdr := range []string{"en\u202eus", "en\u0085us"} {
		t.Run("remove_factor "+strconv.Quote(hdr), func(t *testing.T) {
			t.Parallel()
			r := enrolledUser(t)
			r.setFailures(t, 9)
			r.sql(t, `DELETE FROM identity.attempt`)
			c, out, _ := r.do(t, "DELETE", "/auth/mfa", r.login, `{"code":"`+r.code(t, r.secret, 3)+`"}`, "Accept-Language", hdr)
			if c != 403 || s(out, "code") != "invalid_code" {
				t.Fatalf("the wrong code that reaches the cap: %d %v", c, out)
			}
			r.lockedAtTheCap(t)
		})
		t.Run("login_mfa "+strconv.Quote(hdr), func(t *testing.T) {
			t.Parallel()
			r := enrolledUser(t)
			r.setFailures(t, 9)
			ch := r.password(t)
			c, out, _ := r.do(t, "POST", "/auth/login/mfa", "", `{"challenge":"`+ch+`","code":"`+r.code(t, r.secret, 3)+`"}`, "Accept-Language", hdr)
			if c != 401 || s(out, "code") != "invalid_code" {
				t.Fatalf("the wrong code that reaches the cap: %d %v", c, out)
			}
			r.lockedAtTheCap(t)
		})
	}
}

// lockedAtTheCap checks the factor of the rig is at the cap and locked, and that its owner was told, with the default locale.
func (r *mfaRig) lockedAtTheCap(t *testing.T) {
	t.Helper()
	if n := r.failures(t); n != 10 {
		t.Errorf("%d failures, want the cap of 10", n)
	}
	if !r.locked(t, r.login) {
		t.Error("the update that reached the cap left no mfa_locked_until")
	}
	if m := r.mails.next(t); m.Purpose != identity.PurposeFactorLocked || m.To != r.email || m.Locale != "" {
		t.Errorf("the notice: %q to %q in %q", m.Purpose, m.To, m.Locale)
	}
}

// An app that lists the mail plugin and lacks the row for the module's create of a mail still locks: the lock commits, the notice fails alone (an
// error in the log), at both callers of the judge.
func TestTheLockCommitsWhenItsNoticeIsRefused(t *testing.T) {
	t.Parallel()
	t.Run("remove_factor", func(t *testing.T) {
		t.Parallel()
		r := enrolledUser(t)
		r.noMailRow(t)
		r.setFailures(t, 9)
		r.remove(t, r.login, r.code(t, r.secret, 3), 403, "invalid_code")
		if n := r.failures(t); n != 10 {
			t.Errorf("%d failures, want the cap of 10", n)
		}
		if !r.locked(t, r.login) {
			t.Error("the refused notice rolled the lock back")
		}
		r.remove(t, r.login, r.code(t, r.secret, 0), 403, "factor_locked")
		r.mails.none(t, "the row is not there")
	})
	t.Run("login_mfa", func(t *testing.T) {
		t.Parallel()
		r := enrolledUser(t)
		r.noMailRow(t)
		r.setFailures(t, 9)
		r.second(t, r.password(t), "code", r.code(t, r.secret, 3), 401)
		if n := r.failures(t); n != 10 {
			t.Errorf("%d failures, want the cap of 10", n)
		}
		if !r.locked(t, r.login) {
			t.Error("the refused notice rolled the lock back")
		}
		r.mails.none(t, "the row is not there")
	})
}

// The cleanup of a factor reset (the factor and its recovery codes) commits whatever its notice does: an app with no row for the module's create
// of a mail loses the notice (an error in the log), never the cleanup.
func TestAFactorResetCleanupCommitsWhenItsNoticeFails(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.r.confirmed(t, o.annTok) // the notice of the confirm is a row of the transaction: the row is still there
	o.r.noMailRow(t)
	if c := o.act(t, o.bobTok, o.ann, "factor_reset"); c != 200 {
		t.Fatalf("factor_reset: %d", c)
	}
	eventually(t, "the factor and the recovery codes of ann are left", func() bool {
		return o.r.count(t, `SELECT count(*) FROM identity.mfa WHERE user_id = '`+o.ann+`'`)+o.r.count(t, `SELECT count(*) FROM identity.recovery WHERE user_id = '`+o.ann+`'`) == 0
	})
}
