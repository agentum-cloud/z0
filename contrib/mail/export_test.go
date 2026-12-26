// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mail

import (
	"context"
	"crypto/x509"
	"net"
	"time"
)

// Deliver runs one delivery by hand: a test makes it the last attempt, or a redelivery.
var Deliver = deliver

// Exchange is the longest exchange with a server, Ending what the end of a row may take after it, and Lease what the handler has for one delivery.
const (
	Exchange = exchange
	Ending   = ending
	Lease    = lease
)

// SMTPTo is SMTP whose every connection leads to addr, whatever the host, whose certificates are judged by roots and whose exchange ends after limit.
func SMTPTo(addr string, roots *x509.CertPool, limit time.Duration, server, from string, text func(context.Context, Message) (Text, error)) (Transport, error) {
	s, err := newSender(server, from, text)
	if err != nil {
		return nil, err
	}
	s.roots, s.limit = roots, limit
	s.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	return s.send, nil
}

// Addr is where SMTP connects for the address server.
func Addr(server string) string {
	s, err := newSender(server, "a@example.com", func(context.Context, Message) (Text, error) { return Text{}, nil })
	if err != nil {
		return err.Error()
	}
	return s.addr
}
