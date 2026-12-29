import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import type { FastifyInstance } from 'fastify'
import { buildApp } from '../server/app.ts'
import { demoConfig } from '../server/config.ts'
import { Db } from '../server/db.ts'
import { DemoVm } from '../server/demo.ts'
import { Monitor } from '../server/monitor.ts'

const HOST = 'localhost:8788'
const db = new Db(':memory:')
const vm = new DemoVm()
vm.delay = 20
const monitor = new Monitor(db, vm, vm, 'demo-vps', true)
let app: FastifyInstance
let cookie = ''
const call = (method: 'GET' | 'POST' | 'PUT', url: string, payload?: object, headers: Record<string, string> = {}) =>
  app.inject({ method, url, ...(payload && { payload }), headers: { host: HOST, origin: `http://${HOST}`, cookie, ...headers } })
const idle = async () => { while (monitor.snapshot().busy) await new Promise(r => setTimeout(r, 5)) }

before(async () => {
  app = await buildApp({ config: demoConfig(), db, hv: vm, guest: vm, monitor })
  await monitor.tick()
  const res = await call('POST', '/api/login', { password: 'demo' })
  assert.equal(res.statusCode, 200)
  const set = String(res.headers['set-cookie'])
  assert.match(set, /HttpOnly/); assert.match(set, /SameSite=Strict/)
  cookie = set.split(';')[0]!
})
after(() => app.close())

test('rejects requests without a session, from other origins and for unknown hosts', async () => {
  for (const url of ['/api/snapshot', '/api/settings', '/api/containers']) assert.equal((await call('GET', url, undefined, { cookie: '' })).statusCode, 401)
  assert.equal((await call('POST', '/api/vm/power', { action: 'start' }, { cookie: '' })).statusCode, 401)
  assert.equal((await call('POST', '/api/vm/power', { action: 'shutdown' }, { origin: 'https://evil.example' })).statusCode, 403)
  assert.equal((await call('POST', '/api/vm/power', { action: 'shutdown' }, { origin: '' })).statusCode, 403)
  assert.equal((await call('GET', '/api/snapshot', undefined, { host: 'evil.example' })).statusCode, 403)
  assert.equal((await call('GET', '/api/snapshot', undefined, { host: 'pc.tail1.ts.net' })).statusCode, 200)
})

test('websockets need a session and a matching origin', async () => {
  await assert.rejects(app.injectWS('/ws/terminal', { headers: { host: HOST, origin: `http://${HOST}` } }))
  await assert.rejects(app.injectWS('/ws/terminal', { headers: { host: HOST, origin: 'https://evil.example', cookie } }))
  const ws = await app.injectWS('/ws/live', { headers: { host: HOST, origin: `http://${HOST}`, cookie } })
  ws.terminate()
})

test('destructive actions need the VM name', async () => {
  assert.equal((await call('POST', '/api/vm/power', { action: 'turnoff' })).statusCode, 400)
  assert.equal((await call('POST', '/api/vm/power', { action: 'turnoff', confirm: 'wrong' })).statusCode, 400)
  const [cp] = (await call('GET', '/api/checkpoints')).json()
  assert.equal((await call('POST', `/api/checkpoints/${cp.id}/restore`, { confirm: 'wrong' })).statusCode, 400)
  assert.equal((await call('POST', '/api/vm/power', { action: 'format' })).statusCode, 400)
})

test('power cycle, exclusive actions and offline configuration', async () => {
  assert.equal((await call('POST', '/api/vm/power', { action: 'shutdown' })).statusCode, 202)
  assert.equal((await call('POST', '/api/vm/power', { action: 'start' })).statusCode, 409)
  await idle()
  assert.equal(monitor.snapshot().vm?.state, 'Off')
  assert.equal(monitor.snapshot().guest, null)
  const cfg = { cpuCount: 4, memoryMB: 4096, dynamicMemory: false, autoStart: 'Start' }
  assert.equal((await call('PUT', '/api/vm/config', { ...cfg, cpuCount: 9999 })).statusCode, 400)
  assert.equal((await call('PUT', '/api/vm/config', cfg)).statusCode, 202)
  await idle()
  assert.equal(monitor.snapshot().vm?.cpuCount, 4)
  await call('POST', '/api/vm/power', { action: 'start' })
  await idle()
  assert.equal(monitor.snapshot().vm?.state, 'Running')
})

test('shell metacharacters in names never reach the VPS', async () => {
  for (const name of ["x'; reboot; '", '$(id)', '-a', 'a b', '../x']) {
    const before = db.events().filter(e => e.ok).length
    assert.notEqual((await call('POST', '/api/containers', { name, verb: 'stop' })).statusCode, 200)
    assert.notEqual((await call('GET', `/api/services/logs?name=${encodeURIComponent(name + '.service')}`)).statusCode, 200)
    assert.equal(db.events().filter(e => e.ok).length, before)
  }
})

test('telegram token is stored but never returned', async () => {
  const s = { cpuPercent: 80, memPercent: 80, diskPercent: 80, sustainMinutes: 5, telegramChatId: '42', sites: [] }
  const res = await call('PUT', '/api/settings', { ...s, telegramToken: '123:secretsecret' })
  assert.equal(res.statusCode, 200)
  assert.equal(res.json().hasTelegramToken, true)
  assert.ok(!res.body.includes('secretsecret') && !(await call('GET', '/api/settings')).body.includes('secretsecret'))
  assert.equal((await call('PUT', '/api/settings', { ...s, sites: ['file:///etc/passwd'] })).statusCode, 400)
  await call('PUT', '/api/settings', { ...s, telegramToken: null })
})

test('locks login after repeated failures, and logout ends the session', async () => {
  for (let i = 0; i < 5; i++) assert.equal((await call('POST', '/api/login', { password: 'nope' })).statusCode, 401)
  assert.equal((await call('POST', '/api/login', { password: 'demo' })).statusCode, 429)
  assert.equal((await call('POST', '/api/logout')).statusCode, 200)
  assert.equal((await call('GET', '/api/snapshot')).statusCode, 401)
})
