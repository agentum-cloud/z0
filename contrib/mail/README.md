# contrib/mail

The mail plugin of z0. Tagged with each minor release of z0, and by itself for a fix. A name may change in any minor release, with a line in the CHANGELOG, and no clock runs for it until v1.0.0 ([stability](../../docs/stability.md)). z0 renders no mail and keeps no template: a module or a flow writes a record of the resource `mail`, and the handler named `mail` gives it to your `Transport`, which renders and sends it. The row ends `sent`, `dropped` or `failed` with its code wiped.

```go
send := func(ctx context.Context, m mail.Message) error { /* SMTP, an API of a provider; render by m.Purpose */ return nil }
_, mailPlugin := mail.New(send)
z0.Run(schemas, mailPlugin, z0.WithSeed(seed) /* the two rows below */)
```

## The resource

`mail` has `purpose` (what the message is for: the Transport renders by it), `record_id` (the record it is about), `to` (one address: no name, list, quote, bracket or line break, so a header built from it holds no other, and no leading hyphen, so a command line is never given an option), `locale`, `expires_in` (seconds, from the create, at most a year; a writer with no end leaves it out, and 0 or less is a code run out), `code` (a **Secret**) and `status`. A create always starts at `queued`. Only the handler named `mail` patches or deletes a row (`Only`); every other write of one is a 403 whatever the rows say.

## The rows the app writes

The resource is closed until the app says who may use it:

- who creates: for identity, `$request.handler = identity` and `$request.action = create` (a flow: the row of its principal);
- the plugin's own end of a row: `$request.handler = mail` and `$request.action` in `patch`, `update`. The start refuses to run without it.

Both are in `examples/identity/seed.json`. A row that reads `mail` shows no `code`.

A row that lets a writer create a mail lets its holder make the app send any purpose, code and address as itself (a forged `reset` through the real Transport): give it to the module and to the flows that send, nobody else. A reader of `mail` sees `to` and `purpose`, and a `purpose` such as `account_exists` marks an address that is registered.

## The code

`code` is a Secret: no answer, event, audit row, outbox row or expression of a row holds it, and a row of the policy cannot name it. The handler reads it only inside `z0.Do(AsHandler)`, sends between two `Do`s, and wipes it in the patch that sets `sent`, `dropped` or `failed`. The code is closed to every API and data path, not to trusted Go: an app's own `Do` (`Tx.Get`, `Tx.List`, a Hook's reader) reads the column raw.

## Delivery

- At least once, 20 attempts, a 90 s lease. An error of the Transport is retried; the text is stored in the outbox row, so it must not hold the code. The last failure ends the row `failed`.
- A crash between the send and the wipe sends twice. A provider that dedups does it by `Message.ID` (the record's id, the same at every redelivery).
- A redelivery of an ended row sends nothing.
- `Message.ExpiresIn` is the time left at the delivery (`expires_in` less the time since the create, rounded up to a second; the create's instant is that of the request that made it, also for a write in a goroutine after it). A message with none left (or an `expires_in` of 0 or less) is `dropped` and not sent; the time left never exceeds `expires_in`, whatever the clocks say.
- On the last attempt the code is wiped before the Transport runs, so a crash in it leaves no code in a queued row. The one window left is a crash before that commit: the row stays `queued` with its code until the outbox redelivers it, and a process that is gone for good leaves it there.

## The setting `mail.send.enabled`

Live, default true: listing the plugin turns mail on. An administrator turns it off; a message is then `dropped` and its code wiped, never held. The setting exists only when the plugin is listed, so `z0.LookupSetting(ctx, "mail.send.enabled")` also tells a module whether mail exists (identity does so: with no plugin it sends nothing and that is no error).
