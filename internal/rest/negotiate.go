// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// mediaHyper is the media type of z0 Hypermedia (docs/hypermedia.md).
const mediaHyper = "application/vnd.z0+json"

// wantsHyper says whether the client asks for z0 Hypermedia: its Accept names the
// type with a weight above 0, and no other JSON range has a higher one. Without
// such an Accept, or with only */*, the answer is the plain JSON.
func wantsHyper(req *http.Request) bool {
	hyper, other := 0.0, 0.0
	for _, part := range strings.Split(req.Header.Get("Accept"), ",") {
		mt, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil {
			continue
		}
		q := 1.0
		if s, ok := params["q"]; ok {
			if v, err := strconv.ParseFloat(s, 64); err == nil {
				q = v
			}
		}
		switch mt {
		case mediaHyper:
			hyper = max(hyper, q)
		case "application/json", "application/*", "*/*":
			other = max(other, q)
		}
	}
	return hyper > 0 && hyper >= other
}

// etagOf is the entity-tag of version in a representation: "3" for the plain JSON and
// "3.z0" for z0 Hypermedia, since a strong tag names one sequence of bytes (RFC 9110
// 8.8.3). If-Match takes either, because both name the version.
func etagOf(version int64, hyper bool) string {
	if hyper {
		return fmt.Sprintf(`"%d.z0"`, version)
	}
	return fmt.Sprintf(`"%d"`, version)
}

// acceptsHyper says whether an address that answers only in z0 Hypermedia (the entry)
// may answer: Accept is absent, or has a range that z0 Hypermedia fits with a weight above 0.
func acceptsHyper(req *http.Request) bool {
	if strings.TrimSpace(req.Header.Get("Accept")) == "" {
		return true
	}
	for _, part := range strings.Split(req.Header.Get("Accept"), ",") {
		mt, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil || (mt != mediaHyper && mt != "application/*" && mt != "*/*") {
			continue
		}
		if q, err := strconv.ParseFloat(params["q"], 64); params["q"] == "" || err != nil || q > 0 {
			return true
		}
	}
	return false
}
