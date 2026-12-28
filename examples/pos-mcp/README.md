# POS configured over MCP

[The Go app](main.go) declares seven resources, their relations and two sale actions, then calls `z0.Run`. The app has no Go hooks, seed policy or flow installer. PostgreSQL stores the policy and flow versions that an MCP client drafts and the owner puts in force.

## Run it

From the z0 root, build the app and create a fresh PostgreSQL database. Use the same database URL for both processes.

```sh
(cd examples/pos-mcp && go build -o /tmp/z0-pos-mcp .)
createdb pos_mcp
export DATABASE_URL=postgres://localhost/pos_mcp
export POS_OWNER_KEY=$(openssl rand -hex 16)
/tmp/z0-pos-mcp ddl | psql "$DATABASE_URL" -v ON_ERROR_STOP=1
/tmp/z0-pos-mcp init --owner pos-owner
Z0_LISTEN=127.0.0.1:8091 /tmp/z0-pos-mcp
```

In a second terminal with the same `DATABASE_URL` and `POS_OWNER_KEY`, run the example client once:

```sh
python3 examples/pos-mcp/replay.py /tmp/z0-pos-mcp
```

The client opens the app's built-in MCP server over stdio with `Z0_ACTOR=pos-owner`. It uses `open` and `run` to draft the app's [policy tables](inputs/policies.json) and the [checkout flow](inputs/checkout.json). A client over stdio is an agent, so it puts nothing in force: the owner does, by a request with the header `Pos-Owner-Key` ([main.go](main.go)), which the script sends in their place. z0 draws the id of a flow, so the client creates the flow first, and the policies grant that identity before the flow is activated. The input files describe MCP payloads. The running app reads its active versions from PostgreSQL.

The REST test uses the loopback demo policies for an unauthenticated cashier. The stdio client names the owner by the local operating system account. This setup is for a local trial: whoever has the key is the owner. In an app with a sign-in, what an AI puts in force waits for a person's yes ([docs/policy-reference.md](../../docs/policy-reference.md#a-person-confirms-what-an-ai-puts-in-force)).

## How checkout works

1. The cashier sends one REST `POST /batch` to create the sale, create its line items and move it to `submitted`. The policy checks line prices against the catalogue, checks available inventory, and verifies that subtotal, cost, tax, total and points agree with the records. A refused item or move rolls back the batch.
2. The `sale.submit` event starts the flow. It marks the sale paid, creates a points credit when a customer is attached, and issues a receipt. These operations commit individually.
3. Available stock is stock received less the quantities in live sale items. Creating a line reserves stock by adding a record. Deleting a draft line releases its reservation. Points are the sum of a customer's loyalty credits. The example client reads the receipt, inventory and daily profit through REST.

The sale policy checks a demonstration tax of 8% with half-up cent rounding and one loyalty point per whole dollar paid. The `method` field records the payment method confirmed by the cashier. A real gateway would be an additional integration step.

The test ([pg_test.go](pg_test.go), `cd examples/pos-mcp && go test ./...`, PostgreSQL as in the z0 gate) does what `replay.py` does, in process: it drafts the policies and the flow through `open` and `run`, puts them in force as the owner, then covers a two-line checkout with tax and loyalty, insufficient stock rolling back the whole batch, and refusal of a forged tax amount.
