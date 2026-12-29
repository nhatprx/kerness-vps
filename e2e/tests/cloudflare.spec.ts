import type { Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { act, expect, open, shot, sticksOut, test } from './fixtures.ts'

const LOGIN = 'https://dash.cloudflare.com/oauth2/auth'

/** There is no internet here, so this is the page where the owner allows it or not. The browser takes it for one of Cloudflare. */
async function serveLogin(page: Page, answer: string | ((address: string) => Promise<string>)) {
  const asked: URL[] = []
  await page.route(`${LOGIN}?*`, async route => {
    const address = new URL(route.request().url())
    asked.push(address)
    const back = typeof answer === 'string' ? `${address.searchParams.get('redirect_uri')}?${answer}&state=${address.searchParams.get('state')}` : await answer(address.href)
    return route.fulfill({ contentType: 'text/html', body: `<a href="${back.replaceAll('&', '&amp;')}">Go on</a>` })
  })
  return asked
}

async function setClient(page: Page, button: string, id: string) {
  await page.getByRole('button', { name: button }).click()
  await page.getByLabel('Client ID').fill(id)
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
}

test('signing in leads to Cloudflare and back into the same session', async ({ owner }) => {
  await open(owner, 'cloudflare')
  await setClient(owner, 'Use your own OAuth client', '0123456789abcdef')
  const asked = await serveLogin(owner, 'error=access_denied')
  await owner.getByRole('button', { name: 'Connect with Cloudflare' }).click()
  await owner.getByRole('link', { name: 'Go on' }).click()
  // The cookie of the session does not come along from another website, and nobody has to sign in again all the same.
  await expect(owner.getByRole('main')).toContainText('You cancelled at Cloudflare')
  expect(owner.url()).toBe('http://localhost:8787/#cloudflare')
  expect(Object.fromEntries(asked[0]!.searchParams)).toMatchObject({ client_id: '0123456789abcdef', redirect_uri: 'http://localhost:8787/cloudflare', code_challenge_method: 'S256' })
  await shot(owner, 'cloudflare-cancelled')

  // The same answer again belongs to no sign-in any more.
  await owner.goto('about:blank')
  await owner.goto(`/cloudflare?code=made-up&state=${asked[0]!.searchParams.get('state')}`)
  await expect(owner.getByRole('main')).toContainText('This sign-in is old')
  await setClient(owner, 'Change OAuth client', '')
  await expect(owner.getByLabel('API token')).toBeVisible()
})

/** What install.sh would have put on a VPS: the group of the tunnel program, the program, and the right to start it. */
function installTunnel() {
  const run = (command: string) => execFileSync('sh', ['-ec', command])
  run(`
    grep -q '^vps-control-web:' /etc/group || groupadd vps-control-web
    mkdir -p /usr/local/lib/vps-control
    touch /usr/local/lib/vps-control/cloudflared
    printf '#!/bin/sh\\necho "$*" >>/tmp/sudo\\n' >/usr/local/bin/sudo
    chmod +x /usr/local/bin/sudo`)
  return {
    actions: () => execFileSync('cat', ['/tmp/sudo'], { encoding: 'utf8' }).trim().split('\n').map(line => line.replace(/^.*systemctl /, '')),
    remove: () => run('rm -rf /usr/local/lib/vps-control /usr/local/bin/sudo /tmp/sudo'),
  }
}

test('the dashboard and the page agree about everything that Cloudflare is for', async ({ owner, vps }) => {
  const { cloudflare } = vps
  const main = owner.getByRole('main'), names = main.getByRole('table', { name: 'Names in use' })
  const program = installTunnel()
  await vps.incus.start('shop')
  await cloudflare.addRecord({ type: 'CNAME', name: 'taken.example.com', content: 'of-another-vps.cfargotunnel.com', proxied: true, comment: 'vps-control' })
  await cloudflare.addRecord({ type: 'A', name: 'www.example.com', content: '192.0.2.1', proxied: false, comment: 'A website' })

  await test.step('signing in', async () => {
    await open(owner, 'cloudflare')
    await setClient(owner, 'Use your own OAuth client', cloudflare.client)
    await serveLogin(owner, cloudflare.authorize)
    await main.getByRole('button', { name: 'Connect with Cloudflare' }).click()
    await owner.getByRole('link', { name: 'Go on' }).click()
    await expect(main.getByRole('row', { name: 'example.com' })).toContainText('Active')
    await expect(main).toContainText('Sign-in at Cloudflare')
  })

  await test.step('names of a project', async () => {
    await open(owner, 'projects')
    await act(owner, 'shop', 'Domains')
    const add = async (name: string) => {
      await owner.getByLabel('Domain', { exact: true }).fill(name)
      await owner.getByLabel('Port').fill('3000')
      await owner.getByRole('button', { name: 'Save' }).click()
    }
    const form = owner.getByRole('dialog', { name: 'Domains of shop' })
    await add('www.example.com')
    await expect(owner.getByText('www.example.com is already used for something else at Cloudflare')).toBeVisible()
    await add('shop.example.com')
    await expect(form.getByRole('listitem').filter({ hasText: 'shop.example.com' })).toContainText('Port 3000')
    await add('taken.example.com')
    await owner.getByRole('dialog', { name: 'Use taken.example.com here?' }).getByRole('button', { name: 'Use it here' }).click()
    await expect(form.getByRole('listitem').filter({ hasText: 'taken.example.com' })).toContainText('Port 3000')
    await form.getByRole('button', { name: 'Remove' }).last().click()
    await expect(form.getByRole('listitem')).toHaveCount(1)
    await form.getByRole('button', { name: 'Close' }).click()
    expect(program.actions()).toContain('restart vps-control-web.service')
  })

  await test.step('Auto-update IP', async () => {
    await open(owner, 'devices')
    await main.getByRole('button', { name: 'Auto-update IP' }).click()
    await owner.getByLabel('Domain name').fill('vps.example.com')
    await owner.getByRole('button', { name: 'Save' }).click()
    await expect(owner.getByRole('dialog')).toHaveCount(0)
    await open(owner, 'cloudflare')
    await expect(names.getByRole('row', { name: 'shop.example.com' })).toContainText('Project shop, port 3000')
    await expect(names.getByRole('row', { name: 'vps.example.com' })).toContainText('203.0.113.5')
    await main.getByRole('button', { name: 'Repair' }).click()
    await expect(owner.getByText('The domains are being repaired')).toBeVisible()
    await shot(owner, 'cloudflare-names')
    const { records, tunnels } = await cloudflare.state()
    expect(records.map(({ name }) => name).sort()).toEqual(['shop.example.com', 'vps.example.com', 'www.example.com'])
    expect(tunnels).toBe(1)
  })

  await test.step('disconnecting leaves only what is of others', async () => {
    await main.getByRole('button', { name: 'Disconnect' }).click()
    const ask = owner.getByRole('dialog', { name: 'Disconnect Cloudflare?' })
    await ask.getByLabel('The record vps.example.com').selectOption('Delete it too')
    await ask.getByLabel('Type "disconnect" to confirm').fill('disconnect')
    await ask.getByRole('button', { name: 'Disconnect' }).click()
    await expect(main.getByRole('button', { name: 'Connect with Cloudflare' })).toBeVisible()
    await expect(main).not.toContainText('example.com')
    const { records, tunnels, signIns } = await cloudflare.state()
    expect(records.map(({ name }) => name)).toEqual(['www.example.com'])
    expect({ tunnels, signIns }).toEqual({ tunnels: 0, signIns: 0 })
    expect(program.actions().at(-1)).toBe('stop vps-control-web.service')
  })

  await test.step('an API token does the same', async () => {
    await main.getByRole('button', { name: 'Use an API token instead' }).click()
    await main.getByLabel('API token').fill(await cloudflare.makeToken())
    await main.getByRole('button', { name: 'Connect', exact: true }).click()
    await expect(main.getByRole('row', { name: 'example.com' })).toContainText('Active')
    await expect(main).toContainText('API token')
    await main.getByRole('button', { name: 'Disconnect' }).click()
    await owner.getByRole('dialog').getByRole('button', { name: 'Disconnect' }).click()
    await expect(main).toContainText('Cloudflare is disconnected')
    await setClient(owner, 'Change OAuth client', '')
  })
  await vps.incus.stop()
  program.remove()
})

// What follows is hard to bring about, so the browser gets the answers of a VPS that has it.
const STATE = {
  kind: 'oauth', canSignIn: true, ownClient: '', since: Date.UTC(2026, 11, 30, 9), error: null as string | null,
  zones: [{ name: 'example.com', account: 'Home', status: 'active' }, { name: 'a-domain-with-a-very-long-name-indeed.example', account: 'An account with a long name', status: 'pending' }],
  tokenPage: 'https://dash.cloudflare.com/?to=/:account/api-tokens', userTokenPage: 'https://dash.cloudflare.com/profile/api-tokens',
}
const DOMAINS = [{ name: 'shop.example.com', project: 'shop', port: 3000 }, { name: 'docs.a-domain-with-a-very-long-name-indeed.example', site: 'docs' }, { name: 'files.example.com', storage: true }, { name: 'agents.example.com', pool: true }]

async function serveConnected(page: Page) {
  let state: typeof STATE = STATE, domains: object[] = DOMAINS
  await page.route('**/api/cloudflare', route => route.fulfill({ json: state }))
  await page.route('**/api/domains', route => route.fulfill({ json: { domains, connected: domains.length > 0, error: null } }))
  await page.route('**/api/dyndns', route => route.fulfill({ json: { name: 'vps.example.com', ip: '203.0.113.5', error: null } }))
  await page.route('**/api/cloudflare/disconnect', route => {
    state = { ...state, kind: '', since: 0, zones: [], error: null }
    domains = []
    return route.fulfill({ json: { left: 'These records stayed: shop.example.com. Remove them at https://dash.cloudflare.com/' } })
  })
  return { end: () => { state = { ...state, error: 'Cloudflare ended the connection. Connect again on the page Cloudflare. Your domains keep working' } } }
}

for (const [name, look] of Object.entries({ light: {}, dark: { colorScheme: 'dark' }, phone: { width: 360 } } as Record<string, { colorScheme?: 'dark'; width?: number }>)) {
  test(`the page Cloudflare of a connected VPS, ${name}`, async ({ owner }) => {
    if (look.colorScheme) await owner.emulateMedia({ colorScheme: look.colorScheme })
    if (look.width) await owner.setViewportSize({ width: look.width, height: 740 })
    const check = async (what: string) => {
      await shot(owner, `cloudflare-${what}-${name}`)
      expect.soft(await sticksOut(owner), what).toEqual([])
    }
    const vps = await serveConnected(owner)
    await open(owner, 'cloudflare')
    const main = owner.getByRole('main')
    await expect(main.getByRole('row', { name: 'shop.example.com' })).toContainText('Project shop, port 3000')
    await expect(main.getByRole('row', { name: 'vps.example.com' })).toContainText('Up to date')
    await check('connected')

    vps.end()
    await expect(main).toContainText('Cloudflare ended the connection')
    await check('ended')
    await main.getByRole('button', { name: 'Connect again' }).click()
    await check('sign-in')
    await main.getByRole('button', { name: 'Use an API token instead' }).click()
    await check('token')
    await main.getByRole('button', { name: 'Back' }).click()
    await main.getByRole('button', { name: 'Cancel' }).click()

    await main.getByRole('button', { name: 'Disconnect' }).click()
    const ask = owner.getByRole('dialog', { name: 'Disconnect Cloudflare?' })
    await expect(ask.getByRole('button', { name: 'Disconnect' })).toBeDisabled()
    await ask.getByLabel('Type "disconnect" to confirm').fill('disconnect')
    await check('disconnect')
    await ask.getByRole('button', { name: 'Disconnect' }).click()
    await expect(main).toContainText('These records stayed: shop.example.com')
    await expect(main.getByRole('link', { name: 'https://dash.cloudflare.com/' })).toBeVisible()
    await check('left')
  })
}

test('on a phone the address of the last page is pasted', async ({ owner }) => {
  await owner.setViewportSize({ width: 360, height: 740 })
  await owner.route('**/api/cloudflare', route => route.fulfill({ json: { ...STATE, kind: '', since: 0, zones: [] } }))
  // Only the answer decides, as this computer could come back.
  await owner.route('**/api/cloudflare/sign-in', route => route.fulfill({ json: { url: `${LOGIN}?state=abc`, returns: false } }))
  await open(owner, 'cloudflare')
  await owner.getByRole('button', { name: 'Connect with Cloudflare' }).click()
  await expect(owner.getByRole('link', { name: 'Open Cloudflare' })).toHaveAttribute('href', `${LOGIN}?state=abc`)
  await owner.getByLabel('Address of the last page').fill('http://localhost:8787/cloudflare?code=c&state=abc')
  await shot(owner, 'cloudflare-paste-phone')
  expect(await sticksOut(owner)).toEqual([])
})

test('a name of another VPS is only taken over after a question', async ({ owner, vps }) => {
  await vps.incus.start('shop')
  await serveConnected(owner)
  const sent: unknown[] = []
  await owner.route('**/api/projects/shop/domains/new.example.com', route => {
    const body = route.request().postDataJSON() as { takeOver: boolean }
    sent.push(body)
    return body.takeOver ? route.fulfill({ json: { ok: true } }) : route.fulfill({ status: 409, json: { error: 'It belongs to another VPS', otherVPS: true } })
  })
  await open(owner, 'projects')
  await act(owner, 'shop', 'Domains')
  await owner.getByLabel('Domain', { exact: true }).fill('new.example.com')
  await owner.getByLabel('Port').fill('8080')
  await shot(owner, 'domains')
  await owner.getByRole('button', { name: 'Save' }).click()
  const ask = owner.getByRole('dialog', { name: 'Use new.example.com here?' })
  await expect(ask).toBeVisible()
  await shot(owner, 'domains-other-vps')
  await ask.getByRole('button', { name: 'Use it here' }).click()
  await expect(owner.getByRole('dialog', { name: 'Domains of shop' })).toBeVisible()
  await expect(owner.getByLabel('Domain', { exact: true })).toHaveValue('')
  expect(sent).toEqual([{ port: 8080, takeOver: false }, { port: 8080, takeOver: true }])
  await vps.incus.stop()
})
