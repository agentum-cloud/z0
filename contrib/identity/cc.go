// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

// clientGrant is the client credentials grant (RFC 6749 4.4): c authenticated with its secret and the operator gave it an actor. It writes
// ONE access token, for that user, of the client's ceiling (agent or service, never a person); no refresh token, no grant, no ID token.
func (m *Identity) clientGrant(w http.ResponseWriter, r *http.Request, c client, f url.Values) {
	switch {
	case len(f["scope"]) > 1:
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	case len(f["resource"]) > 1:
		oauthError(w, http.StatusBadRequest, "invalid_target")
		return
	}
	ctx := r.Context()
	family := newUUID()
	var p pair
	var refused string
	err := m.serializable(ctx, false, func(tx pgx.Tx) error {
		p, refused = pair{}, ""
		// the client and the actor are read HERE: a delete or a disable that commits after this read makes the transaction run again
		cur, ok, e := m.client(ctx, tx, c.id)
		if e != nil {
			return e
		}
		kind := z0.ParseKind(cur.ceiling)
		var live bool
		if ok && cur.method != authNone && cur.actor != "" && (kind == z0.KindAgent || kind == z0.KindService) {
			if e = tx.QueryRow(ctx, `SELECT identity.can_act($1::uuid)`, cur.actor).Scan(&live); e != nil {
				return e
			}
		}
		if !live {
			refused = "unauthorized_client"
			return nil
		}
		// the last issuing path: asked as the client's actor, with no user and the methods [] (never NULL: a row on amr sees a known empty set)
		if e = m.askSession(ctx, tx, sessionAsk{actor: cur.actor, client: cur.id, kind: kind, amr: []string{}}); e != nil {
			if errors.Is(e, errSessionRefused) {
				refused = "unauthorized_client"
				return nil
			}
			return e
		}
		// there is no user at the other end to identify or to be away from: never openid nor offline_access, whatever the row says now
		scopes := slices.DeleteFunc(m.grantable(cur, strings.Fields(f.Get("scope"))), func(s string) bool { return s == "openid" || s == "offline_access" })
		if len(scopes) == 0 {
			refused = "invalid_scope"
			return nil
		}
		aud := m.cfg.Resource
		if res := normalResource(f.Get("resource")); res != "" {
			known, e := m.issuable(ctx, tx, res)
			if e != nil {
				return e
			}
			if !known {
				refused = "invalid_target"
				return nil
			}
			aud = res
		}
		ttl := m.accessTTL(ctx)
		token, digest := newToken(prefixAccess)
		// no grant; the client's row, read live in the statement: the token dies with its client (P1b Go-must 4)
		if e = wrote(tx.Exec(ctx, insClientAccess, digest, family, cur.actor, nil, orNull(cur.row), list(scopes), aud, nil, "", ttl.Seconds(), string(kind), "", cur.id, z0.At(ctx), "")); errors.Is(e, errCannotAct) {
			refused = "unauthorized_client" // the actor was disabled since the read above
			return nil
		}
		p = pair{access: token, expiresIn: ttl, scopes: scopes}
		return e
	})
	switch {
	case err != nil:
		unavailable(w, err)
	case refused != "":
		oauthError(w, http.StatusBadRequest, refused)
	default:
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, http.StatusOK, p.json())
	}
}
