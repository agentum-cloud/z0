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

// leakyHook calls the module's Hook but shows it the old external id, so the guard of that one member is dropped.
type leakyHook struct{ userFields }

func (leakyHook) Hook() z0.Hook {
	h := identity.User{}.Hook()
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		seen := maps.Clone(rec)
		seen["external_id"] = req.Old["external_id"]
		return h(ctx, req, seen)
	}
}

// noHook is a User of the application's own with no Hook at all.
type noHook struct{ userFields }

// startWith starts the app of the module (and its seed of the user's table) with user as the resource of the users, and answers the error of the start.
func startWith(t *testing.T, user z0.Interface, userRows string) error {
	t.Helper()
	pool := identity.NewDB(t, nil)
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true})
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
	if err == nil || !strings.Contains(err.Error(), `"external_id"`) || strings.Contains(err.Error(), `"email"`) {
		t.Errorf("the start of an app whose Hook lets external_id through: %v", err)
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

// With rows that let no person create a user nothing can be asked of the Hook: the rows alone refuse the person, and the app starts.
func TestTheStartWithRowsThatRefuseAPersonStillStarts(t *testing.T) {
	t.Parallel()
	type User struct {
		z0.Schema
		openHook
	}
	if err := startWith(t, User{}, tableOf("user", "", ownUserRow)); err != nil {
		t.Errorf("the start of an app whose rows refuse a person's create of a user: %v", err)
	}
}
