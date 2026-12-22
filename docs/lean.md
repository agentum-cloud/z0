# What is proved, and what is not

Like Cedar, z0 models its core rules in Lean 4 and proves them with machine-checked proofs, using only Lean's standard axioms. The proofs
are about the model; tests check the Go code. Cedar's second step, checking the real code against the model on random inputs, is on our
roadmap.

An example. An order names a customer. The model says when a create, an update or a delete is accepted, and the theorem
`Reference.reachable_inv` says that no sequence of accepted requests leaves a live order that names a deleted customer. The Go check that
refuses the delete cites the theorem beside it, and tests run it on PostgreSQL. The proof cannot see a mistake in the Go or in the SQL; a test can.

The proofs are in a repository of their own, z0-laws. It is private today, so a reader without access can read which law a piece of code
cites and cannot check the proof.

## What is modelled

These are the groups of the README of z0-laws, which lists every module.

| Group | In plain words |
|---|---|
| The write path and the policy | what one write reads, checks and stores: references, unique values, masked and secret fields, the replay of a request, the audit row |
| Scopes, grants and principals | what a token may ask, whom an agent acts for, the named actions of a status, who may approve, what an anonymous reader sees |
| Decision tables and conditions | how the rows of a table give one answer, with "unknown" as a third value |
| Modules and handlers | what a module's own code may write, and what no request can write in its place |
| Identity and OAuth | tokens, sessions, second factors, passkeys, invitations, accounts, signing keys, logout, authorization requests |
| Outbox, runner and flow | the delivery of a committed write, and the runs of a flow: tries, waits, schedules, compensation |
| Settings | the bounds and the default of a setting, a value that may only tighten, a change that applies exactly what was approved |
| Files and JSON | who may read the bytes of a file and when they are removed, and where in a JSON value an error points |
| Business arithmetic | ledgers, periods, rounding, sequences; no code of z0 cites these: they are for the applications built on it |

## What is not

- **The Go code.** No tool derives it from the model or compares the two. A law beside a function says what the function is meant to do;
  its tests say what it does.
- **The SQL.** The model has the check, not the statement that makes it.
- **PostgreSQL.** The laws about writes assume that whole transactions run in one serial order, or at READ COMMITTED what the law's header
  says of it. They do not prove that PostgreSQL gives it.
- **The rows and the code of your application.** The laws hold for any permission table; they do not say that your table expresses what you
  meant. A Hook, a handler and a middleware of yours are Go that nobody proved.
- **What a module of z0-laws leaves out.** The header of each file says what its laws assume and what they do not say. Read it before you
  rely on a law.

## The law lines

A Go comment of z0 cites a law in one form, the module and the theorem, on a line of its own:

```
// Law: Reference.reachable_inv
```

`TestLawLines` holds the form in the core and in the modules of `contrib/`: one theorem on a line, at most one such line in a comment. The
comments of tests cite laws too, and may go on in prose after the name. The SQL files cite laws in `-- Law:` lines, which nothing checks yet.

With a clone of z0-laws, check that the theorems these Go lines cite exist:

```
bin/laws ../z0-laws
```

It prints each line that names no theorem and exits 1 when one of them is outside the tests. It compares names only. That the theorems
hold is checked in z0-laws itself: `lake build` checks every proof, `bin/check-axioms Z0laws` that each rests on Lean's three standard
axioms alone, and `bin/check-kernel all Z0laws` replays them through Lean's kernel.

That a law says what the code beside it needs is a judgement: read the statement and the code together.
