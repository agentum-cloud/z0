# contrib/mail

The mail plugin of z0. A module of the program writes a record of the resource `mail`, and the handler named `mail` gives it to your `Transport`, which sends it. The row ends `sent`, `dropped` or `failed` with its code wiped.

Tagged with each minor release of z0, and by itself for a fix. A name may change in any minor release, with a line in the CHANGELOG, and no clock runs for it until v1.0.0 ([stability](../../docs/stability.md)).

```go
send, err := mail.SMTP(os.Getenv("SMTP_URL"), os.Getenv("MAIL_FROM"), id.MailText("web"))
_, mailPlugin := mail.New(send)
z0.Run(schemas, mailPlugin) // the plugin brings the rule of its resource; those of your own an owner puts in force
```

## Any SMTP server

`mail.SMTP(address, from, text)` is a `Transport` over an SMTP server, with the standard library alone.

| `address` | |
|---|---|
| `smtps://user:password@smtp.example.com` | TLS from the first byte, port 465 when none is given |
| `smtp://user:password@smtp.example.com` | STARTTLS, port 587 when none is given |
| `smtp://127.0.0.1:1025` | an inbox on this machine: with no TLS when the server offers none |
| `smtp://mailpit:1025?tls=off` | an inbox with a name (a compose file): never TLS |

- **TLS is not a wish.** A server that offers none is an error, and nothing is sent to it, but at a loopback address or with `?tls=off`. The certificate is always checked, at a loopback address too. `tls=off` with a password is refused at the start, but for a loopback address.
- The login is PLAIN, inside TLS; with no user there is none. LOGIN and XOAUTH2 are not there. A character such as `/ ? #` or `%` in the user or the password is written with its percent code (`%2F` for `/`).
- `from` is `noreply@example.com` or `Notes <noreply@example.com>`: an address your server lets you send from.
- `text` is `func(context.Context, mail.Message) (mail.Text, error)`: a `Subject` and a `Body` in plain text, by `m.Purpose` and, if you like, `m.Locale`. `contrib/identity` has the texts of its own messages, `id.MailText`.
  A `Text` with no subject or no body says that the purpose has none: the message is `failed` at once. No value of a message or a text can add a line to the header, or a recipient.
- A wrong address or sender is an error at the start, which says what is wrong and never quotes the address.
- Messages are sent one after another in the order they were written, so an older code does not come after a newer one unless it had to be tried again.
  One has 60 seconds in all, which is what a server that goes silent holds those behind it for. A handler of your own that calls the `Transport` needs a `Lease` above a minute (`examples/saas`).
- A recipient outside ASCII goes to a server that offers `SMTPUTF8` and is an error at any other.
- The `Message-ID` is made of `Message.ID`, so it is the same when a message is sent twice.
- An error has the step and the server's number, `recipient: 451 4.7.1 come back later`, and is in the outbox row. The words of the server are left out once it has read the message, for they may repeat it.

## The resource

A row of `mail` has:

| Field | What it is |
|---|---|
| `purpose` | what the message is for: the Transport renders by it |
| `record_id` | the record it is about |
| `to` | one address: no name, list, quote, bracket or line break, so a header built from it holds no other, and no leading hyphen, so a command line is never given an option |
| `locale` | the `Accept-Language` the request carried |
| `expires_in` | seconds, from the create, at most a year. A writer with no end leaves it out, and 0 or less is a code run out |
| `code` | a **Secret** |
| `status` | a create always starts at `queued` |

Only the handler named `mail` patches or deletes a row (`Only`); every other write of one is a 403 whatever the rows say.

## Who writes a mail

The plugin brings the first table of `mail`, so there is no row to write for it:

- **any module of the program** creates one (`module-creates-mail`): code that you listed, which says itself to whom it writes, as itself or for the person it acts for;
- the plugin ends it (`mail-ends-mail`). A table of your own keeps this row, `$request.handler = mail` and `$request.action` in `patch`, `update`: the start refuses to run without it;
- **no person, no agent and no flow** creates one, and nobody reads one. A flow that is to send needs an entry of your seed that extends the table and names the flow, by
  `{"field": "$actor.id", "eq": {"flow": "<its name>"}}` and `$request.action` `create`. A row that reads `mail` shows no `code`.

**Give the row that creates a mail to the flows that send, nobody else.** It lets its holder make the app send any purpose, code and address as itself (a forged `reset` through the real Transport).

A reader of `mail` sees `to` and `purpose`, and a `purpose` such as `account_exists` marks an address that is registered.

## The code

`code` is a Secret: no answer, event, audit row, outbox row or expression of a row holds it, and a row of the policy cannot name it. The handler reads it only inside `z0.Do(AsHandler)`, sends between two `Do`s, and wipes it in the patch that sets `sent`, `dropped` or `failed`.

The code is closed to every API and data path, not to trusted Go: an app's own `Do` (`Tx.Get`, `Tx.List`, a Hook's reader) reads the column raw.

## Delivery

- At least once, 20 attempts, a 90 s lease. An error of the Transport is retried; the text is stored in the outbox row, so it must not hold the code. The last failure ends the row `failed`.
- An error that wraps `mail.ErrPermanent` ends the row `failed` at once, and is logged: no other attempt can succeed.
  `SMTP` says so of a purpose with no text, and of a recipient that the server says does not exist: a 5xx with the enhanced status `5.1.1`, `5.1.2`, `5.1.3`, `5.1.6` or `5.1.10`.
- Every other refusal is tried again, a `550` that gives no such status too. Servers say the same when they want a login, do not know the sender or have sent their quota: an operator repairs that, and nobody's mail is lost by it.
- A crash between the send and the wipe sends twice. A provider that dedups does it by `Message.ID` (the record's id, the same at every redelivery).
- A redelivery of an ended row sends nothing.
- `Message.ExpiresIn` is the time left at the delivery: `expires_in` less the time since the create, rounded up to a second. It never exceeds `expires_in`, whatever the clocks say.
  The create's instant is that of the request that made it, also for a write in a goroutine after it. A message with none left (or an `expires_in` of 0 or less) is `dropped` and not sent.
- On the last attempt the code is wiped before the Transport runs, so a crash in it leaves no code in a queued row.
  The one window left is a crash before that commit: the row stays `queued` with its code until the outbox redelivers it, and a process that is gone for good leaves it there.

## The setting `mail.send.enabled`

Live, default true: listing the plugin turns mail on. An administrator turns it off; a message is then `dropped` and its code wiped, never held.

The setting exists only when the plugin is listed, so `z0.LookupSetting(ctx, "mail.send.enabled")` also tells a module whether mail exists. Identity does so: with no plugin it sends nothing and that is no error.
