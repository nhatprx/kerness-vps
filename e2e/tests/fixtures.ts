import { test as base, chromium, expect, type BrowserContext, type Page } from '@playwright/test'
import { writeFileSync } from 'node:fs'
import { PASSWORD, Vps } from './vps.ts'

export { expect, PASSWORD }

interface Fixtures {
  /** What the browser may complain about in this file or test. */
  expected: RegExp | undefined
  /** What a browser complained about in this test. Must be empty at the end, apart from `expected`. It also sees to it that the key of the session is in no address. */
  watch: (context: BrowserContext, expected?: RegExp) => void
  /** The owner on their own computer, signed in. `page` is the same computer before that. */
  owner: Page
  /** Opens the dashboard on another computer, with a key file. */
  openWith: (keyFile: string, expected?: RegExp) => Promise<Page>
}

export const test = base.extend<Fixtures, { vps: Vps; ownVps: string }>({
  /** A file that sets this gets a VPS that no other file has used. */
  ownVps: ['', { option: true, scope: 'worker' }],
  vps: [async ({ ownVps: _ }, use) => {
    const vps = new Vps()
    try {
      await vps.start()
      await use(vps)
    } finally { await vps.stop() }
  }, { scope: 'worker', auto: true }],

  expected: [undefined, { option: true }],

  watch: async ({ expected: ofTest }, use) => {
    const problems: string[] = []
    const addresses: string[] = [], keys = new Set<string>()
    await use((context, expected = ofTest) => {
      const add = (text: string) => { if (!expected?.test(text)) problems.push(text) }
      const visit = (page: Page) => {
        page.on('websocket', socket => addresses.push(socket.url()))
        page.on('framenavigated', frame => addresses.push(frame.url()))
      }
      context.pages().forEach(visit)
      context.on('page', visit)
      context.on('request', request => {
        addresses.push(request.url(), request.headers()['referer'] ?? '')
        const key = request.headers()['x-vps-key']
        if (key) keys.add(key)
      })
      context.on('weberror', error => add(`Error: ${error.error().stack}`))
      context.on('console', message => {
        // The answers behind these are looked at below.
        if (['error', 'warning'].includes(message.type()) && !message.text().startsWith('Failed to load resource')) add(`Console: ${message.text()}`)
      })
      context.on('response', response => {
        const path = new URL(response.url()).pathname, status = response.status()
        // The API says 502 when a part of the VPS is missing, and 4xx when it refuses. A page of its own always loads.
        const isFine = path.startsWith('/api/') ? status < 500 && status !== 404 || status === 502 : status < 400
        if (!isFine) add(`${response.request().method()} ${path}: ${status}`)
      })
    })
    expect(problems, 'The browser reports no errors').toEqual([])
    const all = decodeURIComponent(addresses.join('\n'))
    expect([...keys].filter(key => all.includes(key)), 'The key of the session is in no address').toEqual([])
  },

  page: async ({ page, watch }, use) => {
    watch(page.context())
    await use(page)
  },

  owner: async ({ page }, use) => {
    await page.goto('/')
    await signInAgain(page)
    await leaveFirstRun(page)
    await use(page)
  },

  openWith: async ({ vps, watch }, use, testInfo) => {
    const ends: (() => Promise<void>)[] = []
    await use(async (keyFile, expected) => {
      const computer = await vps.addComputer(keyFile)
      ends.push(computer.stop)
      const program = testInfo.outputPath('chromium')
      writeFileSync(program, `#!/bin/sh\nexec ${computer.enter} browser "$@"\n`, { mode: 0o755 })
      const browser = await chromium.launch({ executablePath: program })
      ends.push(() => browser.close())
      const page = await browser.newPage()
      watch(page.context(), expected)
      await page.goto('/')
      return page
    })
    for (const end of ends.reverse()) await end()
  },
})

/** The id of each page and its name, as in the sidebar. Agent Pool is not on this VPS, so it is not in there: see pool.spec.ts. */
export const PAGES = {
  overview: 'Overview', instances: 'Instances', storage: 'Storage', backups: 'Backups',
  terminal: 'Terminal', docker: 'Docker', services: 'Services',
  people: 'People', devices: 'Devices', keys: 'Keys for agents', events: 'Events', cloudflare: 'Cloudflare', settings: 'Settings',
}

/** Goes to a page by its address, and waits until it shows its data or why there is none. */
export async function open(page: Page, id: string) {
  await page.evaluate(id => { location.hash = id }, id)
  await expect(page.getByRole('main').getByText('Loading…')).toHaveCount(0)
}

export const shot = (page: Page, name: string) => page.screenshot({ path: `/out/shots/${name}.png` })

/** The three ways in which a page has to look right. */
export const LOOKS: Record<string, { colorScheme?: 'dark'; width?: number }> = { light: {}, dark: { colorScheme: 'dark' }, phone: { width: 360 } }

/** Makes the browser look like that, and returns what takes a picture and sees that nothing sticks out. */
export async function lookLike(page: Page, name: string, topic: string) {
  const { colorScheme, width } = LOOKS[name]!
  if (colorScheme) await page.emulateMedia({ colorScheme })
  if (width) await page.setViewportSize({ width, height: 740 })
  return async (what: string) => {
    await shot(page, `${topic}-${what}-${name}`)
    expect.soft(await sticksOut(page), what).toEqual([])
  }
}

/** A new VPS first offers its owner an address, until one of the tests has said "later". */
export async function leaveFirstRun(page: Page) {
  const overview = page.getByRole('heading', { name: 'Overview' }), later = page.getByRole('button', { name: 'Do this later' })
  await expect(overview.or(later)).toBeVisible()
  await expect(page.getByRole('main').getByText('Loading…')).toHaveCount(0) // before that, the heading is there also when the first run comes
  if (await later.isVisible()) await later.click()
  await expect(overview).toBeVisible()
}

/** On a device of the owner. */
export const signInAgain = async (page: Page) => {
  await page.getByLabel('Password').fill(PASSWORD)
  await page.getByRole('button', { name: 'Sign in' }).click()
}

export const signIn = async (page: Page, name: string, password: string) => {
  await page.getByLabel('Name').fill(name)
  await page.getByLabel('Password').fill(password)
  await page.getByRole('button', { name: 'Sign in' }).click()
}

/** Reads the file that a link in the dashboard offers. */
export async function download(page: Page, button: string | RegExp): Promise<string> {
  const [file] = await Promise.all([page.waitForEvent('download'), page.getByRole('link', { name: button }).click()])
  const parts = await (await file.createReadStream()).toArray()
  return Buffer.concat(parts).toString()
}

/** The half of the session that is not in the cookie. */
export const keyOf = (page: Page) => page.evaluate(() => localStorage.getItem('vps-key') ?? '')

/** What the browser gets when it asks for more than the page offers. `page.request` would not go through its computer. */
export const statusOf = async (page: Page, method: string, path: string, body: object = {}) =>
  page.evaluate(async ([method, path, body, key]) => (await fetch(path, { method, headers: { 'x-vps-key': key }, ...(method !== 'GET' && { body }) })).status,
    [method, `/api/${path}`, JSON.stringify(body), await keyOf(page)] as const)

export const opensSocket = async (page: Page, path: string) => page.evaluate(([path, key]) => new Promise<boolean>(done => {
  const ws = new WebSocket(`ws://${location.host}/ws/${path}`, ['vps', `vps-key.${key}`])
  ws.onopen = () => { ws.close(); done(true) }
  ws.onerror = () => done(false)
}), [path, await keyOf(page)] as const)

export async function act(page: Page, row: string, action: string) {
  await page.getByRole('button', { name: `Actions for ${row}` }).click()
  await page.getByRole('button', { name: action, exact: true }).click()
}

/** What sticks out to the right of the window, where a phone would have to scroll sideways to see it. */
export const sticksOut = (page: Page) => page.evaluate(() => {
  const isScrolled = (e: Element) => e.scrollWidth > e.clientWidth
  const frames = [document.documentElement, ...document.querySelectorAll('main, dialog[open]')].filter(isScrolled)
  return frames.flatMap(frame => [...frame.querySelectorAll('*')]
    .filter(e => e.getBoundingClientRect().right > frame.getBoundingClientRect().left + frame.clientWidth + 1)
    .map(e => `<${e.tagName.toLowerCase()}> ${e.textContent!.trim().slice(0, 60)}`).slice(0, 5).concat(`(in ${frame.tagName.toLowerCase()})`))
})

/** What people choose at their first sign-in. */
export const OWN = 'my very own password'

/** The owner adds a person and hands over the password and the key file. */
export async function addPerson(owner: Page, name: string, rights: Record<string, string>, functions = 0) {
  await open(owner, 'people')
  await owner.getByRole('button', { name: 'Add person' }).click()
  await owner.getByLabel('Name').fill(name)
  // They only work on what is shared with them.
  await owner.getByLabel('Instances', { exact: true }).fill('0')
  await owner.getByLabel('Functions', { exact: true }).fill(String(functions))
  await shot(owner, `add-person-${name}`)
  await owner.getByRole('button', { name: 'Add', exact: true }).click()
  const handover = owner.getByRole('dialog', { name: `Temporary password of ${name}` })
  const password = (await handover.getByText(/^[A-Z2-7]{26}$/).textContent())!
  await handover.getByRole('button', { name: 'Next: key file' }).click()
  const key = await download(owner, `Download ${name}-first.conf`)
  await owner.getByRole('button', { name: 'Close' }).click()
  await share(owner, name, rights)
  await expect(owner.getByRole('row', { name })).toContainText('Temporary password')
  return { password, key }
}

/** What the dashboard offers after somebody was added: several instances at once for each right. */
async function share(owner: Page, name: string, rights: Record<string, string>) {
  const offer = owner.getByRole('dialog', { name: `Share instances with ${name}?` })
  // It comes at the moment when the key file leaves the page, which is later than when it gets closed. With nothing on the VPS that could be shared, it does not come.
  await expect(owner.locator('dialog', { hasText: `Key file of ${name}-first` })).toHaveCount(0)
  if (Object.keys(rights).length === 0 && !await offer.isVisible()) return
  await expect(offer.getByText('sees none of your instances yet')).toBeVisible()
  for (const right of new Set(Object.values(rights))) {
    await owner.getByRole('button', { name: 'Add instances' }).click()
    const pick = owner.getByRole('dialog', { name: `Share instances with ${name}`, exact: true })
    for (const [project] of Object.entries(rights).filter(([, one]) => one === right)) await pick.getByRole('checkbox', { name: project }).check()
    await pick.getByLabel('Right on all of them').selectOption(right)
    await shot(owner, `share-with-${name}`)
    await pick.getByRole('button', { name: /^Add \d/ }).click()
    await expect(pick).toBeHidden()
  }
  await owner.getByRole('dialog').getByRole('button', { name: Object.keys(rights).length > 0 ? 'Done' : 'Not now' }).click()
  await expect(owner.getByRole('dialog')).toHaveCount(0)
}

export async function firstSignIn(page: Page, name: string, temporary: string) {
  await signIn(page, name, temporary)
  await expect(page.getByRole('heading', { name: 'Choose your password' })).toBeVisible()
  expect(await statusOf(page, 'GET', 'projects'), 'before choosing a password').toBe(403)
  await shot(page, 'choose-password')
  await page.getByLabel('Temporary password').fill(temporary)
  await page.getByLabel('New password', { exact: true }).fill(OWN)
  await page.getByLabel('New password again').fill(OWN)
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { name: 'Instances' })).toBeVisible()
}
