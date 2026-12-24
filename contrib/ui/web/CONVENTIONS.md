# Conventions of `@z0/ui` and `@agentum-cloud/z0-sdk`

Binding for every change under `contrib/ui/web`. A rule that a tool can check is checked (`pnpm run web`); the rest is read by the
reviewer. A change that needs an exception writes the reason next to the code and in the pull request.

## Components
- **shadcn/ui is the component base.** A component is added from the shadcn registry into `src/components/ui/` and edited only to bind
  our tokens (a CSS variable instead of a literal, a variant name). A copy with any other local change is refused: the registry takes it
  as a prop or a variant, or the component is new and says why.
- **A registry copy that breaks a z0 rule is rewritten, not exempted.** Some shadcn components break the `z0` rules as shipped (the chart
  writes a `<style>` with `dangerouslySetInnerHTML`; the sidebar and the progress bar pass `style`). The copy is rewritten to our tokens
  (CSS variables and classes, no inline style, no raw HTML) when it is added. Only when that is impossible is a reasoned
  `eslint-disable-next-line <rule> -- <reason>` allowed: it names the rule and why, `z0/disable-needs-reason` checks that the rule and
  the reason are there (a directive with no rule name, and a rule config comment `/* eslint <rule>: off */`, are refused), and the
  pull request lists it. A config comment that turns `z0/disable-needs-reason` itself off stops that check from running: the reviewer reads for it. The lint rule `no-inline-style` is the only control of `style` (React applies `style` through the CSSOM, which the
  CSP `style-src` does not block), so nothing else will catch a copy that slips one in.
- **Variants with `cva`, class merging with `cn()`** (`src/lib/cn.ts`). Behaviour comes from Radix primitives, never from a hand-made
  focus trap, popover or listbox. Follow the shadcn version of the day for `data-slot` and refs (ref as a prop).
- **Composition over props.** A part that varies is a child (`<Card><CardHeader/></Card>`), not a ten-prop switch. A prop that is a
  flag for one caller is a sign the caller wants its own component.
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
| widgets, pages and slots by name | the registry (`src/registry.ts`) |
| colours, radii, fonts, spacing | the theme: CSS variables (tokens) and Tailwind's names for them |
| text the person reads | the i18n catalogue (`t(key)`); English is the default; no language is written in code |
| routing, layout, menus | one router, one shell, menus from the page config |
| the config of the page | `src/config.ts` reads and validates it once |

## Layers
`sdk` < `logic` < `components` < `pages`. The `sdk` layer is the package `@agentum-cloud/z0-sdk`: import it by that name and never by a path into
`packages/sdk`; `src/sdk.ts` only gives its symbols on as those of `@z0/ui`. A layer imports itself and the layers to its left, never one to its right. Nothing imports
`pages` but the registry. `src/shell` (the frame: menu, size classes, sheet) sits above `components`: it imports them, none of them imports it,
and it does not import `pages` (it draws the `children` it is given; `app.tsx` mounts it). `src/lib`, `src/config.ts`, `src/i18n.ts`,
`src/router.ts` and `src/locales` are the base under every layer and import nothing else of ours. `src/registry.ts`
(widgets, pages and slots by name) is a place of its own: it is the one place that wires pages, so it imports them by name and a page is
reached only through it; `sdk`, `logic`, `lib` and `config` never import it. `src/app.tsx` is the root component and only `src/main.tsx` (the entry, imported by nothing)
imports it. Every file of `src` is in one of these places or in a
place named in `.dependency-cruiser.cjs` (`PLACES`) first. `src` and `packages/sdk` import no Node built-in and no package missing from their own `package.json`.
A source of the SDK is under `packages/sdk/src` and imports nothing outside it. dependency-cruiser enforces it, and the SDK is type-checked by
its own `tsconfig.json`, which has no DOM types.

## Forbidden in `src` and `packages/sdk` (the `z0` ESLint rules and the gate)
- a literal user-visible string (JSX text, `aria-label`, `title`, `placeholder`) outside the catalogue;
- the `style` attribute on any JSX element, a component too (it forwards `style` to the DOM, whatever holds the value), a `style` key in
  the props given to `createElement` or `cloneElement`; a component's own prop gets another name (`look`, `variant`);
- `dangerouslySetInnerHTML`, `srcDoc`, `innerHTML` and `outerHTML` written, `document.write`, `setAttribute` of `srcdoc`, `style` or `on*`,
  `eval` and `new Function` (or `Function` under another name);
- a colour literal (hex, `rgb(`, `hsl(`, `oklch(`, a Tailwind `-[#...]`): use a token;
- `fetch`, `XMLHttpRequest`, `EventSource`, `WebSocket`, `WebTransport`, `sendBeacon`, `BroadcastChannel`, `postMessage` and any
  `Promise<Response>` outside `packages/sdk` (a type such as `WebSocket | null` is fine);
- `localStorage`, `sessionStorage`, `indexedDB`, `document.cookie`, `cookieStore`, `caches` and `navigator.storage`: a draft or a token is
  never stored in the browser;
- reading a field the API can mask without handling `undefined`.

## Read by the reviewer, checked by no tool
These rules have no check in the gate; the reviewer reads them, and a defect found there is a finding like any other:
- `prefers-reduced-motion` is respected, and focus returns to the trigger when a dialog closes;
- no global store, one router, one source of each concern (the table above);
- English only in code, comments and messages;
- no cast written to silence the compiler (the strict flags catch some, not all);
- a colour literal in a `.css` file (`no-colour-literal` reads TypeScript strings only);
- a user-visible string outside JSX (`document.title = '...'`, a toast message);
- a rule config comment that turns a rule off, above all `/* eslint z0/disable-needs-reason: off, z0/no-web-storage: off */`, which the
  rule that checks directives cannot see once it is off: the reviewer reads every `/* eslint ... */` comment of the diff;
- a deliberate cast or alias that hides a global from the rules: `(window.opener as Window).localStorage`, `window.Function`,
  `const g = globalThis; g.Function`, and `createElement('div', { style })` built from a props object held in a variable.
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
- Every TypeScript and JavaScript file carries the copyright header (`bin/headers`).
- English only: code, comments, messages and docs.
