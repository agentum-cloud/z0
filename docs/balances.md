# Keep a balance right

Points, money, stock: people add and take. This page keeps the points on Lan's card right ([its code](../examples/points)).

## The mistake

The card has a field `points`, and each sale writes the new number:

```text
Lan has 100 points.
Till A and till B read 100.
Till A sells for 60 and writes 40.
Till B sells for 50 and writes 50.
```

Lan spent 110 of 100, and has 50 left. And nobody can say where a point went.

## The way

**Each time points are given or spent is a record, a move, and the balance is their sum.** In `z0/schema/points.go`:

```go
// Package schema declares cards of points.
package schema

import "github.com/agentum-cloud/z0"

// Card is the card of a person. It has no field for its points: they are the sum of its moves.
type Card struct{ z0.Schema }

func (Card) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100).Title(),
		z0.String("person").MaxLen(100).Filter().Comment("The id of its person's account."),
	}
}

// PointMove is points that were given (above 0) or spent (below 0), and why.
type PointMove struct{ z0.Schema }

func (PointMove) Fields() []z0.Field {
	return []z0.Field{
		z0.String("reason").MaxLen(200).Title(),
		z0.Int("points").Check(`{"field": "points", "ne": 0}`),
	}
}

// Edges names the card, and the move this one takes back: Unique, so a move is taken back once.
func (PointMove) Edges() []z0.Edge {
	return []z0.Edge{
		z0.To("card", Card{}),
		z0.To("takes_back", PointMove{}).Optional().Unique(),
	}
}

// Immutable: no request changes a move.
func (PointMove) Immutable() bool { return true }
```

Add these two tables to the list in `policy/seed.json`:

```json
[{"name": "cards", "resource": "card", "table": {
  "hit": "PRIORITY",
  "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "default": {"effect": "deny"},
  "rows": [
    {"key": "own-card", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["get", "list"]}, {"field": "person", "eq": {"ref": "$actor.id"}}]}},
    {"key": "shop", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["create", "get", "list"]}, {"field": "$actor.owner", "eq": true}]}}
  ]}},
 {"name": "points", "resource": "point_move", "table": {
  "hit": "PRIORITY",
  "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "default": {"effect": "deny"},
  "inputs": [
    {"name": "balance", "value": {"sum": {"resource": "point_move", "field": "points",
      "where": {"field": "card_id", "eq": {"ref": "$record.card_id"}}}}},
    {"name": "mine", "value": {"count": {"resource": "card", "where": {"all": [
      {"field": "id", "eq": {"ref": "$record.card_id"}}, {"field": "person", "eq": {"ref": "$actor.id"}}]}}}},
    {"name": "wrong", "value": {"sum": {"resource": "point_move", "field": "points", "where": {"all": [
      {"field": "id", "eq": {"ref": "$record.takes_back_id"}}, {"field": "card_id", "eq": {"ref": "$record.card_id"}}]}}}}
  ],
  "rows": [
    {"key": "moves-stay", "then": {"effect": "deny"}, "when": {"field": "$request.action", "in": ["delete", "erase"]}},
    {"key": "shop-takes-back", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "takes_back_id", "ne": null}, {"field": "$actor.owner", "eq": false}]}},
    {"key": "spend-your-own", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "points", "lt": 0}, {"field": "$input.mine", "lt": 1}, {"field": "$actor.owner", "eq": false}]}},
    {"key": "take-back-whole", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "takes_back_id", "ne": null}, {"field": "points", "ne": {"-": [0, {"ref": "$input.wrong"}]}}]}},
    {"key": "not-enough-points", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "points", "lt": {"-": [0, {"ref": "$input.balance"}]}}]}},
    {"key": "own-moves", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["get", "list"]}, {"field": "$input.mine", "gte": 1}]}},
    {"key": "own-spends", "then": {"effect": "allow"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "points", "lt": 0}, {"field": "$input.mine", "gte": 1}]}},
    {"key": "shop", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["create", "get", "list"]}, {"field": "$actor.owner", "eq": true}]}}
  ]}}]
```

Then make the migration and put the rules in force ([how](../AGENTS.md#add-a-resource)).

- **Nobody changes or deletes a move**, an owner neither, nor a card.
- **`not-enough-points` holds for everybody**, an AI and a workflow too. A workflow that gives points needs
  [a row that admits it](start.md#5-let-a-workflow-do-the-waiting); it spends nothing and takes nothing back.
- **The shop** makes the card with the `id` its person has in `GET /users` (unchecked: if wrong, take the points back and make another), gives, spends at its till, and takes back. It is `$actor.owner`: an owner of the app, **or an AI that works for one**
  ([a person alone](policy-reference.md#the-direct-row)). For your staff, change each `$actor.owner` ([how](policy-reference.md#the-record-in-an-aggregate)).
- **Lan** sees her card and spends from it. `shop-takes-back` and `spend-your-own` stand before the rows that count, so no answer
  [tells anybody else](policy-reference.md#inputs-and-aggregates) how many points she has.

## Two at once

Each write adds up the moves in its own transaction, and PostgreSQL does not let two count the same points: it stops one, z0 runs it
again, and now the rule sees the other spend.

## One sale, sent twice

The connection breaks. The till sends the sale again, with the same `Idempotency-Key`:

```sh
curl -s localhost:8080/point_moves -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: sale-4711' -d "{\"card_id\": \"$CARD\", \"points\": -40, \"reason\": \"Coffee\"}"
```

The second gets the answer of the first. **Whoever sends the request makes the key**, one for each sale; the forms of z0 UI and the steps of a workflow do,
and an AI gives it as `key` of [`run`](mcp.md#2-two-tools). It is kept for a day. For longer, give the move a `Unique()` field for the number of the sale.

## What the answers mean

Lan has 30 points:

```text
{"code":"forbidden","decision":"points","detail":"a policy refused the request","row":"not-enough-points","status":403,"title":"Forbidden"}
```

| The answer | Was it written? | What to do |
|---|---|---|
| 201 | yes | give the coffee |
| 403 `not-enough-points` | no | say that there are too few, and do not send it again |
| 409 `contention`, 503 `timeout` | no | too many at once, or too slow: send it again, with the same key |
| 503 `outcome_unknown`, or none | nobody knows | the same |
| 409 `unique_conflict` | before, not now | that number of a sale, or that taking back, is there: read it |

## A mistake is taken back

Ann gave 500 points and meant 50. She makes a move of `-500` whose `takes_back_id` names the wrong one, then one of `50`. A move is taken back whole,
once, and while the card has the points.

## Money

The same rules hold for `z0.Decimal("points", 12, 2)`, with the places of the currency: 2 for the euro, 0 for the yen. A wallet holds one currency.
**Round once: where the price is worked out, before the move is made.** z0 rounds nothing: an amount with more places is a 400.

## When a card has many moves

A spend in a shop of 2,000 cards, by one till, and by 20 at once, a card each:

| Moves of the card | added up: one till | 20 tills | sum kept: one till | 20 tills |
|---|---|---|---|---|
| 100 | 3 ms | 1,300 a second | 2 ms | 1,300 a second |
| 1,000 | 3 ms | 260 a second | 2 ms | 1,100 a second |
| 10,000 | 9 ms | 60 a second | 2 ms | 1,300 a second |
| 1,000,000 | 79 ms | | 2 ms | |

(Apple M4, 16 GB, PostgreSQL 18.7 in a container, `BenchmarkASpend`.) **From a few hundred moves a card, in a shop where many sell at once, keep the sum on
the card too.** The database adds each move to it, and no request can write it:

1. The edge of a move becomes `z0.To("card", Card{}).Part()`, and the card gets a balance. **It has the kind and the places of `points`**, or each move is
   rounded and the card pays too much:

```go
z0.Int("points")
z0.Int("balance").Generated()

z0.Decimal("points", 12, 2)
z0.Decimal("balance", 18, 2).Generated()
```

2. This SQL is [a migration of your own](schema.md#hand-written-files), after the one with the column. Moves wait while it runs:

```sql
ALTER TABLE cards ALTER COLUMN balance SET DEFAULT 0;
DO $do$ BEGIN
  CREATE FUNCTION card_balance() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
    UPDATE cards SET balance = balance + NEW.points WHERE id = NEW.card_id;
    RETURN NULL;
  END $$;
  CREATE TRIGGER point_moves_balance AFTER INSERT ON point_moves FOR EACH ROW EXECUTE FUNCTION card_balance();
  UPDATE cards c SET balance = (SELECT coalesce(sum(points), 0) FROM point_moves WHERE card_id = c.id AND deleted_at IS NULL);
END $do$;
```

3. The input `balance` of `points` reads one number:

```json
{"name": "balance", "value": {"sum": {"resource": "card", "field": "balance",
  "where": {"field": "id", "eq": {"ref": "$record.card_id"}}}}}
```

Run this right after, and every night: it names each card that has another number, as one has when a move was deleted:

```sql
SELECT c.id, c.balance, coalesce(sum(m.points), 0) AS moves
  FROM cards c LEFT JOIN point_moves m ON m.card_id = c.id AND m.deleted_at IS NULL
 GROUP BY c.id
HAVING c.balance IS DISTINCT FROM coalesce(sum(m.points), 0);
```

Now a card shows its balance. Without it, a client adds up `GET /point_moves?card_id=<id>`.

## What z0 does not do

Accounts, double entry, exchange of currencies. The [example ERP](../examples/erp/z0/app/finance/README.md) has a journal.
