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
	"maps"
	"mime"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform"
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
// of oauth_client): the caller is a visitor (the zero z0.Principal: no actor, $request.anonymous true), which the shipped rows do not allow (a row marked "anonymous": true does), and the rows see the record that
// would be written, so an operator's row can judge its redirect addresses and name. An initial access token (RFC 7591 1.2) is not supported: z0
// removes the Authorization header from a public route, so no registration carries a person; to restrict who registers, keep it off or write the row.
func (m *Identity) register(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !m.reg.dcr.Get(ctx) {
		http.NotFound(w, r)
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		registerError(w, http.StatusBadRequest, "invalid_client_metadata", "the body is JSON")
		return
	}
	var who z0.Principal // a visitor: a real outside user may be called "anonymous", so no actor is invented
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
	rec := registrationRecord(id, rm)
	if f := m.spy.Load(); f != nil {
		(*f)(z0.Request{Resource: "oauth_client", Op: z0.OpCreate, New: rec, Actor: who.Actor, Kind: who.Kind}, who)
	}
	issued, err := m.insertDynamic(ctx, who, keyOf("register", m.addr(r)), rec, rm)
	switch {
	case errors.Is(err, z0.ErrForbidden), errors.Is(err, z0.ErrNotFound): // the rows of oauth_client refuse the create (or hide what it made): the same answer
		registerError(w, http.StatusForbidden, "access_denied", "the policy does not let this caller register a client")
		return
	case errors.Is(err, errRegistrationFull), errors.Is(err, errRegistrationAddress):
		w.Header().Set("Retry-After", "3600") // room comes only when a consent is withdrawn, at no time a setting knows: an hour, a guess
		registerError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the server keeps as many registered clients as it may")
		return
	case err != nil:
		slog.Warn("identity: the registration failed", "error", err)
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
	if rm.logoutURI != "" {
		out["backchannel_logout_uri"], out["backchannel_logout_session_required"] = rm.logoutURI, rm.sidNeeded
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Pragma", "no-cache") // Cache-Control: no-store is set by secure() on every route of the provider
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(out)
}

// registrationRecord is the client a registration asks the engine to create: public, PKCE-bound, untrusted, the agent ceiling, whatever the body said.
func registrationRecord(id string, rm regMeta) map[string]any {
	redirects := make([]any, len(rm.redirects))
	for i, u := range rm.redirects {
		redirects[i] = u
	}
	rec := map[string]any{"client_id": id, "name": rm.name, "redirect_uris": redirects, "allowed_scopes": strings.Join(rm.scopes, " "), "kind_ceiling": string(z0.KindAgent),
		"token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false, "source": sourceDynamic, "id_token_alg": rm.idAlg,
		"backchannel_logout_session_required": rm.sidNeeded}
	if rm.logoutURI != "" {
		rec["backchannel_logout_uri"] = rm.logoutURI
	}
	if rm.postLogout != nil {
		l := make([]any, len(rm.postLogout))
		for i, u := range rm.postLogout {
			l[i] = u
		}
		rec["post_logout_redirect_uris"] = l
	}
	return rec
}

var (
	errRegistrationFull    = errors.New("identity: the limit of registered clients is reached")
	errRegistrationAddress = errors.New("identity: the limit of registered clients of one address is reached")
)

// evictUnused deletes the oldest registered client that nobody holds a consent for (of the requester when one is named, else of all): a flood of
// registrations nobody uses is pruned after unused_ttl, but must not keep a new registration out until then. A client with a live grant is never deleted.
// The handler deletes it (z0.AsHandler: the Hook, the row of the app for $request.handler = identity, the outbox row; a soft delete, as any delete of
// the engine, so the counts of the limits, which look at the rows not deleted, see it gone); the trigger revokes the tokens that are left. It reports
// whether a client went. SERIALIZABLE: a consent that races the delete aborts one of them.
func (m *Identity) evictUnused(ctx context.Context, requester string) (gone bool, err error) {
	err = z0.Do(ctx, z0.AsHandler(m.self), func(tx z0.Tx) error {
		gone = false
		var id string
		switch err := platform.SQL(tx).QueryRow(tx.Context(), `SELECT c.id::text FROM public.oauth_clients c LEFT JOIN registration r ON r.client_id = c.client_id
			WHERE c.source = 'dynamic' AND c.deleted_at IS NULL AND ($1 = '' OR r.requester = $1)
			AND NOT EXISTS (SELECT 1 FROM public.oauth_grants g WHERE g.client_id = c.client_id AND g.revoked_at IS NULL AND g.deleted_at IS NULL)
			ORDER BY c.created_at LIMIT 1 FOR UPDATE OF c SKIP LOCKED`, requester).Scan(&id); {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return err
		}
		if _, err := tx.Delete("oauth_client", id); err != nil {
			return err
		}
		gone = true
		return nil
	})
	return gone, err
}

// noRoom is what the run of insertDynamic returns, to be undone, when the client it made is one too many: the one to make room by deleting
// is the requester's own (the limit of one address) or any (the limit of all).
type noRoom struct{ requester string }

func (noRoom) Error() string { return "identity: no room for the registration" }

// insertDynamic makes the registered client as the caller, who (z0.As: a visitor): ONE z0.Do creates it through the engine, so the rows of
// oauth_client judge the record that would be written, the Hook completes it (registeringKey tells it the id and the source are the module's) and the
// outbox row is left, and the registration row of who asked (the limits count by it) is written in the same transaction. The limits are counted
// after the create, in the same transaction, the new client included: past one, the run is undone (noRoom) and the module deletes the oldest unused
// client of the requester (the limit of one address: it never makes room by deleting another address's) or of all (evictUnused, another Do, as the
// module), then tries again; one that finds nothing to delete is errRegistrationAddress or errRegistrationFull. A refusal of the rows is the error
// z0.ErrForbidden, before anything is deleted.
func (m *Identity) insertDynamic(ctx context.Context, who z0.Principal, requester string, rec map[string]any, rm regMeta) (issued int64, err error) {
	body := maps.Clone(rec)
	if rm.idAlg == "" {
		delete(body, "id_token_alg") // none: the module signs with RS256
	}
	perAddr, most := int(m.reg.dcrPerIP.Get(ctx)), int(m.reg.dcrMax.Get(ctx))
	for range 4 {
		err = z0.Do(context.WithValue(ctx, registeringKey{}, rec["client_id"]), z0.As(who), func(tx z0.Tx) error {
			if _, err := platform.SQL(tx).Exec(tx.Context(), `INSERT INTO registration (client_id, requester) VALUES ($1, $2)`, rec["client_id"], requester); err != nil {
				return err
			}
			if _, err := tx.Create("oauth_client", maps.Clone(body)); err != nil {
				return err
			}
			var n, mine int
			if err := platform.SQL(tx).QueryRow(tx.Context(), `SELECT count(*), count(*) FILTER (WHERE r.requester = $1) FROM oauth_clients c LEFT JOIN registration r ON r.client_id = c.client_id
				WHERE c.source = 'dynamic' AND c.deleted_at IS NULL`, requester).Scan(&n, &mine); err != nil {
				return err
			}
			switch { // the new client is counted: past the limit, not at it
			case mine > perAddr:
				return &noRoom{requester}
			case n > most:
				return &noRoom{""}
			}
			return platform.SQL(tx).QueryRow(tx.Context(), `SELECT extract(epoch FROM created_at)::bigint FROM oauth_clients WHERE client_id = $1`, rec["client_id"]).Scan(&issued)
		})
		var full *noRoom
		if !errors.As(err, &full) {
			return issued, err
		}
		gone, e := m.evictUnused(ctx, full.requester)
		switch {
		case e != nil: // the module's own delete, refused or failed: not the caller's refusal (z0 logged it)
			return 0, errors.New("identity: making room for a registration: " + e.Error()) // not wrapped: a refusal of the module's delete is no 403 of the caller
		case !gone && full.requester != "":
			return 0, errRegistrationAddress
		case !gone:
			return 0, errRegistrationFull
		}
	}
	return 0, errRegistrationFull // others took the room as fast as it was made
}
