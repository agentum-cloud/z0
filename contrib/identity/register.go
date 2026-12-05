// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
)

const (
	registerPath    = "/register"
	maxRegisterBody = 8 << 10
)

func registerError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": desc})
}

// register is POST /register, dynamic client registration (RFC 7591), off unless identity.registration.enabled. It makes a PUBLIC client that
// asks for nothing it may not have: PKCE is required, the ceiling is agent, it is not trusted, it has no secret, and nothing in the body can
// say otherwise (those members are not read). RFC 7592 (reading, changing and deleting a client by its registration access token) is not
// supported: the answer has no registration_access_token and no registration_client_uri. Who may register is a row of the policy (the create
// of oauth_client): the caller is a visitor (the zero z0.Principal: no actor, $request.anonymous true), which the shipped rows do not allow, and the rows see the record that
// would be written, so an operator's row can judge its redirect addresses and name. An initial access token (RFC 7591 1.2) is not supported: z0
// removes the Authorization header from a public route, so no registration carries a person; to restrict who registers, keep it off or write the row.
func (m *Module) register(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !m.reg.dcr.Get(ctx) {
		http.NotFound(w, r)
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		registerError(w, http.StatusBadRequest, "invalid_client_metadata", "the body is JSON")
		return
	}
	var who z0.Principal // a visitor: a real outside user may be called "anonymous", so no actor is invented (audit I7)
	n, win := int(m.reg.dcrRate.Get(ctx)), m.thrSet.window.Get(ctx)
	switch ok, retry, err := m.thr.pass(ctx, keyed{keyOf("register", m.addr(r)), rule{n, win}}); {
	case err != nil:
		registerError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "try again later")
		return
	case !ok:
		w.Header().Set("Retry-After", retryAfter(retry))
		registerError(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many registrations from this address")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRegisterBody+1)) // a body over the cap is cut, and a cut object is never valid JSON
	var doc map[string]any
	if err != nil || json.Unmarshal(body, &doc) != nil || doc == nil {
		registerError(w, http.StatusBadRequest, "invalid_client_metadata", "the body is a JSON object of at most 8 KB")
		return
	}
	rm, merr := m.checkMeta(doc, false)
	if merr != nil {
		registerError(w, http.StatusBadRequest, merr.code, merr.desc)
		return
	}
	id := randomID(24)
	redirects := make([]any, len(rm.redirects))
	for i, u := range rm.redirects {
		redirects[i] = u
	}
	rec := map[string]any{"client_id": id, "name": rm.name, "redirect_uris": redirects, "allowed_scopes": strings.Join(rm.scopes, " "), "kind_ceiling": "agent",
		"token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false, "source": sourceDynamic, "owner": "", "id_token_alg": rm.idAlg}
	if rm.postLogout != nil {
		l := make([]any, len(rm.postLogout))
		for i, u := range rm.postLogout {
			l[i] = u
		}
		rec["post_logout_redirect_uris"] = l
	}
	if f := m.spy.Load(); f != nil {
		(*f)(z0.Request{Resource: "oauth_client", Op: z0.OpCreate, New: rec, Actor: who.Actor, Kind: who.Kind}, who)
	}
	switch err := z0.Allowed(ctx, z0.Request{Resource: "oauth_client", Op: z0.OpCreate, New: rec}, who); {
	case err == nil:
	case errors.Is(err, z0.ErrForbidden):
		registerError(w, http.StatusForbidden, "access_denied", "the policy does not let this caller register a client")
		return
	default:
		slog.Warn("identity: the registration question failed, so the answer is no", "error", err)
		registerError(w, http.StatusForbidden, "access_denied", "the policy could not be asked")
		return
	}
	issued, err := m.insertDynamic(ctx, who, keyOf("register", m.addr(r)), rec, rm)
	if errors.Is(err, errRegistrationFull) || errors.Is(err, errRegistrationAddress) {
		w.Header().Set("Retry-After", "3600") // room comes only when a consent is withdrawn, at no time a setting knows: an hour, a guess
		registerError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the server keeps as many registered clients as it may")
		return
	}
	if err != nil {
		registerError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "try again later")
		return
	}
	out := map[string]any{"client_id": id, "client_id_issued_at": issued, "redirect_uris": rm.redirects, "client_name": rm.name, "grant_types": rm.grantTypes,
		"response_types": []string{"code"}, "token_endpoint_auth_method": authNone, "scope": strings.Join(rm.scopes, " "), "id_token_signed_response_alg": cmp.Or(rm.idAlg, rs256)}
	if rm.postLogout != nil {
		out["post_logout_redirect_uris"] = rm.postLogout
	}
	if rm.appType != "" {
		out["application_type"] = rm.appType
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Pragma", "no-cache") // Cache-Control: no-store is set by secure() on every route of the provider
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(out)
}

var (
	errRegistrationFull    = errors.New("identity: the limit of registered clients is reached")
	errRegistrationAddress = errors.New("identity: the limit of registered clients of one address is reached")
)

// evictUnused deletes the oldest registered client that nobody holds a consent for (of the requester when one is named, else of all): a flood of
// registrations nobody uses is pruned after unused_ttl, but must not keep a new registration out until then. A client with a live grant is never deleted.
// The delete revokes what is left (the trigger). It reports whether a client went. SERIALIZABLE: a consent that races the delete aborts one of them.
func evictUnused(ctx context.Context, tx pgx.Tx, requester string) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM public.oauth_clients WHERE id = (SELECT c.id FROM public.oauth_clients c LEFT JOIN identity.registration r ON r.client_id = c.client_id
		WHERE c.source = 'dynamic' AND c.deleted_at IS NULL AND ($1 = '' OR r.requester = $1)
		AND NOT EXISTS (SELECT 1 FROM public.oauth_grants g WHERE g.client_id = c.client_id AND g.revoked_at IS NULL AND g.deleted_at IS NULL)
		ORDER BY c.created_at LIMIT 1 FOR UPDATE OF c SKIP LOCKED)`, requester)
	return tag.RowsAffected() == 1, err
}

// insertDynamic writes the client the way the module writes a grant: by SQL, after the policy said yes. The ghost fields record who asked.
func (m *Module) insertDynamic(ctx context.Context, who z0.Principal, requester string, rec map[string]any, rm regMeta) (issued int64, err error) {
	rj, _ := json.Marshal(rm.redirects)
	var owner *string
	if o, _ := rec["owner"].(string); o != "" {
		owner = &o
	}
	var by, kind *string // a visitor has neither: NULL
	if who.Actor != "" {
		by = &who.Actor
	}
	if who.Kind != "" {
		k := string(who.Kind)
		kind = &k
	}
	err = m.serializable(ctx, false, func(tx pgx.Tx) error {
		var n, mine int
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE r.requester = $1) FROM oauth_clients c LEFT JOIN identity.registration r ON r.client_id = c.client_id
			WHERE c.source = 'dynamic' AND c.deleted_at IS NULL`, requester).Scan(&n, &mine); err != nil {
			return err
		}
		if mine >= int(m.reg.dcrPerAddr.Get(ctx)) { // the address's own oldest unused one goes: it never makes room by deleting another address's
			gone, err := evictUnused(ctx, tx, requester)
			if err != nil {
				return err
			}
			if !gone {
				return errRegistrationAddress
			}
			n--
		}
		if n >= int(m.reg.dcrMax.Get(ctx)) {
			gone, err := evictUnused(ctx, tx, "")
			if err != nil {
				return err
			}
			if !gone {
				return errRegistrationFull
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO identity.registration (client_id, requester) VALUES ($1, $2)`, rec["client_id"], requester); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO oauth_clients (id, version, created_at, updated_at, created_by, updated_by, client_id, name, redirect_uris, allowed_scopes,
			kind_ceiling, token_endpoint_auth_method, pkce_required, trusted, source, owner,
			ceiling_set_by_kind, ceiling_set_by_actor, trusted_set_by_kind, trusted_set_by_actor, pkce_set_by_kind, pkce_set_by_actor, id_token_alg, post_logout_redirect_uris)
			VALUES (gen_random_uuid(), 1, now(), now(), $1, $1, $2, $3, $4::jsonb, $5, 'agent', 'none', true, false, 'dynamic', $6, $7, $1, $7, $1, $7, $1, NULLIF($8, ''), $9::jsonb) RETURNING extract(epoch FROM created_at)::bigint`,
			by, rec["client_id"], rm.name, string(rj), strings.Join(rm.scopes, " "), owner, kind, rm.idAlg, jsonList(rm.postLogout)).Scan(&issued)
	})
	return issued, err
}
