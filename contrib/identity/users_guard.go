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
)

// frozenMembers are the members of a user that the Hook of [User] keeps from every write of the API, and that the start probes: no purpose of
// the module frees disabled_at and external_id, and the others only for the purposes of members.
var frozenMembers = []string{"email", "email_key", "email_verified_at", "disabled_at", "external_id", "mfa_confirmed_at", "credentials_changed_at"}

// errProbed ends the Do of a probe that was admitted: the Do is rolled back, so the probe leaves no user and no outbox row.
var errProbed = errors.New("identity: the probe of the User Hook was admitted")

// checkUserGuard is the start check of the Hook of the application's User: an app whose own User declares a Hook of its own that does not call
// [User.Hook] drops the guard (Go's method set: nothing else sees it), so the start asks the registered Hook what a person's patch of each member
// of frozenMembers gets, with no key of the module's. For each member it runs a Do, rolled back whatever the answer, that puts a probe user in the
// table by SQL (a create through the engine would run the handlers and leave an outbox row, and the engine writes a record once per Do) and
// patches the member as that user itself: the Hook of the module refuses; a Hook that admits it is refused here, naming the resource and the
// member. The rows of the application judge the patch as they judge any person: a patch they refuse (no row lets a person patch a user, or that
// member) proves nothing and passes, since then the rows alone refuse that write.
func (m *Module) checkUserGuard(ctx context.Context) error {
	for _, member := range frozenMembers {
		open, err := m.probeMember(ctx, member)
		switch {
		case err != nil:
			return err
		case open:
			return fmt.Errorf("identity: the Hook of the resource %q admits a person's write of the member %q: it does not keep the members of the module frozen. A User of your own with a Hook of its own must call identity.User{}.Hook() and return its error (docs/identity.md, \"Under a policy engine\")", "user", member)
		}
	}
	return nil
}

// probeMember patches member of a probe user as that user, in one Do that is rolled back, and says whether the patch was admitted.
func (m *Module) probeMember(ctx context.Context, member string) (open bool, err error) {
	id := newUUID()
	addr := "probe-" + id + "@z0-probe.invalid"
	key, err := EmailKey(addr)
	if err != nil {
		return false, err
	}
	at := time.Unix(0, 0).UTC().Format(time.RFC3339)
	value := map[string]any{"email": "other-" + addr, "email_key": "other-" + key, "external_id": "probe", "disabled_at": at, "email_verified_at": at, "mfa_confirmed_at": at, "credentials_changed_at": at}[member]
	asked := false // the patch was made: its refusal, by the Hook or by the rows, is the answer
	err = z0.Do(ctx, z0.As(z0.Principal{Actor: id, Kind: z0.KindPerson}), func(tx z0.Tx) error {
		open, asked = false, false
		if _, e := tx.SQL().Exec(tx.Context(), `INSERT INTO users (id, version, created_at, updated_at, email, email_key) VALUES ($1, 1, now(), now(), $2, $3)`, id, addr, key); e != nil {
			return e
		}
		asked = true
		if _, e := tx.Patch("user", id, map[string]any{member: value}); e != nil {
			return e
		}
		open = true
		return errProbed
	})
	if !asked {
		slog.WarnContext(ctx, "identity: the Hook of the resource user was not probed at the start: a probe user could not be put in its table (a column of your own with no default?)", "error", err)
	}
	return open, nil
}
