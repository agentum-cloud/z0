# Keep a balance right

People add to a number and take from it: points, money, stock. This page keeps one right, the points on Lan's card ([its code](../examples/points)).

## The mistake

The card has a field `points`, and each sale writes the new number:

```text
Lan has 100 points.
Till A reads 100. Till B reads 100.
Till A sells for 60 and writes 40.
Till B sells for 50 and writes 50.
```

Lan spent 110 points of 100, and has 50 left. And nobody can say where a point went.

## The way

Keep no number, but what happened: **each time points are given or spent is a record, a move, and the balance is their sum.** In `z0/schema/points.go`:

```go
// Package schema declares cards that people collect points on.
package schema

import "github.com/agentum-cloud/z0"

// Card is of the person who made it. It has no field for its points: they are the sum of its moves.
type Card struct{ z0.Schema }

func (Card) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100).Title()} }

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

The rules do the counting. Add these two tables to the list in `policy/seed.json`:

```json
[{"name": "cards", "resource": "card", "table": {
  "hit": "PRIORITY",
  "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "default": {"effect": "deny"},
  "rows": [
    {"key": "own-card", "then": {"effect": "allow"}, "when": {"field": "created_by", "eq": {"ref": "$actor.id"}}},
    {"key": "shop-reads", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["get", "list"]}, {"field": "$actor.owner", "eq": true}]}}
  ]}},
 {"name": "points", "resource": "point_move", "table": {
  "hit": "PRIORITY",
  "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "default": {"effect": "deny"},
  "inputs": [
    {"name": "balance", "value": {"sum": {"resource": "point_move", "field": "points",
      "where": {"field": "card_id", "eq": {"ref": "$record.card_id"}}}}},
    {"name": "mine", "value": {"count": {"resource": "card", "where": {"all": [
      {"field": "id", "eq": {"ref": "$record.card_id"}}, {"field": "created_by", "eq": {"ref": "$actor.id"}}]}}}},
    {"name": "wrong", "value": {"sum": {"resource": "point_move", "field": "points", "where": {"all": [
      {"field": "id", "eq": {"ref": "$record.takes_back_id"}}, {"field": "card_id", "eq": {"ref": "$record.card_id"}}]}}}}
  ],
  "rows": [
    {"key": "moves-stay", "then": {"effect": "deny"}, "when": {"field": "$request.action", "in": ["delete", "erase"]}},
    {"key": "spend-your-own", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "points", "lt": 0}, {"field": "takes_back_id", "eq": null}, {"field": "$input.mine", "lt": 1}]}},
    {"key": "take-back-whole", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "takes_back_id", "ne": null}, {"field": "points", "ne": {"-": [0, {"ref": "$input.wrong"}]}}]}},
    {"key": "not-enough-points", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "points", "lt": {"-": [0, {"ref": "$input.balance"}]}}]}},
    {"key": "reads", "then": {"effect": "allow"}, "when": {"all": [{"field": "$request.action", "in": ["get", "list"]},
      {"any": [{"field": "$input.mine", "gte": 1}, {"field": "$actor.owner", "eq": true}]}]}},
    {"key": "holder-spends", "then": {"effect": "allow"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "points", "lt": 0}, {"field": "takes_back_id", "eq": null}, {"field": "$input.mine", "gte": 1}]}},
    {"key": "shop-gives", "then": {"effect": "allow"}, "when": {"all": [{"field": "$request.action", "eq": "create"},
      {"field": "$actor.owner", "eq": true}, {"any": [{"field": "points", "gt": 0}, {"field": "takes_back_id", "ne": null}]}]}}
  ]}}]
```

Then make the migration and put the rules in force, as for [any resource](../AGENTS.md#add-a-resource).

| The row | What it does |
|---|---|
| `moves-stay` | nobody deletes a move, an owner neither, and by `Immutable()` nobody changes one |
| `spend-your-own` | only the person of the card spends; it stands before the count, so that nobody else learns how many there are |
| `take-back-whole` | what takes a move back has its number the other way round, on its card |
| `not-enough-points` | adds up the moves of the card, and refuses what would take it below 0 |

- **The `deny` rows hold for everybody**: the owner, the AI of Lan, a workflow. A workflow that gives points needs
  [a row that admits it](start.md#5-let-a-workflow-do-the-waiting).
- **Only an owner of the app gives points and takes a move back.** For your staff, change what asks `$actor.owner`
  ([an example](policy-reference.md#the-record-in-an-aggregate)).
- **A card is of whoever made it.** If the shop makes them, give the card a field for its person, and let `own-card` and `mine` ask that.
- **Whoever may change the rules can lift them.** Each version of a table is kept.

## Two at once

Each write adds up the moves in its own transaction, and PostgreSQL does not let two count the same points: it stops one, and z0 runs that one
again. Now the rule sees the other spend.

## One sale, sent twice

The connection breaks: did the sale go through? The till sends it again, with the same `Idempotency-Key`:

```sh
curl -s localhost:8080/point_moves -H "Authorization: Bearer $LAN" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: sale-4711' -d "{\"card_id\": \"$CARD\", \"points\": -40, \"reason\": \"Coffee\"}"
```

The second gets the answer of the first, and nothing is spent again. **Whoever sends the request makes the key**, one for each sale. The forms of z0 UI
and the steps of a workflow have one by themselves; an AI gives it as `key` of [`run`](mcp.md#2-two-tools).
It is kept for a day. For longer, give the move a `Unique()` field for the number of the sale.

## What the answers mean

Lan has 30 points, and sends that request:

```text
{"code":"forbidden","decision":"points","detail":"a policy refused the request","row":"not-enough-points","status":403,"title":"Forbidden"}
```

| The answer | Was it written? | What to do |
|---|---|---|
| 201 | yes | give her the coffee |
| 403, `"row":"not-enough-points"` | no | say that there are too few, and do not send it again |
| 409 `contention`, 503 `timeout` | no | too many at once, or too slow: send the same request again, with the same key |
| 503 `outcome_unknown`, or none | nobody knows | the same |

Only a 201 is a sale.

## A mistake is taken back

Ann gave 500 points and meant 50. She makes a move of `-500` whose `takes_back_id` names the wrong one, and then one of `50`. A move is taken back
whole, and once: the second is a 409. If Lan has spent the points already, the answer is `not-enough-points`.

## Money

The same rules hold for `z0.Decimal("points", 12, 2)`, with the places of the currency: 2 for the euro, 0 for the yen. A wallet holds one currency.
**Round once: where the price is worked out, before the move is made.** An amount with more places than the field is a 400; z0 rounds none for you.

## When a card has very many moves

| One spend of a card with | the moves added up | the sum kept on the card |
|---|---|---|
| 100 moves | 3 ms | 3 ms |
| 10,000 moves | 4 ms | 3 ms |
| 100,000 moves | 18 ms | 3 ms |
| 1,000,000 moves | 78 ms | 3 ms |

Apple M4, 16 GB, PostgreSQL 18.7 in a container, one spend at a time (`go test -run '^$' -bench ASpend ./examples/points`).

A card used daily has 10,000 moves after 27 years: leave it as it is. What gets hundreds of moves a day keeps its sum too. The database adds each
move to it, in the transaction of the move, and no request can write it:

1. The card gets the field `z0.Int("balance").Generated()`, and the edge of a move becomes `z0.To("card", Card{}).Part()`.
2. This SQL is [a migration of your own](schema.md#hand-written-files), after the one with the column:

```sql
ALTER TABLE cards ALTER COLUMN balance SET DEFAULT 0;
CREATE FUNCTION card_balance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE cards SET balance = balance + NEW.points WHERE id = NEW.card_id;
  RETURN NULL;
END $$;
-- in one transaction, and the trigger first: no move is made until the sums are
CREATE TRIGGER point_moves_balance AFTER INSERT ON point_moves FOR EACH ROW EXECUTE FUNCTION card_balance();
UPDATE cards c SET balance = (SELECT coalesce(sum(m.points), 0) FROM point_moves m WHERE m.card_id = c.id AND m.deleted_at IS NULL);
```

3. The input `balance` of the table `points` reads one number:

```json
{"name": "balance", "value": {"sum": {"resource": "card", "field": "balance",
  "where": {"field": "id", "eq": {"ref": "$record.card_id"}}}}}
```

The moves are still the truth. Run this every night. It names each card whose number is not their sum:

```sql
SELECT c.id, c.balance, coalesce(sum(m.points), 0) AS sum_of_moves
  FROM cards c LEFT JOIN point_moves m ON m.card_id = c.id AND m.deleted_at IS NULL
 GROUP BY c.id
HAVING c.balance IS DISTINCT FROM coalesce(sum(m.points), 0);
```

Now a card shows its balance. Without it, a client adds up `GET /point_moves?card_id=<id>`, page by page.

## What z0 does not do

z0 has no accounts, no double entry and no exchange of currencies. For those you need a journal, as the
[example ERP](../examples/erp/z0/app/finance/README.md) has.
