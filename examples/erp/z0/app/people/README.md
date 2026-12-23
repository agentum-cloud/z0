# people: cases 7, 8, 13, 14 and 16

The HR and identity side of the ERP: employees and their hire and leave, the onboarding checklist and the laptop ticket, access a person asks
for and loses at an instant, the groups (`hr`, `it`, `mfa-required`), the trial workspace a sign-up gets, and the notes the flows leave.
Schemas are `people.go`. Every rule is a row or a flow of `seed/people.json`, but `user`'s rows, in the app's `seed/identity.json`; the
rows on identity's `invitation` and `session` are entries of `seed/people.json` marked `extend` (below).

## Who is who

`group_member` puts a user in a team. Each table counts the teams it needs as an aggregate input: `hr` and `it` count the actor's
`group_member` rows of that team, and `staff` counts their `staff_member` (as in the master tables). HR writes employees and moves the dates
of open onboarding tasks. IT decides access requests and adds or removes group members. Staff ask for access for themselves and move the end
of a trial that is still running. Customers read their own workspace and rename it. No hand-written route, no Hook and no SQL.

## The cases

| Case | Test | Verdict | Flows | How |
|---|---|---|---|---|
| 7 Hire | TestCase07HireInvitesAndLinks, TestCase07AddressInAnotherCase | runs | people-hire, people-onboarding-late | `employee.hire` starts a run. It invites the address and keeps that invitation on the employee (`record_invitation`, a Strict edge only this flow's row sets, once), opens the laptop ticket and the checklist due in 72 h, leaves a note, waits until the invitation leaves `pending` (168 h), and ends there unless it was accepted (step `answer`: a revoked or expired invitation ends the run at once). Then in an `each` over `list_users` by email it links the user made after the invitation (`link` and `staff` have a `when` on `$item.created_at` against the invitation's `created_at`, a stamp every masked answer shows; an `each` filters by equality alone) through `link`, a Strict edge only this flow's row moves, and only while the employee is `hired`, and makes the `staff_member`. So the user linked is the one the accept of this hire's invitation made, never an account that existed before it (the owner's, a customer's). A hire left unlinked leaves HR a note on the employee (steps `linked` and `unmatched`). An `at` flow on `due_at` marks an open task late. |
| 8 Leave | TestCase08NoticeOnLastDay, TestCase08NoticeBeforeAccept, TestCase08OwnerInvitedIsNotOffboarded, TestCase08OwnerLinksAnOlderAccount | runs | people-offboard | `give_notice` (HR, in person, `HighImpact`) sets `leaves_at`. At that instant an `at` flow disables the linked user (login, API key and consent token all 401 after; only a user an employee links or the hire invited, row `people-offboard` of user, below), deletes their `staff_member` and `group_member` rows, revokes their active memberships, revokes the invitation the hire kept if it is still pending (that one by its id: another invitation to the same address is not touched), disables the user of an accept the link refused (a hire who accepted while `leaving`: step `stray`, only a user made after this employee's own invitation), and marks the employee `left`. An employee whose account is older than the hire (staff the owner made before HR used the flow) is linked by the owner, never by HR (below). **Decision (§11):** offboarding deletes `staff_member` and the groups, so an `enable` later gives back no master rights and no HR or IT power. |
| 13 Access expires | TestCase13AccessExpires | runs | people-access | `approve` (IT, in person, never on their own request) starts the run. It makes the membership, waits until `revoked` with a deadline of `$input.ends_at`, and on the timeout revokes it. A hand revoke ends the wait, and the revoke step is skipped. A deny row caps `ends_at` at 90 days on create, update and patch. |
| 14 Onboarding after verify | TestCase14OnboardingAfterVerify | runs | people-welcome, people-trial-nudge, people-trial-end | On `user.verify_email`, the criteria `$old.email_verified_at eq null`, `$new... ne null` and `$new.credentials_changed_at eq null` make a 14-day trial workspace and a welcome note for a sign-up. Identity proves a sign-up's address with no cut of credentials, and every other first proof with one: the owner's at start, and the accept of an invitation by a person who had signed up and not proved the address yet. So the owner and staff get no trial. A reset proves the address again and makes nothing. A customer who signs up and resets the password before the first proof gets a proof with a cut too, so no trial either (the trigger is narrow, never wide). Two `at` flows on `trial_ends_at` (offset −264 h, and 0) send the reminder and expire the trial. |
| 16 MFA group | TestCase16MfaGroup | runs | people-mfa-nudge | A deny row on `session` counts the person's `mfa-required` membership and refuses a login whose `$request.amr` lacks `mfa`. Identity then answers 401 `mfa_enrolment_required` to a person with no factor and `mfa_required` to an enrolled one. On `group_member.create` the flow ends at once for someone already enrolled. Otherwise it notifies, waits for `mfa_confirmed_at` until `enrol_due_at`, and reminds once on the timeout. |

Controls that hold after the fact. Each test tries every one as staff and gets refused:
- A hired employee's `user_id` is moved by `link` alone, and only the hire flow's row (and the owner's own row, below) allows it. HR's create or patch of `user_id` is refused,
  and HR's `link` is 403. The flow links only an employee still `hired` (row `hire-flow-links-a-hired`, `$old.status eq hired`): a hire
  given notice while the run waits is not linked or made staff when they accept, the run stops at the link. It links only an employee nobody
  links yet (`$old.user_id eq null`): an account the owner linked while the run waited stays linked, the run stops at the link, and the
  offboard disables the owner's choice (TestCase08HireKeepsTheOwnersLink). `leaves_at` is moved by `give_notice` alone. HR edits an employee while it is `offer` or `hired`, and only `name`,
  `starts_on` and `department_id`. A `left` employee is frozen.
- The due date of a `late` task does not move. HR's patch row asks `$old.status eq open`.
- An approved access request does not change: the requester edits only while `new`. Approval is direct (`not $actor.via intersects`, the
  token one of session, access, key or oauth), by IT, and never by the requester (`created_by ne $actor.id`). A request names its requester as
  its `user_id` (`user_id eq $actor.id`), so nobody asks for another person. No membership is made by hand.
- A trial's end is moved by staff only while it is `trial`. The person renames their workspace and does nothing else.
- `hr` and `it` are the owner's alone. IT adds and removes the members of every other group, of staff only (`$input.target_staff`, the
  target's `staff_member`), and never its own (`user_id ne $actor.id`): IT puts no customer account in a group and does not leave
  `mfa-required`; another IT person or the owner changes an IT person's groups. A member cannot leave `mfa-required` by deleting their own row.
- The invitation the offboard revokes is the one the hire flow kept (`invitation_id`, Strict, set by `record_invitation` under the row
  `hire-flow-keeps-the-invitation` while it is empty); HR's `record_invitation` is 403. HR's give_notice and patch keep the reference and read nothing
  of the invitation.
- The offboard disables only a user an employee links or the hire invited (row `people-offboard` of user): one an employee links
  (`people_hired`: `user_id`, which only the hire flow's row, while it is empty, and the owner's set), or one made after an invitation of
  `people-hire` to its address that was accepted (`people_invited`, step `stray`). Step `stray` also skips a user made before this employee's
  own invitation (its `when` on `$item.created_at` against the kept invitation's `created_at`, as the hire's join). That `when` is the only
  guard for a user another employee links: `people_hired` counts any employee, so the row admits them. Staff Leo, hired and linked, who accepts
  a second hire's invitation to his address, stays enabled when HR gives that second employee notice (TestCase08LinkedStaffNotStray). Any other
  user, the owner's account above all, is untouched: an employee HR makes with the owner's address, hired, accepted by the owner and
  given notice, is marked `left` and the owner stays enabled (TestCase08OwnerInvitedIsNotOffboarded). `people_hired` keeps a hire who changed
  their address after the link in reach (TestCase08NoticeOnLastDay).
- **An account older than the hire is linked by the owner.** Staff the owner made before HR used the hire flow (an `erptest.Person`, IT,
  HR), a customer who becomes staff, a hire whose clock check failed: the hire's join never links them (the `unmatched` note). The owner
  links the employee to the account with the action `link`, under a row of their own on `employee`, which no seed may name (the owners'
  ids are the deploy's). A link chooses whose account the offboard disables, so `link` is `HighImpact` like `give_notice` (an AI host asks the
  person first), and the row asks what `give_notice`'s does: the owner in person,
  directly, by a session, access, key or oauth token:
  `{"key":"owner-links","when":{"all":[{"field":"$actor.id","eq":"<owner's id>"},{"field":"$request.action","eq":"link"},{"field":"$request.kind","eq":"person"},{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}]},"then":{"effect":"allow"}}`,
  with a `get`. HR has no such row. The offboard then disables by that link (TestCase08OwnerLinksAnOlderAccount, whose row is the owner's
  admin row `world-owner-employee`; TestCase08HireKeepsTheOwnersLink puts this row in force). An employee nobody links is offboarded without a disable: the owner disables and unstaffs by
  hand.

## Rows on identity's tables

Each flow needs rows on resources that identity owns. The hire flow creates an `invitation` and lists and gets users. The offboard flow
lists and disables users and gets and revokes the invitation the hire kept. A flow that creates a record naming a user, or names one in a
write, must be able to get that user; a write that keeps the reference reads nothing of it (`docs/relations.md`, "A target that leaves the
scope"). Case 16's deny row lives on `session`.
- **`user`**: the app's seed holds its table (`seed/identity.json`), and the module's rows are there, appended to it (N3): `flows-get-users`
  (the `get` of every flow of the module that reads a user, and agents-sponsor-gone's, one row with `in`), `people-flows-list-users` (the
  hire's and the offboard's `list`) and `people-offboard` (its `disable`, of the user the hire invited: its inputs `people_hired` and
  `people_invited`, above). Until 19.1 a seed row naming a flow closed `user` at the first
  start (gap S2: the owner resolve read the raw seed table), so these were 8 rows in `tables/user.json` the tests put in force by hand.
- **`invitation` and `session`** get their table from the identity plugin's own seed. The module's rows on them are the entries
  `people-invitation` and `people-session` of `seed/people.json`, marked `"extend": true`: the start appends their inputs and rows to
  identity's tables and puts the merged tables in force at the first install, with the flows (core's S1, story 19.4; a later release's change
  is a draft the owner activates). A row key or an input name that identity's table holds too stops the start. Until 19.4 a seed could not
  add rows to a table another plugin seeds, so these were `tables/*.json` the tests put in force by hand.

The row that has no flow is in `seed/identity.json`: `people-staff-edge-check` lets a staff person `get` a user and see `disabled_at` alone, no
`list`, no agent and no address. A create judges every reference it makes against the target's rows, so a staff person's create of an access
request, a workspace, an IT ticket and IT's create of a group member each need a `get` of the user their record names. A write that keeps a
reference judges nothing of it (story 19.6, gap S4 closed), so HR's give_notice and staff's patch of a workspace need no row.

Rows on other modules' resources, appended to the owner's entry (N3): `seed/identity.json` user, `people-staff-edge-check`;
`master/seed/master.json` staff_member, `people-hire-makes-staff` and `people-offboard-ends-staff`.

## Gaps and findings

- **Known gap, payroll:** payroll (G1) is merged, but the hire's `create_payroll_profile` step is not built: a payroll profile needs a
  monthly `gross` and a `tax_rate`, and an employee holds neither, so where the hire takes them from is open (18.23 F). Subtest `payroll`
  of case 7 is skipped until then.
- **Closed by 19.13e (P5, identity's addresses):** `employee.email` is `z0.Email`, as identity's `user.email` and `invitation.email` are, so the
  hire flow joins the accepted user by address and case 7 runs whole. An Email is kept in lower case: an address HR types in another case
  than the user's (`Leo@example.com` for `leo@example.com`) is the same address: the join finds the user. A user made before the invitation
  is still not linked (the guard on `$item.created_at`), and the note "No user has this address ..." (step `unmatched`, row
  `hr-reads-employee-notes`; TestCase07AddressInAnotherCase) leaves HR told.
- **A window left after the link guard:** a `link` made while `hired`, then give_notice and its offboard both landing between the run's `link`
  and `staff` steps (one run's two calls, milliseconds apart, against a `leaves_at` that must be in the future and an `at` scan), would make
  the `staff_member` after the unstaff. It is recorded, not closed.
- **A window left in the offboard:** it reads the kept invitation and revokes it while `pending`. An accept landing between the two steps
  makes the revoke a 403 (identity refuses a write of an accepted invitation), so the offboard run is an incident for a person to finish.
  It is recorded, not closed.
- **The disable of an unlinked accept joins by address:** step `stray` finds the user by `list_users` on the employee's address, as the hire's
  join does, and only when the kept invitation was accepted; the addresses are core's Email, so the case HR types is no difference.
- **Closed by 19.1:** a seed table naming a flow closed it at the first start (S2), and the rows on `user` were one per flow. They are
  three rows of the seed now, with `in`.
- **Closed by 19.12a:** since 19.1 the offboard's `disable` was in force from the first start for any user, so HR could have the owner
  disabled (an employee with the owner's address, hired, accepted, given notice). It is bounded to the user the hire invited (above). The
  welcome no longer gives the owner and staff a trial (case 14).
- **Closed by 19.12:** a leaver whose account predated the hire kept everything (the offboard's `stray` was refused and the run stopped as
  an incident). The owner links such an account, and `people_hired` no longer asks that the employee predate the user. `stray` disables
  only a user made after this employee's own invitation, so an address reused by an older account is not reached through another hire's
  invitation.
- **The owner set is not in a row:** the bound says nothing of who owns the app. An owner whose user the accept of a hire's invitation made is
  that hire, and is disabled at their `leaves_at`; so is an address the owner set names after HR invited it, whose user is made after the
  invitation. A guard of the last owner is core's (19.3), not a row.

## Measures (§7)

| | |
|---|---|
| schema Go (`people.go`) | 186 lines, 9 resources |
| logic Go | 0 |
| integration Go | 0 (no Plugin, no SQL, no `app.go` line) |
| seed JSON | `seed/people.json` 134 lines: 9 tables, 50 rows, 8 flows (30 steps), and 2 entries that extend identity's tables: 4 rows. 6 rows appended to identity's and master's entries (one of the 3 flow rows on `user` names agents' flow too) |
| SQL | 0 |
| tests (`people_test.go`) | 688 lines, including `act`, `hireWaiting` and a TOTP of 10 lines for case 16 |
| rows the tests add | 2 owner admin rows (`group_member` create, get; `employee` get, link in case 8's owner link) |
| save warnings | none logged |

Rows by resource (`seed/people.json`): department 2, employee 10, onboarding_task 5, it_ticket 3, notification 6, access_request 7, membership 5, group_member 5, workspace 7; extends: invitation 3, session 1; `seed/identity.json`: user 4 (`people-staff-edge-check` and the three flow rows).

Wall time (`go test ./z0/app/people/`, seven tests in parallel, 2026-12-20): 23.5 s, with the `at` flows scanning every 10 s (`z0.flow.wait_poll` pinned in `TestMain`). 19.5 removed the pin: a pass comes at the next
due date, never later than P.

**M8, an address is verified once (case 14):** `user.verify_email` with `$old.email_verified_at eq null` makes one run per address. A reset proves
the address again and starts none, and Cat keeps one workspace.

**M3, the closed domains the rows name:** `$request.kind` `person`, `agent`. `$request.token` `session`, `access`, `key`, `oauth`.
`$request.amr` `mfa`. `$request.action` names the actions above. `team` values `hr`, `it`, `mfa-required` are data, not a closed domain.
