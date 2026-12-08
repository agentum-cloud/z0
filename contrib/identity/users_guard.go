// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/jackc/pgx/v5/pgconn"
)

// frozenMembers are the members of a user that the Hook of [User] keeps from every write of the API, and that the start probes: no purpose of
// the module frees disabled_at and external_id, and the others only for the purposes of members.
var frozenMembers = []string{"email", "email_key", "email_verified_at", "disabled_at", "external_id", "mfa_confirmed_at", "credentials_changed_at"}

// errProbed ends the Do of a probe that was admitted: the Do is rolled back, so the probe leaves no user and no outbox row.
var errProbed = errors.New("identity: the probe of the User Hook was admitted")

// WithoutStartProbe leaves the start check of the Hook of the application's User and of the rows `person-creates-user` and
// `person-patches-own-user` out of [Module.Options] (Experimental). It is UNSAFE: the module then trusts that the Hook of your User keeps the
// members of the module frozen (a User of your own that does not call [User.Hook] drops the guard, and nothing says so) and that the two rows
// exist (without them every sign-up and proof answers 503 at the request, not at the start). Use it only when the start cannot put a probe
// user in the table (a NOT NULL column of your own with no Default or Generated, and no user to copy) and you cannot give the column one.
func WithoutStartProbe() Option { return func(o *options) { o.noStartProbe = true } }

// A way to put the probe user in the table: a copy of an existing user, else a row of the column defaults.
type insertWay func(tx z0.Tx, id, addr, key string) error

var errNoUserToCopy = errors.New("identity: no user to copy")

// copyUser inserts the probe user as a copy of the oldest live user (every column of an application's own included, so a required one is filled), with
// a new id and address and none of the members the Hook freezes.
func copyUser(tx z0.Tx, id, addr, key string) error {
	tag, err := tx.SQL().Exec(tx.Context(), `INSERT INTO users SELECT (jsonb_populate_record(NULL::users, to_jsonb(u) || jsonb_build_object('id', $1::text, 'email', $2::text, 'email_key', $3::text, 'version', 1, 'created_at', now(), 'updated_at', now(), 'deleted_at', NULL, 'external_id', NULL, 'email_verified_at', NULL, 'mfa_confirmed_at', NULL, 'credentials_changed_at', NULL, 'disabled_at', NULL))).* FROM users u WHERE u.deleted_at IS NULL ORDER BY u.created_at, u.id LIMIT 1`, id, addr, key)
	if err == nil && tag.RowsAffected() == 0 {
		err = errNoUserToCopy
	}
	return err
}

// defaultsUser inserts the probe user from the column defaults: id, email and email_key only.
func defaultsUser(tx z0.Tx, id, addr, key string) error {
	_, err := tx.SQL().Exec(tx.Context(), `INSERT INTO users (id, version, created_at, updated_at, email, email_key) VALUES ($1, 1, now(), now(), $2, $3)`, id, addr, key)
	return err
}

// checkUserGuard is the start check of the Hook of the application's User and of the two rows of a person: it fails closed. An app whose own User
// declares a Hook of its own that does not call [User.Hook] drops the guard (Go's method set: nothing else sees it), so the start asks the
// registered Hook what a person's patch of each member of frozenMembers gets, with no key of the module's. For each member it runs a Do, rolled
// back whatever the answer, that puts a probe user in the table by SQL (a create through the engine would run the handlers and leave an outbox row,
// and the engine writes a record once per Do) and patches the member as that user itself: the Hook of the module refuses; a Hook that admits it is
// refused here, naming the resource and the member. The probe user is a copy of an existing user (new id and address), else made from the column
// defaults; when it cannot be inserted (a column of your own that is NOT NULL with no default, a unique tuple) the start is refused, naming the column
// and the two ways out: a Default or Generated on the column, or [WithoutStartProbe]. The rows are asked too: the rows of the application must let a
// person create a user and patch their own (`person-creates-user`, `person-patches-own-user`), or no sign-up and no proof could be made: a
// missing one stops the start naming it. The probe is a lint, not a guard: it asks one question, a person's own patch of each member, so a Hook that
// admits another principal's write is not found by it.
func (m *Module) checkUserGuard(ctx context.Context) error {
	if m.opt.noStartProbe {
		slog.WarnContext(ctx, "identity: WithoutStartProbe: the Hook of the resource user and the rows person-creates-user and person-patches-own-user are NOT checked at the start")
		return nil
	}
	if err := m.checkPersonRows(ctx); err != nil {
		return err
	}
	var way insertWay
	var failed []error
	for _, w := range []insertWay{copyUser, defaultsUser} {
		res, err := m.probeMember(ctx, frozenMembers[0], w)
		if err != nil {
			return err
		}
		if res.asked {
			way = w
			break
		}
		failed = append(failed, res.insertErr)
	}
	if way == nil {
		return cannotProbe(failed[len(failed)-1])
	}
	for _, member := range frozenMembers {
		res, err := m.probeMember(ctx, member, way)
		switch {
		case err != nil:
			return err
		case res.open:
			return fmt.Errorf("identity: the Hook of the resource %q admits a person's write of the member %q: it does not keep the members of the module frozen. A User of your own with a Hook of its own must call identity.User{}.Hook() and return its error (docs/identity.md, \"Under a policy engine\")", "user", member)
		}
	}
	return nil
}

// cannotProbe is the refusal of a start that could not put a probe user in the table.
func cannotProbe(err error) error {
	what := fmt.Sprint(err)
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok {
		what = pg.Message
		switch {
		case pg.ColumnName != "":
			what += " (the column " + pg.ColumnName + ")"
		case pg.ConstraintName != "":
			what += " (the constraint " + pg.ConstraintName + ")"
		}
	}
	return fmt.Errorf("identity: the start cannot put a probe user in the table users to ask the Hook of the resource user (%s). Give that column a Default or Generated in your User, or start the module with identity.WithoutStartProbe(), which is unsafe: the module then trusts the Hook of your User and the two rows of a person (docs/identity.md, \"Under a policy engine\")", what)
}

// checkPersonRows asks the rows of the application, as a person, whether a person may create a user (the sign-up and CreateUser) and patch their
// own (a proof, a reset, a factor), with the rows' own question ([z0.Allowed]) on a made-up record, so no stored user and no read row is needed.
func (m *Module) checkPersonRows(ctx context.Context) error {
	id := newUUID()
	addr := "probe-" + id + "@z0-probe.invalid"
	key, err := EmailKey(addr)
	if err != nil {
		return err
	}
	person := z0.Principal{Actor: id, Kind: z0.KindPerson}
	record := map[string]any{"id": id, "email": addr, "email_key": key}
	changed := map[string]any{"id": id, "email": addr, "email_key": key, "email_verified_at": time.Now().UTC().Format(time.RFC3339)}
	for _, q := range []struct {
		row, what string
		req       z0.Request
	}{
		{"person-creates-user: `$request.action` create and `$request.kind` person, on user", "create a user", z0.Request{Resource: "user", Op: z0.OpCreate, New: record}},
		{"person-patches-own-user: `$request.action` patch, `$request.kind` person and `id` `$actor.id`, on user, with the `fields` of the module's purposes", "patch their own user", z0.Request{Resource: "user", Op: z0.OpPatch, Old: record, New: changed}},
	} {
		switch err := z0.Allowed(ctx, q.req, person); {
		case err == nil:
		case errors.Is(err, z0.ErrForbidden):
			return errors.New("identity: the rows of the application do not let a person " + q.what + ": add the row " + q.row + " (docs/identity.md, \"The rows the module needs\"); without it every sign-up, proof and reset answers 503. WithoutStartProbe() skips this check (unsafe)")
		default:
			return fmt.Errorf("identity: the start could not ask the rows whether a person may %s: %w", q.what, err)
		}
	}
	return nil
}

// probeResult is what a probe of one member found: open, the patch was admitted; asked, the probe user could be inserted (else insertErr says why).
type probeResult struct {
	open, asked bool
	insertErr   error
}

// probeMember patches member of a probe user as that user, in one Do that is rolled back, and says what became of the patch.
func (m *Module) probeMember(ctx context.Context, member string, insert insertWay) (res probeResult, err error) {
	id := newUUID()
	addr := "probe-" + id + "@z0-probe.invalid"
	key, err := EmailKey(addr)
	if err != nil {
		return res, err
	}
	at := time.Unix(0, 0).UTC().Format(time.RFC3339)
	value := map[string]any{"email": "other-" + addr, "email_key": "other-" + key, "external_id": "probe", "disabled_at": at, "email_verified_at": at, "mfa_confirmed_at": at, "credentials_changed_at": at}[member]
	err = z0.Do(ctx, z0.As(z0.Principal{Actor: id, Kind: z0.KindPerson}), func(tx z0.Tx) error {
		res = probeResult{}
		if e := insert(tx, id, addr, key); e != nil {
			res.insertErr = e
			return e
		}
		res.asked = true
		if _, e := tx.Patch("user", id, map[string]any{member: value}); e != nil {
			return e
		}
		res.open = true
		return errProbed
	})
	if !res.asked && res.insertErr == nil {
		res.insertErr = err // the Do did not reach the insert (no transaction)
	}
	return res, nil // every branch ends the Do with an error: the Do is rolled back, and what the probe found is in res
}
