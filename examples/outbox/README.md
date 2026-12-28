# outbox

Tasks whose writes are handed to a handler ([docs/outbox.md](../../docs/outbox.md)). Who may read and change a task is data, so an app that lists `Task` starts closed: nobody may use a task until an owner has put a rule in force.
In the tests `ann`, an owner, does (a task is for whoever made it, and a row is for the handler's actor `tasks-bot`), and `TestTheTestPeopleCanChangeThePolicy` changes
that rule. The handler needs its row as everybody does: without one its write back is refused. The package wires no login, so an app that uses it brings its own `z0.WithAuth`.

This example is a module of its own and runs on PostgreSQL. Its tests use the PostgreSQL of `Z0_TEST_PG` (default `127.0.0.1:5464`) and are skipped when none answers.
