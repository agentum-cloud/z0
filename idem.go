package z0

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

// KeyRecord is the answer kept under an Idempotency-Key.
type KeyRecord struct {
	Actor, Key  string    // the key belongs to whoever sent it ("" until there is authentication)
	Fingerprint []byte    // of the request that made the answer; a different request under the key is refused
	Status      int       // the answer
	ETag        string    //
	Location    string    //
	Body        []byte    //
	At          time.Time // when it was kept
}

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

// response is an answer to a write, kept as the bytes that are sent.
type response struct {
	code     int
	etag     string
	location string
	body     []byte
}

// respond builds the answer for rec; a 204 has no body.
func respond(req *http.Request, code int, rec Record, base string) response {
	res := response{code: code}
	if code == http.StatusNoContent {
		return res
	}
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(rec) // a Record holds only JSON values
	res.body = buf.Bytes()
	if _, ok := rec["version"]; ok { // a batch answer is no record and has no version
		res.etag = `"` + strconv.FormatInt(version(rec), 10) + `"`
	}
	if code == http.StatusCreated {
		path, _, _ := strings.Cut(req.RequestURI, "?") // the URL as sent, so a prefix cut by http.StripPrefix stays
		res.location = base + strings.TrimSuffix(path, "/") + "/" + rec["id"].(string)
	}
	return res
}

func (res response) write(w http.ResponseWriter, replayed bool) {
	if res.code != http.StatusNoContent {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-cache") // revalidate with the ETag; no shared cache keeps a record
		if res.etag != "" {
			w.Header().Set("ETag", res.etag)
		}
	}
	if res.location != "" {
		w.Header().Set("Location", res.location)
	}
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	w.WriteHeader(res.code)
	_, _ = w.Write(res.body)
}

// PurgeKeys forgets the Idempotency-Keys kept before the given time and says
// how many it forgot. A key older than a day is never replayed whether or not it
// is still there; this only frees the space. Call it from a schedule of your own,
// for example PurgeKeys(ctx, store, time.Now().Add(-24*time.Hour)).
func PurgeKeys(ctx context.Context, s Store, before time.Time) (int, error) {
	var n int
	err := s.Do(ctx, func(tx Tx) (err error) {
		n, err = tx.PurgeKeys(before)
		return
	})
	return n, err
}
