# contrib/ui: the interface of a z0 application

A module of its own (`github.com/agentum-cloud/z0/contrib/ui`) so that z0 core gains no dependency. The guide is [docs/ui.md](../../docs/ui.md); this file holds the details.

Tagged with each minor release of z0, and by itself for a fix. A name may change in any minor release, with a line in the CHANGELOG, and no clock runs for it until v1.0.0 ([stability](../../docs/stability.md)).

| Name | What it is |
|---|---|
| `UITheme` | the resource `ui_theme`: a name, `tokens` (`light`, `dark`, `shared`) and `warnings`; Immutable. Its fields `Base` (the application's own tokens) and `Fonts` (the families the application hosts) are the application's, in code. |
| `UIAppearance` | the resource `ui_appearance`: the pointer to the theme in force (one live record, the unique `slot`), an edge `theme`; `PATCH` rolls back, `DELETE` resets, the theme in use cannot be deleted. |
| `NewTheme(base, fonts...)` | the `UITheme` an application can give `New` with `WithThemes()`: it checks `base` by the grammar and the floor and each family name, and returns the error when the application is built. |
| `u.Plugin()` | what the application gives `z0.New` next to the schemas. The themes bring the scope `ui:theme`. |
| `WithThemes()` | both resources and their first permission tables through `u.Plugin()`. A person or an agent that holds `ui:theme` creates and deletes a theme and writes the pointer (the theme in force cannot be deleted). |
| `Scope` | the string `ui:theme`. |
| `New(schemas, opts...)` | the `*UI` of an application: it checks the session, the prefix and the schemas and reads the embedded bundle (no I/O). |
| `WithSession(s)`, `WithPrefix(p)` | the session of a browser (required) and the prefix of the pages (default `/app`). |
| `WithLogout(href)` | the path of the application that takes a POST to sign out (identity's `/end_session`); the menu sends a plain form there. None by default; `New` refuses a value that is not an absolute clean path of the application. |
| `WithAccount(href)` | the path of the application where a person looks after their own account (identity's `/account`): the line "Your account" of the menu. None by default; checked as `WithLogout` is. |
| `WithName(name)`, `WithBreakpoint(px)` | what the application is called (default: the last word of the path of the program's Go module) and the width under which the menu is a sheet (default 768). |
| `Page(path, title, Need(resource, op))` | a page of the application's own, for whoever the rules allow op on resource (`z0.OpList` or `z0.OpCreate`); no `Need` is an error. |
| `Bundle(fsys)` | the application's own build, by the Vite preset of `@agentum-cloud/z0-ui`, in the place of the embedded one; checked by `New`. |
| `Menu(label, names...)`, `Submenu(label, resources...)` | a section of the menu, and an entry of one that opens. |
| `MenuIcon(label, icon)`, `Icon(name)`, `PageIcon(name)` | the icon of a submenu, a resource and a page, by its name in Lucide. A `Menu` with a `MenuIcon` is an entry that opens. |
| `Resource(name, opts...)` | how a resource is shown: `Columns(members...)` of its list, `Groups(Group(label, members...)...)` of its record and its form, `Icon(name)`, `Tones(field, tones)` for the colours of the words of an Enum, `Hidden()` for no entry in the menu. `New` refuses a name that is none, with the nearest there is. |
| `(*UI).Plugin()` | what the application gives `z0.New`: `Plugin.Pages` at the prefix, and a public `Route` for the files of the bundle under `/app-assets/`. |

The bundle is `dist/`, the build of `web/`, committed.

- `dist.hash` is the hash of its sources, and `TestTheBundleIsTheBuildOfTheSources` fails when they moved on. `dist.sums` is the SHA-256 of each file.
- `dist/THIRD-PARTY-NOTICES.txt`, written by the build from the lockfile, carries the licences of the code the bundle ships and is served at `/app-assets/THIRD-PARTY-NOTICES.txt`.
- The config of the page is `testdata/config.golden.json` on both sides. See [docs/ui.md](../../docs/ui.md), "The pages".

`lucide/` holds the drawings of the icons of Lucide and their licence; `node scripts/icons.mjs` in `web/` writes them from the package of the lockfile, and `pnpm run web` checks them.

| Package | What it holds |
|---|---|
| `theme` | the design tokens as data: the default theme and its presets (`default.json`, embedded), the closed grammar every stored value must match, the contrast floor, and the merge of stored, application and default values |

`theme` is pure: no I/O, no SQL, no clock. A value of a theme is never copied into a stylesheet; the grammar parses it and the output is built again from what was parsed. The module itself writes no SQL and has no writer: a test keeps it so (it imports no database package and holds no query).

The Hook of the theme is the one door, for a person and for an agent alike. Core records `created_kind` and `created_via` on every record.
The pointer keeps its own `set_kind` and `set_via` (a Hook field, no SQL, no writer), because core records the kind and the agent of a creation only, not of a later write.

The tests run in this module, on the PostgreSQL of `Z0_TEST_PG` (skipped when none answers): `cd contrib/ui && go test ./...`. `testdata/schema.sql` holds the tables z0 prints for the two resources.
