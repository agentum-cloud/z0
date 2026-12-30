"""Act as an MCP client that drafts policy and flow, put them in force as the owner, then exercise REST checkout."""

import json
import math
import os
from pathlib import Path
import subprocess
import sys
import time
from decimal import Decimal
from datetime import datetime, timedelta, timezone
from urllib.error import HTTPError
from urllib.request import Request, urlopen
from uuid import uuid4


OWNER = "pos-owner"
BASE = os.getenv("POS_URL", "http://127.0.0.1:8091")
INPUTS = Path(__file__).with_name("inputs")


def round_trip_decimal(token):
    # A draft can copy a number the operator did not edit. Refuse any number
    # that the standard JSON encoder would send back with a different value.
    value = float(token)
    if not math.isfinite(value) or Decimal(json.dumps(value)) != Decimal(token):
        raise ValueError("this client cannot preserve the decimal, use an exact JSON client")
    return value


def read_json(text):
    return json.loads(text, parse_float=round_trip_decimal, parse_constant=round_trip_decimal)


def call_mcp(process, method, params=None):
    message = {"jsonrpc": "2.0", "method": method, "params": params or {}}
    if not method.startswith("notifications/"):
        message["id"] = 1
    process.stdin.write(json.dumps(message) + "\n")
    process.stdin.flush()
    if "id" not in message:
        return None
    while line := process.stdout.readline():
        reply = read_json(line)
        if reply.get("id") == message["id"]:
            if "error" in reply:
                raise RuntimeError(reply["error"])
            return reply["result"]
    raise RuntimeError(f"MCP closed before responding to {method}")


def tool(process, name, **arguments):
    reply = call_mcp(process, "tools/call", {"name": name, "arguments": arguments})
    if reply.get("isError"):
        raise RuntimeError(f"{name} {arguments.get('href')}: {reply['content']}")
    return read_json(reply["content"][0]["text"])


def create(process, path, body):
    return tool(process, "run", href=path, control="create", input=body)["document"]


def activate(process, path, version_id):
    # A version is immutable: the decision or the flow it belongs to is what activates it.
    # The MCP client is an agent, so the owner does it, by a request of their own.
    parent = tool(process, "open", href=path)
    headers = {"Content-Type": "application/json", "If-Match": parent["etag"], "Pos-Owner-Key": os.environ["POS_OWNER_KEY"]}
    body = json.dumps({"active_version_id": version_id}).encode()
    with urlopen(Request(BASE + path + "/activate", data=body, headers=headers), timeout=10):
        pass


def publish(binary):
    with subprocess.Popen(
        [binary, "mcp"], env={**os.environ, "Z0_ACTOR": OWNER},
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, encoding="utf-8",
    ) as process:
        call_mcp(process, "initialize", {
            "protocolVersion": "2025-06-18", "capabilities": {},
            "clientInfo": {"name": "pos-demo-installer", "version": "1"},
        })
        call_mcp(process, "notifications/initialized")
        tools = call_mcp(process, "tools/list")["tools"]
        assert {"open", "run"} <= {item["name"] for item in tools}
        # z0 draws the id of a flow, so the flow comes first: the policies grant that one identity.
        flow_id = create(process, "/flows", {"name": "pos-checkout"})["id"]
        specs = read_json((INPUTS / "policies.json").read_text().replace('"@flow"', json.dumps(flow_id)))
        for resource, table in specs.items():
            decision = create(process, "/decisions", {"name": "pos-" + resource, "resource": resource})
            version = create(process, "/decision_versions", {"decision_id": decision["id"], "table": table})
            activate(process, "/decisions/" + decision["id"], version["id"])
            print(f"MCP drafted, and the owner put in force, the policy of {resource}", flush=True)
        definition = read_json((INPUTS / "checkout.json").read_text())
        version = create(process, "/flow_versions", {"flow_id": flow_id, "definition": definition})
        activate(process, "/flows/" + flow_id, version["id"])
        print(f"MCP drafted, and the owner put in force, the checkout flow {flow_id}", flush=True)
        process.stdin.close()


def api(path, body=None, key=None):
    headers = {"Content-Type": "application/json"}
    if key:
        headers["Idempotency-Key"] = key
    data = json.dumps(body).encode() if body is not None else None
    try:
        with urlopen(Request(BASE + path, data=data, headers=headers), timeout=10) as response:
            return response.status, read_json(response.read())
    except HTTPError as exc:
        return exc.code, read_json(exc.read())


def rest(path, body=None, key=None):
    status, result = api(path, body, key)
    if status >= 400:
        raise RuntimeError(f"{path}: HTTP {status} {result}")
    return result


def try_checkout():
    customer = rest("/customers", {"name": "Mai", "email": "mai@example.test"})
    day = datetime.now(timezone(timedelta(hours=7))).date().isoformat()
    coffee = rest("/products", {
        "name": "Coffee", "sku": "CF", "barcode": "893100001", "category": "Drinks",
        "price_cents": 500, "cost_cents": 200, "stock_received": 4,
    })
    bread = rest("/products", {
        "name": "Bread", "sku": "BR", "barcode": "893100002", "category": "Bakery",
        "price_cents": 125, "cost_cents": 30, "stock_received": 1,
    })
    assert rest("/products?barcode=893100001")["items"][0]["id"] == coffee["id"]
    rest("/expenses", {"day": day, "description": "Supplies", "category": "Shop", "amount_cents": 200})

    def purchase(lines, subtotal, tax, cost, points):
        sale_id = str(uuid4())
        sale = {
            "id": sale_id, "customer_id": customer["id"], "method": "cash", "day": day,
            "subtotal_cents": subtotal, "tax_cents": tax, "total_cents": subtotal + tax,
            "cost_cents": cost, "points": points,
        }
        operations = [{"resource": "sales", "op": "create", "body": sale}]
        for product, qty in lines:
            operations.append({"resource": "sale_items", "op": "create", "body": {
                "sale_id": sale_id, "product_id": product["id"], "quantity": qty,
                "unit_price_cents": product["price_cents"], "unit_cost_cents": product["cost_cents"],
                "subtotal_cents": qty * product["price_cents"], "cost_cents": qty * product["cost_cents"],
            }})
        operations.append({"resource": "sales", "op": "submit", "id": sale_id, "if_match": 1 + len(lines)})
        return sale_id, api("/batch", {"operations": operations}, "checkout:" + sale_id)

    bad_id, (status, problem) = purchase([(coffee, 1), (bread, 2)], 750, 60, 260, 8)
    assert status == 403 and problem["errors"][0]["index"] == 2, (status, problem)
    assert api("/sales/" + bad_id)[0] == 404
    assert rest("/sale_items?product_id=" + coffee["id"])["items"] == []
    print("REST refused insufficient stock and rolled back the whole cart", flush=True)

    _, (status, problem) = purchase([(coffee, 1)], 500, 0, 200, 5)
    assert status == 403 and problem["errors"][0]["index"] == 2, (status, problem)
    print("REST refused a forged tax amount", flush=True)

    sale_id, (status, result) = purchase([(coffee, 2), (bread, 1)], 1125, 90, 430, 12)
    assert status == 200, (status, result)
    print(f"REST submitted sale: {sale_id}", flush=True)
    for _ in range(80):
        receipts = rest("/receipts?sale_id=" + sale_id)["items"]
        if receipts:
            break
        time.sleep(0.25)
    else:
        raise RuntimeError("checkout flow did not issue a receipt")

    sale = rest("/sales/" + sale_id)
    credits = rest("/loyalty_credits?customer_id=" + customer["id"])["items"]
    assert sale["status"] == "paid" and len(credits) == 1 and credits[0]["points"] == 12
    sold = rest("/sale_items?product_id=" + coffee["id"])["items"]
    remaining = coffee["stock_received"] - sum(r["quantity"] for r in sold)
    sales = rest(f"/sales?day={day}&status=paid")["items"]
    expenses = rest(f"/expenses?day={day}")["items"]
    profit = sum(r["subtotal_cents"] - r["cost_cents"] for r in sales) - sum(r["amount_cents"] for r in expenses)
    assert remaining == 2 and profit == 495
    print(f"Receipt {receipts[0]['id']}: $12.15, 12 points, 2 coffee units left, $4.95 daily profit", flush=True)


if __name__ == "__main__":
    publish(sys.argv[1])
    try_checkout()
