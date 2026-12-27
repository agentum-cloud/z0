// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed" // passwords.txt
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// The OWASP floor for argon2id, constants on purpose: a host that measures them too slow changes the code, not a setting. A stored
// hash made with other parameters is verified with its own and rewritten with these on the next good login.
const (
	argonMemory  = 19456 // KiB
	argonTime    = 2
	argonThreads = 1
	keyLen       = 32
	saltLen      = 16

	// What a stored hash may ask for. A string above them is refused without being computed: a row somebody planted must not make
	// the server allocate more than a gigabyte per login or spin for minutes.
	maxMemory  = 1 << 20 // KiB: 1 GiB
	maxTime    = 10
	maxThreads = 16
	minSalt    = 8
	maxSalt    = 64
	minKey     = 16
	maxKey     = 64

	minPassword = 8    // characters of a new password (ASVS V6.2.1)
	maxPassword = 1024 // bytes (Django CVE-2013-1443: an unbounded password is a CPU lever)
	maxEmail    = 254  // characters of an address: the one bound of the column, the key and every body

	hashSlots = 8
	hashWait  = time.Second
)

// commonPasswords is one password a line, in lower case (passwords.NOTICE.txt says where they are from).
//
//go:embed passwords.txt
var commonPasswords string

// passwordRuleFmt is the one text of the rule of a new password, with its floor (characters) and its ceiling (bytes); passwordSizeRule is the
// text of a password presented to be matched, which only has the two sizes.
const (
	passwordRuleFmt = "the password must be at least %d characters, at most %d bytes, not a common one, and not the part of the address before the @ or the host of the site, with digits or without"
	passwordSizeFmt = "the password must be %d to %d bytes"
)

var (
	passwordRule     = fmt.Sprintf(passwordRuleFmt, minPassword, maxPassword) // the floor; the rule of the day is [Identity.passwordRule]
	passwordSizeRule = fmt.Sprintf(passwordSizeFmt, minPassword, maxPassword)
)

// passwordSized bounds a password that is presented: nothing outside it matches a stored one. A stored password is not judged by the rules
// of a new one, or a rule added later would lock its owner out.
func passwordSized(p string) bool { return len(p) >= minPassword && len(p) <= maxPassword }

// passwordOK is the floor of [Identity.passwordOK] (ASVS V6.2.1, V6.2.4) with no setting and no word of a context: only tests use it (AddUser of
// export_test.go, the list's own test); the doors (sign-up, change, reset) call the method.
// ponytail: one linear scan of 30 KB, far under the argon2 hash that follows it.
func passwordOK(p string) bool { return passwordAtLeast(p, minPassword) }

// passwordAtLeast is passwordOK with a floor of its own.
func passwordAtLeast(p string, floor int) bool {
	return utf8.RuneCountInString(p) >= floor && len(p) <= maxPassword && !strings.Contains("\n"+commonPasswords, "\n"+strings.ToLower(p)+"\n")
}

var errBadHash = errors.New("identity: the stored hash is not an argon2id PHC string within the limits")

// params of one PHC string.
type phc struct {
	m, t uint32
	p    uint8
	salt []byte
	key  []byte
}

// parsePHC reads $argon2id$v=19$m=..,t=..,p=..$salt$key (unpadded standard base64) and refuses everything outside the ceilings.
func parsePHC(s string) (phc, error) {
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v=19" {
		return phc{}, errBadHash
	}
	var h phc
	kv := strings.Split(parts[3], ",")
	if len(kv) != 3 {
		return phc{}, errBadHash
	}
	for i, want := range []string{"m=", "t=", "p="} {
		if !strings.HasPrefix(kv[i], want) {
			return phc{}, errBadHash
		}
		n, err := strconv.ParseUint(kv[i][2:], 10, 32)
		if err != nil || kv[i][2:] != strconv.FormatUint(n, 10) {
			return phc{}, errBadHash
		}
		switch i {
		case 0:
			h.m = uint32(n)
		case 1:
			h.t = uint32(n)
		default:
			if n > maxThreads {
				return phc{}, errBadHash
			}
			h.p = uint8(n)
		}
	}
	if h.m < 8*uint32(h.p) || h.m > maxMemory || h.t < 1 || h.t > maxTime || h.p < 1 {
		return phc{}, errBadHash
	}
	var err error
	if h.salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil || len(h.salt) < minSalt || len(h.salt) > maxSalt {
		return phc{}, errBadHash
	}
	if h.key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil || len(h.key) < minKey || len(h.key) > maxKey {
		return phc{}, errBadHash
	}
	return h, nil
}

func (h phc) current() bool {
	return h.m == argonMemory && h.t == argonTime && h.p == argonThreads && len(h.salt) == saltLen && len(h.key) == keyLen
}

func encode(h phc) string {
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", h.m, h.t, h.p, base64.RawStdEncoding.EncodeToString(h.salt), base64.RawStdEncoding.EncodeToString(h.key))
}

// hasher runs argon2id behind a semaphore: a hash holds 19 MiB and a core, 100 at once held about 1.9 GiB, so at most hashSlots run
// and a request that finds none free in hashWait is refused (503) rather than queued without bound.
type hasher struct {
	slots  chan struct{}
	active atomic.Int32
	peak   atomic.Int32
	// waiting counts the callers blocked in acquire: a test that holds every slot reads it to know a request is at the wait.
	waiting atomic.Int32
}

func newHasher() *hasher { return &hasher{slots: make(chan struct{}, hashSlots)} }

func (h *hasher) acquire(ctx context.Context) error {
	t := time.NewTimer(hashWait)
	defer t.Stop()
	h.waiting.Add(1)
	select {
	case h.slots <- struct{}{}:
		h.waiting.Add(-1)
	case <-t.C:
		h.waiting.Add(-1)
		return errBusy
	case <-ctx.Done():
		h.waiting.Add(-1)
		return ctx.Err()
	}
	n := h.active.Add(1)
	for p := h.peak.Load(); n > p && !h.peak.CompareAndSwap(p, n); p = h.peak.Load() {
	}
	return nil
}

func (h *hasher) release() {
	h.active.Add(-1)
	<-h.slots
}

// make hashes password with the constants and a fresh salt.
func (h *hasher) make(ctx context.Context, password string) (string, error) {
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()
	salt := make([]byte, saltLen)
	_, _ = rand.Read(salt) // never fails (Go 1.24)
	return encode(phc{argonMemory, argonTime, argonThreads, salt, argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, keyLen)}), nil
}

// check verifies password against a stored hash with the parameters it carries. rehash says it is right and the hash is not made with
// the constants. A hash the ceilings refuse is an error and nothing is computed.
func (h *hasher) check(ctx context.Context, password, stored string) (ok, rehash bool, err error) {
	p, err := parsePHC(stored)
	if err != nil {
		return false, false, err
	}
	if err := h.acquire(ctx); err != nil {
		return false, false, err
	}
	defer h.release()
	got := argon2.IDKey([]byte(password), p.salt, p.t, p.m, p.p, uint32(len(p.key))) // #nosec G115 -- parsePHC bounds len(p.key) to maxKey
	ok = subtle.ConstantTimeCompare(got, p.key) == 1
	return ok, ok && !p.current(), nil
}

// passwordOK says p may become the password of the user of the address email under identity.password.min_length: long enough, not a common
// one, and none of [Identity.contextWords]. An email of "" (not known yet) leaves out the address's word only.
func (m *Identity) passwordOK(ctx context.Context, p, email string) bool {
	return passwordAtLeast(p, m.acct.passwordMin.Get(ctx)) && !slices.ContainsFunc(m.contextWords(email), func(w string) bool {
		bare := noDigits(w)
		return strings.EqualFold(p, w) || bare != "" && strings.EqualFold(noDigits(p), bare)
	})
}

// noDigits is s without its digits: bob12345 is bob.
func noDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}
		return r
	}, s)
}

// contextWords are the words of its context a new password may not be, with digits or without, compared after case folding (ASVS V6.1.2 and V6.2.11): the local part of
// the user's address and the host of the module's address (the issuer; without the provider, Config.Resource, as for the passkey party). The list is
// these two, fixed and written in docs/identity.md ("Security notes"); it is not a setting.
func (m *Identity) contextWords(email string) []string {
	var words []string
	if at := strings.LastIndexByte(email, '@'); at > 0 {
		words = append(words, email[:at])
	}
	if u, err := url.Parse(cmp.Or(m.cfg.Issuer, m.cfg.Resource)); err == nil && u.Hostname() != "" {
		words = append(words, u.Hostname())
	}
	return words
}

// passwordRule is the refusal text of passwordOK.
func (m *Identity) passwordRule(ctx context.Context) string {
	return fmt.Sprintf(passwordRuleFmt, m.acct.passwordMin.Get(ctx), maxPassword)
}
