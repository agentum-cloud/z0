# support: cases 10, 11 and 15

Tickets and their SLA, leads and their score, segment, sales rep and nurture mail. Schemas are `support.go`, every rule a row or a flow of
`seed/support.json`; no row on master's `customer`: a flow's write of a ticket keeps its customer and reads nothing of it (the three
`get` rows gap S4 needed went with story 19.6). No hand-written route, no Hook, no SQL, no Plugin. A standing agent (agents' README) reads
tickets and leads only through `agent-reads`, an active profile; `agent-suspended` and `agent-unsponsored` refuse it while its profile is
suspended or its sponsor is not staff and enabled.

## The cases

| Case | Test | Verdict | Flows | How |
|---|---|---|---|---|
| 10 SLA and escalation | TestCase10Escalation | runs | support-sla, support-escalate | `ticket.create` gives the priority and `respond_by` from the ticket's tier (gold, vip: p1 in 1 h; standard: p3 in 8 h), as `when` branches. The tier is the customer's: a create whose `customer_tier` is not its customer's tier is 403 `tier-is-the-customers`. An `at` flow on `respond_by` (criteria `status eq new`) escalates a ticket nobody answered; an answered one has no run. |
| 11 Score and nurture | TestCase11ScoreAndNurture | runs | support-lead-intake, support-nurture | `score` is `GeneratedAs` (min(size, 50) + min(budget, 50)), so no body sets it. 60 or more qualifies at once; less schedules `follow_up_at` in 24 h. At that instant an `at` flow (criteria `status eq new`) drafts and sends the day-1 mail; a lead a person contacted first gets none. |
| 15 Segment | TestCase15Segment | runs | support-lead-intake | `email_domain` is `GeneratedAs` (`split_part` of the address). An `each` over `list_free_mail_domains` by that domain counts the match; the segment is then b2c (a free-mail domain), enterprise (size over 50) or b2b, written once by `classify` (row `intake-classifies-once`, `$old.segment eq null`). |
| 15 Round robin | TestCase15RoundRobinSkew | runs | support-lead-assign | `lead.create` lists the sales reps sorted by `last_assigned_at` (a list step, ids only), stamps the first with the run's instant (the rep's `assign`, `{"now":"0s"}`, `expect` `precondition_failed`) and gives it the lead (the lead's `assign`). A new rep starts at 1970, so it sorts first. One sign-up after another splits evenly; twenty at once are all given, with a skew the test logs. There is no argmin and no lock. |

**Why the round robin holds** (an app copying it keeps this shape). The rep is stamped with an instant, never with a value computed from a read:
no step reads the rep and writes back what it read plus one. Two runs that list before either stamps give their leads to the same rep, and a
stamp another overtook is refused (`precondition_failed`) and walked past; either way the field holds the instant of a real assignment, so the
next list after the burst sees the true order and the skew is that burst's, never added to the next. A counter (`leads + 1` from a read)
loses an update under the same race and never catches up: its rep looks less loaded than it is, takes more, and the drift grows with every
burst.

Controls, each tried and refused in the tests:
- `priority`, `respond_by`, `category`, `segment`, `status` and `follow_up_at` are Strict: no create or patch writes them.
- Staff move `respond_by` nearer only (deny `sooner-only`: the new value after `$old.respond_by`, or empty).
- A VIP customer's ticket is categorized by a person in person only (deny `vip-in-person`: any `$actor.via` or a token outside the direct
  list); case 18's flow run, which carries its agent in `$actor.via`, stops there (agents' README).
- A lead's address is the creator's own unless they are staff (deny `own-address`: a count of the actor's `user` row with that email); a
  customer signs up only directly (the direct row), reads only their own lead, and classifies nothing.
- A free-mail domain is written by staff in person; a customer is 403.
- A negative company size or budget is refused (`Min(0)`).

## Gaps and findings

- **New gap, value tables in a seed:** `CheckSeeds` asks a resource for every table entry (`internal/decision/decisions_seed.go`), so the SLA
  and segment tables of the trial are `when` branches of the flows, not decisions an owner edits as data.
- **Open since 19.13e (a ruling is owed):** `email` is `z0.Email`, as identity's `user.email` is (the `own-address` count compares the two, and core's
  kind rule refuses a String against an Email). `email_domain` can no longer be `GeneratedAs` over it: `split_part` takes a String, not an Email
  (`kind_mismatch`), so the field is a plain Optional String nobody sets, and cases 11 and 15 (the intake flow's `each` by that domain) fail.

## Measures (§7)

| | |
|---|---|
| schema Go (`support.go`) | 103 lines, 4 resources (19.10 added `sales_rep` and the lead's rep) |
| logic, integration Go, SQL | 0 |
| seed JSON | 80 lines: 4 tables, 33 rows (ticket 14, lead 13, sales_rep 3, free_mail_domain 3), 5 flows (14 steps) |
| tests (`support_test.go`) | 262 lines |
| rows the tests add | none |

Wall time (`go test ./z0/app/support/`, three tests in parallel, 2026-12-20): 20.9 s, `z0.flow.wait_poll` pinned to 10 s in `TestMain` (19.5 removed the pin: a date's scan comes at its next due).

**M3, the closed domains the rows name:** `$request.kind` `person`, `agent`; `$request.token` `session`, `access`, `key`, `oauth`; tiers
`standard`, `gold`, `vip`.
