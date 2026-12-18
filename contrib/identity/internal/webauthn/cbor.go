// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package webauthn

import (
	"encoding/binary"
	"errors"
	"math"
	"unicode/utf8"
)

// The CBOR a WebAuthn ceremony carries (RFC 8949, the CTAP2 canonical subset that W3C WebAuthn Level 3 §6.5 and §6.5.1 reference): the
// attestation object (a map of text keys) and the credential public key (a COSE_Key, a map of integer keys) inside the authenticator data. Only
// what those two hold is read: unsigned and negative integers, byte and text strings, arrays, maps, false, true and null, every length
// definite. A float, a tag, an indefinite length, a map key twice, a text that is not UTF-8 or a nesting deeper than maxDepth is refused, and
// no length is trusted past the bytes left, so a crafted input cannot make the decoder allocate more than it holds.

// maxDepth bounds the nesting: a COSE key is a map of scalars inside the authenticator data inside the attestation object (3); an extension's
// output may nest a little more.
const maxDepth = 8

// maxPrealloc is the most room an array or a map is made with before its items are read: a length is trusted only as far as the bytes left, and
// each of maxDepth levels could claim them all, so the room beyond it grows as the items are read (a COSE key has 4 or 5 members).
const maxPrealloc = 16 //mutant:equivalent const-swap only the first room changes: append grows it, every answer is the same

// errCBOR is every refusal of the decoder.
var errCBOR = errors.New("webauthn: malformed CBOR")

// decodeCBOR reads one item at the start of b and returns it with the bytes after it. An integer is an int64 (one outside int64 is refused), a
// byte string a []byte (a copy), a text a string, an array a []any, a map a map[any]any whose keys are int64 or string.
func decodeCBOR(b []byte) (v any, rest []byte, err error) {
	return decodeItem(b, 0)
}

func decodeItem(b []byte, depth int) (any, []byte, error) {
	if depth > maxDepth || len(b) == 0 {
		return nil, nil, errCBOR
	}
	major, info := b[0]>>5, b[0]&0x1f
	b = b[1:]
	if major == 7 {
		switch info {
		case 20:
			return false, b, nil
		case 21:
			return true, b, nil
		case 22:
			return nil, b, nil
		}
		return nil, nil, errCBOR // undefined, a simple value, a float, a break
	}
	n, b, err := argument(info, b)
	if err != nil {
		return nil, nil, err
	}
	switch major {
	case 0:
		if n > math.MaxInt64 {
			return nil, nil, errCBOR
		}
		return int64(n), b, nil
	case 1:
		if n > math.MaxInt64 {
			return nil, nil, errCBOR
		}
		return -1 - int64(n), b, nil
	case 2, 3:
		if n > uint64(len(b)) {
			return nil, nil, errCBOR
		}
		s := b[:n]
		if major == 3 {
			if !utf8.Valid(s) {
				return nil, nil, errCBOR
			}
			return string(s), b[n:], nil
		}
		return append([]byte(nil), s...), b[n:], nil
	case 4:
		if n > uint64(len(b)) { // each item takes at least one byte
			return nil, nil, errCBOR
		}
		out := make([]any, 0, min(n, maxPrealloc))
		for range n {
			var v any
			if v, b, err = decodeItem(b, depth+1); err != nil {
				return nil, nil, err
			}
			out = append(out, v)
		}
		return out, b, nil
	case 5:
		if n > uint64(len(b))/2 { // each pair takes at least two bytes
			return nil, nil, errCBOR
		}
		out := make(map[any]any, min(n, maxPrealloc))
		for range n {
			var k, v any
			if k, b, err = decodeItem(b, depth+1); err != nil {
				return nil, nil, err
			}
			switch k.(type) {
			case int64, string:
			default:
				return nil, nil, errCBOR
			}
			if _, twice := out[k]; twice {
				return nil, nil, errCBOR
			}
			if v, b, err = decodeItem(b, depth+1); err != nil {
				return nil, nil, err
			}
			out[k] = v
		}
		return out, b, nil
	}
	return nil, nil, errCBOR // 6: a tag
}

// argument reads the argument of a head whose additional information is info: the value itself below 24, else the 1, 2, 4 or 8 bytes after
// the head. 31 (an indefinite length) and 28 to 30 (reserved) are refused.
func argument(info byte, b []byte) (uint64, []byte, error) {
	switch {
	case info < 24:
		return uint64(info), b, nil
	case info == 24 && len(b) >= 1:
		return uint64(b[0]), b[1:], nil
	case info == 25 && len(b) >= 2:
		return uint64(binary.BigEndian.Uint16(b)), b[2:], nil
	case info == 26 && len(b) >= 4:
		return uint64(binary.BigEndian.Uint32(b)), b[4:], nil
	case info == 27 && len(b) >= 8:
		return binary.BigEndian.Uint64(b), b[8:], nil
	}
	return 0, nil, errCBOR
}
