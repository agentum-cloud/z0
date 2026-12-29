// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

type connections struct {
	Address, Endpoint                string
	Clients                          []setup
	Keys                             []accountKey
	NewClient, ClientsShut, KeysShut bool
	Work                             []workLink
}
type workLink struct{ Path, Label string }
type setup struct{ ID, Name, Claude, Login, Codex string }

var separators = regexp.MustCompile(`[^A-Za-z0-9]+`)

func (k accountKey) Addresses() []string { return strings.Fields(k.Audience) }

type accountKey struct {
	ID, Name, Scopes, Audience, State string
	Since                             time.Time
	Used, Until                       *time.Time
	May                               string `db:"-"`
}

func (m *Identity) shows(ctx context.Context, tx pgx.Tx, who z0.Principal, res, id string, fields ...string) bool {
	return m.askIn(ctx, tx, z0.Request{RequireFields: fields, Resource: res, Op: z0.OpGet, Old: map[string]any{"id": id}}, who) == nil
}

func (m *Identity) namedScopes(ctx context.Context, who z0.Principal, may map[string]bool, scopes []string) string {
	says, names := m.inWords(ctx, who, may, scopes)
	for i, name := range names {
		if says[i] != name {
			says[i] += " (" + name + ")"
		}
	}
	return strings.Join(says, ", ")
}

// Commands are copied into a shell. Quote even configured addresses and public ids.
func commandArg(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func (m *Identity) connectionsOf(ctx context.Context, tx pgx.Tx, who z0.Principal) (c connections, err error) {
	c.Address = m.cfg.Resource
	c.Endpoint = c.Address + "/mcp"
	list := func(res string) bool { return m.askIn(ctx, tx, z0.Request{Resource: res, Op: z0.OpList}, who) == nil }
	// The form asks for a recent sign-in when the owner submits it.
	if err = tx.QueryRow(ctx, `SELECT `+ownerIs+`$1)`, who.Actor).Scan(&c.NewClient); err != nil {
		return c, err
	}
	if c.ClientsShut = !list("oauth_client"); !c.ClientsShut {
		name := "z0-" + strings.Trim(separators.ReplaceAllString(c.Address, "-"), "-")
		// Every approved client is read: the rows hide some, so a limit comes after them.
		rows, e := tx.Query(ctx, `SELECT id::text,client_id,name,redirect_uris,allowed_scopes FROM oauth_clients c WHERE deleted_at IS NULL AND actor_id IS NULL AND kind_ceiling='agent' AND pkce_required AND NOT trusted AND token_endpoint_auth_method='none' AND (source='static' OR (source='api' AND created_kind='person' AND created_via IS NULL AND `+ownerIs+`c.created_by))) ORDER BY id`)
		if e != nil {
			return c, e
		}
		type candidate struct {
			Row, ID, Name string
			Redirects     []string
			Scopes        string
		}
		clients, e := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
		if e != nil {
			return c, e
		}
		for _, a := range clients {
			if len(c.Clients) == maxApps {
				break
			}
			if slices.ContainsFunc(a.Redirects, func(uri string) bool {
				return !redirectMatch([]string{uri}, "http://localhost:8765/callback") && !redirectMatch([]string{uri}, "http://127.0.0.1/callback")
			}) || len(m.grantable(client{scopes: strings.Fields(a.Scopes)}, nil)) == 0 || !m.shows(ctx, tx, who, "oauth_client", a.Row, "client_id", "name", "redirect_uris", "allowed_scopes") {
				continue
			}
			item := setup{ID: a.ID, Name: a.Name}
			endpoint, id := commandArg(c.Endpoint), commandArg(a.ID)
			if redirectMatch(a.Redirects, "http://localhost:8765/callback") {
				item.Claude = "claude mcp add --transport http --scope local --client-id " + id + " --callback-port 8765 " + name + " " + endpoint
				item.Login = "claude mcp login " + name
			}
			if redirectMatch(a.Redirects, "http://127.0.0.1/callback") {
				item.Codex = "codex mcp add " + name + " --url " + endpoint + " --oauth-client-id " + id
			}
			if item.Claude != "" || item.Codex != "" {
				c.Clients = append(c.Clients, item)
			}
		}
	}
	if c.KeysShut = !list("api_key"); !c.KeysShut {
		rows, e := tx.Query(ctx, `SELECT id::text,name,scopes,audience,CASE WHEN expires_at<=now() THEN 'expired' ELSE status END,created_at,last_used_at,expires_at FROM api_keys WHERE actor_id=$1 AND deleted_at IS NULL ORDER BY created_at DESC LIMIT $2`, who.Actor, maxApps)
		if e != nil {
			return c, e
		}
		keys, e := pgx.CollectRows(rows, pgx.RowToStructByPos[accountKey])
		if e != nil {
			return c, e
		}
		for _, k := range keys {
			if m.shows(ctx, tx, who, "api_key", k.ID, "name", "scopes", "audience", "status", "created_at", "last_used_at", "expires_at") {
				c.Keys = append(c.Keys, k)
			}
		}
	}
	for _, item := range []struct{ res, label string }{{"decision", "Rule drafts"}, {"flow", "Flow drafts"}, {"approval_request", "Open requests"}, {"approval", "Votes"}, {"flow_run", "Live runs"}} {
		if list(item.res) {
			c.Work = append(c.Work, workLink{item.res + "s", item.label})
		}
	}
	return c, nil
}
