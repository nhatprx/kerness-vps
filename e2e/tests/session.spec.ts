import { createServer, request } from 'node:http'
import { expect, keyOf, open, opensSocket, PASSWORD, signInAgain, statusOf, test } from './fixtures.ts'

// What a browser says when something is refused, or when a session ends.
test.use({ expected: /WebSocket connection to .* failed|blocked by CORS policy|^Console: Framing/ })

test('a reload and a second tab need no password, and one that is signed out ends in both', async ({ owner }) => {
  await owner.reload()
  await expect(owner.getByRole('heading', { name: 'Overview' })).toBeVisible()
  const second = await owner.context().newPage()
  await second.goto('/#terminal')
  await expect(second.getByText('Connected', { exact: true })).toBeVisible()
  await owner.getByRole('button', { name: 'Sign out' }).click()
  await expect(second.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await signInAgain(owner)
  // The other tab has the same session, and notices.
  await expect(second.getByRole('heading', { name: 'Terminal' })).toBeVisible()
  await second.close()
})

test('a new password keeps the tabs of this browser, with a new key, and ends every copy of the old one', async ({ owner }) => {
  const second = await owner.context().newPage()
  await second.goto('/#events')
  await expect(second.getByRole('heading', { name: 'Events' })).toBeVisible()
  const cookies = await owner.context().cookies(), old = await keyOf(owner)
  const change = async (from: string, to: string) => {
    await owner.getByRole('button', { name: 'Change password' }).click()
    await owner.getByLabel('Current password').fill(from)
    await owner.getByLabel('New password', { exact: true }).fill(to)
    await owner.getByLabel('New password again').fill(to)
    await owner.getByRole('button', { name: 'Save' }).click()
    await expect(owner.getByText('Your password is changed')).toBeVisible()
    await expect(owner.getByRole('dialog')).toHaveCount(0)
  }
  await change(PASSWORD, 'another good password')
  expect(await keyOf(owner)).not.toBe(old)
  // Longer than both take to connect again.
  await owner.waitForTimeout(5000)
  for (const page of [owner, second]) {
    await expect(page.getByRole('heading', { name: 'Sign in' })).toHaveCount(0)
    await expect(page.getByText(/^Connection to the dashboard lost/)).toHaveCount(0)
    expect(await statusOf(page, 'GET', 'me')).toBe(200)
  }
  await change('another good password', PASSWORD)
  await second.close()
  const now = await owner.context().cookies(), key = await keyOf(owner)
  await owner.context().addCookies(cookies)
  await owner.evaluate(old => localStorage.setItem('vps-key', old), old)
  expect(await statusOf(owner, 'GET', 'me')).toBe(401)
  await owner.context().addCookies(now)
  await owner.evaluate(key => localStorage.setItem('vps-key', key), key)
  expect(await statusOf(owner, 'GET', 'me')).toBe(200)
})

test('the cookie alone opens nothing, and neither does the key alone', async ({ owner }) => {
  const key = await keyOf(owner), context = owner.context(), cookies = await context.cookies()
  expect(await opensSocket(owner, 'live')).toBe(true)
  await owner.goto('about:blank')
  await owner.route('http://localhost:8787/empty', route => route.fulfill({ contentType: 'text/html', body: '' }))
  await owner.goto('/empty')
  await owner.evaluate(() => localStorage.removeItem('vps-key'))
  for (const path of ['me', 'snapshot', 'devices']) expect(await statusOf(owner, 'GET', path), path).toBe(401)
  for (const path of ['live', 'terminal']) expect(await opensSocket(owner, path), path).toBe(false)
  await context.clearCookies()
  await owner.evaluate(key => localStorage.setItem('vps-key', key), key)
  expect(await statusOf(owner, 'GET', 'me')).toBe(401)
  expect(await opensSocket(owner, 'terminal')).toBe(false)
  await context.addCookies(cookies)
  expect(await statusOf(owner, 'GET', 'me')).toBe(200)
})

// Such as a page that the owner is just writing. The browser sends it the cookie of the dashboard, because cookies do not know ports.
test('a program on another port of localhost gets the cookie, and can do nothing with it', async ({ owner }) => {
  let cookie = ''
  const other = createServer((req, res) => {
    cookie = req.headers.cookie ?? cookie
    res.setHeader('content-type', 'text/html').end('<h1>Another program</h1>')
  })
  await new Promise<void>(done => other.listen(9999, '127.0.0.1', done))
  try {
    const page = await owner.context().newPage()
    await page.goto('http://localhost:9999/')
    expect(cookie, 'this is what the key is for').toContain('vps_session=')

    // The program itself, from the same computer.
    const ask = (port: number, path: string, more: Record<string, string> = {}, method = 'GET') => new Promise<{ status: number; text: string }>((done, fail) => {
      const sent = request({ port, path, method, headers: { cookie, ...more } }, async res => done({ status: res.statusCode!, text: (await res.toArray()).join('') }))
      sent.on('upgrade', (res, socket) => { socket.destroy(); done({ status: res.statusCode!, text: '' }) })
      sent.on('error', fail).end()
    })
    for (const path of ['me', 'snapshot', 'devices', 'people', 'storage', 'settings']) expect((await ask(8787, `/api/${path}`)).status, path).toBe(401)
    expect((await ask(8787, '/api/devices', { 'x-vps-key': 'GUESSED' }, 'POST')).status).toBe(401)
    expect((await ask(8787, '/api/pool/open', {}, 'POST')).status).toBe(401)
    for (const path of ['live', 'terminal']) {
      const upgrade = { connection: 'Upgrade', upgrade: 'websocket', 'sec-websocket-version': '13', 'sec-websocket-key': 'AAAAAAAAAAAAAAAAAAAAAA==' }
      expect((await ask(8787, `/ws/${path}`, upgrade)).status, path).toBe(401)
    }
    expect(await ask(8788, '/')).toMatchObject({ status: 401, text: expect.stringContaining('Open Agent Pool from the dashboard') })

    // Its page, in the browser of the owner.
    const tried = await page.evaluate(async () => {
      const read = (path: string, init: RequestInit = {}) => fetch(`http://localhost:8787${path}`, { credentials: 'include', ...init }).then(res => `${res.status}`, () => 'refused')
      const socket = (names?: string[]) => new Promise(done => {
        const ws = new WebSocket('ws://localhost:8787/ws/terminal', names)
        ws.onopen = () => done('open')
        ws.onerror = () => done('refused')
      })
      const frame = document.body.appendChild(document.createElement('iframe'))
      frame.src = 'http://localhost:8787/'
      await new Promise(done => { frame.onload = done })
      let stored: string
      try { stored = String(frame.contentWindow!.localStorage.getItem('vps-key')) } catch { stored = 'refused' }
      return [await read('/api/me'), await read('/api/devices', { method: 'POST', body: '{"name":"evil","person":"owner"}' }), await socket(), await socket(['vps', 'vps-key.GUESSED']), stored, String(localStorage.getItem('vps-key'))]
    })
    expect(tried).toEqual(['refused', 'refused', 'refused', 'refused', 'refused', 'null'])
    await page.close()
    await open(owner, 'devices')
    await expect(owner.getByRole('row', { name: 'evil' })).toHaveCount(0)
  } finally { await new Promise(done => { other.close(done); other.closeAllConnections() }) }
})
