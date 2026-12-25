# `@agentum-cloud/z0-ui`

A page of your own in the interface of a [z0](https://github.com/agentum-cloud/z0) app. z0 already draws every list, record and form of your app at `/app`, with
no React to write. When one screen has to be yours, a board, a counter for the front desk, you write that one in React and keep the rest: the menu, the sign-in,
the theme, the words for each thing that can go wrong.

[A page of your own](https://github.com/agentum-cloud/z0/blob/main/docs/ui.md#a-page-of-your-own) is the guide, and
[`examples/ui-page`](https://github.com/agentum-cloud/z0/tree/main/examples/ui-page) a whole app with one page.

## Install

```sh
pnpm add @agentum-cloud/z0-ui react react-dom
pnpm add -D vite tailwindcss @tailwindcss/vite @vitejs/plugin-react typescript@5 @types/react @types/react-dom
```

The package is built and tried with TypeScript 5. Take the version of the z0 release your app is built with. When you write through `useClient`, add `@agentum-cloud/z0-sdk` at the same version
for its `newDraft`. Before v1.0.0 its names may change in any release, each time with a line in the
[CHANGELOG](https://github.com/agentum-cloud/z0/blob/main/CHANGELOG.md), so keep the version pinned in your lockfile.

## Three files

```ts
// vite.config.ts
import { z0ui } from '@agentum-cloud/z0-ui/vite'
import { defineConfig } from 'vite'

export default defineConfig({ plugins: [z0ui()] })
```

```tsx
// src/main.tsx
import { start } from '@agentum-cloud/z0-ui'
import { Late } from './late'

start({ pages: { '/late': Late } })
```

```tsx
// src/late.tsx
import { Heading, Link, Notice, ProblemScreen, RecordActions, useList } from '@agentum-cloud/z0-ui'

export function Late() {
  const orders = useList('/orders?status=new&sort=created_at')
  if (orders.state === 'loading') return <Heading title="Late orders" />
  if (orders.state === 'failed') return <ProblemScreen problem={orders.problem} again={orders.again} />
  return (
    <>
      <Heading title="Late orders" />
      {orders.data.items.length === 0 && <Notice title="Nothing is late" level={2}>A new order that waits for you is shown here.</Notice>}
      <ul className="divide-y rounded-lg border bg-card">
        {orders.data.items.map((item) => (
          <li key={item.key} className="flex items-center justify-between gap-4 px-4 py-3 text-sm">
            <Link to={item.path} className="py-0.5 font-medium hover:underline">{item.name}</Link>
            <RecordActions item={item} card />
          </li>
        ))}
      </ul>
    </>
  )
}
```

`vite build` writes `dist`, and the Go program gives it to the interface with `ui.Bundle` and `ui.Page`. There is no `index.html` to write.

## What there is

| Name | What it is |
|---|---|
| `start({ pages })` | starts the interface, with the component of each page of your own by its path |
| `Heading` | the title of the page, and what stands beside it |
| `RecordList`, `RecordDetails`, `RecordForm` | a list, a record and a form, as z0 draws them, by their paths: `/orders`, `/orders/<id>` |
| `RecordActions` | what this person may do to a record now, with the questions and the answers that go with it |
| `RecordValue` | the value of a field, as z0 draws it: a record it names by its name |
| `useList(href)`, `useRecord(path)` | records to draw in your own way: `loading`, `ready` or `failed`, and kept up to date with what an action has changed |
| `useClient()` | the client of the API, for anything else ([`@agentum-cloud/z0-sdk`](https://www.npmjs.com/package/@agentum-cloud/z0-sdk)). What it writes, `useList` has after `again()` |
| `Notice`, `ProblemScreen`, `Skeleton` | nothing to show, a refusal in words, a place that is loading |
| `Button`, `Link` | a button, and a link to a page of the app |

Classes are those of [Tailwind](https://tailwindcss.com) under the names of the theme (`bg-card`, `text-muted-foreground`, `rounded-lg`), so a page follows the theme
of the app and its dark mode. No other colour has a name.

Licence: Apache-2.0. The package holds copies of parts of shadcn/ui and of the font Inter, whose licences are in `THIRD-PARTY-NOTICES.txt`.
