// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

type connections struct {
	MCPOff, OtherIssuer, CIMD, DCR   bool
	Automatic                        setup
	Address, Endpoint                string
	Clients                          []setup
	Keys                             []accountKey
	NewClient, ClientsShut, KeysShut bool
	Work                             []workLink
}
type workLink struct{ Path, Label string }
type setup struct{ ID, Name, Claude, Login, Codex, OpenCode, Auth string }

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

// The same name and address are used for automatic registration and public clients.
// The caller supplies only callbacks actually matched by the provider.
func instructions(address, id string, claude, codex bool) setup {
	name := "z0-" + strings.Trim(separators.ReplaceAllString(address, "-"), "-")
	endpoint := address + "/mcp"
	item := setup{ID: id}
	if claude {
		flags := ""
		if id != "" {
			flags = " --client-id " + commandArg(id) + " --callback-port 8765"
		}
		item.Claude = "claude mcp add --transport http --scope local" + flags + " " + name + " " + commandArg(endpoint)
		item.Login = "claude mcp login " + name
	}
	if codex {
		item.Codex = "codex mcp add " + name + " --url " + commandArg(endpoint)
		remote := map[string]any{"type": "remote", "url": endpoint}
		if id != "" {
			item.Codex += " --oauth-client-id " + commandArg(id)
			remote["oauth"] = map[string]string{"client_id": id}
		}
		config, _ := json.MarshalIndent(map[string]any{"mcp": map[string]any{"servers": map[string]any{name: remote}}}, "", "  ")
		item.OpenCode = string(config)
		item.Auth = "opencode mcp auth " + name
	}
	return item
}

func (m *Identity) connectionsOf(ctx context.Context, tx pgx.Tx, who z0.Principal) (c connections, err error) {
	c.Address = m.cfg.Resource
	c.Endpoint = c.Address + "/mcp"
	c.MCPOff, c.OtherIssuer = m.mcpOff || !z0.MCPHTTPEnabled(ctx), m.mcpOther
	if !c.MCPOff && !c.OtherIssuer {
		c.CIMD, c.DCR = m.reg.cimd.Get(ctx), m.reg.dcr.Get(ctx)
		if c.CIMD || c.DCR {
			c.Automatic = instructions(c.Address, "", c.DCR, true)
		}
	}
	list := func(res string) bool { return m.askIn(ctx, tx, z0.Request{Resource: res, Op: z0.OpList}, who) == nil }
	// The form asks for a recent sign-in when the owner submits it.
	if err = tx.QueryRow(ctx, `SELECT `+ownerIs+`$1)`, who.Actor).Scan(&c.NewClient); err != nil {
		return c, err
	}
	if c.ClientsShut = !list("oauth_client"); !c.ClientsShut && !c.MCPOff && !c.OtherIssuer {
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
			}) || !slices.ContainsFunc(m.grantable(client{scopes: strings.Fields(a.Scopes)}, nil), func(scope string) bool { return scopeWords[scope] == "" }) || !m.shows(ctx, tx, who, "oauth_client", a.Row, "client_id", "name", "redirect_uris", "allowed_scopes") {
				continue
			}
			item := instructions(c.Address, a.ID, redirectMatch(a.Redirects, "http://localhost:8765/callback"), redirectMatch(a.Redirects, "http://127.0.0.1/callback"))
			item.Name = a.Name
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
