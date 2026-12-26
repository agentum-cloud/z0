// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mail

import (
	"bytes"
	"cmp"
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
	netmail "net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0"
)

// Text is what a message says: plain text, in any language. A line of Body ends with "\n".
type Text struct{ Subject, Body string }

// exchange is how long one message has, from the connection to the server's last word. It ends well inside the lease of the handler, so the row is
// ended by whoever sent the message; and it is long, for an answer that comes after it is a message sent twice.
const exchange = 60 * time.Second //mutant:equivalent const-swap how it stands to the lease is what counts: TestAnExchangeFitsIntoTheLease

// farewell is how long the server has for its answer to QUIT: the message is taken by then, and its row waits to be ended.
const farewell = 5 * time.Second //mutant:equivalent const-swap a second more is no other behaviour

// SMTP is a [Transport] that sends through the SMTP server at address, from the sender from, what text says of each message.
//
// address is smtps://user:password@smtp.example.com, which is TLS from the first byte (port 465 unless it names one), or smtp://..., which is
// STARTTLS (port 587). The certificate of the server is always checked. A server that offers no TLS is an error, never a message in the clear, with
// two exceptions: a server on a loopback address, and ?tls=off at the end of the address, for an inbox of a development machine that has a name.
// tls=off with a password is refused, but for a loopback address. The login is PLAIN; without a user there is none. A character such as / ? # or %
// in the user or the password is written with its percent code.
//
// from is noreply@example.com or "Notes <noreply@example.com>". text gives the words by m.Purpose: contrib/identity has those of its own messages
// (MailText). An error of text is tried again; a Text with no subject or no body says that the purpose has none, and the message fails for good.
//
// One message may take a minute. The handler of [New] has the time; one of your own that calls the Transport needs a [z0.Handler] Lease above that.
//
// An address or a sender that cannot be used is an error here, which never holds the address: there is a password in it.
func SMTP(address, from string, text func(context.Context, Message) (Text, error)) (Transport, error) {
	s, err := newSender(address, from, text)
	if err != nil {
		return nil, err
	}
	return s.send, nil
}

type sender struct {
	host, addr     string // the server, and where to connect to it
	implicit, off  bool   // smtps: TLS from the first byte; ?tls=off: none
	loopback       bool
	user, password string
	from           *netmail.Address
	text           func(context.Context, Message) (Text, error)
	limit          time.Duration
	dial           func(ctx context.Context, network, addr string) (net.Conn, error) // a test's double leads to its own server
	roots          *x509.CertPool                                                    // nil: those of the system (a test has its own)
}

var oneAddress = regexp.MustCompile(address)

// newSender reads the address and the sender. Its errors quote neither: a password that is not escaped can stand in any part of an address, and in the
// sender when the two are given in the wrong order.
func newSender(server, from string, text func(context.Context, Message) (Text, error)) (*sender, error) {
	if server == "" {
		return nil, errors.New("mail: the address of the SMTP server is empty: give one, such as smtps://user:password@smtp.example.com")
	}
	const escape = "; a character such as / ? # or % in the user or the password is written with its percent code (%2F for /)"
	u, err := url.Parse(server)
	if err != nil {
		return nil, errors.New("mail: the address of the SMTP server is not a URL such as smtps://user:password@smtp.example.com" + escape)
	}
	s := &sender{host: u.Hostname(), implicit: u.Scheme == "smtps", off: u.RawQuery == "tls=off", text: text, limit: exchange, dial: (&net.Dialer{}).DialContext}
	s.loopback = strings.EqualFold(s.host, "localhost") || net.ParseIP(s.host).IsLoopback()
	port := cmp.Or(u.Port(), map[bool]string{true: "465", false: "587"}[s.implicit])
	s.addr = net.JoinHostPort(s.host, port)
	if u.User != nil {
		s.user = u.User.Username()
		s.password, _ = u.User.Password()
	}
	a, fromErr := netmail.ParseAddress(from)
	n, portErr := strconv.ParseUint(port, 10, 16)
	switch {
	case u.Scheme != "smtp" && u.Scheme != "smtps":
		return nil, errors.New("mail: the scheme of the address of the SMTP server is smtp (STARTTLS) or smtps (TLS from the first byte)")
	case s.host == "" || u.Path != "" && u.Path != "/" || u.Fragment != "":
		return nil, errors.New("mail: the address of the SMTP server is a scheme, a user and a password, a host and a port, and nothing after them but ?tls=off" + escape)
	case portErr != nil || n == 0:
		return nil, errors.New("mail: the port of the address of the SMTP server is a number from 1 to 65535")
	case u.RawQuery != "" && !s.off:
		return nil, errors.New("mail: the one parameter of the address of the SMTP server is tls=off" + escape)
	case s.off && s.implicit:
		return nil, errors.New("mail: the address of the SMTP server asks for TLS (smtps) and for none (tls=off): choose one")
	case u.User != nil && (s.user == "" || s.password == ""):
		return nil, errors.New("mail: the address of the SMTP server has a user and a password, or neither")
	case s.off && s.user != "" && !s.loopback:
		return nil, errors.New("mail: tls=off would send the password of the SMTP server in the clear: take tls=off away, or the user and the password")
	case fromErr != nil || !oneAddress.MatchString(a.Address) || !isASCII(a.Address):
		return nil, errors.New(`mail: the sender is one address, such as noreply@example.com or "Notes <noreply@example.com>"`)
	case text == nil:
		return nil, errors.New("mail: SMTP needs the function that gives the text of a message")
	}
	a.Name = oneLine(a.Name)
	s.from = a
	return s, nil
}

// send is one exchange with the server for one message, over a connection of its own.
func (s *sender) send(ctx context.Context, m Message) error {
	if !oneAddress.MatchString(m.To) {
		return fmt.Errorf("the recipient is not one address: %w", ErrPermanent)
	}
	text, err := s.text(ctx, m)
	if err != nil {
		return fmt.Errorf("the text of %q: %w", m.Purpose, err)
	}
	text.Subject = oneLine(text.Subject)
	if text.Subject == "" || text.Body == "" {
		return fmt.Errorf("the purpose %q has no text: %w", m.Purpose, ErrPermanent)
	}
	ctx, cancel := context.WithTimeout(ctx, s.limit)
	defer cancel()
	conn, err := s.dial(ctx, "tcp", s.addr)
	if err != nil {
		return s.fault("connect", err, m)
	}
	defer func() { _ = conn.Close() }()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil { // the dialer's limit is of the connection alone: a server may say nothing after it
		return s.fault("connect", err, m)
	}
	c, err := s.open(ctx, conn, m)
	if err != nil {
		return err
	}
	if international, _ := c.Extension("SMTPUTF8"); !international && !isASCII(m.To) { // RFC 6531 3.1; an operator repairs it, by another server
		return errors.New("recipient: the address is not in ASCII, and the server takes no such address (it does not offer SMTPUTF8)")
	}
	if err := c.Mail(s.from.Address); err != nil {
		return s.fault("sender", err, m)
	}
	if err := c.Rcpt(m.To); err != nil {
		if noSuchAddress(err) {
			return fmt.Errorf("%w: %w", s.fault("recipient", err, m), ErrPermanent)
		}
		return s.fault("recipient", err, m)
	}
	w, err := c.Data()
	if err != nil {
		return s.fault("data", err, m)
	}
	if _, err := w.Write(s.compose(z0.At(ctx), m, text)); err != nil { // never closed then: the close is the line that says the message is whole
		return s.fault(stepMessage, err, m)
	}
	if err := w.Close(); err != nil {
		return s.fault(stepMessage, err, m)
	}
	// The server has the message: what comes after it is no failure, or the message is sent twice.
	late := time.AfterFunc(farewell, func() { _ = conn.Close() })
	_ = c.Quit()
	late.Stop()
	return nil
}

// open greets the server on conn, over TLS, and logs in.
func (s *sender) open(ctx context.Context, conn net.Conn, m Message) (*smtp.Client, error) {
	conf := &tls.Config{ServerName: s.host, RootCAs: s.roots, MinVersion: tls.VersionTLS12}
	if s.implicit {
		secure := tls.Client(conn, conf)
		if err := secure.HandshakeContext(ctx); err != nil {
			return nil, s.fault("TLS", err, m)
		}
		conn = secure
	}
	name := s.host
	if s.loopback {
		name = "localhost" // PlainAuth gives a password without TLS to this name alone
	}
	c, err := smtp.NewClient(conn, name)
	if err != nil {
		return nil, s.fault("greeting", err, m)
	}
	_, domain, _ := strings.Cut(s.from.Address, "@")
	if err := c.Hello(domain); err != nil { // not "localhost", which some servers refuse
		return nil, s.fault("hello", err, m)
	}
	if !s.implicit && !s.off {
		offered, _ := c.Extension("STARTTLS")
		switch {
		case offered:
			if err := c.StartTLS(conf); err != nil {
				return nil, s.fault("TLS", err, m)
			}
		case !s.loopback:
			return nil, errors.New("TLS: the server offers none (STARTTLS), so nothing was sent to it: use smtps, or another port")
		}
	}
	if s.user != "" {
		if _, ways := c.Extension("AUTH"); !slices.Contains(strings.Fields(strings.ToUpper(ways)), "PLAIN") {
			return nil, errors.New("login: the server offers no PLAIN login")
		}
		if err := c.Auth(smtp.PlainAuth("", s.user, s.password, name)); err != nil {
			return nil, s.fault("login", err, m)
		}
	}
	return c, nil
}

// stepMessage is the step in which the server has read the message, the code in it: from there on its words are not kept.
const stepMessage = "message"

// fault is err as it may be stored and logged: the step, the number of the server's answer, and its words, unless they can hold the code or the password.
func (s *sender) fault(step string, err error, m Message) error {
	var answer *textproto.Error
	var garbage textproto.ProtocolError
	switch {
	case errors.As(err, &garbage): // its text is the line of the server
		return fmt.Errorf("%s: the answer of the server is not SMTP", step)
	case !errors.As(err, &answer):
		return fmt.Errorf("%s: %w", step, err)
	}
	words := " " + oneLine(answer.Msg)
	login := base64.StdEncoding.EncodeToString([]byte("\x00" + s.user + "\x00" + s.password))
	if step == stepMessage || slices.ContainsFunc([]string{s.password, login, m.Code}, func(secret string) bool { return secret != "" && strings.Contains(answer.Msg, secret) }) {
		words = ""
	}
	return fmt.Errorf("%s: %d%s", step, answer.Code, words)
}

// nobodyThere is the enhanced status (RFC 3463) that says the address does not exist: its mailbox (5.1.1), its domain (5.1.2), its form (5.1.3), a mailbox
// that has moved (5.1.6), a domain that takes no mail (5.1.10). It may stand on any line of the answer.
var nobodyThere = regexp.MustCompile(`(?m)^5\.1\.(10|[1236])\b`)

// noSuchAddress says that the answer to a recipient refuses that address for good. Any other 5xx is tried again, one that says nothing of its reason too:
// a server answers a recipient so when it wants a login, does not know the sender, or has sent its quota of the hour, and somebody who can bring that
// about, or who fills one mailbox, must not lose the mail of the others.
func noSuchAddress(err error) bool {
	var answer *textproto.Error
	return errors.As(err, &answer) && answer.Code/100 == 5 && nobodyThere.MatchString(answer.Msg)
}

// compose is the message as it is sent. Nothing in it can begin a line of the header: the texts are of one line and encoded, and the rest is an address, a
// number or escaped.
func (s *sender) compose(at time.Time, m Message, text Text) []byte {
	_, domain, _ := strings.Cut(s.from.Address, "@")
	fold := func(words string) string { return strings.ReplaceAll(words, "?= =?", "?=\r\n =?") } // a long text is several encoded words: one on a line
	var b bytes.Buffer
	for _, h := range [][2]string{
		{"From", fold(s.from.String())},
		{"To", "<" + m.To + ">"},
		{"Subject", fold(mime.QEncoding.Encode("utf-8", text.Subject))},
		{"Date", at.UTC().Format(time.RFC1123Z)},
		{"Message-ID", "<" + url.QueryEscape(m.ID) + "@" + domain + ">"},
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	w := quotedprintable.NewWriter(&b)
	_, _ = io.WriteString(w, text.Body) // (a Buffer takes everything)
	_ = w.Close()
	return b.Bytes()
}

func isASCII(s string) bool { return !strings.ContainsFunc(s, func(r rune) bool { return r > '~' }) }

// oneLine is s with each run of white space, a line break too, as one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
