# Write a rule and a workflow by hand

For a person at a terminal, once the app runs: a rule that no page offers, and a workflow, with `curl` and `jq`. Most apps need neither, for the ready-made rules are
[on the screen](ui.md#choosing-who-may-use-a-resource). An AI may write both for you, in the running app and [as a task of its own](mcp.md#an-ai-that-operates-an-application).

A wish about who may do what inside a request to build is handed over to the owner. It is no request for a draft.
You can switch tasks in the same conversation. Name the app, ask for an inactive draft and review it yourself before activation.
Neither is a part of the code. Whoever writes that, an AI too, leaves both to you: they are data in the app, and in none of its files.

You need the app of [the first steps](start.md) as it is after step 3: Ann owns it, Bob has joined, and the rule of the invoices is "Everybody together", where somebody who did
not write an invoice approves it.

## 1. A rule is a table of rows

This is what the page wrote when Ann chose. Save it as `rule.json`:

```json
{"hit": "PRIORITY",
  "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "default": {"effect": "deny"},
  "rows": [
    {"key": "approved-stays", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "eq": "approved"}]}},
    {"key": "cancelled-stays", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "eq": "cancelled"}]}},
    {"key": "approved-by-the-step-alone", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["update", "patch"]}, {"field": "$new.status", "eq": "approved"},
      {"any": [{"field": "$old.status", "eq": null}, {"field": "$old.status", "ne": "approved"}]}]}},
    {"key": "cancelled-by-the-step-alone", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["update", "patch"]}, {"field": "$new.status", "eq": "cancelled"},
      {"any": [{"field": "$old.status", "eq": null}, {"field": "$old.status", "ne": "cancelled"}]}]}},
    {"key": "only-an-owner", "then": {"effect": "deny"}, "when":
      {"all": [{"field": "$request.action", "in": ["cancel"]}, {"field": "$actor.owner", "eq": false}]}},
    {"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["approve"]},
      {"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}},
    {"key": "a-person-decides", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["approve", "cancel"]}, {"field": "$request.kind", "ne": "person"}]}},
    {"key": "owners", "then": {"effect": "allow"}, "when": {"field": "$actor.owner", "eq": true}},
    {"key": "everybody", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.kind", "in": ["person", "agent"]},
      {"field": "$request.action", "in": ["get", "list", "create", "update", "patch"]}]}},
    {"key": "somebody-else-decides", "then": {"effect": "allow"}, "when":
      {"all": [{"field": "$actor.present", "eq": true}, {"field": "$request.action", "in": ["approve"]}]}}
  ]}
```

- A row has a name, a condition and an effect. A `deny` row wins over every `allow` row, and what no row allows is refused.
- `everybody` admits every person who signs in, and an AI that works for one: right for the two of them, and too much for a real app.
- `not-your-own` keeps an approval from whoever wrote the invoice. `approved-by-the-step-alone` belongs to it: without it Bob could send another amount
  and `approved` in one request.

## 2. Save it, and put it in force

Those are two requests: whoever writes the rules saves a version, and a person puts it in force. In the
directory `shop`, give yourself a short way to send a request as somebody, with the passwords the two chose (a sign-in lasts an hour):

```sh
sign_in() { curl -s localhost:8080/auth/login -H 'Content-Type: application/json' -d "{\"email\": \"$1\", \"password\": \"$2\"}" | jq -r .access_token; }
ANN=$(sign_in owner@example.test 'the password of Ann')
BOB=$(sign_in bob@example.test 'the password of Bob')
as() { who=$1; shift; curl -s -H "Authorization: Bearer $who" -H 'Content-Type: application/json' "$@"; }
```

`RULE` is the rule of the invoice, which the page has made. (For a resource that has none, `POST /decisions` with `{"name": "who-may-use-invoices", "resource": "invoice"}` makes it.)
What cannot be saved is not put in force, and the answer says why:

```sh
RULE=$(as $ANN 'localhost:8080/decisions?resource=invoice' | jq -r '.items[0].id')
save_rule() {
  saved=$(jq --arg r "$RULE" '{decision_id: $r, table: .}' rule.json | as $ANN localhost:8080/decision_versions -d @-)
  NEW=$(printf '%s' "$saved" | jq -er .id) || { printf '%s\n' "$saved"; return 1; }
}
put_in_force() {
  now=$(as $ANN localhost:8080/decisions/$RULE | jq .version)
  as $ANN -X POST localhost:8080/decisions/$RULE/activate -H "If-Match: \"$now\"" -d "{\"active_version_id\": \"$NEW\"}"
}
save_rule && put_in_force
```

That is the rule of before, so nothing has changed yet. Ann writes an invoice and tries to approve it:

```sh
ID=$(as $ANN localhost:8080/invoices -d '{"customer": "Florist", "issued": "2026-01-15", "amount": "150.00"}' | jq -r .id)
as $ANN -X POST localhost:8080/invoices/$ID/approve -H 'If-Match: "1"' -d '{}'
```

```json
{"code":"forbidden","decision":"who-may-use-invoices","detail":"a policy refused the request","row":"not-your-own","status":403,"title":"Forbidden"}
```

The answer names the row that refused, and her screen has lost the button. Bob may:

```sh
as $BOB -X POST localhost:8080/invoices/$ID/approve -H 'If-Match: "1"' -d '{}' | jq .status
```

```json
"approved"
```

`If-Match` is the version you read. If somebody changed the invoice since, the answer is a 412, and nothing is overwritten.

## 3. Change a rule while the app runs

A large invoice should say why. No page offers that, so write it. Put this row first in the `rows` of `rule.json`, with a comma after it:

```json
{"key": "say-why-over-1000", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "eq": "approve"}, {"field": "amount", "gt": 1000}, {"field": "note", "eq": null}]}}
```

Save it, and put it in force:

```sh
save_rule && put_in_force
```

No restart. Ann writes a large invoice with no note, and Bob tries to approve it:

```sh
ID=$(as $ANN localhost:8080/invoices -d '{"customer": "Carpenter", "issued": "2026-01-16", "amount": "5000.00"}' | jq -r .id)
as $BOB -X POST localhost:8080/invoices/$ID/approve -H 'If-Match: "1"' -d '{}' | jq .row
```

```json
"say-why-over-1000"
```

A version is never edited. To go back, put an older one in force. Bob cannot do any of this. On the screen the versions are under **Rules**, each in
sentences. More: [policy](policy.md).

## 4. Let a workflow do the waiting

An invoice that nobody approves should not stay open for ever. A workflow is data too. Save this as `flow.json`:

```json
{"trigger": {"type": "invoice.create"},
 "steps": [
  {"stepId": "approval", "expect": ["wait_timeout"],
   "wait": {"record": {"resource": "invoice", "id": "$input.id"}, "until": {"field": "status", "eq": "approved"}, "timeout": "20s"}},
  {"stepId": "cancel", "when": {"field": "$steps.approval.code", "ne": null},
   "operationId": "cancel_invoice", "parameters": {"id": "$input.id"}}]}
```

It starts when an invoice is created, waits for the approval, and cancels the invoice if the wait ran out. Twenty seconds is for the trial;
a real one says `"72h"`, and the wait survives a restart.

```sh
FLOW=$(as $ANN localhost:8080/flows -d '{"name": "cancel-late", "title": "Cancel what nobody approves"}' | jq -r .id)
use_flow() {
  new=$(jq --arg f "$FLOW" '{flow_id: $f, definition: .}' flow.json | as $ANN localhost:8080/flow_versions -d @- | jq -r .id)
  now=$(as $ANN localhost:8080/flows/$FLOW | jq .version)
  as $ANN -X POST localhost:8080/flows/$FLOW/activate -H "If-Match: \"$now\"" -d "{\"active_version_id\": \"$new\"}"
}
use_flow
```

A workflow has an account of its own, and no rights: it is no person and no agent, so the row `everybody` does not admit it. Add this row
to `rows`:

```json
{"key": "cancel-late", "then": {"effect": "allow"}, "when": {"all": [
  {"field": "$actor.id", "eq": {"flow": "cancel-late"}}, {"field": "$request.action", "in": ["get", "cancel"]}]}}
```

And a `deny` row wins. Two of them keep `cancel` for an owner in person: except the workflow from both, for this step alone, then save the rule and put it in force.
Without the name of the step it could approve as well, as somebody who did not write the invoice.

```sh
jq '(.rows[] | select(.key == "only-an-owner" or .key == "a-person-decides") | .when.all) +=
  [{"any": [{"field": "$request.action", "ne": "cancel"}, {"field": "$actor.id", "ne": {"flow": "cancel-late"}}]}]' \
  rule.json > rule.new && mv rule.new rule.json
save_rule && put_in_force
```

Create an invoice, wait half a minute, and look:

```sh
as $ANN localhost:8080/invoices -d '{"customer": "Bakery", "issued": "2026-01-16", "amount": "20.00"}'
sleep 30
as $ANN 'localhost:8080/invoices?customer=Bakery' | jq '.items[0].status'
```

```json
"cancelled"
```

`/flow_runs` and `/flow_steps` show what each run did. Now give the wait its real length, or it cancels each new invoice that waits for its yes:

```sh
sed -i.bak 's/"20s"/"72h"/' flow.json && use_flow
```

More: [flows](flow.md).
