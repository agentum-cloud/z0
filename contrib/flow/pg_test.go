// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/flow"
)

// startPG is start over PostgreSQL 18 (a database of its own with testdata/schema.sql: what `z0 ddl` prints for flow.Schemas(app)), with a source
// of rules that allows what the module leaves to the policy.
func startPG(t *testing.T) harness {
	t.Helper()
	admin := "postgres://z0:z0@127.0.0.1:5464/postgres?sslmode=disable"
	if u := os.Getenv("Z0_TEST_PG"); u != "" {
		admin = u
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		if os.Getenv("Z0_REQUIRE_PG") != "" {
			t.Fatalf("no PostgreSQL: %v", err)
		}
		t.Skipf("no PostgreSQL: %v", err)
	}
	name := fmt.Sprintf("flow_%d", time.Now().UnixNano())
	if _, err := c.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); _ = c.Close(ctx) })
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	d, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(ctx) }()
	schema, err := os.ReadFile("testdata/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("Z0_STORE", "")
	t.Setenv("DATABASE_URL", u.String())
	t.Setenv("Z0_SCHEMA_CHECK", "warn")
	all, err := flow.Schemas(app)
	if err != nil {
		t.Fatal(err)
	}
	a, err := z0.New(all, append(flow.Options(), z0.WithAuth(aud, verify, "https://idp.test"),
		z0.WithRules(func(string) z0.Rule { return allow }))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return harness{t, a}
}

// stamps are the fields of a version the publisher's request fixes and nothing after it may change.
var stamps = []string{"digest", "published_by", "published_via", "published_kind", "published_token_kind", "published_scopes", "published_at",
	"published_request", "allow_list", "high_impact", "scopes", "authority_expires_at"}

// Two activations of two published versions of one flow at once, 50 rounds on PostgreSQL: whatever the order and the retries, one version is
// active and the other retired, the head of the flow names the active one, and the stamps of both are what the publish wrote.
func TestActivationsOfTwoVersionsOfOneFlowRace(t *testing.T) {
	h := startPG(t)
	for round := 0; round < 50; round++ {
		f := h.newFlow(fmt.Sprintf("race_%02d", round))
		var paths, digests [2]string
		var before [2]map[string]any
		for i := range paths {
			d := h.draft("ann", f, good)
			paths[i] = "/flow_versions/" + s(d, "id")
			h.must(200, "ann", "POST", paths[i]+"/publish", `{}`)
			digests[i] = s(h.must(200, "ann", "GET", paths[i], ""), "digest")
			before[i] = h.must(200, "ann", "GET", paths[i], "")
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range paths {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				tok := []string{"ann", "bob"}[i]
				for try := 0; try < 8; try++ { // a stale ETag (the other activation retired this version meanwhile) is a 412: read again
					code, m := h.call(tok, "POST", paths[i]+"/activate", `{"confirm_digest":"`+digests[i]+`"}`)
					if code == 200 {
						return
					}
					if code != 412 && code != 409 {
						t.Errorf("round %d: activation %d: %d %v", round, i, code, m)
						return
					}
				}
				t.Errorf("round %d: activation %d never got through", round, i)
			}()
		}
		close(start)
		wg.Wait()
		var active, retired int
		var activeID string
		for i := range paths {
			m := h.must(200, "ann", "GET", paths[i], "")
			switch s(m, "status") {
			case "active":
				active++
				activeID = s(m, "id")
			case "retired":
				retired++
			default:
				t.Errorf("round %d: version %d is %s", round, i, s(m, "status"))
			}
			for _, k := range stamps {
				if fmt.Sprint(m[k]) != fmt.Sprint(before[i][k]) {
					t.Errorf("round %d: version %d: %s changed: %v, was %v", round, i, k, m[k], before[i][k])
				}
			}
		}
		if active != 1 || retired != 1 {
			t.Errorf("round %d: %d active, %d retired", round, active, retired)
		}
		if head := s(h.must(200, "ann", "GET", "/flows/"+f, ""), "active_version_id"); head != activeID {
			t.Errorf("round %d: the head names %s, the active version is %s", round, head, activeID)
		}
		if t.Failed() {
			return
		}
	}
}

// Two principals publish one draft at once, 50 rounds: exactly one publishes, and the stamps are that one's whole (a retry after a serialization
// failure re-stamps from the same request, never a mix of the two).
func TestPublishRaceStampsOnePrincipal(t *testing.T) {
	h := startPG(t)
	f := h.newFlow("publish_race")
	for round := 0; round < 50; round++ {
		path := "/flow_versions/" + s(h.draft("ann", f, good), "id")
		var wg sync.WaitGroup
		codes := make([]int, 2)
		start := make(chan struct{})
		for i, tok := range []string{"ann", "bot"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				codes[i], _ = h.call(tok, "POST", path+"/publish", `{}`)
			}()
		}
		close(start)
		wg.Wait()
		m := h.must(200, "ann", "GET", path, "")
		wins := 0
		for _, c := range codes {
			if c == 200 {
				wins++
			}
		}
		if wins != 1 || s(m, "status") != "published" {
			t.Fatalf("round %d: codes %v, status %s", round, codes, s(m, "status"))
		}
		kind, via := s(m, "published_kind"), s(m, "published_via")
		if (kind != "person" || via != "") && (kind != "agent" || via != "bot") || s(m, "published_by") != "ann" {
			t.Fatalf("round %d: stamps are a mix: by %s via %q kind %s", round, s(m, "published_by"), via, kind)
		}
		if (kind == "person") != (codes[0] == 200) {
			t.Fatalf("round %d: the stamps are those of the loser: kind %s, codes %v", round, kind, codes)
		}
	}
}
