// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build s157todo

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/decision"
)

// FlowVersion and FlowTask are fixtures of the resources of contrib/flow (a module of contrib/ may not import another, tests included): the fields
// the engine's rows read and the moves the meta rows judge. The module's own checks are tested in the module; the policy under test is the engine's.
type FlowVersion struct{ z0.Schema }

func (FlowVersion) Fields() []z0.Field {
	return []z0.Field{
		z0.String("definition").MaxLen(200).Optional(),
		z0.String("digest").MaxLen(64).Optional(),
		z0.Enum("status").Values("draft", "published", "active", "retired", "discarded").Default("draft").Strict().Filter(),
		z0.Enum("renewal").Values("none", "a", "b").Default("none").Strict(),
		z0.Enum("adoption").Values("none", "a", "b").Default("none").Strict(),
		z0.String("published_by").MaxLen(255).Optional(),
		z0.JSON("allow_list").Optional(),
		z0.JSON("scopes").Optional(),
		z0.JSON("adopted_from_authors").Optional(), // who wrote the content before an adopter copied it: the module's, here set by the body
		z0.Time("authority_expires_at").Optional(),
		z0.Bool("high_impact").Optional().Filter(),
	}
}

func (FlowVersion) Moves() []z0.Move {
	return []z0.Move{
		z0.MoveTo("publish", "status", "published").From("draft"),
		z0.MoveTo("activate", "status", "active").From("published", "retired").HighImpact(),
		z0.MoveTo("retire", "status", "retired").From("active"),
		z0.MoveTo("discard", "status", "discarded").From("draft"),
		z0.MoveAny("renew", "renewal"),
		z0.MoveAny("adopt", "adoption"),
	}
}

// Writers keeps everyone who wrote the version, as the module's does.
func (FlowVersion) Writers() bool { return true }

// Hook is the part of the module's the engine meets: an activation retires the version that was active through the Writer (its own write of the request, which the engine judges as the move retire).
func (FlowVersion) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Move == "activate" && req.Outer == nil {
			rows, err := z0.ReaderFrom(ctx).List("flow_version", 10, z0.Eq("status", "active"))
			if err != nil {
				return err
			}
			for _, r := range rows {
				if err := z0.WriterFrom(ctx).Patch("flow_version", decision.Str(r, "id"), map[string]any{"status": "retired"}); err != nil {
					return err
				}
			}
		}
		return nil
	}
}

type FlowTask struct{ z0.Schema }

func (FlowTask) Fields() []z0.Field {
	return []z0.Field{
		z0.Enum("status").Values("open", "resolved").Default("open").Strict().Filter(),
		z0.Enum("kind").Values("stuck", "parked", "expired").Filter(),
		z0.JSON("detail").Optional(),
		z0.String("resolved_by").MaxLen(255).Optional(),
		z0.Time("resolved_at").Optional(),
	}
}

func (FlowTask) Moves() []z0.Move {
	return []z0.Move{z0.MoveTo("resolve", "status", "resolved").From("open")}
}

func verifyFlow(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{aud, aud + "/mcp"}}
	switch tok {
	case "ann", "bob", "cat", "dan":
	case "viaann":
		p.Actor, p.Via = "ann", "bot"
	case "dviabot": // dan, tied to the authors only through the agent
		p.Actor, p.Via = "dan", "bot"
	case "viabob":
		p.Actor, p.Via = "bob", "bot"
	case "bot":
		p.Kind = z0.KindAgent
	case "unk":
		p.Kind = z0.KindUnknown
	case "sys":
		p.Kind = z0.KindSystem
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

type fwApp struct {
	t   *testing.T
	url string
	db  *pgx.Conn
}

// call is one request as tok; a write to a record, and a move, send the ETag the record has in the store (read there, so a principal that may
// not read the record can still be tried).
func (a *fwApp) call(tok, method, path, body string) (int, map[string]any) {
	a.t.Helper()
	var hdr []string
	if method == "PATCH" || (method == "POST" && strings.Count(path, "/") == 3) {
		id := strings.Split(path, "/")[2]
		table := "flow_versions"
		if strings.HasPrefix(path, "/flow_tasks") {
			table = "flow_tasks"
		}
		var v int64
		if err := a.db.QueryRow(context.Background(), `SELECT version FROM `+table+` WHERE id = $1`, id).Scan(&v); err != nil {
			a.t.Fatal(err)
		}
		hdr = []string{"If-Match", fmt.Sprintf(`"%d"`, v)}
	}
	code, out, _ := send(a.t, tok, method, a.url+path, body, hdr...)
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	return code, m
}

// draft has ann write a draft (high is "true", "false" or "" for NULL) and answers its path.
func (a *fwApp) draft(high string) string {
	a.t.Helper()
	body := `{"definition":"d","scopes":["a","b"]`
	if high != "" {
		body += `,"high_impact":` + high
	}
	code, m := a.call("ann", "POST", "/flow_versions", body+`}`)
	if code != 201 {
		a.t.Fatalf("draft: %d %v", code, m)
	}
	return "/flow_versions/" + m["id"].(string)
}

// at is a draft in this status (set in the store: the moves under test are the ones sent over HTTP).
func (a *fwApp) at(high, status string) string {
	a.t.Helper()
	path := a.draft(high)
	if _, err := a.db.Exec(context.Background(), `UPDATE flow_versions SET status = $2 WHERE id = $1`, strings.TrimPrefix(path, "/flow_versions/"), status); err != nil {
		a.t.Fatal(err)
	}
	return path
}

func (a *fwApp) status(path string) string {
	a.t.Helper()
	var s string
	if err := a.db.QueryRow(context.Background(), `SELECT status FROM flow_versions WHERE id = $1`, strings.TrimPrefix(path, "/flow_versions/")).Scan(&s); err != nil {
		a.t.Fatal(err)
	}
	return s
}

func (a *fwApp) move(tok, path, move, body string) int {
	a.t.Helper()
	code, _ := a.call(tok, "POST", path+"/"+move, body)
	return code
}

func (a *fwApp) task() string {
	a.t.Helper()
	var id string
	if err := a.db.QueryRow(context.Background(), `INSERT INTO flow_tasks (id, version, created_at, updated_at, status, kind) VALUES (gen_random_uuid(), 1, now(), now(), 'open', 'stuck') RETURNING id::text`).Scan(&id); err != nil {
		a.t.Fatal(err)
	}
	return "/flow_tasks/" + id
}

// The adopted-copy journey (authorship follows an adoption) is not ported: contrib/flow's adopt move is deleted in story 15.8 (tools/briefs/plan-158.md);
// if adopt returns, the source's authors become data the rows read (docs/deferred.md).
