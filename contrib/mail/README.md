# contrib/mail

The mail plugin of z0 (Experimental until a tag). z0 renders no mail and keeps no template: a module or a flow writes a record of the resource `mail`, and the handler named `mail` gives it to your `Transport`, which renders and sends it. The row ends `sent`, `dropped` or `failed` with its code wiped.

```go
send := func(ctx context.Context, m mail.Message) error { /* SMTP, an API of a provider; render by m.Purpose */ return nil }
_, mailPlugin := mail.New(send)
z0.Run(schemas, mailPlugin, z0.WithSeed(seed) /* the two rows below */)
```

## The resource

`mail` has `purpose` (what the message is for: the Transport renders by it), `ref` (the record it is about), `to`, `locale`, `expires_in` (seconds), `code` (a **Secret**), `state` and `attempts`. A create always starts at `queued`. Only the handler named `mail` patches or deletes a row (`Only`); every other write of one is a 403 whatever the rows say.

## The rows the app writes

The resource is closed until the app says who may use it:

- who creates: for identity, `$request.handler = identity` and `$request.action = create` (a flow: the row of its principal);
- the plugin's own end of a row: `$request.handler = mail` and `$request.action` in `patch`, `update`. The start refuses to run without it.

Both are in `examples/identity/seed.json`. A row that reads `mail` shows no `code`.

## The code

`code` is a Secret: no answer, event, audit row, outbox row or expression of a row holds it, and a row of the policy cannot name it. The handler reads it only inside `z0.Do(AsHandler)`, sends between two `Do`s, and wipes it in the patch that sets `sent`, `dropped` or `failed`.

## Delivery

- At least once, 20 attempts, a 90 s lease. An error of the Transport is retried; the text is stored in the outbox row, so it must not hold the code. The last failure ends the row `failed`.
- A crash between the send and the wipe sends twice. A provider that dedups does it by `Message.ID` (the record's id, the same at every redelivery).
- A redelivery of an ended row sends nothing.

## The setting `mail.send.enabled`

Live, default true: listing the plugin turns mail on. An administrator turns it off; a message is then `dropped` and its code wiped, never held. The setting exists only when the plugin is listed, so `z0.LookupSetting(ctx, "mail.send.enabled")` also tells a module whether mail exists (identity does so: with no plugin it sends nothing and that is no error).
