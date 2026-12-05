# outbox

Tasks whose writes are handed to a handler ([docs/outbox.md](../../docs/outbox.md)). Who may read and change a task is data: `policy/seed.json` (an owner-only row
for `task` and a row for the handler's actor `tasks-bot`), put in force at the first start. The package wires no login, so an app that uses it
brings its own `z0.WithAuth`; the tables are changed by their owners, `ann` and `bob`, as `TestTheTestPeopleCanChangeThePolicy` does with a
test verifier.

This example is a module of its own (it imports `contrib/policy`) and runs on PostgreSQL: the memory store does not run the seed, so every resource would
be closed (`outbox.Options` logs a warning). Its tests use the PostgreSQL of `Z0_TEST_PG` (default `127.0.0.1:5464`) and are skipped when none answers.
