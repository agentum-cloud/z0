// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// Base is the entry URL, checked once at start.
type Base struct {
	u      *url.URL
	prefix string // path of the entry URL, ends in "/"
}

func canonHost(u *url.URL) string {
	h, p := strings.ToLower(u.Hostname()), u.Port()
	if (u.Scheme == "http" && p == "80") || (u.Scheme == "https" && p == "443") {
		p = ""
	}
	if p == "" {
		if strings.Contains(h, ":") {
			return "[" + h + "]"
		}
		return h
	}
	return net.JoinHostPort(h, p)
}

func NewBase(raw string) (*Base, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the entry URL must be http(s)://host[:port]/path/")
	}
	u.Host = canonHost(u)
	p := u.EscapedPath()
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return &Base{u: u, prefix: p}, nil
}

// Resolve returns the URL to send for an href taken from a document or the agent,
// or an error; it never returns a URL outside the origin and path of the entry URL.
func (b *Base) Resolve(href string) (*url.URL, error) {
	if href == "" {
		return b.u, nil
	}
	if !strings.HasPrefix(href, "/") || strings.HasPrefix(href, "//") {
		return nil, errors.New("not an absolute path")
	}
	for _, c := range href {
		if c < 0x21 || c == 0x7f || c == '\\' || c > 0x7e {
			return nil, errors.New("bad character")
		}
	}
	low := strings.ToLower(href)
	if strings.Contains(low, "%2e") || strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(low, "%00") {
		return nil, errors.New("encoded dot, slash, backslash or NUL")
	}
	u, err := url.Parse(href)
	if err != nil {
		return nil, err
	}
	for seg := range strings.SplitSeq(u.Path, "/") {
		if seg == "." || seg == ".." {
			return nil, errors.New("dot segment")
		}
	}
	r := b.u.ResolveReference(u)
	r.Fragment, r.RawFragment = "", ""
	if r.Scheme != b.u.Scheme || canonHost(r) != b.u.Host || r.User != nil {
		return nil, errors.New("other origin")
	}
	if p := r.EscapedPath(); p+"/" != b.prefix && !strings.HasPrefix(p, b.prefix) {
		return nil, errors.New("outside the path of the entry URL")
	}
	return r, nil
}
