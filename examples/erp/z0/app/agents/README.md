# agents: cases 18, 19 and 20

AI agents in the two modes of round tables 105 and 106. **Assistant**: a person's consent through `erp-assistant`, the person with the client
in `$actor.via`, holding no more than that person. **Standing**: a user of its own with a machine client (client_credentials) and an
`agent_profile` the owner makes: its sponsor (staff), its mode (`plan`, `ask`, `auto`), its daily cap, and what it may pay (envelope and
budget). Schemas are `agents.go`, every rule a row or a flow of `seed/agents.json`, except its flow's read of a user in the app's `seed/identity.json` and the rows on
support's `ticket` and `lead` and finance's `payment_run` (below). No hand-written route, no Hook, no SQL, no Plugin.

**A standing agent is an agent, never a person.** Its user is no person and has no `staff_member`: the owner makes it with identity's
`CreateNonPerson` (erptest's `Standing`), its kind is fixed at the create, and it authenticates only through its machine client, kind
`agent` (a machine client's actor must be such a user). No path gives that user a person's login: identity's `can_login` refuses it a
password, a code, a session, a passkey, a factor, a link and an invitation, and a reset to its address answers as one to an address no
account has. So no row of staff or of a person admits it: what it reads and does is the agent rows alone (`agent-reads` on `ticket`,
`lead` and `agent_task`, `agent-reads-own` on its drafts, `agents-reads` on `payment_run`), each asking an active profile.

**The authority is read when the agent acts.** On every table an agent row grants on, two deny rows judge the agent at the request:
`agent-suspended` (its profile is suspended: every action, reads included) and `agent-unsponsored` (its sponsor is no longer a
`staff_member`, or the sponsor's user is disabled), through the inputs `sponsors` (a `values` of the profile's `sponsor_id`),
`sponsor_staff` and `sponsor_enabled`. The flow agents-sponsor-gone sets the visible status after a disable; the rows hold in the window before it lands, and for a deleted
`staff_member`, which starts no flow. A row that
refuses an actor filters a list (docs/policy.md, "Reads: the rows filter"): the refused agent lists nothing and gets 404 on a record it
cannot read, and the row is named on a create.

## The cases

| Case | Test | Verdict | Flows | How |
|---|---|---|---|---|
| 18 Triage, assistant | TestCase18AssistantMode | runs, the owner widens `erp-assistant` (below) | agents-task, agents-triage | Each ticket opens an `agent_task`. The assistant proposes a category; a wait (72 h, `expect wait_timeout`, then `end`) holds until a person accepts or rejects; on `accepted` the run categorizes the ticket by the task's stored `ticket_id`. The assistant categorizes nothing itself. |
| 18 Triage, standing | TestCase18StandingMode | runs | agents-task, agents-triage | The same with an active profile (`standing-proposes`, the direct chain); its user is not staff and has no password. A machine user with no profile, or a suspended agent, reads no task and proposes nothing (404: it cannot read the task); resumed, it proposes again. |
| 18 VIP | both | runs | agents-triage | The run's write on a VIP customer's ticket is refused (`vip-in-person` on `ticket`: its `$actor.via` holds the agent), the run is an incident at `apply`, a person categorizes in person. |
| 20 Outreach modes | TestCase20Modes | runs | agents-tell-sponsor | A standing draft names its own active profile. `plan` and `ask`: the agent's send is 403 `not-in-auto` (a person sends in `ask`). `auto`: it sends its own drafts up to the cap, then 403 `over-daily-cap`. The sponsor is told of each draft (`agent_notice`). No one but the agent names its profile: a person's draft, or their assistant's, naming it is 403 `profile-is-own`, and the sponsor is told of nothing. |
| 20 Cap under concurrency | TestCase20CapConcurrent | runs | | 10 sends at once, cap 3: exactly 3 sent. |
| 19 Suspend | TestCase19Suspend, TestCase18StandingMode | runs | agents-sponsor-gone | A suspended agent reads nothing, drafts nothing (403 `agent-suspended`), sends nothing and proposes nothing. Its sponsor resumes it in person; the agent and other staff cannot. Disabling the sponsor's user suspends every active agent they sponsor (`each` over `list_agent_profiles`); before that run lands, the next row holds. |
| 19 Sponsor at use | TestCase20SponsorDisabled, TestCase19SponsorAtUse | runs | | The sponsor disabled, in the window before agents-sponsor-gone suspends (the test writes the disable's stamp in SQL, which starts no flow): the profile is still `active`, and the agent drafts nothing (403 `agent-unsponsored`), sends and reads nothing. The sponsor's `staff_member` deleted: the payer lists no run and releases nothing (`agents-unsponsored`). A suspended payer the same (`agents-suspended`), until its sponsor resumes it. |
| 19 Envelope and approval | TestCase19EnvelopeAndApproval | runs, data (rows on finance's `payment_run`, N3) | ap-weekly-run (finance's) | A standing agent releases a run (finance's `approve`) alone within its profile's `pay_envelope` (`agents-release`). Over it, 403 `agents-over-envelope` unless it cites an `approval_request` it asked with a person's approving vote (`created_kind eq person`); its own vote and its sponsor's assistant's are 403 `approve-person-only` (core's row). The run then goes on: the flow's wait sees `approved` and the bank gets the payment (D107 c). |
| 19 No envelope | TestCase19NoEnvelope | runs, data | | A profile with no envelope or no budget releases nothing, alone or with a person's vote (403 `agents-limits-unset`). |
| 19 Budget | TestCase19EnvelopeAndApproval, TestCase19BudgetConcurrent | runs, data | | `pay_budget` bounds what the agent released in 24 h, summed by the server: the runs it approved (`updated_by`, `updated_at`) and their payments. One run over the whole budget is 403 `agents-run-over-budget`, a run past what is left 403 `agents-over-budget`; no vote lifts either, a person releases in person. Three releases of 600.00 at once under 1,500.00: exactly two. |

Controls, each tried and refused in the tests:
- Four-eyes on `agent_task` (deny `four-eyes`: `$request.writers` intersects the actor and their chain): the agent, the person it acts for,
  and the person whose ticket opened the task (the flow wrote it for them) cannot accept; another staff member accepts, directly.
- The agent changes neither its mode, nor its cap, nor its status: a profile is made by the owner (a test admin row; no seed names owners).
  The sponsor patches `mode` alone (the row's `fields`) and suspends or resumes, in person. Other staff change nothing.
- A sponsor is staff (deny `sponsor-is-staff` on create, update, patch, resume): the owner's profile for a customer sponsor is refused.
  And at use: `agent-unsponsored` (above).
- Caps and counts are the server's: `daily_cap` is the profile's, the count is the agent's sends of 24 h (`updated_by`, `updated_at`).
- **The anomaly ruled out under concurrency** is write skew on that count: each send reads it and writes a row it counts. The judge reads it
  in the write's SERIALIZABLE transaction, so of two sends that read the same count one is aborted (40001), retried and refused. The
  budget of case 19 is the same: each release reads the agent's approved runs of the window and sums their payments, then writes a run
  into that set.
- The agent cannot raise `pay_envelope` or `pay_budget`: its own patch is refused (403), its sponsor patches `mode` alone (403), and its
  sponsor's assistant (kind agent) reads no profile (404). Only the owner writes a profile.

## Case 19: the mapping onto G1's finance (lead's ruling, option B)

The plan's "an agent posts a `journal_entry`, `post` HighImpact" does not exist in G1's finance: an entry has no `post` and no status (a
create is posted). An agent's payment authority is the release of a `payment_run` instead, which is finance's `approve` (the flow
ap-weekly-run then releases the payments to the bank). Finance's code and SQL are unchanged (`approve` is not `HighImpact()`); G4 adds to
finance's `payment_run` entry (N3) 11 inputs (`agents_active`, `agents_envelope`, `agents_budget`, `agents_released`,
`agents_released_ids`, `agents_spent`, `agents_person_votes`, `agents_suspended`, `agents_sponsors`, `agents_sponsor_staff`,
`agents_sponsor_enabled`) and 8 rows (`agents-reads`, `agents-release`, `agents-suspended`, `agents-unsponsored`, `agents-limits-unset`,
`agents-over-envelope`, `agents-run-over-budget`, `agents-over-budget`). The deny rows apply to `kind ne person` or `kind eq agent` (RT106
§3), so staff's `staff-approves` is as G1 built it. The envelope and the budget are the profile's (`pay_envelope`, `pay_budget`, both
Optional: none set releases nothing, not even with a vote, `agents-limits-unset`).

The budget's source is `updated_by` and `updated_at` of an approved run: it holds because nothing writes a run after its approve (no row
grants it; finance's README names the dependency, and TestCase19EnvelopeAndApproval fails when staff are offered a write on an approved
run). Measures it cost:
- A row nests at most `all` of `any` (depth 4 counted with the table), so "over the whole budget, or past what is left" is two rows.
- A `sum` of nothing cannot be computed, so "what is left" needs the count guard `agents_released gte 1`.
- An `any` in an aggregate's `where` that names the record judged is refused at save (`unindexed_read`), so the run's own payments cannot
  be summed with the earlier ones in one input.
- A list input (`values`) on the right of `in` inside an aggregate's `where` works (`agents_spent`, `agents_sponsor_staff`).
- A deny row that reads `agents_active` with no kind atom refused finance's handler (its `confirm` of a payment re-reads the run, and the
  input cannot be computed for it: a NULL denies), so `agents-unsponsored` asks `kind eq agent`.
- The votes are core's `approval` rows, which the tests add (finance's N5): since 19.4 a seed `extend` entry could give the staff's rows, a
  follow-up; rows that name the owners stay the tests', since no seed names the owners.

## The assistant's scopes and the user row

- `erp-assistant` is a static client, a seed record made at the first install; its `allowed_scopes` are master's. A module added later
  reaches it as an admin's act: `assist` in the test patches the client as the owner (an admin row on `oauth_client`).
- `agents-sponsor-gone` gets the user it triggers on (its suspend keeps the profile's users and reads nothing of them since story 19.6,
  gap S4 closed): it is named in `flows-get-users` of the
  app's `seed/identity.json`, beside people's flows (people's README). Until 19.1 a seed row naming a flow closed `user` (gap S2), and the
  row was `tables/user.json`, put in force by hand.
- **At-use rows kept after S2 (19.1):** `agent-unsponsored` / `agents-unsponsored` on `ticket`, `lead`, `agent_task`, `outbound_message`
  and `payment_run` stay. They still guard what the flow cannot: a sponsor whose `staff_member` is deleted (no flow runs), and the window
  between a sponsor's disable and the suspend the flow makes after it.

## Gaps and findings

- **Finding:** under the concurrent sends core logs `ERROR flow: the triggers of a write could not be read ... (SQLSTATE 40001)` once; the
  sends' answers and counts are right, and `outbound_message.send` starts no flow, so nothing was lost here.
- Gap S4 (above), closed by story 19.6.

## Measures (§7)

| | |
|---|---|
| schema Go (`agents.go`) | 105 lines, 4 resources |
| logic, integration Go, SQL | 0 |
| seed JSON | 75 lines: 4 tables, 34 rows (agent_profile 8, agent_task 10, outbound_message 14, agent_notice 2), 4 flows (7 steps); 1 flow name in `seed/identity.json`'s `flows-get-users`; on support's `ticket` and `lead` (the agent's suspend and sponsor) 8 inputs and 4 rows, 12 lines; on finance's `payment_run` (case 19) 11 inputs and 8 rows, 19 lines |
| tests (`agents_test.go`) | 765 lines, including `assist`, `standing`, `admin`, `lists` and case 19's `ledger` (40 lines that make a payment run as finance's tests do) |
| rows the tests add | owner admin rows on `agent_profile` (create, get), `oauth_client` (get, patch), `user` (disable), `staff_member` (delete), `bank_connection`, `vendor_bill` (get); the actors' ask and vote rows on core's `approval_request` and `approval` (N5) |

Wall time (`go test ./z0/app/agents/`, ten tests in parallel, 2026-12-20): 20.7 s.

**Decided by case 19:** D107 (c) holds as data (the agent cites, the run goes on; no flow citation, N2). M9: no row needs `updated_kind`
or `updated_via`: a person's vote is `created_kind` of the `approval`, the agent's release `updated_by` of the run. D31: the budget is a
count and a sum row, the envelope a row, the vote core's approvals.

**M3, the closed domains the rows name:** `$request.kind` `person`, `agent`; `$request.token` `session`, `access`, `key`, `oauth`; the
client `erp-assistant` in `$actor.via`.
