# agents: cases 18, 19 and 20

AI agents in the two modes of round tables 105 and 106. **Assistant**: a person's consent through `erp-assistant`, the person with the client
in `$actor.via`, holding no more than that person. **Standing**: a user of its own with a machine client (client_credentials) and an
`agent_profile` the owner makes: its sponsor (staff), its mode (`plan`, `ask`, `auto`) and its daily cap. Schemas are `agents.go`, every rule
a row or a flow of `seed/agents.json`, except the row in `tables/user.json` (below). No hand-written route, no Hook, no SQL, no Plugin.

## The cases

| Case | Test | Verdict | Flows | How |
|---|---|---|---|---|
| 18 Triage, assistant | TestCase18AssistantMode | runs, the owner widens `erp-assistant` (below) | agents-task, agents-triage | Each ticket opens an `agent_task`. The assistant proposes a category; a wait (72 h, `expect wait_timeout`, then `end`) holds until a person accepts or rejects; on `accepted` the run categorizes the ticket by the task's stored `ticket_id`. The assistant categorizes nothing itself. |
| 18 Triage, standing | TestCase18StandingMode | runs | agents-task, agents-triage | The same with an active profile (`standing-proposes`, the direct chain); a machine user with no profile proposes nothing. |
| 18 VIP | both | runs | agents-triage | The run's write on a VIP customer's ticket is refused (`vip-in-person` on `ticket`: its `$actor.via` holds the agent), the run is an incident at `apply`, a person categorizes in person. |
| 20 Outreach modes | TestCase20Modes | runs | agents-tell-sponsor | A standing draft names its own active profile. `plan` and `ask`: the agent's send is 403 `not-in-auto` (a person sends in `ask`). `auto`: it sends its own drafts up to the cap, then 403 `over-daily-cap`. The sponsor is told of each draft (`agent_notice`). |
| 20 Cap under concurrency | TestCase20CapConcurrent | runs | | 10 sends at once, cap 3: exactly 3 sent. |
| 19 Suspend | TestCase19Suspend | runs | agents-sponsor-gone | A suspended agent drafts and sends nothing (deny `agent-suspended`, on every write; the same row stands on `agent_task`, untested there). Its sponsor resumes it in person; the agent and other staff cannot. Disabling the sponsor's user suspends every active agent they sponsor (`each` over `list_agent_profiles`). |
| 19 Envelope, approval, budget | TestCase19EnvelopeAndApproval, TestCase19BudgetConcurrent | **stopped**, a question to the lead | | G1's `journal_entry` has no `post` and no status (a create is posted, lines are `journal_line`), and a `payment` needs a `payment_run` and a unique `vendor_bill`, which only `ap-weekly-run` makes. |

Controls, each tried and refused in the tests:
- Four-eyes on `agent_task` (deny `four-eyes`: `$request.writers` intersects the actor and their chain): the agent, the person it acts for,
  and the person whose ticket opened the task (the flow wrote it for them) cannot accept; another staff member accepts, directly.
- The agent changes neither its mode, nor its cap, nor its status: a profile is made by the owner (a test admin row; no seed names owners).
  The sponsor patches `mode` alone (the row's `fields`) and suspends or resumes, in person. Other staff change nothing.
- A sponsor is staff (deny `sponsor-is-staff` on create, update, patch, resume): the owner's profile for a customer sponsor is refused.
- Caps and counts are the server's: `daily_cap` is the profile's, the count is the agent's sends of 24 h (`updated_by`, `updated_at`).
- **The anomaly ruled out under concurrency** is write skew on that count: each send reads it and writes a row it counts. The judge reads it
  in the write's SERIALIZABLE transaction, so of two sends that read the same count one is aborted (40001), retried and refused.

## The assistant's scopes and the user rows (workarounds)

- `erp-assistant` is a static client, a seed record made at the first install; its `allowed_scopes` are master's. A module added later
  reaches it as an admin's act: `assist` in the test patches the client as the owner (an admin row on `oauth_client`).
- `agents-sponsor-gone` gets the user it triggers on and the users its suspend re-checks (gap S4). A seed row naming a flow on `user` closes
  that table (gap S2), so the row is `tables/user.json`, put in force by `extend` as people's tests do (people's README).

## Gaps and findings

- **Stopped, case 19's finance shape** (above). Measured instead on agents' own records: suspend (row and flow) and a 24-hour cap under
  concurrency (case 20).
- **Finding:** under the concurrent sends core logs `ERROR flow: the triggers of a write could not be read ... (SQLSTATE 40001)` once; the
  sends' answers and counts are right, and `outbound_message.send` starts no flow, so nothing was lost here.
- Gaps S2, S4 (above).

## Measures (§7)

| | |
|---|---|
| schema Go (`agents.go`) | 101 lines, 4 resources |
| logic, integration Go, SQL | 0 |
| seed JSON | 63 lines: 4 tables, 30 rows (agent_profile 7, agent_task 9, outbound_message 12, agent_notice 2), 4 flows (7 steps); `tables/user.json` 1 row |
| tests (`agents_test.go`) | 393 lines, including `assist`, `extend`, `standing`, `admin` |
| rows the tests add | owner admin rows on `agent_profile` (create, get), `oauth_client` (get, patch), `user` (disable) |

Wall time (`go test ./z0/app/agents/`, five tests in parallel, 2026-12-20): 15.5 s.

**M3, the closed domains the rows name:** `$request.kind` `person`, `agent`; `$request.token` `session`, `access`, `key`, `oauth`; the
client `erp-assistant` in `$actor.via`.
