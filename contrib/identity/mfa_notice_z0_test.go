// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

// W5-M delta review DH1, DL1 and DL2: a notice never rolls back the security write it reports when that write tightens security. The count of a
// wrong second-factor code, its lock and the cleanup of a factor reset commit whatever their notice does. W6-IL (deferred D2L1): the notice is a
// row of the same transaction, so a committed lock has it and a failure before the COMMIT leaves neither; a refused notice runs the transaction
// again without it.

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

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
		t.Run("remove_authenticator "+strconv.Quote(hdr), func(t *testing.T) {
			t.Parallel()
			r := enrolledUser(t)
			r.setFailures(t, 9)
			r.sql(t, `DELETE FROM attempt`)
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
		t.Error("the update that reached the cap left no authenticator_locked_until")
	}
	if m := r.mails.next(t); m.Purpose != identity.PurposeAuthenticatorLocked || m.To != r.email || m.Locale != "" {
		t.Errorf("the notice: %q to %q in %q", m.Purpose, m.To, m.Locale)
	}
}

// An app that lists the mail plugin and lacks the row for the module's create of a mail still locks: the lock commits, the notice fails alone (an
// error in the log), at both callers of the judge.
func TestTheLockCommitsWhenItsNoticeIsRefused(t *testing.T) {
	t.Parallel()
	t.Run("remove_authenticator", func(t *testing.T) {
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
		r.remove(t, r.login, r.code(t, r.secret, 0), 403, "authenticator_locked")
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
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 204 {
		t.Fatalf("reset_factors: %d", c)
	}
	eventually(t, "the factor and the recovery codes of ann are left", func() bool {
		return o.r.count(t, `SELECT count(*) FROM mfa WHERE user_id = '`+o.ann+`'`)+o.r.count(t, `SELECT count(*) FROM recovery WHERE user_id = '`+o.ann+`'`) == 0
	})
}

// crashAtCommit makes every COMMIT that inserted a row of mails fail (a deferred trigger that raises): a failure after the lock's statement and its
// notice's, before the COMMIT. undo drops the trigger; the end of the test drops the function, so the database is lent again as it was.
func (r *tokRig) crashAtCommit(t *testing.T) (undo func()) {
	t.Helper()
	r.sql(t, `CREATE FUNCTION crash_at_commit() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'a crash before the commit'; END$$`)
	t.Cleanup(func() { r.sql(t, `DROP FUNCTION crash_at_commit() CASCADE`) })
	r.sql(t, `CREATE CONSTRAINT TRIGGER crash_at_commit AFTER INSERT ON mails DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION crash_at_commit()`)
	return func() { r.sql(t, `DROP TRIGGER crash_at_commit ON mails`) }
}

// D2L1: the wrong code that reaches the cap writes the count, the lock and the notice in one transaction, at both callers of the judge. A failure
// after the lock's statement and before the COMMIT leaves neither the lock nor the notice (the count is still 9); the same code once the failure
// is gone commits the lock with its notice row.
func TestALockAndItsNoticeCommitTogether(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"remove_authenticator", "login_mfa"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			r := enrolledUser(t)
			r.setFailures(t, 9)
			wrong := func(status int) {
				t.Helper()
				if path == "remove_authenticator" {
					code := "invalid_code"
					if status != 403 {
						code = ""
					}
					r.remove(t, r.login, r.code(t, r.secret, 3), status, code)
					return
				}
				r.second(t, r.password(t), "code", r.code(t, r.secret, 3), status)
			}
			undo := r.crashAtCommit(t)
			wrong(503)
			if n := r.failures(t); n != 9 {
				t.Errorf("the transaction that failed before its COMMIT left %d failures, want 9", n)
			}
			if r.locked(t, r.login) {
				t.Error("the transaction that failed before its COMMIT left the lock")
			}
			if n := r.count(t, `SELECT count(*) FROM mails WHERE purpose = '`+identity.PurposeAuthenticatorLocked+`'`); n != 0 {
				t.Errorf("the transaction that failed before its COMMIT left %d notices", n)
			}
			undo()
			status := 403
			if path == "login_mfa" {
				status = 401
			}
			wrong(status)
			if n := r.failures(t); n != 10 || !r.locked(t, r.login) {
				t.Errorf("the committed wrong code: %d failures, locked %v", n, r.locked(t, r.login))
			}
			if n := r.count(t, `SELECT count(*) FROM mails WHERE purpose = '`+identity.PurposeAuthenticatorLocked+`' AND "to" = '`+r.email+`'`); n != 1 {
				t.Errorf("the committed lock has %d notice rows, want 1", n)
			}
			if m := r.mails.next(t); m.Purpose != identity.PurposeAuthenticatorLocked {
				t.Errorf("the notice sent: %q", m.Purpose)
			}
		})
	}
}

// D2L1 for the cleanup of a factor reset: a failure before the COMMIT leaves the factor and no notice; without it the cleanup commits with its
// notice row.
func TestAFactorResetAndItsNoticeCommitTogether(t *testing.T) {
	t.Parallel()
	o := newOffboard(t)
	o.r.confirmed(t, o.annTok)
	left := func() int {
		return o.r.count(t, `SELECT count(*) FROM mfa WHERE user_id = '`+o.ann+`'`) + o.r.count(t, `SELECT count(*) FROM recovery WHERE user_id = '`+o.ann+`'`)
	}
	notices := func() int {
		return o.r.count(t, `SELECT count(*) FROM mails WHERE purpose = '`+identity.PurposeFactorReset+`'`)
	}
	undo := o.r.crashAtCommit(t)
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 503 {
		t.Fatalf("reset_factors that fails before its COMMIT: %d, want 503", c)
	}
	if left() == 0 || notices() != 0 {
		t.Errorf("the reset that failed before its COMMIT left %d rows of the factor and %d notices", left(), notices())
	}
	undo()
	if c := o.act(t, o.bobTok, o.ann, "reset_factors"); c != 204 {
		t.Fatalf("reset_factors: %d", c)
	}
	if left() != 0 || notices() != 1 {
		t.Errorf("the committed reset left %d rows of the factor and %d notices, want 0 and 1", left(), notices())
	}
	// a user that is not there is not found, whichever run of the transaction reads it
	if c, out, _ := o.r.do(t, "POST", "/users/6f9619ff-8b86-4011-b42d-00c04fc964ff/reset_factors", o.bobTok, `{}`); c != 404 {
		t.Errorf("reset_factors of no user: %d %v, want 404", c, out)
	}
}

// onStatement runs fn once, at the first statement whose SQL holds match, before it is sent.
type onStatement struct {
	match string
	fn    atomic.Value // func()
	once  sync.Once
}

func (o *onStatement) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if f, _ := o.fn.Load().(func()); f != nil && strings.Contains(d.SQL, o.match) {
		o.once.Do(f)
	}
	return ctx
}

func (*onStatement) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// The transaction of a remove_authenticator reads the freshness of the caller's login again (callerTell's needFresh, credentialOK): a login that goes
// stale after the check of the caller (reauth, whose read of the password is the moment) and before the transaction is the 401 step-up, and
// nothing is removed.
func TestARemoveReadsTheFreshnessOfTheLoginAgainInItsTransaction(t *testing.T) {
	t.Parallel()
	tr := &onStatement{match: "LEFT JOIN password w ON w.user_id = u.id"}
	r := enrolledTraced(t, tr)
	tr.fn.Store(func() {
		if _, err := r.pool.Exec(context.Background(), `UPDATE token SET auth_time = now() - interval '11 minutes' WHERE kind = 'access'`); err != nil {
			t.Error(err)
		}
	})
	r.remove(t, r.login, r.code(t, r.secret, 0), 401, "insufficient_user_authentication")
	if n := r.count(t, `SELECT count(*) FROM mfa WHERE confirmed_at IS NOT NULL`); n != 1 {
		t.Errorf("the remove of a login that went stale left %d factors on, want 1", n)
	}
}
