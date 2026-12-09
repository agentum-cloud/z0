// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// Idempotency-Key (the IETF httpapi draft, as Stripe uses it): a client that
// sends a write of a record with a key and has no answer can send it again with
// the same key and get the answer the first one made, and no second write.
//
// The key and the answer are kept in the same transaction as the write, so a
// replay is exact: either both are there or neither is. Two requests with one
// key at the same time cannot both write, because the second finds the key taken
// when its transaction is run again, and replays.

// KeyTTL is how long a key is kept, and so how long it is replayed: a request older than this is a new one. serve.go purges
// with the same constant, so a key is never forgotten while it can still be replayed.
// ponytail: fixed at a day, like Stripe; make it an option when someone needs another.
const KeyTTL = 24 * time.Hour

// errKeptLater is a kept answer in an encoding of a later version of z0 (a rollback, or two versions on one database): the
// first request may have been done, and its answer cannot be read.
var errKeptLater = errors.New("z0: the answer kept under the Idempotency-Key was written by a newer version")

var errKeyReused = errors.New("z0: the Idempotency-Key was used with a different request")

// maxKey is the longest Idempotency-Key; the text of the 400 and the OpenAPI document read it.
const maxKey = 255

var validKey = regexp.MustCompile(fmt.Sprintf(`^[\x21-\x7e]{1,%d}$`, maxKey))

// idemKey reads the Idempotency-Key of a request whose row takes it ("" for none; the other rows ignore it). It answers 400
// itself when the key cannot be used. The header is a quoted string in the draft and a bare one
// in Stripe's API; both are taken, and they name the same key.
func idemKey(w http.ResponseWriter, req *http.Request, takes bool) (string, bool) {
	if !takes {
		return "", true
	}
	k := strings.TrimSpace(req.Header.Get("Idempotency-Key"))
	if k == "" {
		return "", true
	}
	if len(k) >= 2 && k[0] == '"' && k[len(k)-1] == '"' {
		k = k[1 : len(k)-1]
	}
	if !validKey.MatchString(k) {
		problem(w, http.StatusBadRequest, codeInvalidHeader, fmt.Sprintf("Idempotency-Key must be 1 to %d printable ASCII characters without spaces", maxKey))
		return "", false
	}
	return k, true
}

// fpFormat is the first byte of a fingerprint stored now; a fingerprint of the first format is the bare 32 bytes of a SHA-256
// (see legacyFingerprint).
const fpFormat = 2

// hash is the SHA-256 of the method, the path, the version of If-Match on a row that takes it, and the body as the handler
// understood it (so the same data in another key order or spacing is the same request).
func hash(req *http.Request, payload any) []byte {
	body, _ := json.Marshal(payload) // maps marshal with sorted keys
	h := sha256.New()
	h.Write([]byte(req.Method + " " + req.URL.Path + "\n"))
	h.Write(body)
	return h.Sum(nil)
}

// fingerprint says what request a key was used with. shown is the payload with every Secret member cut to its JSON type (hideSecrets),
// so no stored fingerprint is a hash of a body that holds a Secret value, a PIN cannot be guessed back from it, and a replay with
// another Secret value under the same key is answered as a replay.
func fingerprint(req *http.Request, shown any) []byte {
	return append([]byte{fpFormat}, hash(req, shown)...)
}

// legacyFingerprint is the fingerprint of the first format, a SHA-256 of the whole payload. It is only compared with a row stored
// before fpFormat, until the row's key is older than KeyTTL.
// ponytail: drop this branch (and the length test in write) one release after the format 2 ships.
func legacyFingerprint(req *http.Request, payload any) []byte { return hash(req, payload) }

// sameRequest says whether the stored fingerprint of a key is the one of this request.
func sameRequest(stored, fp []byte, req *http.Request, payload any) bool {
	if len(stored) == sha256.Size { // a row of the first format
		return bytes.Equal(stored, legacyFingerprint(req, payload))
	}
	return bytes.Equal(stored, fp)
}

// hideSecrets is body with the value of each Secret member of r cut to its JSON type: its presence is part of the request, its
// value is not. A body without a Secret is returned as it is.
func hideSecrets(r model.Resource, body map[string]any) map[string]any {
	var cut map[string]any
	for _, f := range r.Fields {
		v, sent := body[f.Name]
		if !f.Secret || !sent {
			continue
		}
		if cut == nil {
			cut = maps.Clone(body)
		}
		cut[f.Name] = "z0:secret:" + jsonType(v)
	}
	if cut == nil {
		return body
	}
	return cut
}

func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "number"
}

// response is an answer to a write: the status, the Location of a new record and the
// record (or the result of a batch) that is answered, from which either
// representation is made. A delete has the record it hid, though plain JSON sends none.
type response struct {
	code     int
	location string
	rec      model.Record
	embedded map[string]any // _embedded of a get with expand
	denied   engine.Denied  // the controls the rule denies now, as the probe found them
	// requestID is the id of the request that made the answer: a replay answers with it, not with the id of the request that replays.
	requestID string
	// scopes are the scope names the write asked of the rule (model.WithScopeNotes), kept with the answer: a replay is held to them.
	scopes []string
	// once is the value of a Digest field this request made: send adds it to the answer of this request and to no other (encodeKept and
	// replay never hold it).
	once map[string]string
}

// respond builds the answer for rec.
func (h resourceHandler) respond(req *http.Request, code int, rec model.Record) response {
	res := response{code: code, rec: rec, requestID: model.RequestIDFrom(req.Context())}
	if code == http.StatusCreated {
		res.location = h.collection(req) + "/" + rec["id"].(string)
	}
	return res
}

// keptVersion is the version of the encoding of a kept answer (KeyRecord.Value); a Store keeps the bytes whole.
const keptVersion = 1

// kept is the answer that is kept under an Idempotency-Key.
type kept struct {
	V        int             `json:"v"`
	Status   int             `json:"status"`
	Location string          `json:"location,omitempty"`
	Body     json.RawMessage `json:"body"`
	// RequestID is absent from an answer kept before it was added (an additive member: the version of the encoding stays 1).
	RequestID string `json:"request_id,omitempty"`
	// Scopes are the names the write asked; a write always asks some, so a row without them is a store fault (replayCheck).
	Scopes []string `json:"scopes,omitempty"`
}

// decodeKept reads what a KeyRecord holds back into the answer it was made from.
func decodeKept(value []byte) (response, error) {
	var k kept
	if err := json.Unmarshal(value, &k); err != nil {
		return response{}, err
	}
	if k.V > keptVersion {
		return response{}, errKeptLater
	}
	if k.V != keptVersion {
		return response{}, errors.New("version " + strconv.Itoa(k.V) + " of the encoding is not known")
	}
	var rec model.Record
	if err := model.Unmarshal(k.Body, &rec); err != nil {
		return response{}, err
	}
	return response{code: k.Status, location: k.Location, rec: rec, requestID: k.RequestID, scopes: k.Scopes}, nil
}

// replayCheck says whether the kept answer res may be sent again to the token and actor of this request, from the token and the kept
// snapshot alone: it reads no row of the target and asks no rule of the write's operation (the write changed what that rule reads, so
// a draft the write sent would refuse its own replay, and the client would write twice).
//   - (a) The token holds every scope name the write asked of the rule (res.scopes; a row with none is a store fault). A lacking name is a *model.Refusal that names every lacking name, and never read.
//   - (b) What is shown comes next, only when the answer shows a record (a plain delete's 204 shows none). A record the token may not
//     read is cut from the answer, which keeps its status and has an empty body, never a 403 or a 404 (Calvin, 2026-12-09): the client
//     learns that its write happened, and nothing more. "May not read" is: no read scope, a get rule that denies (engine.ReplayScope, deleted
//     records included for a deleted snapshot; the snapshot in res, not the record as it is now), or a record outside that scope. A record it
//     may read is masked as that get masks it (engine.Mask). The rule is asked once for each resource; in a batch each item is cut alone.
//
// A missing name is an error (a 403); a get rule's refusal of any kind (a denial, a step-up, an error, a panic) cuts the record and is
// logged. With no policy nothing is asked, so the answer is the one kept.
func (h resourceHandler) replayCheck(ctx context.Context, tx model.Tx, res *response, hyper bool) error {
	type item struct {
		r   model.Resource
		rec model.Record
		put func(model.Record) // nil cuts the record from the answer
	}
	var items []item
	if h.batched == nil {
		if res.code != http.StatusNoContent || hyper {
			items = []item{{h.r, res.rec, func(rec model.Record) {
				if res.rec = rec; rec == nil {
					res.location = "" // it names the record
				}
			}}}
		}
	} else {
		results, _ := res.rec["results"].([]any)
		if len(results) != len(h.batched) {
			return &model.Refusal{} // the same body, so the same operations: closed if it ever differs
		}
		for i, v := range results {
			m, _ := v.(map[string]any)
			if rec, ok := m["record"].(map[string]any); ok { // a delete keeps no record
				items = append(items, item{h.batched[i], rec, func(rec model.Record) {
					if rec == nil {
						delete(m, "record")
					} else {
						m["record"] = map[string]any(rec)
					}
				}})
			}
		}
	}
	if len(res.scopes) == 0 { // every write keeps the names it asked: a row without them was not written by this code
		return errors.New("z0: the answer kept under the key has no scope names")
	}
	if err := engine.ReplayCheck(ctx, h.r, res.scopes); err != nil {
		return err
	}
	who := model.ActorFrom(ctx)
	held, checked := who.CheckedScopes()
	unchecked := ctx // the rows alone are asked of a read: the token stays, its check does not
	if checked {
		t := *who.Token
		t.Check = false
		who.Token = &t
		unchecked = model.WithActor(ctx, who)
	}
	type asked struct {
		fs     []model.Where
		shown  map[string]model.Cond
		denied bool
	}
	type key struct {
		resource string
		deleted  bool
	}
	scopes := map[key]asked{}
	for _, it := range items {
		if checked && !slices.Contains(held, it.r.Plural+":read") {
			it.put(nil)
			continue
		}
		k := key{it.r.Name, !model.IsLive(it.rec)}
		a, done := scopes[k]
		if !done {
			var err error
			// the read scope is asked above, so that its lack is no 403: the rule alone is asked here
			if a.fs, a.shown, err = engine.ReplayScope(unchecked, tx, it.r, k.deleted); err != nil {
				ref, ok := errors.AsType[*model.Refusal](err)
				if !ok {
					return err
				}
				if ref.Cause != nil { // a step-up, an error or a panic of the rule: the client never learns of it, the log is where it shows
					slog.ErrorContext(ctx, "z0: policy error", "resource", it.r.Name, "error", ref.Cause)
				}
				a.denied = true
			}
			scopes[k] = a
		}
		if a.denied {
			it.put(nil)
			continue
		}
		in, err := model.Matches(tx, a.fs, it.rec)
		if err != nil {
			return err
		}
		if !in {
			it.put(nil)
			continue
		}
		rec, err := engine.Mask(tx, it.r, it.rec, a.shown)
		if err != nil {
			return err
		}
		it.put(rec)
	}
	return nil
}

// encodeKept is the Value of the KeyRecord that keeps res.
func encodeKept(res response) []byte {
	b, _ := json.Marshal(kept{V: keptVersion, Status: res.code, Location: res.location, Body: plainBody(res.rec), RequestID: res.requestID, Scopes: res.scopes}) // plainBody ends in a newline, which Marshal compacts
	return b
}

// plainBody is the JSON of rec as the plain API answers it.
func plainBody(rec model.Record) []byte {
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(rec) // a Record holds only JSON values
	return buf.Bytes()
}

// send answers with res in the representation the request asks for. z0 Hypermedia
// applies to a record; a delete then answers 200 with the record it hid, where
// plain JSON answers 204. The answer of a batch is plain JSON either way.
func (h resourceHandler) send(w http.ResponseWriter, req *http.Request, res response, replayed bool) {
	isRecord := res.rec["version"] != nil
	hyper := isRecord && wantsHyper(req)
	code, ctype, etag := res.code, "application/json", ""
	var body []byte
	once := map[string]string(nil)
	if !replayed {
		once = res.once
	}
	shown := res.rec
	if len(once) > 0 { // the one answer that holds a value: no cache keeps it
		shown = maps.Clone(res.rec)
		for k, v := range once {
			shown[k] = v
		}
		w.Header().Set("Cache-Control", "no-store")
	}
	switch {
	case hyper:
		var buf bytes.Buffer
		doc := h.recordDoc(req, res.rec, true, res.denied)
		for k, v := range once {
			doc[k] = v
		}
		if res.embedded != nil {
			doc["_embedded"] = res.embedded
		}
		_ = json.NewEncoder(&buf).Encode(doc)
		body, ctype, etag = buf.Bytes(), mediaHyper, etagOf(model.Version(res.rec), true)
		if code == http.StatusNoContent {
			code = http.StatusOK
		}
	case code != http.StatusNoContent && (!replayed || res.rec != nil): // a replay cut to nothing (replayCheck) has no body
		body = plainBody(shown)
		if isRecord {
			etag = etagOf(model.Version(res.rec), false)
		}
	}
	if body != nil && etag != "" {
		w.Header().Set("ETag", etag)
	}
	if res.location != "" {
		w.Header().Set("Location", res.location)
	}
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
		if res.requestID != "" {
			w.Header().Set(headerRequestID, res.requestID)
		}
	}
	writeBody(w, code, ctype, body)
}

// PurgeKeys forgets the Idempotency-Keys kept before the given time and says
// how many it forgot. A key older than a day is never replayed whether or not it
// is still there; this only frees the space. z0 serve calls it every hour with
// time.Now().Add(-KeyTTL).
func PurgeKeys(ctx context.Context, s model.Store, before time.Time) (int, error) {
	var n int
	err := s.Do(ctx, func(tx model.Tx) (err error) {
		n, err = tx.PurgeKeys(before)
		return
	})
	return n, err
}
