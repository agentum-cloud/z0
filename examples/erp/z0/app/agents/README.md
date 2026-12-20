# agents: cases 18, 19 and 20

AI agents in the two modes of round tables 105 and 106. **Assistant**: a person's consent through `erp-assistant`, the person with the client
in `$actor.via`, holding no more than that person. **Standing**: a user of its own with a machine client (client_credentials) and an
`agent_profile` the owner makes: its sponsor (staff), its mode (`plan`, `ask`, `auto`), its daily cap, and what it may pay (envelope and
budget). Schemas are `agents.go`, every rule a row or a flow of `seed/agents.json`, except the row in `tables/user.json` and the rows on
finance's `payment_run` (below). No hand-written route, no Hook, no SQL, no Plugin.

## The cases

| Case | Test | Verdict | Flows | How |
|---|---|---|---|---|
| 18 Triage, assistant | TestCase18AssistantMode | runs, the owner widens `erp-assistant` (below) | agents-task, agents-triage | Each ticket opens an `agent_task`. The assistant proposes a category; a wait (72 h, `expect wait_timeout`, then `end`) holds until a person accepts or rejects; on `accepted` the run categorizes the ticket by the task's stored `ticket_id`. The assistant categorizes nothing itself. |
| 18 Triage, standing | TestCase18StandingMode | runs | agents-task, agents-triage | The same with an active profile (`standing-proposes`, the direct chain); a machine user with no profile proposes nothing. |
| 18 VIP | both | runs | agents-triage | The run's write on a VIP customer's ticket is refused (`vip-in-person` on `ticket`: its `$actor.via` holds the agent), the run is an incident at `apply`, a person categorizes in person. |
| 20 Outreach modes | TestCase20Modes | runs | agents-tell-sponsor | A standing draft names its own active profile. `plan` and `ask`: the agent's send is 403 `not-in-auto` (a person sends in `ask`). `auto`: it sends its own drafts up to the cap, then 403 `over-daily-cap`. The sponsor is told of each draft (`agent_notice`). |
| 20 Cap under concurrency | TestCase20CapConcurrent | runs | | 10 sends at once, cap 3: exactly 3 sent. |
| 19 Suspend | TestCase19Suspend | runs | agents-sponsor-gone | A suspended agent drafts and sends nothing (deny `agent-suspended`, on every write; the same row stands on `agent_task`, untested there). Its sponsor resumes it in person; the agent and other staff cannot. Disabling the sponsor's user suspends every active agent they sponsor (`each` over `list_agent_profiles`). |
| 19 Envelope and approval | TestCase19EnvelopeAndApproval | runs, data (rows on finance's `payment_run`, N3) | ap-weekly-run (finance's) | A standing agent releases a run (finance's `approve`) alone within its profile's `pay_envelope` (`agents-release`). Over it, 403 `agents-over-envelope` unless it cites an `approval_request` it asked with a person's approving vote (`created_kind eq person`); its own vote and its sponsor's assistant's are 403 `approve-person-only` (core's row). The run then goes on: the flow's wait sees `approved` and the bank gets the payment (D107 c). |
| 19 Budget | TestCase19EnvelopeAndApproval, TestCase19BudgetConcurrent | runs, data | | `pay_budget` bounds what the agent released in 24 h, summed by the server: the runs it approved (`updated_by`, `updated_at`) and their payments. One run over the whole budget is 403 `agents-run-over-budget`, a run past what is left 403 `agents-over-budget`; no vote lifts either, a person releases in person. Three releases of 600.00 at once under 1,500.00: exactly two. |

Controls, each tried and refused in the tests:
- Four-eyes on `agent_task` (deny `four-eyes`: `$request.writers` intersects the actor and their chain): the agent, the person it acts for,
  and the person whose ticket opened the task (the flow wrote it for them) cannot accept; another staff member accepts, directly.
- The agent changes neither its mode, nor its cap, nor its status: a profile is made by the owner (a test admin row; no seed names owners).
  The sponsor patches `mode` alone (the row's `fields`) and suspends or resumes, in person. Other staff change nothing.
- A sponsor is staff (deny `sponsor-is-staff` on create, update, patch, resume): the owner's profile for a customer sponsor is refused.
- Caps and counts are the server's: `daily_cap` is the profile's, the count is the agent's sends of 24 h (`updated_by`, `updated_at`).
- **The anomaly ruled out under concurrency** is write skew on that count: each send reads it and writes a row it counts. The judge reads it
  in the write's SERIALIZABLE transaction, so of two sends that read the same count one is aborted (40001), retried and refused. The
  budget of case 19 is the same: each release reads the agent's approved runs of the window and sums their payments, then writes a run
  into that set.
- The agent cannot raise `pay_envelope` or `pay_budget`: its own patch is refused, its sponsor patches `mode` alone, and its sponsor's
  assistant (kind agent) reads no profile. Only the owner writes a profile.

## Case 19: the mapping onto G1's finance (lead's ruling, option B)

The plan's "an agent posts a `journal_entry`, `post` HighImpact" does not exist in G1's finance: an entry has no `post` and no status (a
create is posted). An agent's payment authority is the release of a `payment_run` instead, which is finance's `approve` (the flow
ap-weekly-run then releases the payments to the bank). Finance's code and SQL are unchanged (`approve` is not `HighImpact()`); G4 adds to
finance's `payment_run` entry (N3) 7 inputs (`agents_active`, `agents_envelope`, `agents_budget`, `agents_released`,
`agents_released_ids`, `agents_spent`, `agents_person_votes`) and 4 rows (`agents-release`, `agents-over-envelope`,
`agents-run-over-budget`, `agents-over-budget`). The deny rows apply to `kind ne person` (RT106 §3), so staff's `staff-approves` is as G1
built it. The envelope and the budget are the profile's (`pay_envelope`, `pay_budget`, both Optional: none set releases nothing).

The budget's source is `updated_by` and `updated_at` of an approved run: it holds because nothing writes a run after its approve (no row
grants it). Measures it cost:
- A row nests at most `all` of `any` (depth 4 counted with the table), so "over the whole budget, or past what is left" is two rows.
- A `sum` of nothing cannot be computed, so "what is left" needs the count guard `agents_released gte 1`.
- An `any` in an aggregate's `where` that names the record judged is refused at save (`unindexed_read`), so the run's own payments cannot
  be summed with the earlier ones in one input.
- A list input (`values`) on the right of `in` inside an aggregate's `where` works (`agents_spent`).
- The votes are core's `approval` rows, which a seed cannot extend (finance's N5): the test's owner rows let the actors ask and vote.

## The assistant's scopes and the user rows (workarounds)

- `erp-assistant` is a static client, a seed record made at the first install; its `allowed_scopes` are master's. A module added later
  reaches it as an admin's act: `assist` in the test patches the client as the owner (an admin row on `oauth_client`).
- `agents-sponsor-gone` gets the user it triggers on and the users its suspend re-checks (gap S4). A seed row naming a flow on `user` closes
  that table (gap S2), so the row is `tables/user.json`, put in force by `extend` as people's tests do (people's README).

## Gaps and findings

- **Finding:** under the concurrent sends core logs `ERROR flow: the triggers of a write could not be read ... (SQLSTATE 40001)` once; the
  sends' answers and counts are right, and `outbound_message.send` starts no flow, so nothing was lost here.
- Gaps S2, S4 (above).

## Measures (§7)

| | |
|---|---|
| schema Go (`agents.go`) | 104 lines, 4 resources |
| logic, integration Go, SQL | 0 |
| seed JSON | 63 lines: 4 tables, 30 rows (agent_profile 7, agent_task 9, outbound_message 12, agent_notice 2), 4 flows (7 steps); `tables/user.json` 1 row; on finance's `payment_run` (case 19) 7 inputs and 4 rows, 11 lines |
| tests (`agents_test.go`) | 600 lines, including `assist`, `extend`, `standing`, `admin` and case 19's `ledger` (40 lines that make a payment run as finance's tests do) |
| rows the tests add | owner admin rows on `agent_profile` (create, get), `oauth_client` (get, patch), `user` (disable), `bank_connection`, `vendor_bill` (get); the actors' ask and vote rows on core's `approval_request` and `approval` (N5) |

Wall time (`go test ./z0/app/agents/`, seven tests in parallel, 2026-12-20): 20.6 s; TestCase19EnvelopeAndApproval 19.7 s (four payment runs),
TestCase19BudgetConcurrent 15.3 s.

**Decided by case 19:** D107 (c) holds as data (the agent cites, the run goes on; no flow citation, N2). M9: no row needs `updated_kind`
or `updated_via`: a person's vote is `created_kind` of the `approval`, the agent's release `updated_by` of the run. D31: the budget is a
count and a sum row, the envelope a row, the vote core's approvals.

**M3, the closed domains the rows name:** `$request.kind` `person`, `agent`; `$request.token` `session`, `access`, `key`, `oauth`; the
client `erp-assistant` in `$actor.via`.
