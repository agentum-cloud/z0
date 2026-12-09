// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
)

// userFields are the fields of identity.User: what a User of the application's own that does not embed identity.User declares.
type userFields struct{}

func (userFields) Fields() []z0.Field { return identity.User{}.Fields() }

// openHook is the Hook of an application that wrote its own and dropped the guard: it admits every write.
type openHook struct{ userFields }

func (openHook) Hook() z0.Hook {
	return func(context.Context, z0.Request, map[string]any) error { return nil }
}

// wrapsHook calls the module's Hook inside its own and returns its error.
type wrapsHook struct{ userFields }

func (wrapsHook) Hook() z0.Hook {
	h := identity.User{}.Hook()
	return func(ctx context.Context, req z0.Request, rec map[string]any) error { return h(ctx, req, rec) }
}

// leakyHook calls the module's Hook but shows it the old credentials_changed_at, so the guard of that one member is dropped (external_id and
// disabled_at are outside the fields of the shipped row person-patches-own-user: the rows alone keep them, so the probe cannot see them leak).
type leakyHook struct{ userFields }

func (leakyHook) Hook() z0.Hook {
	h := identity.User{}.Hook()
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		seen := maps.Clone(rec)
		seen["credentials_changed_at"] = req.Old["credentials_changed_at"]
		return h(ctx, req, seen)
	}
}

// noHook is a User of the application's own with no Hook at all.
type noHook struct{ userFields }

// startWith starts the app of the module (and its seed of the user's table) with user as the resource of the users, and answers the error of the start.
func startWith(t *testing.T, user z0.Interface, userRows string) error {
	t.Helper()
	return startWithDB(t, user, userRows, "")
}

// startWithDB is startWith on a database that ran alter first (a column of the application's own) and a module made with opts.
func startWithDB(t *testing.T, user z0.Interface, userRows, alter string, opts ...identity.Option) error {
	t.Helper()
	pool := identity.NewDB(t, nil)
	if alter != "" {
		if _, err := pool.Exec(context.Background(), alter); err != nil {
			t.Fatal(err)
		}
	}
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	app, err := z0.New([]z0.Interface{user, identity.Session{}, identity.APIKey{}}, append(append(m.Options(), z0.WithPool(pool), z0.WithAuth(resource, verify, "https://idp.example")), seedOf(userRows, tableOf("api_key", "", moduleEndsKeys))...)...)
	if err == nil {
		t.Cleanup(app.Close)
	}
	return err
}

// An application whose User declares a Hook of its own that does not call the module's drops the guard (the method of the outer type shadows the
// promoted one): the start refuses, naming the resource and the member that a person could write.
func TestTheStartRefusesAUserWhoseOwnHookDropsTheGuard(t *testing.T) {
	t.Parallel()
	type User struct {
		z0.Schema
		openHook
	}
	err := startWith(t, User{}, userTable)
	if err == nil || !strings.Contains(err.Error(), `"user"`) || !strings.Contains(err.Error(), `"email"`) || !strings.Contains(err.Error(), "identity.User{}.Hook()") {
		t.Errorf("the start of an app whose User admits every write: %v", err)
	}
}

// A Hook that keeps every member but one is refused naming that member.
func TestTheStartNamesTheMemberAHookLetsThrough(t *testing.T) {
	t.Parallel()
	type User struct {
		z0.Schema
		leakyHook
	}
	err := startWith(t, User{}, userTable)
	if err == nil || !strings.Contains(err.Error(), `"credentials_changed_at"`) || strings.Contains(err.Error(), `"email"`) {
		t.Errorf("the start of an app whose Hook lets credentials_changed_at through: %v", err)
	}
}

// A User with no Hook has no guard either.
func TestTheStartRefusesAUserWithNoHook(t *testing.T) {
	t.Parallel()
	type User struct {
		z0.Schema
		noHook
	}
	if err := startWith(t, User{}, userTable); err == nil || !strings.Contains(err.Error(), `"email"`) {
		t.Errorf("the start of an app whose User has no Hook: %v", err)
	}
}

// An app that calls the module's Hook inside its own starts.
func TestTheStartAdmitsAUserWhoseHookCallsTheModulesHook(t *testing.T) {
	t.Parallel()
	type User struct {
		z0.Schema
		wrapsHook
	}
	if err := startWith(t, User{}, userTable); err != nil {
		t.Errorf("a wrapping Hook: %v", err)
	}
}

// The module's own User starts (the application's that embeds identity.User, the promoted Hook, is TestUserExtendedByEmbedding's rig).
func TestTheStartAdmitsTheModulesUser(t *testing.T) {
	t.Parallel()
	if err := startWith(t, identity.User{}, userTable); err != nil {
		t.Error(err)
	}
}

// Rows that let no person create a user stop the start, naming the row: no sign-up could be made.
func TestTheStartWithRowsThatRefuseAPersonCreateIsRefused(t *testing.T) {
	t.Parallel()
	err := startWith(t, identity.User{}, tableOf("user", "", ownUserRow, personPatchesUser))
	if err == nil || !strings.Contains(err.Error(), "person-creates-user") {
		t.Errorf("the start of an app whose rows refuse a person's create of a user: %v", err)
	}
}

// Rows that let a person create but not patch their own user stop the start, naming the row: no proof could be made.
func TestTheStartWithRowsThatRefuseAPersonPatchIsRefused(t *testing.T) {
	t.Parallel()
	rows := tableOf("user", "", ownUserRow, personCreatesUser)
	if err := startWith(t, identity.User{}, rows); err == nil || !strings.Contains(err.Error(), "person-patches-own-user") {
		t.Errorf("the module's User: the start of an app whose rows refuse a person's patch of their own user: %v", err)
	}
	type User struct {
		z0.Schema
		openHook
	}
	if err := startWith(t, User{}, rows); err == nil || !strings.Contains(err.Error(), "person-patches-own-user") {
		t.Errorf("an open Hook: the start of an app whose rows refuse a person's patch of their own user: %v", err)
	}
}

// reqUser is a User of an application with a column of its own that is NOT NULL and has no default, and a Hook that drops the guard.
type reqUser struct {
	z0.Schema
	openHook
}

func (reqUser) Fields() []z0.Field {
	return append(identity.User{}.Fields(), z0.String("tenant").MaxLen(20))
}

// reqWrap is the same with the module's Hook called.
type reqWrap struct {
	z0.Schema
	wrapsHook
}

func (reqWrap) Fields() []z0.Field {
	return append(identity.User{}.Fields(), z0.String("tenant").MaxLen(20))
}

const requireTenant = `ALTER TABLE users ADD COLUMN tenant text NOT NULL`

// The probe user cannot be inserted (a required column of the app's own, no user to copy): the start is refused, naming the column and the two
// ways out, whatever the Hook does.
func TestTheStartIsRefusedWhenTheProbeUserCannotBeInserted(t *testing.T) {
	t.Parallel()
	type User struct{ reqUser }
	err := startWithDB(t, User{}, userTable, requireTenant)
	if err == nil || !strings.Contains(err.Error(), "tenant") || !strings.Contains(err.Error(), "Default") || !strings.Contains(err.Error(), "WithoutStartProbe") {
		t.Errorf("the start of an app with an open Hook and a required column: %v", err)
	}
}

// WithoutStartProbe is the explicit way out: the app starts, whatever its Hook does.
func TestWithoutStartProbeStartsAnAppWithARequiredColumn(t *testing.T) {
	t.Parallel()
	type User struct{ reqUser }
	if err := startWithDB(t, User{}, userTable, requireTenant, identity.WithoutStartProbe()); err != nil {
		t.Errorf("the start with WithoutStartProbe: %v", err)
	}
}

// With a user in the table the probe user is a copy of it: a required column of the app's own is filled, the Hook is asked, and the guard that
// is dropped is found; with the module's Hook called the app starts.
func TestTheProbeUserIsACopyOfAnExistingUser(t *testing.T) {
	t.Parallel()
	const existing = requireTenant + `; INSERT INTO users (id, version, created_at, updated_at, email, email_key, tenant) VALUES (gen_random_uuid(), 1, now(), now(), 'a@x.example', 'a@x.example', 'acme')`
	t.Run("open", func(t *testing.T) {
		t.Parallel()
		type User struct{ reqUser }
		if err := startWithDB(t, User{}, userTable, existing); err == nil || !strings.Contains(err.Error(), `"email"`) {
			t.Errorf("an open Hook and a required column, a user to copy: %v", err)
		}
	})
	t.Run("wrapped", func(t *testing.T) {
		t.Parallel()
		type User struct{ reqWrap }
		if err := startWithDB(t, User{}, userTable, existing); err != nil {
			t.Errorf("the module's Hook and a required column, a user to copy: %v", err)
		}
	})
}
