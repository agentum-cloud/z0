// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// The Hook of User admits a write of a user only under the module's key, for the actor of the request, for that person's own record, and only the
// members of the purpose of the key: every other protected member of the record is refused under every purpose.
func TestTheUserHookAdmitsOnlyTheMembersOfThePurpose(t *testing.T) {
	t.Parallel()
	hook := User{}.Hook()
	const id, other = "u1", "u2"
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	old := map[string]any{"id": id, "email": "a@example.com", "email_key": "a@example.com", "email_verified_at": nil, "disabled_at": nil,
		"external_id": nil, "mfa_confirmed_at": nil, "credentials_changed_at": nil}
	with := func(set map[string]any) map[string]any { rec := maps.Clone(old); maps.Copy(rec, set); return rec }
	patch := func(ctx context.Context, actor string, rec map[string]any) error {
		return hook(ctx, z0.Request{Op: z0.OpPatch, Actor: actor, Old: old}, rec)
	}
	for purpose, set := range map[userPurpose]map[string]any{
		writeProof:  {"email_verified_at": at, "credentials_changed_at": at},
		writeChange: {"email": "b@example.com", "email_key": "b@example.com", "email_verified_at": at},
		writeFactor: {"mfa_confirmed_at": at},
	} {
		ctx := withUserWrite(context.Background(), purpose, id)
		if err := patch(ctx, id, with(set)); err != nil {
			t.Errorf("%s: its own members are refused: %v", purpose, err)
		}
		for _, f := range []string{"email", "email_key", "email_verified_at", "disabled_at", "external_id", "mfa_confirmed_at", "credentials_changed_at"} {
			if _, ok := set[f]; ok {
				continue
			}
			var v any = at
			if f == "email" || f == "email_key" || f == "external_id" {
				v = "zzz@example.com"
			}
			if patch(ctx, id, with(map[string]any{f: v})) == nil {
				t.Errorf("%s: the member %s, not the purpose's, is admitted", purpose, f)
			}
		}
		if patch(ctx, other, with(set)) == nil {
			t.Errorf("%s: the key of %s admits a request of %s", purpose, id, other)
		}
		if elsewhere := with(set); patch(ctx, id, func() map[string]any { elsewhere["id"] = other; return elsewhere }()) == nil {
			t.Errorf("%s: the record of another user is admitted", purpose)
		}
		if patch(context.Background(), id, with(set)) == nil {
			t.Errorf("%s: a write with no key is admitted", purpose)
		}
	}
	// A create: the key of a sign-up or CreateUser, the key of the address, nothing of the module's members; verified only for CreateUser.
	create := func(ctx context.Context, actor string, set map[string]any) error {
		return hook(ctx, z0.Request{Op: z0.OpCreate, Actor: actor}, with(set))
	}
	for name, c := range map[string]struct {
		purpose userPurpose
		actor   string
		set     map[string]any
		ok      bool
	}{
		"a sign-up":                          {writeSignup, id, nil, true},
		"CreateUser verified":                {writeCreate, id, map[string]any{"email_verified_at": at}, true},
		"a sign-up that is verified":         {writeSignup, id, map[string]any{"email_verified_at": at}, false},
		"a proof's key":                      {writeProof, id, nil, false},
		"another actor":                      {writeSignup, other, nil, false},
		"an address that is not its key":     {writeSignup, id, map[string]any{"email_key": "Z@example.com"}, false},
		"a factor":                           {writeCreate, id, map[string]any{"mfa_confirmed_at": at}, false},
		"a stamp":                            {writeCreate, id, map[string]any{"credentials_changed_at": at}, false},
		"an external id":                     {writeCreate, id, map[string]any{"external_id": "x-1"}, false},
		"a change's key":                     {writeChange, id, nil, false},
		"a factor's key":                     {writeFactor, id, nil, false},
		"CreateUser's key and a bad address": {writeCreate, id, map[string]any{"email": "nope", "email_key": "nope"}, false},
	} {
		if err := create(withUserWrite(context.Background(), c.purpose, id), c.actor, c.set); (err == nil) != c.ok {
			t.Errorf("%s: %v, admitted %v", name, err, c.ok)
		}
	}
	if create(context.Background(), id, nil) == nil {
		t.Error("a create with no key is admitted")
	}
}
