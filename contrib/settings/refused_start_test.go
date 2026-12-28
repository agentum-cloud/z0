// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package settings_test

import (
	"context"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
)

// Berth is the resource of a module that is added later.
type Berth struct{ z0.Schema }

func (Berth) Fields() []z0.Field { return []z0.Field{z0.String("n").MaxLen(20)} }

const berths = `CREATE TABLE "berths" ("id" uuid PRIMARY KEY, "version" bigint NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "created_by" text,
	"created_kind" text, "created_via" text, "updated_by" text, "deleted_at" timestamptz, "deleted_by" text, "n" text NOT NULL)`

// The stamp of a row follows the declarations of a release: redacted for a key nobody declares, so that no reveal row shows it. A start that declares the key
// and is refused, before the commit of its declaration or after, leaves the stamp of the release that still runs, and the one that starts sets its own, before
// the Start of a plugin.
func TestARefusedStartStampsNoSetting(t *testing.T) {
	t.Parallel()
	db := newPG(t, berths)
	pool := db.pool(t)
	row := func() (s string) {
		t.Helper()
		if err := pool.QueryRow(context.Background(), `SELECT status || ' ' || redacted || ' ' || version FROM settings WHERE key = 'crew.api.max'`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	start := func(opts ...z0.Option) error {
		app, err := z0.New([]z0.Interface{}, append(append(testOptions(), db.opt(t), kek, z0.WithAuth(aud, verifyAll, "https://idp.test")), opts...)...)
		if err == nil {
			app.Close()
		}
		return err
	}
	atStart := ""
	crew := func(p z0.Plugin) z0.Option {
		p.Rules = platform.Of([]byte("[]")) // An unmet Need refuses the start of a module of z0.
		p.Name, p.Settings = "crew", []z0.AnySetting{&z0.Setting[int]{Key: "crew.api.max", Default: 5, Min: 1, Max: 100, Live: true}}
		p.Start = func(context.Context) error { atStart = row(); return nil }
		_, o := z0.WithPlugin(p)
		return o
	}
	if err := start(); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO settings (id, version, created_at, updated_at, key, base, value, status, redacted) VALUES (gen_random_uuid(), 1, now(), now(), 'crew.api.max', 'crew.api.max', '7', 'active', false)`); err != nil {
		t.Fatal(err)
	}
	if err := start(); err != nil {
		t.Fatal(err)
	}
	const hidden = "out_of_bounds true 2"
	if got := row(); got != hidden {
		t.Fatalf("a key nobody declares: %s, want %s", got, hidden)
	}
	needs := func(resource string) z0.Handler {
		return z0.Handler{Needs: []z0.Need{{Resource: resource, Op: z0.OpCreate}}}
	}
	for name, c := range map[string]struct {
		p       z0.Plugin
		says    string
		written bool
	}{
		"before the commit": {z0.Plugin{Schemas: []z0.Interface{Berth{}}, Handler: needs("berth")}, "nothing of it is written", false},
		"after it":          {z0.Plugin{Handler: needs("approval_request")}, `the handler "crew" has no row`, true},
	} {
		err := start(crew(c.p))
		if err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "nothing of it is written") == c.written {
			t.Errorf("%s: %v, want it refused with %q", name, err, c.says)
		}
		if got := row(); got != hidden {
			t.Errorf("%s: the refused start left %s, want %s", name, got, hidden)
		}
	}
	if err := start(crew(z0.Plugin{})); err != nil {
		t.Fatal(err)
	}
	if got := row(); got != "active false 3" || atStart != got {
		t.Errorf("the start that declares the key: %s, and %s at the plugin's Start", got, atStart)
	}
}
