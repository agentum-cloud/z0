// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mail_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http/httptest"
	netmail "net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/pgtest"
)

const (
	smtpUser   = "robot@example.com"
	smtpSecret = "pa/ss 9?#" // the password of the server: no error may hold it
	withLogin  = "robot@example.com:pa%2Fss%209%3F%23@"
	sender     = "Notes <noreply@example.com>"
)

// smtpd is a mail server of one test, on a loopback address. A client that asks for another host is led to it by mail.SMTPTo.
type smtpd struct {
	addr     string
	conf     *tls.Config // with none it offers no TLS
	implicit bool
	// answer is what the server says to a verb (CONNECT is the greeting, "." the end of the message, whose text data is) in place of its own answer:
	// "" is its own, silence nothing for ever, and hangUp closes the connection.
	answer func(verb, data string) string

	mu    sync.Mutex
	clear []string // the lines that came with no TLS
	rcpt  []string // the recipients
	login []string // what AUTH PLAIN held
	mails []string // the messages taken
	conns int
}

const (
	silence = "silence"
	hangUp  = "hang up"
)

// newSMTPD starts the server; roots are what a client judges its certificate by, which is of example.com and of 127.0.0.1.
func newSMTPD(t *testing.T, s *smtpd) (_ *smtpd, roots *x509.CertPool) {
	t.Helper()
	certs := httptest.NewTLSServer(nil) // it has a certificate and nothing else to do
	certs.Close()
	roots = x509.NewCertPool()
	roots.AddCert(certs.Certificate())
	if s.conf != nil {
		s.conf = &tls.Config{Certificates: certs.TLS.Certificates}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.addr = l.Addr().String()
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s, roots
}

func (s *smtpd) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	secure := s.implicit
	if secure {
		c = tls.Server(c, s.conf)
	}
	r := bufio.NewReader(c)
	say := func(verb, data, own string) bool { // false: the conversation is over
		if s.answer != nil {
			if a := s.answer(verb, data); a != "" {
				own = a
			}
		}
		switch own {
		case silence:
			_, _ = io.Copy(io.Discard, r)
			return false
		case hangUp:
			return false
		}
		_, err := io.WriteString(c, own+"\r\n")
		return err == nil
	}
	note := func(fn func()) { s.mu.Lock(); defer s.mu.Unlock(); fn() }
	note(func() { s.conns++ })
	if !say("CONNECT", "", "220 ready") {
		return
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if !secure {
			note(func() { s.clear = append(s.clear, line) })
		}
		verb, rest, _ := strings.Cut(line, " ")
		own, after := "250 ok", func() {}
		switch verb {
		case "EHLO":
			own = "250-example.com\r\n250-AUTH LOGIN PLAIN\r\n250 8BITMIME"
			if s.conf != nil && !secure {
				own = "250-STARTTLS\r\n" + own
				own = "250-example.com\r\n" + own
			}
		case "STARTTLS":
			own = "220 go"
			after = func() { c, secure = tls.Server(c, s.conf), true; r = bufio.NewReader(c) }
		case "AUTH":
			own = "235 welcome"
			b, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(rest, "PLAIN "))
			note(func() { s.login = append(s.login, string(b)) })
		case "RCPT":
			note(func() { s.rcpt = append(s.rcpt, rest) })
		case "QUIT":
			own = "221 bye"
		case "DATA":
			if !say(verb, "", "354 go on") {
				return
			}
			var data strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				data.WriteString(strings.TrimPrefix(l, "."))
			}
			if s.answer == nil || s.answer(".", data.String()) == "" {
				note(func() { s.mails = append(s.mails, data.String()) })
			}
			if !say(".", data.String(), "250 taken") {
				return
			}
			continue
		}
		if !say(verb, "", own) || verb == "QUIT" {
			return
		}
		after()
	}
}

// got is what the server has seen until now.
func (s *smtpd) got() (inClear, rcpt, login, mails []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.clear), slices.Clone(s.rcpt), slices.Clone(s.login), slices.Clone(s.mails)
}

// words is the text of a test: the code is in the body.
func words(_ context.Context, m mail.Message) (mail.Text, error) {
	return mail.Text{Subject: "Your code", Body: "It is " + m.Code + ".\n"}, nil
}

func toAnn() mail.Message {
	return mail.Message{ID: "5b1c2d3e-0000-4000-8000-000000000001", To: "ann@example.org", Purpose: "verify", Code: secret}
}

// smtpTo is the Transport for the address server, led to s.
func smtpTo(t *testing.T, s *smtpd, roots *x509.CertPool, server, from string, text func(context.Context, mail.Message) (mail.Text, error)) mail.Transport {
	t.Helper()
	send, err := mail.SMTPTo(s.addr, roots, pgtest.Patience, server, from, text)
	if err != nil {
		t.Fatal(err)
	}
	return send
}

// read is a message as its reader sees it.
func read(t *testing.T, raw string) (h netmail.Header, subject, body string) {
	t.Helper()
	m, err := netmail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("%v:\n%s", err, raw)
	}
	subject, err = new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil {
		t.Fatal(err)
	}
	return m.Header, subject, strings.ReplaceAll(string(b), "\r\n", "\n")
}

// clean fails when an error tells the password, in any form it goes over the wire, or the code.
func clean(t *testing.T, err error) {
	t.Helper()
	for _, s := range []string{smtpSecret, "pa%2Fss", base64.StdEncoding.EncodeToString([]byte("\x00" + smtpUser + "\x00" + smtpSecret)), secret} {
		if err != nil && strings.Contains(err.Error(), s) {
			t.Errorf("the error tells a secret: %v", err)
		}
	}
}

// Both kinds of address deliver over TLS, with the login inside it; the message says who, when, what kind it is, and has the id of the record.
func TestSMTPDeliversOverTLS(t *testing.T) {
	t.Parallel()
	for server, implicit := range map[string]bool{"smtp://" + withLogin + "example.com": false, "smtps://" + withLogin + "example.com": true} {
		s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, implicit: implicit})
		send := smtpTo(t, s, roots, server, sender, words)
		for range 2 { // the second is a redelivery
			if err := send(t.Context(), toAnn()); err != nil {
				t.Fatalf("%v: %v", implicit, err)
			}
		}
		inClear, rcpt, login, mails := s.got()
		if want := map[bool][]string{false: {"EHLO example.com", "STARTTLS", "EHLO example.com", "STARTTLS"}, true: nil}[implicit]; !slices.Equal(inClear, want) {
			t.Errorf("smtps %v: in the clear went %q", implicit, inClear)
		}
		if len(mails) != 2 || !slices.Equal(rcpt, []string{"TO:<ann@example.org>", "TO:<ann@example.org>"}) || login[0] != "\x00"+smtpUser+"\x00"+smtpSecret {
			t.Fatalf("smtps %v: %d mails to %q, the login %q", implicit, len(mails), rcpt, login)
		}
		h, subject, body := read(t, mails[0])
		if at, err := h.Date(); err != nil || time.Since(at).Abs() > pgtest.Patience {
			t.Errorf("the date %v, %v", at, err)
		}
		for name, want := range map[string]string{"From": `"Notes" <noreply@example.com>`, "To": "<ann@example.org>", "Message-Id": "<" + toAnn().ID + "@example.com>", "Auto-Submitted": "auto-generated",
			"Mime-Version": "1.0", "Content-Type": "text/plain; charset=utf-8", "Content-Transfer-Encoding": "quoted-printable"} {
			if !slices.Equal(h[name], []string{want}) {
				t.Errorf("%s: %q, want %q", name, h[name], want)
			}
		}
		if subject != "Your code" || body != "It is "+secret+".\n" {
			t.Errorf("%q: %q", subject, body)
		}
		if h2, _, _ := read(t, mails[1]); h2.Get("Message-Id") != h.Get("Message-Id") {
			t.Errorf("a redelivery has another Message-ID: %s", h2.Get("Message-Id"))
		}
	}
}

// A server that offers no TLS, or has it taken out of its answer by somebody between, is told nothing: no login, no recipient, no message. A loopback
// address and tls=off are the two exceptions.
func TestSMTPRefusesAServerWithNoTLS(t *testing.T) {
	t.Parallel()
	s, roots := newSMTPD(t, &smtpd{})
	for _, server := range []string{"smtp://example.com", "smtp://" + withLogin + "example.com", "smtps://" + withLogin + "example.com"} {
		ctx, stop := context.WithTimeout(t.Context(), 2*time.Second) // the server waits for a line, and smtps for its handshake: nothing but time ends that
		err := smtpTo(t, s, roots, server, sender, words)(ctx, toAnn())
		stop()
		if err == nil || !strings.HasPrefix(err.Error(), "TLS: ") || errors.Is(err, mail.ErrPermanent) {
			t.Errorf("%s: %v", strings.Split(server, ":")[0], err)
		}
		clean(t, err)
	}
	inClear, rcpt, login, _ := s.got()
	if slices.ContainsFunc(inClear, func(l string) bool { return strings.HasPrefix(l, "AUTH") || strings.HasPrefix(l, "MAIL") }) || len(rcpt)+len(login) != 0 {
		t.Fatalf("in the clear went %q", inClear)
	}
	if err := smtpTo(t, s, roots, "smtp://inbox?tls=off", sender, words)(t.Context(), toAnn()); err != nil {
		t.Errorf("tls=off: %v", err)
	}
	if err := smtpTo(t, s, roots, "smtp://"+withLogin+"127.0.0.2?tls=off", sender, words)(t.Context(), toAnn()); err != nil {
		t.Errorf("a login at a loopback address: %v", err)
	}
	send, err := mail.SMTP("smtp://"+s.addr, sender, words) // as an application says it, with nothing of the tests
	if err == nil {
		err = send(t.Context(), toAnn())
	}
	if _, _, _, mails := s.got(); err != nil || len(mails) != 3 {
		t.Errorf("a loopback address: %v, %d mails in all", err, len(mails))
	}
}

// A certificate nobody vouches for, or of another host, is refused, and the login with it; on a loopback address too.
func TestSMTPRefusesABadCertificate(t *testing.T) {
	t.Parallel()
	for _, implicit := range []bool{false, true} {
		s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, implicit: implicit})
		scheme := map[bool]string{false: "smtp://", true: "smtps://"}[implicit] + withLogin
		for host, trusted := range map[string]*x509.CertPool{"example.com": x509.NewCertPool(), "127.0.0.1": x509.NewCertPool(), "mail.example.net": roots} {
			err := smtpTo(t, s, trusted, scheme+host, sender, words)(t.Context(), toAnn())
			if err == nil || !strings.HasPrefix(err.Error(), "TLS: ") || !strings.Contains(err.Error(), "certificate") {
				t.Errorf("%s, smtps %v: %v", host, implicit, err)
			}
		}
		if _, rcpt, login, _ := s.got(); len(rcpt)+len(login) != 0 {
			t.Errorf("a server with a bad certificate was given %q %q", rcpt, login)
		}
	}
}

// A server that goes silent, at any point, ends the exchange after its limit, which is well inside the lease. Once it has the message, that is no failure.
func TestSMTPDoesNotWaitForASilentServer(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"CONNECT", "EHLO", "STARTTLS", "AUTH", "MAIL", "RCPT", "DATA", "."} {
		s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, answer: func(verb, _ string) string { return map[bool]string{true: silence}[verb == at] }})
		send, err := mail.SMTPTo(s.addr, roots, time.Second, "smtp://"+withLogin+"example.com", sender, words)
		if err != nil {
			t.Fatal(err)
		}
		begun := time.Now()
		err = send(t.Context(), toAnn())
		var late net.Error
		if !errors.As(err, &late) || !late.Timeout() || time.Since(begun) > pgtest.Patience {
			t.Errorf("silent at %s: %v after %v", at, err, time.Since(begun))
		}
		clean(t, err)
	}
	for _, last := range []string{hangUp, "500 what", silence} {
		s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, answer: func(verb, _ string) string { return map[bool]string{true: last}[verb == "QUIT"] }})
		begun := time.Now()
		if err := smtpTo(t, s, roots, "smtp://example.com", sender, words)(t.Context(), toAnn()); err != nil || time.Since(begun) > pgtest.Patience/2 { // (the exchange has the whole of it)
			t.Errorf("the message is taken, and QUIT answered with %q: %v after %v", last, err, time.Since(begun))
		}
	}
}

// Which answers end a message for good: a 5xx to the recipient that says the address does not exist, and no other. The error has the step and the number.
func TestSMTPOnlyAnAddressThatDoesNotExistIsForGood(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		verb, answer string
		forGood      bool
	}{
		{"RCPT", "550 5.1.1 no such user", true}, {"RCPT", "550 5.1.2 no such domain", true}, {"RCPT", "501 5.1.3 not an address", true}, {"RCPT", "551 5.1.6 moved", true}, {"RCPT", "556 5.1.10 it takes no mail", true},
		{"RCPT", "550-5.1.1 no such user\r\n550 5.1.1 look again", true}, {"RCPT", "550-The account is not there.\r\n550 5.1.1 look again", true},
		// said of a login, a relay, a quota, the sender or a mailbox that somebody has filled
		{"RCPT", "550 no such user", false}, {"RCPT", "550 relay not permitted", false}, {"RCPT", "550-Please turn on SMTP Authentication in your mail client.\r\n550 It is off", false},
		{"RCPT", "550 Domain example.com has exceeded the max emails per hour", false}, {"RCPT", "503 This mail server requires authentication", false}, {"RCPT", "535 Authentication required", false},
		{"RCPT", "554 Relay access denied", false}, {"RCPT", "550 Sender verify failed", false}, {"RCPT", "550 5.1.0 sender rejected", false}, {"RCPT", "550-Blocked\r\n550 5.7.1 look here", false},
		{"RCPT", "550 4.7.1 try again later", false}, {"RCPT", "552 Too many recipients", false}, {"RCPT", "552 5.2.2 the mailbox is full", false}, {"RCPT", "550 5.2.1 it receives mail at a rate that is too high", false},
		{"RCPT", "550 5.1.15 what is this", false}, {"RCPT", "550 the status 5.1.1 is not at the beginning", false}, {"RCPT", "450 5.1.1 greylisted", false},
		{"RCPT", "451 come back later", false}, {"RCPT", "530 log in first", false}, {"RCPT", "554 5.7.1 relaying denied", false}, {"RCPT", "550 5.4.5 the quota of the day is used up", false},
		{"RCPT", "550 5.1.8 the domain of the sender is unknown", false}, {"RCPT", "553 5.1.7 bad sender", false},
		{"CONNECT", "554 no", false}, {"EHLO", "550 no", false}, {"STARTTLS", "550 no", false}, {"AUTH", "535 5.7.8 no", false}, {"MAIL", "550 5.1.1 no", false}, {"DATA", "554 no", false}, {".", "554 5.1.1 no", false},
	} {
		s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, answer: func(verb, _ string) string {
			return map[bool]string{true: c.answer}[verb == c.verb || verb == "HELO" && c.verb == "EHLO"]
		}})
		err := smtpTo(t, s, roots, "smtp://"+withLogin+"example.com", sender, words)(t.Context(), toAnn())
		step := map[string]string{"RCPT": "recipient", "CONNECT": "greeting", "EHLO": "hello", "STARTTLS": "TLS", "AUTH": "login", "MAIL": "sender", "DATA": "data", ".": "message"}[c.verb]
		if err == nil || errors.Is(err, mail.ErrPermanent) != c.forGood || !strings.HasPrefix(err.Error(), step+": "+c.answer[:3]) {
			t.Errorf("%s %q: %v", c.verb, c.answer, err)
		}
		if words := strings.Contains(err.Error(), "no"); step == "message" && words {
			t.Errorf("the words of the server after the message are kept: %v", err)
		}
	}
}

// The words of a server that repeats what it was given stay out of the error: the login at the login, the message at its end, SMTP or not.
func TestSMTPKeepsWhatAServerRepeatsOutOfItsErrors(t *testing.T) {
	t.Parallel()
	login := base64.StdEncoding.EncodeToString([]byte("\x00" + smtpUser + "\x00" + smtpSecret))
	for verb, answers := range map[string][]string{
		"AUTH": {"535 not " + login, "535 not " + smtpSecret}, "RCPT": {"550 seen before: " + secret}, ".": {"554 refused: " + secret, "It is " + secret},
	} {
		for _, a := range answers {
			s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, answer: func(v, _ string) string { return map[bool]string{true: a}[v == verb] }})
			err := smtpTo(t, s, roots, "smtp://"+withLogin+"example.com", sender, words)(t.Context(), toAnn())
			if err == nil {
				t.Errorf("%s answered %q is no error", verb, a)
			}
			clean(t, err)
		}
	}
	s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, answer: func(verb, _ string) string { return map[bool]string{true: "250 AUTH LOGIN XOAUTH2"}[verb == "EHLO"] }, implicit: true})
	if err := smtpTo(t, s, roots, "smtps://"+withLogin+"example.com", sender, words)(t.Context(), toAnn()); err == nil || !strings.HasPrefix(err.Error(), "login: ") {
		t.Errorf("a server with no PLAIN: %v", err)
	}
}

// No value adds a line to the header or a recipient to the message: a line break in a name or a subject is a space, one in an id is escaped, and a
// recipient that is not one address is refused before the server is asked for anything.
func TestSMTPNoValueAddsAHeaderOrARecipient(t *testing.T) {
	t.Parallel()
	s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}})
	const more = "\r\nBcc: eve@example.net\r\n\r\nBuy this"
	text := func(context.Context, mail.Message) (mail.Text, error) {
		return mail.Text{Subject: "You are invited to Notes" + more, Body: "Hello.\r\n.\r\nMAIL FROM:<eve@example.net>\r\n"}, nil
	}
	send := smtpTo(t, s, roots, "smtp://example.com", "=?utf-8?b?Tm90ZXMNCkJjYzogZXZlQGV4YW1wbGUubmV0?= <noreply@example.com>", text)
	m := toAnn()
	m.ID = "1@x>" + more
	if err := send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	_, rcpt, _, mails := s.got()
	if len(rcpt) != 1 || len(mails) != 1 {
		t.Fatalf("%q, %d mails", rcpt, len(mails))
	}
	h, subject, body := read(t, mails[0])
	if h["Bcc"] != nil || len(h) != 9 || subject != "You are invited to Notes Bcc: eve@example.net Buy this" || body != "Hello.\n.\nMAIL FROM:<eve@example.net>\n" {
		t.Errorf("%v\n%q\n%q", h, subject, body)
	}
	if a, err := h.AddressList("From"); err != nil || len(a) != 1 || a[0].Address != "noreply@example.com" || a[0].Name != "Notes Bcc: eve@example.net" {
		t.Errorf("from %v, %v", a, err)
	}
	for _, to := range []string{"", "ann@example.org>\r\nRCPT TO:<eve@example.net", "ann@example.org, eve@example.net", "Ann <ann@example.org>", "ann@example.org> NOTIFY=SUCCESS", "ann@example.org\n"} {
		m.To = to
		if err := send(t.Context(), m); !errors.Is(err, mail.ErrPermanent) {
			t.Errorf("%q: %v", to, err)
		}
	}
	if s.mu.Lock(); s.conns != 1 {
		t.Errorf("%d connections, want the first alone", s.conns)
	}
	s.mu.Unlock()
}

// A subject, a name and a body outside ASCII, longer than a line, read back whole, and no line of the message is too long or holds anything but ASCII.
func TestSMTPCarriesEveryLanguage(t *testing.T) {
	t.Parallel()
	s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}})
	subject := strings.TrimSpace(strings.Repeat("Mã xác nhận của bạn 確認コード ", 40))
	body := strings.Repeat("Đây là mã của bạn: 12345678 = đúng. ", 60) + "\n\nhttps://id.example.com/invitation?client_id=notes&token=" + strings.Repeat("x", 90) + "\n. \n"
	send := smtpTo(t, s, roots, "smtp://example.com", `"Sổ tay, của tôi" <noreply@example.com>`, func(context.Context, mail.Message) (mail.Text, error) {
		return mail.Text{Subject: subject, Body: body}, nil
	})
	if err := send(t.Context(), toAnn()); err != nil {
		t.Fatal(err)
	}
	_, _, _, mails := s.got()
	h, gotSubject, gotBody := read(t, mails[0])
	if gotSubject != subject || gotBody != body {
		t.Errorf("read back:\n%q\n%q", gotSubject, gotBody)
	}
	if a, err := h.AddressList("From"); err != nil || a[0].Name != "Sổ tay, của tôi" {
		t.Errorf("from %v, %v", a, err)
	}
	for l := range strings.SplitSeq(mails[0], "\r\n") {
		if len(l) > 100 || bytes.ContainsFunc([]byte(l), func(r rune) bool { return r > '~' || r < ' ' }) {
			t.Errorf("the line %q", l)
		}
	}
}

// A recipient outside ASCII goes to a server that takes one, and is never sent raw to one that does not, which an operator repairs.
func TestSMTPAnAddressOutsideASCII(t *testing.T) {
	t.Parallel()
	for offers, taken := range map[string]bool{"250-example.com\r\n250 SMTPUTF8": true, "250-example.com\r\n250 8BITMIME": false} {
		s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, implicit: true, answer: func(verb, _ string) string { return map[bool]string{true: offers}[verb == "EHLO"] }})
		m := toAnn()
		m.To = "đông@bücher.example"
		err := smtpTo(t, s, roots, "smtps://example.com", sender, words)(t.Context(), m)
		_, rcpt, _, mails := s.got()
		if taken && (err != nil || !slices.Equal(rcpt, []string{"TO:<đông@bücher.example>"}) || len(mails) != 1) {
			t.Errorf("a server with SMTPUTF8: %v, %q", err, rcpt)
		}
		if !taken && (err == nil || !strings.HasPrefix(err.Error(), "recipient: ") || errors.Is(err, mail.ErrPermanent) || len(rcpt)+len(mails) != 0) {
			t.Errorf("a server without: %v, %q", err, rcpt)
		}
	}
}

// An address or a sender that cannot be used is an error at the start, which says what is wrong and never holds a part of the address.
func TestSMTPRefusesAWrongAddressAtTheStart(t *testing.T) {
	t.Parallel()
	const pw = "hunter2"
	for server, want := range map[string]string{
		"":                                            "is empty",
		"example.com":                                 "the scheme",
		"http://robot:" + pw + "@example.com":         "the scheme",
		"robot:" + pw + "@example.com:587":            "the scheme",
		"smtp://robot:" + pw + "/x@example.com":       "not a URL",
		"smtp://robot:" + pw + "#x@example.com":       "not a URL",
		"smtp://robot:" + pw + "%zz@example.com":      "not a URL",
		"smtp://robot/" + pw + "@example.com":         "nothing after",
		"smtp://robot#" + pw + "@example.com":         "nothing after",
		"smtp://robot?" + pw + "@example.com":         "the one parameter",
		"smtp://robot:" + pw + "@":                    "nothing after",
		"smtp://robot:" + pw + "@example.com:0":       "the port",
		"smtp://robot:" + pw + "@example.com:70000":   "the port",
		"smtp://robot@example.com":                    "a user and a password",
		"smtp://:" + pw + "@example.com":              "a user and a password",
		"smtp://robot:" + pw + "@example.com/in":      "nothing after",
		"smtp://example.com?tls=no":                   "the one parameter",
		"smtp://example.com?tls=off&tls=on":           "the one parameter",
		"smtps://example.com?tls=off":                 "choose one",
		"smtp://robot:" + pw + "@example.com?tls=off": "in the clear",
	} {
		send, err := mail.SMTP(server, sender, words)
		if err == nil || send != nil || !strings.HasPrefix(err.Error(), "mail: ") || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), pw) {
			t.Errorf("%q: %v, want %q", server, err, want)
		}
	}
	for _, from := range []string{"", "Notes", "a@example.com, b@example.com", "a@example.com\r\nBcc: b@example.com", `"a b"@example.com`, "đ@example.com", "smtp://robot:" + pw + "@example.com"} {
		if _, err := mail.SMTP("smtp://example.com", from, words); err == nil || !strings.Contains(err.Error(), "the sender is one address") || strings.Contains(err.Error(), pw) {
			t.Errorf("the sender %q: %v", from, err)
		}
	}
	if _, err := mail.SMTP("smtp://example.com", sender, nil); err == nil {
		t.Error("no text is accepted")
	}
	for server, want := range map[string]string{"smtp://example.com": "example.com:587", "smtps://example.com/": "example.com:465", "smtp://[::1]:1025": "[::1]:1025", "smtps://" + withLogin + "example.com:2465": "example.com:2465"} {
		if got := mail.Addr(server); got != want {
			t.Errorf("%s leads to %s, want %s", server, got, want)
		}
	}
}

// The last error of the outbox row of a mail, and how often the row was tried.
func (g *rig) outbox(id string) (tries int, lastError string) {
	g.t.Helper()
	if err := g.pool.QueryRow(context.Background(), `SELECT attempts, coalesce(last_error, '') FROM z0_outbox WHERE handler = 'mail' AND record_id = $1`, id).Scan(&tries, &lastError); err != nil {
		g.t.Fatal(err)
	}
	return tries, lastError
}

// A recipient that does not exist, and a purpose with no text, end the row failed at the first try, its code wiped; a 451 is tried again and then sent.
func TestARefusedRecipientEndsTheRowAtOnce(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	var tries sync.Map
	s := &smtpd{conf: &tls.Config{}}
	s.answer = func(verb, _ string) string {
		if verb != "RCPT" {
			return ""
		}
		_, rcpt, _, _ := s.got()
		last := rcpt[len(rcpt)-1]
		n, again := tries.LoadOrStore(last, 1)
		if again {
			tries.Store(last, n.(int)+1)
		}
		switch {
		case strings.Contains(last, "gone@"):
			return "550 5.1.1 no such user"
		case strings.Contains(last, "later@") && !again:
			return "451 come back later"
		}
		return ""
	}
	_, roots := newSMTPD(t, s)
	g.sink.through(smtpTo(t, s, roots, "smtp://example.com", sender, func(ctx context.Context, m mail.Message) (mail.Text, error) {
		if m.Purpose == "unknown" {
			return mail.Text{}, nil
		}
		return words(ctx, m)
	}))
	unknown := msg("ann@example.org")
	unknown["purpose"] = "unknown"
	for _, c := range []struct {
		name, status string
		rec          map[string]any
		tries        int
	}{{"refused", "failed", msg("gone@example.org"), 1}, {"no text", "failed", unknown, 1}, {"come back", "sent", msg("later@example.org"), 2}} {
		id := g.write(c.rec)
		status := g.ends(id)
		_, code := g.row(id)
		if n, _ := g.outbox(id); status != c.status || code != "" || n != c.tries {
			t.Errorf("%s: %s after %d tries, the code %q", c.name, status, n, code)
		}
	}
	if n, _ := tries.Load("TO:<gone@example.org>"); n != 1 {
		t.Errorf("the refused address was tried %v times", n)
	}
}

// A server that repeats the message in its last answer leaves no code in the outbox row.
func TestAServerThatRepeatsTheMessageLeavesNoCode(t *testing.T) {
	t.Parallel()
	g := newRig(t, rowMail, rowWriter)
	s, roots := newSMTPD(t, &smtpd{conf: &tls.Config{}, answer: func(verb, data string) string {
		if verb != "." {
			return ""
		}
		return "554 refused: " + strings.Join(strings.Fields(data), " ")
	}})
	g.sink.through(smtpTo(t, s, roots, "smtp://example.com", sender, words))
	id := g.write(msg("ann@example.org"))
	for end := time.Now().Add(pgtest.Patience); ; time.Sleep(20 * time.Millisecond) {
		if _, last := g.outbox(id); last != "" {
			if want := fmt.Sprintf("handler mail: send %s: message: 554", id); last != want {
				t.Errorf("the outbox row says %q, want %q", last, want)
			}
			return
		}
		if time.Now().After(end) {
			t.Fatal("the send did not fail")
		}
	}
}
