# contrib/ui: the interface of a z0 application

A module of its own (`github.com/agentum-cloud/z0/contrib/ui`) so that z0 core gains no dependency. Experimental until a tag.

| Package | What it holds |
|---|---|
| `theme` | the design tokens as data: the default theme and its presets (`default.json`, embedded), the closed grammar every stored value must match, the contrast floor, and the merge of stored, application and default values |

`theme` is pure: no I/O, no SQL, no clock. A value of a theme is never copied into a stylesheet; the grammar parses it and the output is built again from what was parsed.

The tests run in this module: `cd contrib/ui && go test ./...`.
