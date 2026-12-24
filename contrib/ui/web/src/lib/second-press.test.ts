// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { passSecondPressOver } from './second-press'

let stop: () => void = () => undefined
const pressed: string[] = []
const [save, pay] = ['save', 'pay'].map((name) => {
  const button = document.createElement('button')
  button.append(document.createElement('span'))
  button.addEventListener('click', () => pressed.push(name))
  return button
})

/** A click at a time and a place; `detail` 0 is one a key makes. */
function click(at: number, on: Element | undefined | null, { x = 100, detail = 1 } = {}): void {
  const event = new MouseEvent('click', { bubbles: true, cancelable: true, clientX: x, clientY: 100, detail })
  vi.spyOn(event, 'timeStamp', 'get').mockReturnValue(at)
  on?.dispatchEvent(event)
}

beforeEach(() => {
  document.body.append(...[save, pay].filter((one) => one !== undefined))
  pressed.length = 0
  stop = passSecondPressOver(document)
})
afterEach(() => {
  stop()
})

it('the second press of a double tap is not one of what has come in the place of the first, and no third is either', () => {
  click(1000, save?.firstElementChild)
  click(1150, pay)
  click(1400, pay)
  click(1850, pay, { detail: 2 }) // a slow double click, as the browser knows it
  expect(pressed).toEqual(['save'])
  click(2200, pay)
  expect(pressed).toEqual(['save', 'pay'])
})

it('the click a label gives its input is no second press', () => {
  const [label, input] = [document.createElement('label'), document.createElement('input')]
  input.type = 'checkbox'
  label.append('x', input)
  document.body.append(label)
  click(5000, label)
  expect(input.checked).toBe(true)
  label.remove()
})

it('any other press goes on: of the same control, at another place, by a key', () => {
  click(1000, save?.firstElementChild)
  click(1100, save)
  click(1200, pay, { x: 160 })
  click(1300, save, { x: 160, detail: 0 })
  expect(pressed).toEqual(['save', 'save', 'pay', 'save'])
})
