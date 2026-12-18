// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// The fetch of a client metadata document and the post of a logout token to a client's backchannel_logout_uri (backchannel.go) are the two
// requests the provider makes to an address a stranger chose, and both go through the one client of this file (fetcher.client), with its own
// rules (draft-ietf-oauth-client-id-metadata-document 6, 10.7, 10.11; ASVS V1.3.6; round table 102, H3): https on port 443 only; every
// address the name resolves to is checked, and the connection is made to the checked address, which is checked again by the dialer at the
// moment of the connect (a name cannot change its answer between the check and the connection); no redirect is followed; no proxy, no cookie, no
// credential; at most maxDocBytes read; one total time limit; a User-Agent that names no operator.

const (
	maxDocBytes  = 5 << 10 // CIMD 10.11
	fetchTimeout = 5 * time.Second
	maxClientURL = 255
)

// forbiddenNets are the address ranges a document is never fetched from: every entry of the IANA IPv4 and IPv6 Special-Purpose Address Registries
// (RFC 6890 and its successors; the ones that are globally reachable too, AS112 and AMT: CIMD 10.7 names the registry, not the reachable ones), the
// ranges that carry an IPv4 address inside an IPv6 one (NAT64, 6to4, Teredo), and everything outside the global unicast 2000::/3 for IPv6.
var forbiddenNets = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24",
		"192.168.0.0/16", "192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "2620:4f:8000::/48", "3fff::/20", "fc00::/7", "fe80::/10", "ff00::/8",
	} {
		ps = append(ps, netip.MustParsePrefix(s))
	}
	return ps
}()

var globalUnicast6 = netip.MustParsePrefix("2000::/3")

// forbidden says a document is never fetched from address a. An IPv4-mapped address is judged as the IPv4 address it carries.
func forbidden(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsMulticast() || (a.Is6() && !globalUnicast6.Contains(a)) {
		return true
	}
	for _, p := range forbiddenNets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// fetchError is a failed fetch: transient (the network, a time limit, a 5xx or 429: try again later, 503 at the token endpoint) or terminal
// (the document is refused: invalid_client).
type fetchError struct {
	transient bool
	why       string
}

func (e *fetchError) Error() string { return "client metadata: " + e.why }

func terminal(format string, a ...any) error {
	return &fetchError{why: fmt.Sprintf(format, a...)}
}

// isTransient says err is a fetchError the client may succeed after.
func isTransient(err error) bool {
	var fe *fetchError
	return errors.As(err, &fe) && fe.transient
}

// checkClientURL is the shape of a Client Identifier URL (CIMD 3): https, no user, a path that is not "/", no dot segment (also written
// %2e), no query, no fragment (a ? or # anywhere in the string). Four more refusals of z0: a name that is an IP address, a host that is not ASCII, a port other than 443, and more than 255 bytes. The URL is
// never normalised: the string given is the identifier and the address fetched.
func checkClientURL(s, port string) error {
	u, err := url.Parse(s)
	bad := err != nil || len(s) > maxClientURL || !strings.HasPrefix(s, "https://") || strings.ContainsAny(s, "\\ \t\r\n#?") || u.User != nil ||
		u.Opaque != "" || u.Hostname() == "" || u.Path == "" || u.Path == "/" || (u.Port() != "" && u.Port() != port)
	if !bad {
		_, e := netip.ParseAddr(strings.Trim(u.Hostname(), "[]"))
		last := u.Hostname()[strings.LastIndex(u.Hostname(), ".")+1:]
		// a host whose last label is a number is an address in a form (2130706433, 0x7f.1, 127.1) that a resolver may read as one
		// a host that is not ASCII is refused: the consent page shows it to the user as the identity of the client, and a look-alike (a Cyrillic а for
		// the Latin one) would pass for another host; the owner of a name with such letters writes it in its xn-- form (CIMD 10.6)
		bad = e == nil || strings.IndexFunc(u.Host, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 || strings.Contains(u.Host, "[") || strings.HasSuffix(u.Hostname(), ".") || strings.TrimLeft(last, "0123456789") == "" || strings.HasPrefix(strings.ToLower(last), "0x")
	}
	if !bad {
		for _, seg := range strings.Split(u.EscapedPath(), "/") {
			if d, e := url.PathUnescape(seg); e != nil || d == "." || d == ".." {
				bad = true
			}
		}
	}
	if bad {
		return terminal("a client identifier URL is https on port 443 with a host name and a path, with no user, query, fragment or dot segment")
	}
	return nil
}

// cacheDirectives are what the response says about keeping it.
type cacheDirectives struct {
	maxAge  time.Duration
	hasAge  bool
	noStore bool // no-store, no-cache or max-age=0: the document is kept for the minimum only
}

func parseCacheControl(v string) (d cacheDirectives) {
	for _, part := range strings.Split(strings.ToLower(v), ",") {
		part = strings.TrimSpace(part)
		switch {
		case part == "no-store" || part == "no-cache":
			d.noStore = true
		case strings.HasPrefix(part, "max-age="):
			if n, err := strconv.ParseInt(strings.Trim(part[len("max-age="):], `"`), 10, 32); err == nil && n >= 0 {
				d.maxAge, d.hasAge = time.Duration(n)*time.Second, true
			}
		}
	}
	return d
}

// fetcher makes the requests. lookup and dialOK are the two seams a test replaces; production uses the resolver and the rules above.
type fetcher struct {
	lookup  func(ctx context.Context, host string) ([]netip.Addr, error)
	dialOK  func(a netip.Addr, port string) bool
	tlsConf *tls.Config
	timeout time.Duration
	port    string // the one port a document is on: 443 (a test server has another)
}

func newFetcher() *fetcher {
	return &fetcher{
		port: "443",
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		dialOK: func(a netip.Addr, port string) bool { return port == "443" && !forbidden(a) },
	}
}

func (f *fetcher) client() *http.Client {
	d := net.Dialer{Timeout: fetchTimeout, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !f.dialOK(ap.Addr(), strconv.Itoa(int(ap.Port()))) {
			return errors.New("the address is not one a client document may be fetched from")
		}
		return nil
	}}
	return &http.Client{
		Timeout: cmp.Or(f.timeout, fetchTimeout), // the whole exchange, the body included: a server that drips bytes is cut here
		Transport: &http.Transport{
			Proxy:                  nil, // a proxy from the environment would make the connection somewhere the check cannot see
			DisableKeepAlives:      true,
			DisableCompression:     true,
			MaxResponseHeaderBytes: 8 << 10,
			TLSClientConfig:        f.tlsConf,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := f.lookup(ctx, host)
				if err != nil || len(ips) == 0 {
					return nil, errors.New("the name does not resolve")
				}
				for _, ip := range ips { // one address that is not allowed refuses the name: a mixed answer is the mark of a rebinding
					if !f.dialOK(ip, port) {
						return nil, errors.New("the name resolves to an address a client document may not be fetched from")
					}
				}
				return d.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // CIMD 6: never follow; a 3xx is an error below
	}
}

// get fetches the document at rawURL (the caller has checked its shape with checkClientURL): the body (at most maxDocBytes) and what the response says about caching. Only a 200 is a document.
func (f *fetcher) get(ctx context.Context, rawURL string) ([]byte, cacheDirectives, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil) // #nosec G704 -- the caller checked the address with checkClientURL; the dialer then refuses every non-public address
	if err != nil {
		return nil, cacheDirectives{}, terminal("the address is not valid")
	}
	req.Header.Set("Accept", "application/json") // CIMD 6
	req.Header.Set("User-Agent", "z0-identity-client-metadata")
	resp, err := f.client().Do(req) // #nosec G704 -- the connection goes to an address checked after DNS by the dialer, and a redirect is never followed
	if err != nil {
		return nil, cacheDirectives{}, &fetchError{transient: true, why: "the document could not be fetched"} // the error text of net/http holds the address: not kept
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return nil, cacheDirectives{}, &fetchError{transient: true, why: "the document server failed"}
	case resp.StatusCode != http.StatusOK:
		return nil, cacheDirectives{}, terminal("the document server answered %d, not 200", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDocBytes+1))
	switch {
	case err != nil:
		return nil, cacheDirectives{}, &fetchError{transient: true, why: "the document could not be read in time"}
	case len(body) > maxDocBytes:
		return nil, cacheDirectives{}, terminal("the document is longer than %d bytes", maxDocBytes)
	}
	return body, parseCacheControl(resp.Header.Get("Cache-Control")), nil
}

// post sends form to rawURL (the caller has checked its shape with checkLogoutURI) by the same client as get, as
// application/x-www-form-urlencoded, and answers the status: a redirect is a status like any other, never followed, and at most maxDocBytes of
// the answer are read. The error of a request that did not get an answer says no address (it is stored as the row's last error).
// Law: Logout.dial_only_public
func (f *fetcher) post(ctx context.Context, rawURL string, form url.Values) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, strings.NewReader(form.Encode())) // #nosec G704 -- checked by checkLogoutURI; the dialer refuses every non-public address
	if err != nil {
		return 0, errors.New("the address is not valid")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded") // Back-Channel Logout 2.5
	req.Header.Set("User-Agent", "z0-identity-backchannel-logout")
	resp, err := f.client().Do(req) // #nosec G704 -- the connection goes to an address checked after DNS by the dialer, and a redirect is never followed
	if err != nil {
		return 0, errors.New("the logout token could not be posted")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDocBytes))
	return resp.StatusCode, nil
}
