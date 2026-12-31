import nodeConsole from 'node:console'
import { cleanup } from '@testing-library/react'
import { afterEach, beforeEach, expect, vi } from 'vitest'
import { closeServer, FakeSocket } from './server.ts'

// happy-dom has no popovers. Their content is always there, so a test can click an action without opening its menu.
HTMLElement.prototype.showPopover ??= () => {}
HTMLElement.prototype.hidePopover ??= () => {}

// Between two tests, a request that comes late would go to a real address otherwise, and count as a mistake of the next one.
globalThis.fetch = () => new Promise(() => {})
globalThis.WebSocket = FakeSocket as unknown as typeof WebSocket

const complaints: string[] = []
beforeEach(() => {
  location.hash = ''
  sessionStorage.clear()
  localStorage.clear()
  vi.stubGlobal('isSecureContext', true) // as at http://localhost. happy-dom does not know it
  const complain = (...args: unknown[]) => {
    const text = args.map(String).join(' ')
    // The page of Agent Pool is in a frame. happy-dom does not load it, which is right, but it says so each time.
    if (!text.includes('Iframe page loading is disabled')) complaints.push(text)
  }
  // happy-dom writes to the console of Node.js, and everything else to the one of vitest.
  for (const one of [console, nodeConsole]) for (const level of ['error', 'warn'] as const) vi.spyOn(one, level).mockImplementation(complain)
})
/** What React or a page writes to the console is a mistake, and so is a request that the test did not expect. */
afterEach(() => {
  cleanup()
  const all = [...complaints.splice(0), ...closeServer()]
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  expect(all).toEqual([])
})
