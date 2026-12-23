// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// The flow resources are core's (flow, flow_version, flow_run, flow_step, flow_wait): nothing to declare here, only the principals and the
// helpers that call them over HTTP and put a record in a state the moves under test start from.

func verifyFlow(_ context.Context, tok string) (z0.Principal, error) {
	p := z0.Principal{Actor: tok, Kind: z0.KindPerson, Audience: []string{aud, aud + "/mcp"}, Claims: map[string]any{"token_kind": "access"}} // a login: only a login's kind is direct
	switch tok {
	case "ann", "bob", "cat", "dan":
	case "viaann":
		p.Actor, p.Via = "ann", "bot"
	case "viabob":
		p.Actor, p.Via = "bob", "bot"
	case "bot":
		p.Kind = z0.KindAgent
	case "unk":
		p.Kind = z0.KindUnknown
	case "sys":
		p.Kind = z0.Kind("system")
	default:
		return z0.Principal{}, z0.ErrInvalidToken
	}
	return p, nil
}

// aDefinition is a definition the save accepts: one delay step.
const aDefinition = `{"steps":[{"stepId":"d","delay":"1h"}]}`

type fwApp struct {
	t   *testing.T
	url string
	db  *pgx.Conn
	seq int
}

// call is one request as tok; a write to a record, and a move, send the ETag the record has in the store (read there, so a principal that may
// not read the record can still be tried).
func (a *fwApp) call(tok, method, path, body string) (int, map[string]any) {
	a.t.Helper()
	var hdr []string
	if method == "PATCH" || method == "DELETE" || (method == "POST" && strings.Count(path, "/") == 3) {
		parts := strings.Split(path, "/")
		var v int64
		if err := a.db.QueryRow(context.Background(), `SELECT version FROM `+parts[1]+` WHERE id = $1`, parts[2]).Scan(&v); err != nil {
			a.t.Fatal(err)
		}
		hdr = []string{"If-Match", fmt.Sprintf(`"%d"`, v)}
	}
	code, out, _ := send(a.t, tok, method, a.url+path, body, hdr...)
	var m map[string]any
	_ = json.Unmarshal([]byte(out), &m)
	return code, m
}

// flow has ann write a flow and answers its id.
func (a *fwApp) flow() string {
	a.t.Helper()
	a.seq++
	code, m := a.call("ann", "POST", "/flows", fmt.Sprintf(`{"name":"f%d"}`, a.seq))
	if code != 201 {
		a.t.Fatalf("flow: %d %v", code, m)
	}
	return m["id"].(string)
}

// draft has ann write a draft of the flow and answers its path.
func (a *fwApp) draft(flowID string) string {
	a.t.Helper()
	code, m := a.call("ann", "POST", "/flow_versions", `{"flow_id":"`+flowID+`","definition":`+aDefinition+`}`)
	if code != 201 {
		a.t.Fatalf("draft: %d %v", code, m)
	}
	return "/flow_versions/" + m["id"].(string)
}

// head puts the draft in force in the store, as the activation would have: the flow names it. The actions under test are the ones sent over HTTP.
func (a *fwApp) head(flowID, path string) {
	a.t.Helper()
	if _, err := a.db.Exec(context.Background(), `UPDATE flows SET active_version_id = $2 WHERE id = $1`, flowID, strings.TrimPrefix(path, "/flow_versions/")); err != nil {
		a.t.Fatal(err)
	}
}

// activate is tok's activate of the flow, naming the version at path; it answers the status.
func (a *fwApp) activate(tok, flowID, path string) int {
	a.t.Helper()
	code, _ := a.call(tok, "POST", "/flows/"+flowID+"/activate", `{"active_version_id":"`+strings.TrimPrefix(path, "/flow_versions/")+`"}`)
	return code
}

// inForce says whether the flow names the version at path.
func (a *fwApp) inForce(flowID, path string) bool {
	a.t.Helper()
	var in bool
	if err := a.db.QueryRow(context.Background(), `SELECT COALESCE(active_version_id::text = $2, false) FROM flows WHERE id = $1`, flowID, strings.TrimPrefix(path, "/flow_versions/")).Scan(&in); err != nil {
		a.t.Fatal(err)
	}
	return in
}

func (a *fwApp) status(path string) string {
	a.t.Helper()
	var s string
	parts := strings.Split(path, "/")
	if err := a.db.QueryRow(context.Background(), `SELECT status FROM `+parts[1]+` WHERE id = $1`, parts[2]).Scan(&s); err != nil {
		a.t.Fatal(err)
	}
	return s
}

func (a *fwApp) move(tok, path, move, body string) int {
	a.t.Helper()
	code, _ := a.call(tok, "POST", path+"/"+move, body)
	return code
}

// run is a running run of the version, written in the store (the engine writes runs; the moves of a person are what is under test).
func (a *fwApp) run(flowID, version string) string {
	a.t.Helper()
	var id string
	if err := a.db.QueryRow(context.Background(), `INSERT INTO flow_runs (id, version, created_at, updated_at, one_run_per_record, status, try, planned, compensation_started, flow_id, flow_version_id)
		VALUES (gen_random_uuid(), 1, now(), now(), false, 'running', 1, false, false, $1, $2) RETURNING id::text`, flowID, strings.TrimPrefix(version, "/flow_versions/")).Scan(&id); err != nil {
		a.t.Fatal(err)
	}
	return "/flow_runs/" + id
}
