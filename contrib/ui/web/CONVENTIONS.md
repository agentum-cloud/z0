# Conventions of `@agentum-cloud/z0-ui` and `@agentum-cloud/z0-sdk`

Binding for every change under `contrib/ui/web`. A rule that a tool can check is checked (`pnpm run web`); the rest is read by the
reviewer. A change that needs an exception writes the reason next to the code and in the pull request.

## Components
- **shadcn/ui is the component base, and a copy of it is never edited.** Look in its registry before you draw a part by hand. A component is
  added to `src/components/ui/` by the shadcn CLI (`components.json`, style `new-york-v4`) and stays as the registry gives it, so a newer one is taken
  by adding it again. What an app needs besides is a class or a prop where it is used, or a component of ours beside it that says why.
  The copies are exempt from the lint rules they break (`eslint.config.js` lists the rules, and the reason once).
  - A copy imports `cn` as a package. That name is an alias of our `src/lib/cn.ts` (`tsconfig.json`, `vite.config.ts`).
  - The hook `use-mobile` is ours (`src/lib/use-mobile.ts`), because the registry's writes the breakpoint in the code.
  - The CLI also writes to `src/index.css` and adds packages: take back the first, and look at each package before you keep it.
- **`style` is for a value that is computed** (a width, a CSS variable). React sets it through the CSSOM, which the policy of the page does not
  govern. A `<style>` element and `setAttribute('style', ...)` are refused.
- **The nonce of a `<style>` element** is given to one part, `react-remove-scroll` (`src/lib/nonce.ts`): Radix puts it behind an open Sheet or
  DropdownMenu. Take `shareNonce` out of `main.tsx` and `bin/check --web-e2e` reports `style-src-elem blocked inline` when the sheet opens. Another
  part that needs the nonce is named here with the test that shows it. The Command, the Popover and the Calendar need none. The Select of the registry
  would: Radix writes a `<style>` for its scroll bar, and the copy has no prop for the nonce. A choice of a few is a menu, `Choices`, or in a form the
  `NativeSelect` and the `RadioGroup`.
  The toasts (`sonner`) write their stylesheet into a `<style>` element and take no nonce, so the build takes that out and `src/index.css` has it
  (`vite.config.ts`; `src/build.test.ts` fails without it). Their place is `src/components/toasts.tsx`, ours, which says why it is no copy.
- **An action of a record runs in one place** (`src/logic/run.ts`), from a press of a person. A screen draws `RecordActions` or `RowActions` and adds no
  way of its own; what is asked and said is the one dialog of the page (`src/components/action-dialog.tsx`). Three rules hold for every control that writes,
  and no control has a guard of its own for them: a key that is held down presses once (`src/lib/held-keys.ts`, for the whole page), the second press of a
  double click or a double tap is never one of what has come in the place of the first (`src/lib/second-press.ts`, for the whole page; a step back, a key or a
  scroll between the two makes it a press of its own), and the button of
  a dialog that does something takes no press before the person can have read it (`useCanBeRead`).
- **A form is one component** (`src/components/form.tsx`): a new record, an edit, an action that takes values. What it asks, what an input holds of a value,
  what is wrong with it and the body that is sent are `src/logic/form.ts`, read from the document; it is sent by `write` of `src/logic/run.ts`, which
  alone makes, keeps and drops an `Idempotency-Key`. A type of field is one more case of `form-field.tsx`. `react-hook-form` holds what is typed; the check
  is our `read`, with no library of schemas. What was typed never leaves the page without a word: what no field takes any more is `LostText`.
- **A lint rule is turned off for one line** by `eslint-disable-next-line <rule> -- <reason>`. `z0/disable-needs-reason` checks that the rule and the
  reason are there; a directive with no rule name, and a rule config comment `/* eslint <rule>: off */`, are refused.
- **Variants with `cva`, class merging with `cn()`** (`src/lib/cn.ts`). Behaviour comes from Radix primitives, never from a hand-made
  focus trap, popover or listbox. Follow the shadcn version of the day for `data-slot` and refs (ref as a prop).
- **Composition over props.** A part that varies is a child (`<Card><CardHeader/></Card>`), not a ten-prop switch. A prop that is a
  flag for one caller is a sign the caller wants its own component.
- **What is drawn works.** A button or a link that leads nowhere yet is not drawn. A control of the API that no screen can run is not drawn either.
- **An icon is never guessed from a name.** An entry of the menu has the one the application names in Go, whose drawing comes with the config as the text of one path (`src/shell/picture.tsx`), or none. The set is `../lucide`, written by `scripts/icons.mjs` from `lucide-react`; `pnpm run icons` fails when that has another.
- **Accessibility by role and name first**, ARIA attributes only where no element says it. Every control has a name; focus returns to the
  trigger when a dialog closes; motion respects `prefers-reduced-motion`.

## React
- State lives where it is used; lift it only as far as two readers need. No global store.
- Server state comes through the SDK only. An effect synchronises with something outside React (a subscription, the DOM, a timer), never
  derives state or reacts to a click ("You Might Not Need an Effect").
- Keys are the record id or the name, never an index of a list that can change. An input is controlled or uncontrolled for its whole life.

## One place per concern
| Concern | Place |
|---|---|
| network, hypermedia, drafts, problems | the package `@agentum-cloud/z0-sdk` in `packages/sdk` (the only code that calls `fetch`; imports nothing of ours and no React) |
| widgets, pages and slots by name, and the resources that have a view of their own | the registry (`src/registry.ts`) |
| a rule, a condition, a formula or an input on the screen | `src/logic/words.ts` makes the parts and groups of the tree, `src/components/drawn.tsx` draws them, and no code joins them to a sentence. A shape of the grammar it does not know is shown as it is written. Each text of the catalogue stands by itself (`src/catalogue.test.ts`) |
| a table to be read on a desk and on a phone | `src/components/stacked-table.tsx`; the lines of a rule have their own, `cells.tsx` |
| what a line of a rule may read, what its box offers, and whether a condition is so | `src/logic/condition.ts`, from the page `view=rule` of the catalogue, and `src/logic/is-it-so.ts`, which asks the service and works nothing out; the table is changed by `src/logic/rule-edit.ts` alone (`e2e/offered.test.ts` holds both against a real service) |
| a line of a rule that is made from questions, and what a line needs beside it | `src/logic/questions.ts`, whose answers make lines as any others (`e2e/offered.test.ts` holds each against the judge of a real service), and `src/logic/rule-also.ts`: what it finds of who sees the record, and who may ask for a yes and give one. No line is made from the conditions of another |
| the ready-made rules, and who may write a list of people that a rule counts | `src/logic/templates.ts`, which reads the questions from the catalogue and sends the answers to the service, and `src/logic/people.ts` |
| the steps of a flow, and what is different between two | `src/logic/flow-words.ts` on the words of a rule, and `src/logic/flow-change.ts`, whose rows are drawn and judged as those of a rule |
| a flow that is changed | `src/logic/flow-edit.ts` alone changes its steps, `src/logic/flow-names.ts` says what may be read at a step, `src/logic/flow-faults.ts` what keeps it from being saved; the text is written by `rewriteFlow` of the SDK (`e2e/offered-flow.test.ts` holds what is offered against a real service) |
| how a run of a flow stands, why it stopped and what is next | `src/logic/flow-run.ts`; a code of the engine has a sentence `run.why-<code>` and a shorter one `run.brief-<code>` (`TestEveryIncidentHasASentence`) |
| what waits for this person, in the menu and on the page of the approvals | `standingOf` of `src/logic/approvals.ts`, counted by `src/logic/waiting.ts` |
| colours, radii, fonts, spacing | the theme: CSS variables (tokens) and Tailwind's names for them |
| text the person reads | the i18n catalogue (`t(key)`); English is the default; no language is written in code |
| routing, layout, menus | one router, one shell, menus from the page config |
| the config of the page | `src/config.ts` reads and validates it once |

## Layers
`sdk` < `logic` < `components` < `views` < `pages`. (A view is the screen of a resource, a list or a record; a page picks a view by its route.) The `sdk` layer is the package `@agentum-cloud/z0-sdk`: import it by that name and never by a path into
`packages/sdk`; `src/sdk.ts` only gives its symbols on as those of `@agentum-cloud/z0-ui`. A layer imports itself and the layers to its left, never one to its right. Nothing imports
`pages` but the registry. `src/shell` (the frame: sidebar, header, the person) sits above `components`: it imports them, none of them imports it,
and it does not import `pages` (it draws the `children` it is given; `app.tsx` mounts it). `src/lib`, `src/config.ts`, `src/i18n.ts`,
`src/router.ts` and `src/locales` are the base under every layer and import nothing else of ours. `src/registry.ts`
(widgets, pages and slots by name) is a place of its own: it is the one place that wires pages, so it imports them by name and a page is
reached only through it; `sdk`, `logic`, `lib` and `config` never import it. `src/app.tsx` is the root component and only `src/start.tsx`
imports it, which `src/main.tsx` (the entry, imported by nothing) calls. `src/index.ts` is the public face of the package and imported by nothing here; `src/parts.tsx` holds what is
made for it alone, the views asked for by the path of a list or a record. A name is added to the public face only with its line in `library.md`, `docs/ui.md` and `docs/stability.md`.
`src/bundle.ts`, `src/vite.ts` and `src/notices.ts` run in Node, in the build, and nothing of the interface imports them. Every file of `src` is in one of these places or in a
place named in `.dependency-cruiser.cjs` (`PLACES`) first. `src` (but for those three) and `packages/sdk` import no Node built-in and no package missing from their own `package.json`.
A source of the SDK is under `packages/sdk/src` and imports nothing outside it. dependency-cruiser enforces it, and the SDK is type-checked by
its own `tsconfig.json`, which has no DOM types.

## Forbidden in `src` and `packages/sdk` (the `z0` ESLint rules and the gate)
- a literal user-visible string (JSX text, `aria-label`, `title`, `placeholder`) outside the catalogue;
- a `<style>` element, in JSX or by `createElement`;
- `dangerouslySetInnerHTML`, `srcDoc`, `innerHTML` and `outerHTML` written, `document.write`, `setAttribute` of `srcdoc`, `style` or `on*`,
  `eval` and `new Function` (or `Function` under another name);
- a colour literal (hex, `rgb(`, `hsl(`, `oklch(`, a Tailwind `-[#...]`): use a token;
- `fetch`, `XMLHttpRequest`, `EventSource`, `WebSocket`, `WebTransport`, `sendBeacon`, `BroadcastChannel`, `postMessage` and any
  `Promise<Response>` outside `packages/sdk` (a type such as `WebSocket | null` is fine). One file is exempt from the last: `src/logic/client.ts`, which
  adds the header `Z0-Person` to each call of the SDK and hands the answer back to it as it came;
- `localStorage`, `sessionStorage`, `indexedDB`, `document.cookie`, `cookieStore`, `caches` and `navigator.storage`: a token or a record is
  never stored in the browser. Three files are exempt: `src/logic/reload.ts` (the time of the last page load to the sign-in, so that a service that
  keeps answering 401 cannot loop), `src/logic/mode.ts` (the cookies of the colour mode, which the server reads, and of the groups of the menu opened and closed, by their places and no name) and `src/logic/drafts.ts` (what was typed
  in the one form of the tab while the page is away, with no secret and no file in it, for the person who typed it alone);
- reading a field the API can mask without handling `undefined`.

## Read by the reviewer, checked by no tool
These rules have no check in the gate; the reviewer reads them, and a defect found there is a finding like any other:
- the page looks right: the reviewer opens the pictures (`sh scripts/pictures.sh <folder>`) and the running app;
- no global store, one router, one source of each concern (the table above);
- English only in code, comments and messages;
- no cast written to silence the compiler (the strict flags catch some, not all);
- a colour literal in a `.css` file (`no-colour-literal` reads TypeScript strings only). `src/theme.default.css` is written by `go generate` in
  `contrib/ui`, never by hand; `src/theme.css` keeps black and white, which the shadcn parts name;
- a user-visible string outside JSX (`document.title = '...'`, a toast message);
- a rule config comment that turns a rule off, above all `/* eslint z0/disable-needs-reason: off, z0/no-web-storage: off */`, which the
  rule that checks directives cannot see once it is off: the reviewer reads every `/* eslint ... */` comment of the diff;
- a deliberate cast or alias that hides a global from the rules: `(window.opener as Window).localStorage`, `window.Function`,
  `const g = globalThis; g.Function`.
The gate does check: the layers, unused files, exports and dependencies, strict types, the literal strings of JSX and its listed
attributes, `eval`, `forwardRef` and an index as a list key, the `z0` rules above and copy-paste.

## How an AI (or a person) writes a screen
Through the registry and the SDK only. Read `packages/sdk/README.md`, take the documents the SDK returns (`_fields`, `_controls`,
`writable`), draw them with the existing widgets, and register a new widget or page by name in the registry. Do not call the network,
do not branch on a resource name in generic code, do not add a style. A bug in a shared part is fixed in that part.

## Reuse audit
Before a component, hook or helper is written, search `src` and the shadcn registry for what could serve. The commit message or the
pull request lists each new unit as "reused X", "extended X by Y" or "new because Z". A second unit that does what an existing one does is a
defect. `jscpd` (copy-paste), `knip` (unused files, exports and dependencies) and dependency-cruiser (layers) run in the gate; a change
does not add a warning.

## Process
- Every change is tested; a new rule or check is seen failing once on a deliberate violation before it is trusted.
- A cause is fixed at the cause: no special case in a caller, no cast to silence the compiler, no `eslint-disable` without a written
  reason.
- Dependencies are pinned exact and installed from the lockfile only. A new one is requested, with its licence (MIT, ISC, Apache-2.0,
  BSD-2/3, 0BSD).
- Every TypeScript and JavaScript file carries the copyright header (`bin/headers`), but the shadcn copies, which have their licence beside them.
- English only: code, comments, messages and docs.
