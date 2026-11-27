// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// Idempotency-Key (the IETF httpapi draft, as Stripe uses it): a client that
// sends a POST or a PATCH with a key and has no answer can send it again with
// the same key and get the answer the first one made, and no second record.
//
// The key and the answer are kept in the same transaction as the write, so a
// replay is exact: either both are there or neither is. Two requests with one
// key at the same time cannot both write, because the second finds the key taken
// when its transaction is run again, and replays.

// keyTTL is how long a key is kept. ponytail: fixed at a day, like Stripe;
// make it an option when someone needs another, and call PurgeKeys on a schedule.
const keyTTL = 24 * time.Hour

var errKeyReused = errors.New("z0: the Idempotency-Key was used with a different request")

var validKey = regexp.MustCompile(`^[\x21-\x7e]{1,255}$`)

// idemKey reads the Idempotency-Key of a POST or a PATCH ("" for none; other
// methods are idempotent already and ignore it). It answers 400 itself when the
// key cannot be used. The header is a quoted string in the draft and a bare one
// in Stripe's API; both are taken, and they name the same key.
func idemKey(w http.ResponseWriter, req *http.Request) (string, bool) {
	if req.Method != http.MethodPost && req.Method != http.MethodPatch {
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
		problem(w, http.StatusBadRequest, codeInvalidHeader, "Idempotency-Key must be 1 to 255 printable ASCII characters without spaces")
		return "", false
	}
	return k, true
}

// fingerprint says what request a key was used with: the method, the path and
// the body as the handler understood it (so the same data in another key order or
// spacing is the same request).
func fingerprint(req *http.Request, payload any) []byte {
	body, _ := json.Marshal(payload) // maps marshal with sorted keys
	h := sha256.New()
	h.Write([]byte(req.Method + " " + req.URL.Path + "\n"))
	h.Write(body)
	return h.Sum(nil)
}

// response is an answer to a write: the status, the Location of a new record and the
// record (or the result of a batch) that is answered, from which either
// representation is made. A delete has the record it hid, though plain JSON sends none.
type response struct {
	code     int
	location string
	rec      model.Record
}

// respond builds the answer for rec.
func (h resourceHandler) respond(req *http.Request, code int, rec model.Record) response {
	res := response{code: code, rec: rec}
	if code == http.StatusCreated {
		res.location = h.root(req) + "/" + h.r.Plural + "/" + rec["id"].(string)
	}
	return res
}

// keptVersion is the version of the encoding of a kept answer (KeyRecord.Value); a Store keeps the bytes whole.
const keptVersion = 1

// kept is the answer that is kept under an Idempotency-Key.
type kept struct {
	V        int             `json:"v"`
	Status   int             `json:"status"`
	ETag     string          `json:"etag,omitempty"`
	Location string          `json:"location,omitempty"`
	Body     json.RawMessage `json:"body"`
}

// decodeKept reads what a KeyRecord holds back into the answer it was made from.
func decodeKept(value []byte) (response, error) {
	var k kept
	if err := json.Unmarshal(value, &k); err != nil {
		return response{}, err
	}
	if k.V != keptVersion {
		return response{}, errors.New("version " + strconv.Itoa(k.V) + " of the encoding is not known")
	}
	var rec model.Record
	if err := model.Unmarshal(k.Body, &rec); err != nil {
		return response{}, err
	}
	return response{code: k.Status, location: k.Location, rec: rec}, nil
}

// encodeKept is the Value of the KeyRecord that keeps res.
func encodeKept(res response, etag string) []byte {
	b, _ := json.Marshal(kept{V: keptVersion, Status: res.code, ETag: etag, Location: res.location, Body: plainBody(res.rec)}) // plainBody ends in a newline, which Marshal compacts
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
	switch {
	case hyper:
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(h.recordDoc(req, res.rec, true))
		body, ctype, etag = buf.Bytes(), mediaHyper, etagOf(model.Version(res.rec), true)
		if code == http.StatusNoContent {
			code = http.StatusOK
		}
	case code != http.StatusNoContent:
		body = plainBody(res.rec)
		if isRecord {
			etag = etagOf(model.Version(res.rec), false)
		}
	}
	if body != nil {
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "private, no-cache") // revalidate with the ETag; no shared cache keeps a record
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
	}
	if res.location != "" {
		w.Header().Set("Location", res.location)
	}
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

// PurgeKeys forgets the Idempotency-Keys kept before the given time and says
// how many it forgot. A key older than a day is never replayed whether or not it
// is still there; this only frees the space. Call it from a schedule of your own,
// for example PurgeKeys(ctx, store, time.Now().Add(-24*time.Hour)).
func PurgeKeys(ctx context.Context, s model.Store, before time.Time) (int, error) {
	var n int
	err := s.Do(ctx, func(tx model.Tx) (err error) {
		n, err = tx.PurgeKeys(before)
		return
	})
	return n, err
}
