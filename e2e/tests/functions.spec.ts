import type { Page } from '@playwright/test'
import { installTunnel } from './cloudflare.ts'
import { act, addPerson, expect, firstSignIn, open, PASSWORD, shot, statusOf, test } from './fixtures.ts'

// The code of these functions really runs, see stand-ins/functions.mjs.
test.use({ ownVps: 'functions' })
test.beforeEach(({ vps }) => vps.incus.start('shop'))
test.afterEach(({ vps }) => vps.incus.stop())

const CODE = `export default async request => {
  console.log('asked for', new URL(request.url).pathname)
  return Response.json({ hello: process.env.NAME, method: request.method, text: await request.text() }, { status: 201 })
}`

async function make(page: Page, name: string, code: string, value?: string) {
  await open(page, 'instances/new')
  await page.getByRole('radio', { name: 'Function' }).check()
  await page.getByLabel('Name', { exact: true }).fill(name)
  await page.getByRole('textbox', { name: 'Code' }).fill(code)
  if (value) {
    await page.getByRole('button', { name: 'Add variable' }).click()
    await page.getByLabel('Name of the variable').fill('NAME')
    await page.getByLabel('Value of NAME').fill(value)
  }
  await page.getByRole('button', { name: 'Deploy', exact: true }).click()
  await expect(page.getByRole('table', { name: 'Deployments' })).toContainText('Live')
}

/** What the function says when somebody presses the button, with its status. */
async function call(page: Page, name: string, body?: string) {
  await open(page, `functions/${name}`)
  if (body !== undefined) {
    await page.getByLabel('Method').selectOption('POST')
    await page.getByLabel('Body').fill(body)
  }
  await page.getByLabel('Path').fill('/orders')
  await page.getByRole('button', { name: 'Call it' }).click()
  return page.getByRole('status', { name: 'Answer' })
}

test('a function is made, tried, changed, brought back and deleted', async ({ owner, vps }) => {
  await make(owner, 'hello', CODE, 'Ada')
  await shot(owner, 'function-live')
  const answer = await call(owner, 'hello', 'some text')
  await expect(answer).toContainText('201')
  await expect(answer).toContainText('{"hello":"Ada","method":"POST","text":"some text"}')
  await expect(owner.getByRole('table', { name: 'Recent runs' })).toContainText('201')
  await shot(owner, 'function-tried')
  await open(owner, 'functions/hello/output')
  await expect(owner.getByRole('main')).toContainText('asked for /orders')

  // A version that does not start says why, and callers keep the one before it.
  await open(owner, 'functions/hello/code')
  await owner.getByRole('textbox', { name: 'Code' }).fill('this is no code')
  await owner.getByRole('button', { name: 'Save and deploy' }).click()
  await open(owner, 'functions/hello/deployments')
  await expect(owner.getByText('Deployment 2 failed: The function does not start. See the log.')).toBeVisible()
  await owner.getByRole('button', { name: 'Open its log' }).click()
  await expect(owner.getByRole('dialog')).toContainText('SyntaxError')
  await owner.keyboard.press('Escape')
  await expect(await call(owner, 'hello')).toContainText('"hello":"Ada"')

  await open(owner, 'functions/hello/code')
  await owner.getByRole('textbox', { name: 'Code' }).fill('export default () => "the second"')
  await owner.getByRole('button', { name: 'Save and deploy' }).click()
  await open(owner, 'functions/hello/deployments')
  const row = (number: number) => owner.getByRole('row', { name: `Deployment ${number}` })
  await expect(row(3)).toContainText('Live')
  await expect(await call(owner, 'hello')).toContainText('the second')
  await open(owner, 'functions/hello/deployments')
  await act(owner, 'deployment 1', 'Make live')
  await owner.getByRole('dialog').getByRole('button', { name: 'Make live' }).click()
  await expect(row(4)).toContainText('Live')
  await expect(await call(owner, 'hello')).toContainText('"hello":"Ada"')

  await open(owner, 'instances')
  await expect(owner.getByRole('row', { name: 'hello' })).toContainText('Function')
  await expect(owner.getByRole('row', { name: 'hello' })).toContainText('Private')
  expect(vps.incus.functionMachines()).toHaveLength(1)
  await expect(owner.getByText(/vps-control-functions/), 'the machine behind it is no instance').toHaveCount(0)
  await act(owner, 'hello', 'Delete')
  await owner.getByLabel('Type "hello" to confirm').fill('hello')
  await owner.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(owner.getByRole('row', { name: 'hello' })).toHaveCount(0)
  expect(vps.incus.functionMachines(), 'the last function takes the machine with it').toEqual([])
})

test('a developer has functions of their own, and the owner gets them when the developer goes', async ({ owner, openWith, vps }) => {
  await make(owner, 'mine', 'export default () => "of the owner"')
  const { password, key } = await addPerson(owner, 'lan', {}, 1)
  const lan = await openWith(key, /^GET \/: 403$|WebSocket/)
  await firstSignIn(lan, 'lan', password)
  await expect(lan.getByText('mine')).toHaveCount(0)
  expect(await statusOf(lan, 'POST', 'projects', { name: 'app' })).toBe(403)
  await make(lan, 'bot', CODE, 'Lan')
  await expect(await call(lan, 'bot')).toContainText('"hello":"Lan"')
  expect(vps.incus.functionMachines(), 'each person has a machine of their own').toHaveLength(2)
  for (const [method, path, body] of [['GET', 'env'], ['GET', 'output'], ['GET', 'log?number=1'], ['POST', 'try', { path: '/' }], ['PUT', 'env', { env: {} }], ['POST', 'publish'], ['DELETE', '', { confirm: 'mine' }]] as const) {
    expect(await statusOf(lan, method, `functions/mine/${path}`.replace(/\/$/, ''), body), `${method} ${path}`).toBe(403)
  }
  expect(await statusOf(lan, 'PUT', 'functions/bot/domains/bank.example.com')).toBe(403)
  await open(lan, 'instances')
  await expect(lan.getByText('1 of your 1 functions are in use')).toBeVisible()
  await expect(lan.getByRole('button', { name: 'New instance' })).toBeDisabled()
  expect(await statusOf(lan, 'POST', 'functions', { name: 'more', config: { runtime: 'node', code: CODE } })).toBe(400)
  await shot(lan, 'member-functions')

  await open(owner, 'people')
  await act(owner, 'lan', 'Remove')
  await expect(owner.getByRole('dialog')).toContainText('Their functions (bot) stay as they are')
  await shot(owner, 'remove-person-with-functions')
  await owner.getByLabel('Type "lan" to confirm').fill('lan')
  await owner.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
  await expect(owner.getByRole('row', { name: 'lan' })).toHaveCount(0)
  // Their device went with them, so nobody answers it any more.
  await expect(statusOf(lan, 'GET', 'functions')).rejects.toThrow('Failed to fetch')
  await expect(await call(owner, 'bot')).toContainText('"hello":"Lan"')
})

test('an agent makes a function and calls it, but never publishes or deletes one', async ({ owner }) => {
  await open(owner, 'keys')
  await owner.getByRole('button', { name: 'Add key' }).click()
  await owner.getByLabel('Name').fill('claude')
  await owner.getByLabel('Your password').fill(PASSWORD)
  await owner.getByRole('button', { name: 'Add', exact: true }).click()
  const secret = (await owner.getByRole('dialog', { name: 'Key claude' }).locator('p').first().textContent())!
  const agent = (method: string, path: string, data?: object) => owner.request.fetch(path, { method, data, headers: { authorization: `Bearer ${secret}` } })
  expect(await (await agent('GET', '/agents.md')).text()).toContain('kerness POST /api/functions/hello/try')
  expect((await agent('POST', '/api/functions', { name: 'made', config: { runtime: 'node', code: CODE }, env: { NAME: 'agent' } })).status()).toBe(200)
  await expect.poll(async () => (await (await agent('GET', '/api/functions')).json()).functions.find((one: { name: string }) => one.name === 'made').live).toBe(1)
  expect(await (await agent('POST', '/api/functions/made/try', { method: 'POST', body: 'x' })).json()).toMatchObject({ status: 201, body: '{"hello":"agent","method":"POST","text":"x"}' })
  expect((await agent('POST', '/api/functions/made/publish')).status()).toBe(403)
  expect((await agent('DELETE', '/api/functions/made', { confirm: 'made' })).status()).toBe(403)
  expect(await (await agent('GET', '/api/functions/made/env')).json()).toEqual({ env: ['NAME'] })
})

test('a function gets its address with Publish, and its door closes with it', async ({ owner, vps }) => {
  const tunnel = installTunnel()
  await make(owner, 'hooks', CODE)
  expect(await statusOf(owner, 'POST', 'cloudflare/token', { token: await vps.cloudflare.makeToken() })).toBe(200)
  expect(await statusOf(owner, 'PUT', 'addresses/base', { domain: 'example.com' })).toBe(200)
  const machine = vps.incus.functionMachines().find(name => vps.incus.devicesOf(name).length > 0)!
  const doors = () => vps.incus.devicesOf(machine).filter(name => name !== 'root')
  const names = async () => (await vps.cloudflare.state()).records.map(({ name }) => name)
  await open(owner, 'functions/hooks')
  await expect(owner.getByText('Nobody can call it from the internet yet')).toBeVisible()
  expect(doors(), 'nothing is open before').toEqual([])
  expect(await names()).not.toContain('hooks.example.com')
  await owner.getByRole('region', { name: 'Publish' }).getByRole('button', { name: 'Publish' }).click()
  await expect(owner.getByText('Creating hooks.example.com')).toBeVisible()
  await expect.poll(names).toContain('hooks.example.com')
  expect(doors()).toHaveLength(1)
  await shot(owner, 'function-public')
  await act(owner, 'hooks', 'Unpublish')
  await owner.getByRole('dialog').getByRole('button', { name: 'Unpublish' }).click()
  await expect.poll(doors).toEqual([])
  await expect.poll(names).not.toContain('hooks.example.com')
  tunnel.remove()
})
