// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// The actions of a record and of a row, in the whole app, against the documents the example app answered (exchanges.json of the SDK).
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import golden from '../../testdata/config.golden.json'
import exchanges from '../packages/sdk/src/__fixtures__/exchanges.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'
import { navigate } from './router'

const config: UIConfig = { ...golden, menus: [{ group: '', icon: '', system: false, links: [{ path: '/orders', label: 'Orders', one: 'order' }, { path: '/customers', label: 'Customers', one: 'customer' }] }] }

const id = exchanges.record.response.body.id
type Doc = Record<string, unknown> & { _controls: Record<string, object> }
/** A recorded answer as one about the record these tests open. */
const about = (body: { id: string }): Doc => JSON.parse(JSON.stringify(body).replaceAll(body.id, id)) as Doc

const order = about(exchanges.record.response.body) // SO-1, new, version 1: pay, cancel (high impact), delete, and update and patch, which need values
const paid = { ...about(exchanges['pay-ok'].response.body), number: 'SO-1' }
const deleted = { ...about(exchanges['delete-ok'].response.body), number: 'SO-1' }
const restored = { ...about(exchanges['restore-ok'].response.body), number: 'SO-1' }
const rows = exchanges['list-page-1'].response.body

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
})
afterEach(() => {
  toast.dismiss()
  cleanup()
})

const isWrite = ({ init }: Asked) => init.method !== 'GET'
const headers = ({ init }: Asked) => new Headers(init.headers)

/** Opens the record, or another address, in an app whose writes are answered by `write`; the record reads as `read()` says. */
function open(write: (asked: Asked, n: number) => Answer | Promise<Answer>, { read = () => order, path = `/orders/${id}`, restore = true }: { read?: () => unknown; path?: string; restore?: boolean | 'unknown' } = {}) {
  window.history.replaceState(null, '', `/app${path}`)
  let n = 0
  const { transport, asked } = serve((a) => {
    if (isWrite(a)) return write(a, n++)
    if (a.path === '/catalogue.json') {
      if (restore === 'unknown') return { status: 503, body: {} }
      const operations = ['order', 'customer'].flatMap((resource) => (restore || resource === 'customer' ? ['list', 'delete', 'restore'] : ['list', 'delete']).map((name) => ({
        id: `${name}_${resource}`, resource, name, path: `/${resource}s${name === 'list' ? '' : '/{id}'}${name === 'restore' ? '/restore' : ''}`,
      })))
      return { body: { resources: [{ name: 'order' }, { name: 'customer' }], operations } }
    }
    if (a.path === '/orders') return { body: rows }
    if (a.path.startsWith('/orders/')) return { body: read() }
    return collectionOf(a.path, [{ name: 'name', type: 'string', title: true }], [])
  })
  render(<App config={config} transport={transport} />)
  return { asked, writes: () => asked.filter(isWrite).map((a) => `${a.init.method ?? ''} ${a.path.replace(id, 'ID')}`), sent: () => asked.filter(isWrite) }
}

const button = (name: string | RegExp) => screen.findByRole('button', { name })
const press = async (name: string | RegExp) => {
  const found = await button(name)
  found.focus()
  fireEvent.click(found)
  return found
}
/** Opens a menu, as the keyboard does, and takes an entry of it. */
const choose = async (menu: string, entry: string) => {
  const trigger = await button(menu)
  trigger.focus()
  fireEvent.keyDown(trigger, { key: 'Enter' })
  fireEvent.click(await screen.findByRole('menuitem', { name: entry }))
  return trigger
}
/** Presses the button of a dialog that does something, once it takes a press. */
const agree = async (name: string | RegExp) => {
  const yes = await button(name)
  await waitFor(() => { expect(yes.getAttribute('aria-disabled')).not.toBe('true') }, { timeout: 3000 })
  fireEvent.click(yes)
}
const toastOf = async (text: string) => within((await screen.findByText(text)).closest('li') ?? document.body)
const dialog = () => screen.findByRole('alertdialog')
const said = async () => (await dialog()).textContent
const settled = () => act(() => new Promise((resolve) => setTimeout(resolve, 20)))
const noDialog = () => waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })

function held() {
  let give: (answer: Answer) => void = () => undefined
  const answer = new Promise<Answer>((resolve) => {
    give = resolve
  })
  return { answer, give: (a: Answer) => { give(a) } }
}

describe('which actions a record has', () => {
  it('are those the document says enough of: what runs at once first, then what asks, for a yes or for values, and what takes it away in the menu', async () => {
    const more = { ...order, _controls: { ...order._controls, approve: { method: 'POST', href: `/orders/${id}/approve` }, note: { method: 'POST', href: `/orders/${id}/note`, type: 'application/json', fields: [{ name: 'text', type: 'string' }] }, evaluate: { method: 'POST', href: `/orders/${id}/evaluate`, type: 'application/json' }, download_file: { method: 'GET', href: `/orders/${id}/file/download` } } }
    open(() => ({ body: paid }), { read: () => more })
    const bar = (await button('Pay')).parentElement
    expect(within(bar ?? document.body).getAllByRole('button').map((b) => b.getAttribute('aria-label') ?? b.textContent)).toEqual(['Pay', 'Approve', 'More actions']) // in the order of the document
    fireEvent.keyDown(await button('More actions'), { key: 'Enter' })
    expect((await screen.findAllByRole('menuitem')).map((item) => item.textContent)).toEqual(['Cancel…', 'Note…', 'Delete…']) // (`evaluate` takes a body the document says nothing of)
  })

  it('are none for a person who may do none, and nothing is drawn of them', async () => {
    open(() => ({ body: paid }), { read: () => exchanges['masked-record'].response.body })
    await screen.findByRole('article')
    expect(within(screen.getByRole('article')).queryAllByRole('button').map((one) => one.textContent)).toEqual(['About this record'])
  })

  it('stand at the foot of a phone, the same', async () => {
    window.innerWidth = 390
    open(() => ({ body: paid }))
    const bar = (await button('Pay')).parentElement
    expect(bar?.className).toContain('sticky')
    expect(within(bar ?? document.body).getAllByRole('button').map((b) => b.getAttribute('aria-label') ?? b.textContent)).toEqual(['Pay', 'Cancel…', 'More actions'])
  })

  it('run from a press and from nothing else: no address, no hash and no step back sends one', async () => {
    const { writes } = open(() => ({ body: paid }), { path: `/orders/${id}?run=pay&action=delete#pay` })
    await button('Pay')
    act(() => {
      navigate(`/app/orders/${id}#delete`)
    })
    act(() => {
      window.history.back()
    })
    await settled()
    expect(writes()).toEqual([])
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })
})

describe('an action that runs at once', () => {
  it('sends the version the person saw and a key of its own, says that it works, passes a second press over, and is done when the service says so', async () => {
    const slow = held()
    const { sent, writes } = open(() => slow.answer)
    const pay = await press('Pay')
    await waitFor(() => { expect(writes()).toEqual(['POST /orders/ID/pay']) })
    expect([pay.textContent, pay.getAttribute('aria-disabled'), pay.hasAttribute('disabled')]).toEqual(['Working…', 'true', false])
    expect(document.activeElement).toBe(pay)
    fireEvent.click(pay)
    fireEvent.click(await button('Cancel…'))
    await settled()
    expect(writes()).toHaveLength(1)
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.queryByText(/^Done/)).toBeNull()
    const [first] = sent()
    expect(first?.init.body).toBeUndefined()
    expect(first === undefined ? [] : [headers(first).get('If-Match'), headers(first).get('Idempotency-Key')?.length]).toEqual(['"1.z0"', 36])

    slow.give({ body: paid })
    expect(await screen.findByText('Done: Pay SO-1')).toBeTruthy()
    expect(screen.getByText('Status is now “Paid”')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull() // the answer holds none
    expect(await button('Ship')).toBeTruthy() // the record is drawn from the answer
    expect(screen.queryByRole('button', { name: 'Pay' })).toBeNull()
    await waitFor(() => { expect(document.activeElement).toBe(screen.getByRole('article')) }) // and not on the action that has come in the place of the one before
  })

  it('is one too when it takes a body and no field, which the service says by an empty list, or by null as one of before did', async () => {
    for (const fields of [[], null]) {
      const { sent } = open(() => ({ body: { ...order, version: 2 } }), { read: () => ({ ...order, _controls: { activate: { method: 'POST', href: `/orders/${id}/activate`, type: 'application/json', fields } } }) })
      await press('Activate')
      expect(await screen.findByText('Done: Activate SO-1')).toBeTruthy()
      expect(sent().map((a) => [a.path, a.init.body, headers(a).get('Content-Type')])).toEqual([[`/orders/${id}/activate`, undefined, null]])
      cleanup()
      toast.dismiss()
    }
  })

  it('is not run by the second click of a double click, nor by a key that is held down', async () => {
    const { writes } = open(() => ({ body: paid }))
    const pay = await button('Pay')
    fireEvent.click(pay, { detail: 2 })
    expect(fireEvent.keyDown(pay, { key: 'Enter', repeat: true })).toBe(false) // taken from the browser, which would press the button
    expect(fireEvent.keyDown(pay, { key: 'Enter' })).toBe(true)
    await settled()
    expect(writes()).toEqual([])
  })

  it('is not run by a key that is held down on anything that is pressed; lines, letters and a scroll go on', async () => {
    open(() => ({ body: paid }), { path: '/orders' })
    const box = await screen.findByRole('searchbox')
    const text = document.createElement('textarea')
    document.body.append(text)
    const goes = (at: Element, key: string) => fireEvent.keyDown(at, { key, repeat: true })
    expect([goes(box, 'Enter'), goes(await button('Status'), ' '), goes(await button('Status'), 'Enter'), goes(text, 'Escape')]).toEqual([false, false, false, false]) // (a held Enter sends a form again and again too)
    for (const beside of [{ ctrlKey: true }, { metaKey: true }]) expect(fireEvent.keyDown(text, { key: 'Enter', repeat: true, ...beside })).toBe(false) // (which make no line, and send a form)
    expect([goes(text, 'Enter'), goes(text, ' '), goes(box, ' '), goes(document.body, ' '), goes(await button('Status'), 'ArrowDown')]).toEqual([true, true, true, true, true])
    text.remove()
  })

  it('goes on when the person goes to another page, and is said there', async () => {
    const slow = held()
    open(() => slow.answer)
    await press('Pay')
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Main menu' })).getByRole('link', { name: 'Customers' }))
    slow.give({ body: paid })
    expect(await screen.findByText('Done: Pay SO-1')).toBeTruthy()
    expect(window.location.pathname).toBe('/app/customers')
  })
})

describe('a secret that an action makes anew', () => {
  it('is shown each time, also when the answer of the time before is still on the screen', async () => {
    const more = { ...order, _controls: { ...order._controls, regenerate: { method: 'POST', href: `/orders/${id}/regenerate` } } }
    let version = 1
    open(() => ({ body: { ...more, version: ++version, secret: `secret-${String(version)}` } }), { read: () => ({ ...more, version }) })
    for (const secret of ['secret-2', 'secret-3']) {
      await press('Regenerate')
      const shown = await screen.findByRole('alertdialog', { name: 'Keep this now: SO-1' })
      expect(within(shown).getByLabelText<HTMLInputElement>('Secret').value).toBe(secret)
      fireEvent.click(within(shown).getByRole('button', { name: 'I have kept it' }))
      await noDialog()
    }
  })
})

describe('an action that asks first', () => {
  it('says what will happen in the words of the application, where it has some, and in no others', async () => {
    open(() => ({ body: paid }), { read: () => ({ ...order, _controls: { ...order._controls, cancel: { ...order._controls.cancel, description: 'The customer is told, and the goods go back.' } } }) })
    await press('Cancel…')
    expect(await said()).toContain('The customer is told, and the goods go back.')
    expect(await said()).not.toContain('This has a large effect')
  })

  it('names the record and what will happen, has the focus on the button that does nothing, and does nothing until it is answered', async () => {
    const { writes } = open(() => ({ body: { ...paid, status: 'cancelled' } }))
    const cancel = await press('Cancel…')
    const text = await said()
    expect(text).toContain('Cancel SO-1?')
    expect(text).toContain('This has a large effect. Be sure before you go on.')
    expect(text).not.toMatch(/high impact|the app/i) // the words of the schema, and not of the person
    expect(text).toContain('It changes “Status”, which is “New” now.')
    // two buttons that begin with "Cancel" would be a trap: the one that does nothing has another word
    expect(within(await dialog()).getAllByRole('button').map((b) => b.textContent)).toEqual(['Go back', 'Cancel SO-1'])
    expect(document.activeElement?.textContent).toBe('Go back')
    fireEvent.keyDown(await dialog(), { key: 'Escape' })
    await noDialog()
    await waitFor(() => { expect(document.activeElement).toBe(cancel) })
    expect(writes()).toEqual([])

    await press('Cancel…')
    await agree('Cancel SO-1')
    expect(await screen.findByText('Status is now “Cancelled”')).toBeTruthy()
    expect(writes()).toEqual(['POST /orders/ID/cancel'])
  })

  it('takes no yes before the person can have read the question, and shows that it is not ready', async () => {
    const { writes } = open(() => ({ body: { ...paid, status: 'cancelled' } }))
    await press('Cancel…')
    const yes = await button('Cancel SO-1')
    expect(yes.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(yes) // the second tap of a double tap, which was for the button that asks
    await settled()
    expect(writes()).toEqual([])
    expect(await said()).toContain('Cancel SO-1?') // still asked
    await agree('Cancel SO-1')
    expect(await screen.findByText('Done: Cancel SO-1')).toBeTruthy()
    expect(writes()).toEqual(['POST /orders/ID/cancel'])
  })

  it('is a delete too, which offers a restore when the answer has one, and not otherwise', async () => {
    const { sent, writes } = open((a) => ({ body: a.init.method === 'DELETE' ? deleted : restored }))
    await choose('More actions', 'Delete…')
    expect(within(await dialog()).getAllByRole('button').map((b) => b.textContent)).toEqual(['Cancel', 'Delete SO-1'])
    expect(document.activeElement?.textContent).toBe('Cancel')
    const text = await said()
    await waitFor(() => { expect(screen.getByRole('alertdialog').textContent).toContain('“Restore” can bring it back') })
    expect(text).not.toContain('belong to it') // no record names an order
    await agree('Delete SO-1')
    const told = await toastOf('SO-1 is deleted')
    expect(told.getByRole('button', { name: 'Close' })).toBeTruthy() // (it waits for the person: a keyboard takes its time to come there)
    expect(screen.getByText('This record is deleted')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Undo' })).toBeNull() // a restore of the record alone is no undo of a delete that took others with it
    fireEvent.click(told.getByRole('button', { name: 'Restore' }))
    const back = await toastOf('SO-1 is restored')
    expect(writes()).toEqual(['DELETE /orders/ID', 'POST /orders/ID/restore'])
    expect(sent().map((a) => headers(a).get('If-Match'))).toEqual(['"1.z0"', '"2.z0"'])
    expect(await button('Pay')).toBeTruthy()
    expect(back.queryByRole('button', { name: 'Restore' })).toBeNull()
  })

  it('says of a delete that what belongs to the record may go too and does not come back, where the document names a list of the record', async () => {
    open(() => ({ body: deleted }), { read: () => about(exchanges['customer-created'].response.body) })
    await choose('More actions', 'Delete…')
    await waitFor(() => { expect(screen.getByRole('alertdialog').textContent).toContain('What belongs to it may be deleted with it, and a restore does not bring that back.') })
  })

  it('says of an erase that it is for good, and the page of the record then says that it is gone', async () => {
    const { writes } = open(() => ({ status: 204, body: undefined }), { read: () => deleted })
    await choose('More actions', 'Erase…')
    expect(await said()).toContain('It is removed for good, with its files. Nobody can bring it back.')
    await agree('Erase SO-1')
    expect(await screen.findByRole('heading', { level: 1, name: 'This record is not here any more' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Go to Orders' }).getAttribute('href')).toBe('/app/orders')
    expect(await screen.findByText('SO-1 is erased for good')).toBeTruthy()
    expect(writes()).toEqual(['POST /orders/ID/erase'])
  })

  it('is not asked on another page: the back button takes the question away', async () => {
    open(() => ({ body: deleted }))
    await press('Cancel…')
    await dialog()
    act(() => {
      navigate('/app/customers')
    })
    await noDialog()
  })
})

describe('when somebody changed the record first', () => {
  it('says what is different, and offers the action on the record as it is now, never sending it by itself', async () => {
    const changed = { ...restored, total: 99, contact: undefined }
    let now: Doc = order
    const { sent, writes } = open((_, n) => {
      if (n > 0) return { body: { ...paid, version: 4 } }
      now = changed
      return problemOf(412, 'Precondition Failed', 'the record changed since the If-Match version; fetch it again', 'precondition_failed')
    }, { read: () => now })
    await press('Pay')
    const text = await said()
    expect(text).toContain('SO-1 has changed since you last saw it')
    expect(text).toContain('“Pay” was not done')
    const facts = within(await dialog())
    expect(facts.getAllByRole('term').map((e) => e.textContent)).toEqual(['Total', 'Contact'])
    expect(facts.getAllByRole('definition').map((e) => e.textContent)).toEqual(['before:10', 'now:99', 'before:ada@example.com', 'now:nothing'])
    expect(document.activeElement?.textContent).toBe('Close')
    await settled()
    expect(writes()).toHaveLength(1)
    expect(within(screen.getByRole('article', { hidden: true })).getByText('99')).toBeTruthy() // the page behind it is the record of now

    await agree('Pay SO-1')
    expect(await screen.findByText('Done: Pay SO-1')).toBeTruthy()
    const [one, two] = sent().map(headers)
    expect([one?.get('If-Match'), two?.get('If-Match')]).toEqual(['"1.z0"', '"3.z0"'])
    expect(one?.get('Idempotency-Key')).not.toBe(two?.get('Idempotency-Key'))
  })

  it('asks again on the new record when the action asks, and says so when it is not offered any more', async () => {
    let now: Doc = order
    const { writes } = open(() => {
      now = { ...order, version: 3, _controls: restored._controls }
      return problemOf(412, 'Precondition Failed', 'x', 'precondition_failed')
    }, { read: () => now })
    await press('Cancel…')
    await agree('Cancel SO-1')
    await screen.findByText('Nothing that you can see is different.')
    await agree('Cancel SO-1')
    expect(await said()).toContain('Cancel SO-1?')
    expect(writes()).toHaveLength(1)
    cleanup()

    now = order
    open(() => {
      now = paid
      return problemOf(412, 'Precondition Failed', 'x', 'precondition_failed')
    }, { read: () => now })
    await press('Pay')
    expect(await said()).toContain('The record does not offer “Pay” any more.')
    expect(within(await dialog()).getAllByRole('button').map((b) => b.textContent)).toEqual(['Close'])
  })
})

describe('when nobody knows whether it was done', () => {
  const lost: readonly (readonly [string, () => Answer])[] = [
    ['the commit was lost', () => problemOf(503, 'Service Unavailable', 'x', 'outcome_unknown')],
    ['the connection was cut', () => { throw new TypeError('Failed to fetch') }],
    ['a gateway answered', () => ({ status: 502, body: 'Bad Gateway' })],
  ]
  for (const [name, answer] of lost) {
    it(`says so, reads the record again and says what it is now, and tries again with the same key: ${name}`, async () => {
      let now: Doc = order
      const { sent } = open((_, n) => {
        if (n > 0) return { body: paid }
        now = paid // it was done, and the answer did not come
        return answer()
      }, { read: () => now })
      await press('Pay')
      const text = await said()
      expect(text).toContain('We do not know whether it was done')
      expect(text).not.toMatch(/Not done|failed/)
      const facts = within(await dialog())
      expect(facts.getAllByRole('term')[0]?.textContent).toBe('Status')
      expect(facts.getAllByRole('definition').slice(0, 2).map((e) => e.textContent)).toEqual(['before:New', 'now:Paid'])
      expect(screen.queryByText(/^Done/)).toBeNull()
      await agree('Try again')
      expect(await screen.findByText('Done: Pay SO-1')).toBeTruthy()
      const [one, two] = sent().map(headers)
      expect([two?.get('If-Match'), two?.get('Idempotency-Key')]).toEqual([one?.get('If-Match'), one?.get('Idempotency-Key')])
    })
  }

  it('says that the record is as it was, or that it cannot be read either', async () => {
    open(() => problemOf(503, 'Service Unavailable', 'x', 'outcome_unknown'))
    await press('Pay')
    expect(await said()).toContain('it is as it was, so far')
    cleanup()
    let down = false
    open(() => {
      down = true
      throw new TypeError('Failed to fetch')
    }, { read: () => { if (down) throw new TypeError('Failed to fetch'); return order } })
    await press('Pay')
    expect(await said()).toContain('The record could not be read either. Check the connection.')
  })

  it('says that it was written since when it was, though in nothing that this person can see', async () => {
    let now: Doc = order
    open(() => {
      now = { ...order, version: 2 }
      return problemOf(503, 'Service Unavailable', 'x', 'outcome_unknown')
    }, { read: () => now })
    await press('Pay')
    const text = await said()
    expect(text).toContain('it was written since, in nothing that you can see')
    expect(text).not.toContain('as it was')
  })

  it('still says so when "try again" finds the session ended: that says nothing of the press before', async () => {
    let down = false
    open((_, n) => {
      if (n > 0) return problemOf(401, 'Unauthorized', 'x', 'unauthorized')
      down = true
      throw new TypeError('Failed to fetch')
    }, { read: () => { if (down) throw new TypeError('Failed to fetch'); return order } })
    await press('Pay')
    await agree('Try again')
    expect(await screen.findByText(/Your session has ended/)).toBeTruthy()
    const text = await said()
    expect(text).toContain('We do not know whether it was done')
    expect(text).not.toContain('Not done')
  })

  it('still says so, and keeps the key, for every refusal that was made before the service looked for the key; one it made afterwards is told in its words', async () => {
    const answers = [
      () => { throw new TypeError('Failed to fetch') },
      () => problemOf(429, 'Too Many Requests', 'x', 'unreadable'),
      () => problemOf(403, 'Forbidden', 'x', 'insufficient_scope'),
      () => problemOf(409, 'Conflict', 'x', 'contention'),
      () => problemOf(422, 'Unprocessable Entity', 'the month is closed', 'hook_refused'),
    ]
    const { sent } = open((_, n) => answers[n]?.() ?? { body: paid })
    await press('Pay')
    for (const n of [1, 2, 3]) {
      expect(await said(), String(n)).toContain('We do not know whether it was done')
      await agree('Try again')
      await waitFor(() => { expect(sent()).toHaveLength(n + 1) })
    }
    expect(await said()).toContain('We do not know whether it was done')
    await agree('Try again')
    expect(await screen.findByText('the month is closed')).toBeTruthy()
    expect(await said()).toContain('Not done: Pay SO-1')
    expect(new Set(sent().map((a) => headers(a).get('Idempotency-Key'))).size).toBe(1)
  })

  it('leads to the login when "try again" asks for a newer sign-in, though the record could be read', async () => {
    let now: Doc = order
    open((_, n) => {
      if (n > 0) return { status: 401, body: { status: 401, title: 'Unauthorized', code: 'insufficient_user_authentication', max_age: 300 }, headers: { 'WWW-Authenticate': 'Bearer error="insufficient_user_authentication", max_age="300"' } }
      now = { ...order, version: 2 }
      return problemOf(503, 'Service Unavailable', 'x', 'outcome_unknown')
    }, { read: () => now })
    await press('Pay')
    await agree('Try again')
    expect(await screen.findByRole('link', { name: 'Sign in again' })).toBeTruthy()
    expect(await said()).toContain('We do not know whether it was done')
    expect(await said()).not.toContain('Nothing has been done')
  })
})

describe('an action whose route takes no key', () => {
  const once = (more: object = {}): Doc => ({ ...order, _controls: { ...order._controls, reset_factors: { method: 'POST', href: `/orders/${id}/reset_factors`, high_impact: true, idempotent: false, headers: { 'If-Match': '"1.z0"' }, ...more } } })
  const lost: readonly (readonly [string, () => Answer])[] = [
    ['the commit was lost', () => problemOf(503, 'Service Unavailable', 'x', 'outcome_unknown')],
    ['the connection was cut', () => { throw new TypeError('Failed to fetch') }],
    ['a gateway answered', () => ({ status: 502, body: 'Bad Gateway' })],
    ['something in front of the service refused, with no code of the service', () => ({ status: 429, body: { error: 'slow down' } })],
    ['the same with a request it says is bad', () => ({ status: 400, body: { status: 400, title: 'Bad Request' } })],
    ['the time ran out', () => problemOf(408, 'Request Timeout', 'x', 'request_timeout')],
  ]
  const ask = async () => {
    await choose('More actions', 'Reset factors…')
    await agree('Reset factors SO-1')
  }

  it('offers a fresh sign-in for a challenge alone and keeps a write without a key uncertain', async () => {
    const { writes } = open(() => ({ status: 401, body: '', headers: { 'WWW-Authenticate': 'Bearer error="insufficient_user_authentication", max_age="0"' } }), { read: () => once() })
    await ask()
    await screen.findByRole('link', { name: 'Sign in again' })
    expect(await said()).toContain('We do not know whether it was done')
    expect(await said()).not.toContain('Nothing has been done')
    expect(within(await dialog()).queryByRole('button', { name: 'Try again' })).toBeNull()
    expect(writes()).toHaveLength(1)
  })

  it('is sent with none, and an answer with nothing in it is a "done" about a record that is still here, as it is now', async () => {
    let now = once()
    const { sent } = open(() => {
      now = { ...once(), status: 'paid', version: 2 }
      return { status: 204, body: undefined }
    }, { read: () => now })
    await ask()
    expect(await screen.findByText('Done: Reset factors SO-1')).toBeTruthy()
    expect(sent().map((a) => headers(a).get('Idempotency-Key'))).toEqual([null])
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('SO-1')
    expect(within(screen.getByRole('article')).getByText('Paid')).toBeTruthy()
  })

  for (const [name, answer] of lost) {
    it(`says that nobody knows, shows the record as it is now, and has no button that sends it again: ${name}`, async () => {
      let now = once()
      const { writes } = open(() => {
        now = { ...once(), status: 'paid', version: 2 }
        return answer()
      }, { read: () => now })
      await ask()
      await screen.findByText('We do not know whether it was done')
      expect(await said()).not.toMatch(/once at most|safe to|Not done/)
      expect(await said()).toContain('Look at it before you ask for it again: it may be done twice.')
      expect(within(await dialog()).getAllByRole('definition').slice(0, 2).map((e) => e.textContent)).toEqual(['before:New', 'now:Paid'])
      expect(within(await dialog()).getAllByRole('button').map((b) => b.textContent)).toEqual(['Close'])
      expect(writes()).toEqual(['POST /orders/ID/reset_factors'])
    })
  }

  it('is the same with values: what was typed stays in sight, and the button that sent it is gone', async () => {
    const { sent } = open(() => { throw new TypeError('Failed to fetch') }, { read: () => once({ type: 'application/json', fields: [{ name: 'why', type: 'string', required: true }] }) })
    await choose('More actions', 'Reset factors…')
    const box = await screen.findByRole('dialog')
    fireEvent.change(within(box).getByRole('textbox', { name: 'Why' }), { target: { value: 'lost phone' } })
    await agree('Reset factors SO-1')
    await screen.findByText('We do not know whether it was done')
    expect(box.textContent).not.toMatch(/once at most|safe to|Press/)
    expect(within(box).queryByRole('button', { name: 'Reset factors SO-1' })).toBeNull()
    expect(within(box).getByRole('textbox', { name: 'Why' })).toHaveProperty('value', 'lost phone')
    fireEvent.keyDown(within(box).getByRole('textbox', { name: 'Why' }), { key: 'Enter', ctrlKey: true })
    await settled()
    expect(sent().map((a) => headers(a).get('Idempotency-Key'))).toEqual([null])
  })
})

describe('when the service refuses', () => {
  const refusal = async (answer: Answer, read?: () => unknown) => {
    const { writes } = open(() => answer, read === undefined ? {} : { read })
    await choose('More actions', 'Delete…')
    await agree(/^Delete (SO-1|Ada)$/)
    await waitFor(() => { expect(screen.queryByText(/^Not done/)).toBeTruthy() })
    await settled()
    expect(writes()).toHaveLength(1)
    return dialog()
  }

  it('says that other records name it, with the way to them', async () => {
    const customer = about(exchanges['customer-created'].response.body)
    const box = await refusal(exchanges['delete-referenced'].response, () => customer)
    expect(box.textContent).toContain('Not done: Delete Ada')
    expect(box.textContent).toContain('Other records still name this one.')
    fireEvent.click(within(box).getByRole('link', { name: 'Orders' }))
    expect(window.location.pathname + window.location.search).toBe(`/app/orders?customer_id=${id}`)
    await noDialog()
  })

  it('says the rule that refused in words, the scope that is missing, and who can help', async () => {
    const forbidden = { status: 403, title: 'Forbidden', code: 'forbidden', detail: 'a policy refused the request', decision: 'orders', row: 'needs-two-approvals' }
    expect((await refusal({ status: 403, body: forbidden })).textContent).toContain('You may not do this now. Ask the person who runs the app if you need it.The rule that says so: Needs two approvals')
    cleanup()
    // the title of the row, in the language of whoever wrote it, with what nobody would see of it
    expect((await refusal({ status: 403, body: { ...forbidden, row_title: 'Hóa đơn trên 500\u200b cần hai người' } })).textContent).toContain('The rule that says so: Hóa đơn trên 500⟨U+200B⟩ cần hai người')
    cleanup()
    expect((await refusal({ status: 403, body: { status: 403, title: 'Forbidden', code: 'insufficient_scope', scope: 'orders:delete' } })).textContent).toContain('What your sign-in lacks: orders:delete')
  })

  it('says why the last owner stays, that a record is gone, and the words of a rule of the app as they are', async () => {
    expect((await refusal(problemOf(409, 'Conflict', 'x', 'last_owner'))).textContent).toContain('This is the last owner who can sign in')
    cleanup()
    expect((await refusal(problemOf(404, 'Not Found', 'x', 'not_found'))).textContent).toContain('The record is not here any more')
    expect(screen.getByRole('heading', { level: 1, hidden: true }).textContent).toBe('This record is not here any more')
    cleanup()
    const box = await refusal(problemOf(422, 'Unprocessable Entity', '<b>a posted invoice</b> cannot be deleted', 'hook_refused'))
    expect(box.textContent).toContain('<b>a posted invoice</b> cannot be deleted')
    expect(within(box).queryByRole('button', { name: 'Try again' })).toBeNull()
  })

  it('offers to ask again when nothing was done for want of time', async () => {
    for (const answer of [problemOf(409, 'Conflict', 'x', 'contention'), problemOf(503, 'Service Unavailable', 'x', 'timeout')]) {
      expect(within(await refusal(answer)).getByRole('button', { name: 'Try again' })).toBeTruthy()
      cleanup()
    }
  })

  it('leads to the login when the session has ended or is not enough, says that nothing was done, and asks nothing by itself', async () => {
    const ended = await refusal(problemOf(401, 'Unauthorized', 'x', 'unauthorized'))
    expect(ended.textContent).toContain('Your session has ended')
    expect(within(ended).getByRole('link', { name: 'Sign in' }).getAttribute('href')).toBe(`/app/orders/${id}`)
    cleanup()
    const weak = await refusal({ status: 401, body: { status: 401, title: 'Unauthorized', code: 'insufficient_user_authentication', acr_values: 'mfa' }, headers: { 'WWW-Authenticate': 'Bearer error="insufficient_user_authentication", acr_values="mfa"' } })
    expect(weak.textContent).toContain('Nothing has been done.')
    expect(within(weak).getByRole('link', { name: 'Sign in again' }).getAttribute('href')).toBe(`/login?return=${encodeURIComponent(`/app/orders/${id}`)}&acr_values=mfa`)
  })

  it('offers the requested second factor when only the challenge says to sign in again', async () => {
    const { writes } = open(() => ({ status: 401, body: '', headers: { 'WWW-Authenticate': 'Bearer error="insufficient_user_authentication", acr_values="mfa", max_age="0"' } }))
    await press('Pay')
    const box = await dialog()
    expect(box.textContent).toContain('We do not know whether it was done')
    expect(box.textContent).not.toContain('Nothing has been done')
    expect(writes()).toHaveLength(1)
    expect(within(box).getByRole('link', { name: 'Sign in again' }).getAttribute('href')).toBe(`/login?return=${encodeURIComponent(`/app/orders/${id}`)}&acr_values=mfa`)
  })

  for (const answer of [
    { status: 303, body: '', headers: { Location: '/login' } },
    { status: 200, body: '<html></html>', headers: { 'Content-Type': 'text/html' } },
  ] as const) {
    it(`offers sign-in without claiming that a ${String(answer.status)} from a gateway proves the write was refused`, async () => {
      const { writes } = open(() => answer)
      await press('Pay')
      expect(await said()).toContain('We do not know whether it was done')
      expect(await said()).not.toContain('Nothing has been done')
      expect(within(await dialog()).getByRole('link', { name: 'Sign in' }).getAttribute('href')).toBe(`/app/orders/${id}`)
      await settled()
      expect(writes()).toHaveLength(1)
    })
  }

  it('keeps a record in sight when something in front of the service answers a 404 of its own', async () => {
    let lost = false
    open(() => {
      lost = true
      return { status: 404, body: 'Not Found' }
    }, { read: () => { if (lost) throw new TypeError('Failed to fetch'); return order } })
    await press('Pay')
    expect(await said()).toContain('We do not know whether it was done') // (it says nothing of the write either: it may have passed it on)
    expect(screen.getByRole('heading', { level: 1, hidden: true }).textContent).toBe('SO-1')
    cleanup()

    let read: () => Answer = () => ({ body: order }) // and the same of the read after an answer that was lost
    window.history.replaceState(null, '', `/app/orders/${id}`)
    const { transport } = serve((a) => {
      if (!isWrite(a)) return a.path.startsWith('/orders/') ? read() : collectionOf(a.path, [], [])
      read = () => ({ status: 404, body: 'Not Found' })
      return problemOf(503, 'Service Unavailable', 'x', 'outcome_unknown')
    })
    render(<App config={config} transport={transport} />)
    await press('Pay')
    expect(await said()).toContain('The record could not be read either.')
    expect(screen.getByRole('heading', { level: 1, hidden: true }).textContent).toBe('SO-1')
  })
})

describe('when somebody else has signed in since the page was opened', () => {
  const another = problemOf(401, 'Unauthorized', 'the session is not that of the person this page was given to', 'another_person')

  it('names the person of the page with every call, a read and a write', async () => {
    const { asked } = open(() => ({ body: paid }))
    await press('Pay')
    await screen.findByText('Done: Pay SO-1')
    expect(asked.length).toBeGreaterThan(2)
    expect(new Set(asked.map((a) => headers(a).get('Z0-Person')))).toEqual(new Set([golden.user.mark]))
  })

  it('says that nothing was done and why, with the way to the page of who is signed in now: from a button and from a question that was open', async () => {
    for (const ask of [() => press('Pay'), async () => { await press('Cancel…'); await agree('Cancel SO-1') }]) {
      const { writes } = open(() => another)
      await ask()
      const text = await screen.findByText(/^Not done/).then(said)
      expect(text).toContain('Somebody else has signed in')
      expect(text).not.toContain('Your session has ended')
      expect(within(await dialog()).getByRole('link', { name: 'Load the page again' }).getAttribute('href')).toBe(`/app/orders/${id}`)
      expect(writes()).toHaveLength(1)
      cleanup()
    }
  })
})

describe('the rows of a list', () => {
  const row = (n: number) => screen.getAllByRole('row')[n] ?? document.body

  it('have the same actions in a menu, which run with the version of the row and draw it from the answer, in its place', async () => {
    const second = rows._items[1]
    const { sent } = open((a) => ({ body: { ...(a.init.method === 'DELETE' ? deleted : paid), id: second?.id, number: 'SO-2', _links: second?._links } }), { path: '/orders' })
    await choose('Actions: SO-2', 'Pay')
    expect(await screen.findByText('Done: Pay SO-2')).toBeTruthy()
    expect(sent().map((a) => [a.path, headers(a).get('If-Match')])).toEqual([[`/orders/${String(second?.id)}/pay`, '"1.z0"']])
    expect(within(row(2)).getByText('Paid')).toBeTruthy()
    expect(within(row(1)).getByText('New')).toBeTruthy()

    await choose('Actions: SO-2', 'Delete…')
    await agree('Delete SO-2')
    expect(await screen.findByText('SO-2 is deleted')).toBeTruthy()
    expect(within(row(2)).getByText('Deleted')).toBeTruthy() // where it was: the row after it is not under the pointer
    expect(within(row(2)).getByRole('link', { name: 'SO-2' })).toBeTruthy()
    fireEvent.keyDown(await button('Actions: SO-2'), { key: 'Enter' })
    expect((await screen.findAllByRole('menuitem')).map((item) => item.textContent)).toEqual(['Restore', 'Erase…'])
  })

  it('say what was done of each record: a second message about one takes the place of its first, and of no other', async () => {
    open((a) => {
      const of = rows._items.find((item) => a.path.includes(item.id))
      return { body: { ...(a.init.method === 'DELETE' ? deleted : paid), id: of?.id, number: of?.['number'], _links: of?._links } }
    }, { path: '/orders' })
    await choose('Actions: SO-1', 'Pay')
    await screen.findByText('Done: Pay SO-1')
    await choose('Actions: SO-2', 'Pay')
    await screen.findByText('Done: Pay SO-2')
    expect(screen.getByText('Done: Pay SO-1')).toBeTruthy()
    await choose('Actions: SO-2', 'Delete…')
    await agree('Delete SO-2')
    await screen.findByText('SO-2 is deleted')
    await waitFor(() => { expect(screen.queryByText('Done: Pay SO-2')).toBeNull() })
    expect(screen.getByText('Done: Pay SO-1')).toBeTruthy()
  })

  it('leave one “Restore” to put away, that of the last record that was deleted', async () => {
    open((a) => {
      const of = rows._items.find((item) => a.path.includes(item.id))
      return { body: { ...deleted, id: of?.id, number: of?.['number'], _links: of?._links } }
    }, { path: '/orders' })
    for (const name of ['SO-1', 'SO-2']) {
      await choose(`Actions: ${name}`, 'Delete…')
      await agree(`Delete ${name}`)
      await screen.findByText(`${name} is deleted`)
    }
    await waitFor(() => { expect(screen.queryByText('SO-1 is deleted')).toBeNull() })
    expect(screen.getByText('SO-2 is deleted')).toBeTruthy()
  })

  it('run nothing from a key that is held down, which opens the menu and stops there', async () => {
    const { writes } = open(() => ({ body: paid }), { path: '/orders' })
    const menu = await button('Actions: SO-1')
    menu.focus()
    fireEvent.keyDown(menu, { key: 'Enter' })
    const pay = await screen.findByRole('menuitem', { name: 'Pay' })
    for (const key of ['Enter', ' ']) fireEvent.keyDown(pay, { key, repeat: true })
    await settled()
    expect(writes()).toEqual([])
    expect(screen.getByRole('menuitem', { name: 'Pay' })).toBeTruthy()
  })

  it('tell the answer about one record after the question about another, which stays: its yes is never the yes of something else', async () => {
    const [slow, slower] = [held(), held()]
    const [, second] = rows._items
    const { writes } = open((a) => (a.path.includes(String(second?.id)) ? slow.answer : slower.answer), { path: '/orders', read: () => { throw new TypeError('Failed to fetch') } })
    await choose('Actions: SO-2', 'Pay')
    await choose('Actions: SO-1', 'Delete…')
    expect(await said()).toContain('Delete SO-1?')
    slow.give(problemOf(412, 'Precondition Failed', 'x', 'precondition_failed'))
    await settled()
    expect(await said()).toContain('Delete SO-1?')
    fireEvent.click(await button('Cancel'))
    await waitFor(async () => { expect(await said()).toContain('SO-2 has changed since you last saw it') })
    expect(writes()).toHaveLength(1)
    fireEvent.click(await button('Close'))
    await noDialog()

    // and it is not lost when the person leaves the question by the back button
    await choose('Actions: SO-1', 'Pay')
    await choose('Actions: SO-2', 'Delete…')
    slower.give(problemOf(412, 'Precondition Failed', 'x', 'precondition_failed'))
    await settled()
    act(() => {
      navigate('/app/customers')
    })
    await waitFor(async () => { expect(await said()).toContain('SO-1 has changed since you last saw it') })
  })

  it('tell two answers one after the other, the first to come first', async () => {
    const answers = [held(), held()] as const
    const [first] = rows._items
    open((a) => answers[a.path.includes(String(first?.id)) ? 0 : 1].answer, { path: '/orders', read: () => { throw new TypeError('Failed to fetch') } })
    await choose('Actions: SO-1', 'Pay')
    await choose('Actions: SO-2', 'Pay')
    answers[1].give(problemOf(412, 'Precondition Failed', 'x', 'precondition_failed'))
    await waitFor(async () => { expect(await said()).toContain('SO-2 has changed') })
    answers[0].give(problemOf(412, 'Precondition Failed', 'x', 'precondition_failed'))
    await settled()
    expect(await said()).toContain('SO-2 has changed') // the one that is being read stays
    fireEvent.click(await button('Close'))
    await waitFor(async () => { expect(await said()).toContain('SO-1 has changed') })
  })

  it('show what was done on the record to who goes back to them, before the list is read again', async () => {
    const [first] = rows._items
    const slow = held()
    let back = false
    window.history.replaceState(null, '', '/app/orders')
    const { transport } = serve((a) => {
      if (isWrite(a)) return { body: { ...paid, id: first?.id, _links: first?._links } }
      if (a.path === '/orders') return back ? slow.answer : { body: rows }
      return a.path.startsWith('/orders/') ? { body: { ...order, id: first?.id, _links: first?._links } } : collectionOf(a.path, [], [])
    })
    render(<App config={config} transport={transport} />)
    fireEvent.click(await screen.findByRole('link', { name: 'SO-1' }))
    await press('Pay')
    await screen.findByText('Done: Pay SO-1')
    back = true
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Where you are' })).getByRole('link', { name: 'Orders' }))
    expect(within(row(1)).getByText('Paid')).toBeTruthy()
  })
})

describe('the restore declaration', () => {
  it.each([false, 'unknown'] as const)('makes no promise of Restore when it is %s', async (restore) => {
    const { asked } = open(() => ({ body: deleted }), { restore })
    await choose('More actions', 'Delete…')
    expect(await said()).not.toMatch(/restore/i)
    expect(asked.some((call) => call.path === '/catalogue.json')).toBe(true)
  })
})

describe('key management', () => {
  const path = `/api_keys/${id}`
  const fields = [{ name: 'name', type: 'string', title: true }, { name: 'status', type: 'string', options: ['active', 'pending'] }]
  const show = (at: string, values: object = {}) => {
    window.history.replaceState(null, '', `/app${at}`)
    const key = { id, version: 1, name: 'Reader', _links: { self: { href: path }, uses: { href: `/uses?key_id=${id}` } }, ...values }
    const { transport, asked } = serve((a) => {
      if (a.path === '/api_keys') return collectionOf(a.path, fields, [key])
      if (a.path === path) return { body: { ...key, _fields: fields, _controls: { delete: { method: 'DELETE', href: path } } } }
      return collectionOf(a.path, [], [])
    })
    const keys = { path: '/api_keys', label: 'Credentials', one: 'credential', resource: 'api_key' }
    render(<App config={{ ...config, release: 'v0.11.0', menus: [{ group: '', icon: '', system: true, links: [keys] }] }} transport={transport} />)
    return asked
  }
  const removed = { deleted_at: '2026-12-01T12:00:00Z' }

  it.each([
    ['active', 'Revoked. This key can no longer be used.'],
    ['pending', 'This key was never usable.'],
  ])('explains a deleted %s key without showing its stored status as current', async (status, message) => {
    show(path, { ...removed, status })
    expect((await screen.findByRole('note')).textContent).toContain(message)
    expect(document.querySelector('dl')?.textContent).not.toMatch(/Active|Pending/)
  })

  it('does not infer whether a masked key was activated', async () => {
    show(path, removed)
    expect((await screen.findByRole('note')).textContent).not.toMatch(/Revoked|never usable/)
    expect(screen.queryByText('Status')).toBeNull()
  })

  it.each([['active', 'Revoked'], ['pending', 'Never usable']])('shows the deletion in a retained %s row', async (status, label) => {
    show('/api_keys', { ...removed, status })
    const row = (await screen.findByRole('link', { name: 'Reader' })).closest('tr')
    expect(row?.textContent).toContain(label)
    expect(row?.textContent).not.toMatch(/Active|Pending/)
  })

  it('says when access ends, keeps the related warning and offers no recovery', async () => {
    show(path, { status: 'active' })
    await choose('More actions', 'Delete…')
    const text = await said()
    expect(text).toContain('Anyone using this key will lose access through it on their next request. You cannot restore it.')
    expect(text).toContain('What belongs to it may be deleted with it.')
    expect(text).not.toContain('“Restore”')
  })

  it.each(['/api_keys', '/api_keys/new'])('links %s to the installed guide and makes no key', async (at) => {
    const asked = show(at)
    const link = await screen.findByRole('link', { name: 'Making a key' })
    expect(link.getAttribute('href')).toBe('https://github.com/agentum-cloud/z0/blob/v0.11.0/docs/identity.md#making-a-key')
    expect(document.body.textContent).toContain('You can manage existing keys here. To create a key, use the API with a direct sign-in from the last 10 minutes. Permissions still apply.')
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(asked.filter(isWrite)).toEqual([])
  })
})

describe('Uncertain writes', () => {
  it('retains uncertainty after an empty HTML response', async () => {
    const { writes } = open(() => ({ status: 200, body: '', headers: { 'Content-Type': 'text/html' } }))
    await press('Pay')
    await settled()
    expect(writes()).toHaveLength(1)
    expect(screen.queryByText('Done: Pay SO-1')).toBeNull()
    expect(document.body.textContent).toContain('We do not know whether it was done')
  })
  it('guards a retry when an open question is older than a day', async () => {
    const { writes } = open(() => problemOf(503, 'Service Unavailable', 'x', 'outcome_unknown'))
    await press('Pay')
    expect(await said()).toContain('We do not know whether it was done')
    const readTime = Date.now
    try {
      Date.now = () => readTime() + 25 * 3600 * 1000
      await agree('Try again')
      await settled()
      expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
      expect(writes()).toHaveLength(1)
    } finally {
      Date.now = readTime
    }
  })
})
