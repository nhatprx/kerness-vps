import { existsSync } from 'node:fs'
import { join } from 'node:path'
import { randomBytes } from 'node:crypto'
import os from 'node:os'
import Fastify, { type FastifyInstance, type FastifyReply, type FastifyRequest } from 'fastify'
import cookie from '@fastify/cookie'
import websocket from '@fastify/websocket'
import fastifyStatic from '@fastify/static'
import type { WebSocket } from 'ws'
import { ROOT, verifyPassword, type Config } from './config.ts'
import type { Db } from './db.ts'
import type { Guest, TerminalHandle, Verb } from './guest.ts'
import type { Hypervisor } from './hyperv.ts'
import { sendTelegram, type Monitor } from './monitor.ts'
import type { HistoryRange, PowerAction, Settings, SettingsView, VmConfig } from './types.ts'

const COOKIE = 'vps_session'
const SESSION_MS = 7 * 86_400_000
const MAX_FAILS = 5
const LOCK_MS = 60_000

export interface Deps { config: Config; db: Db; hv: Hypervisor; guest: Guest; monitor: Monitor }

const POWER_LABEL: Record<PowerAction, string> = { start: 'Bật VPS', shutdown: 'Tắt VPS', restart: 'Khởi động lại VPS', turnoff: 'Ngắt nguồn VPS' }
const VERB_LABEL: Record<Verb, string> = { start: 'Chạy', stop: 'Dừng', restart: 'Khởi động lại' }
const obj = (properties: Record<string, object>, required = Object.keys(properties)) => ({ type: 'object', properties, required, additionalProperties: false })
const body = (properties: Record<string, object>, required?: string[]) => ({ schema: { body: obj(properties, required) } })
const VERB = { type: 'string', enum: ['start', 'stop', 'restart'] }
const NAME = { type: 'string', minLength: 1, maxLength: 256 }

class HttpError extends Error {
  statusCode: number
  constructor(statusCode: number, message: string) { super(message); this.statusCode = statusCode }
}

export async function buildApp({ config, db, hv, guest, monitor }: Deps): Promise<FastifyInstance> {
  const app = Fastify({ bodyLimit: 64 * 1024 })
  const sessions = new Map<string, { expires: number; sockets: Set<WebSocket> }>()
  let fails = 0
  let lockedUntil = 0

  await app.register(cookie)
  await app.register(websocket, { options: { maxPayload: 256 * 1024 } })

  const validSession = (req: FastifyRequest) => {
    const token = req.cookies[COOKIE]
    const s = token ? sessions.get(token) : undefined
    if (!token || !s) return null
    if (s.expires < Date.now()) { endSession(token); return null }
    return { token, ...s }
  }
  const endSession = (token: string) => {
    for (const ws of sessions.get(token)?.sockets ?? []) ws.close(4401)
    sessions.delete(token)
  }
  const sweeper = setInterval(() => { for (const [t, s] of sessions) if (s.expires < Date.now()) endSession(t) }, 60_000)
  sweeper.unref()
  app.addHook('onClose', async () => clearInterval(sweeper))

  // The Host allowlist blocks DNS rebinding; the Origin check blocks cross-site requests and sockets.
  const hostAllowed = (host: string) => {
    const name = host.replace(/:\d+$/, '').toLowerCase()
    return name === 'localhost' || name === '127.0.0.1' || name.endsWith('.ts.net') || config.allowedHosts.includes(name)
  }
  app.addHook('onRequest', async (req, reply) => {
    reply.headers({
      'x-content-type-options': 'nosniff', 'x-frame-options': 'DENY', 'referrer-policy': 'no-referrer',
      'content-security-policy': "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
    })
    const host = req.headers.host ?? ''
    if (!hostAllowed(host)) throw new HttpError(403, 'Host không được phép')
    const isWs = req.url.startsWith('/ws/')
    if (isWs || req.method !== 'GET') {
      let origin = ''
      try { origin = new URL(req.headers.origin ?? '').host } catch { /* missing or malformed */ }
      if (origin !== host) throw new HttpError(403, 'Origin không hợp lệ')
    }
    if ((isWs || req.url.startsWith('/api/')) && req.url !== '/api/login' && !validSession(req)) throw new HttpError(401, 'Chưa đăng nhập')
    if (req.url.startsWith('/api/')) reply.header('cache-control', 'no-store')
  })
  app.setErrorHandler((err: Error & { statusCode?: number; validation?: unknown }, _req, reply) => {
    const code = err.statusCode ?? 502
    // Plain Errors are expected (VPS offline, bad name) and reach the UI; anything else is a bug worth logging.
    if (!err.statusCode && err.constructor !== Error) console.error(err)
    reply.code(code).send({ error: err.validation ? `Dữ liệu không hợp lệ: ${err.message}` : err.message })
  })

  app.post<{ Body: { password: string } }>('/api/login', body({ password: { type: 'string', maxLength: 512 } }), async (req, reply) => {
    if (Date.now() < lockedUntil) throw new HttpError(429, `Sai quá nhiều lần. Thử lại sau ${Math.ceil((lockedUntil - Date.now()) / 1000)} giây.`)
    if (!verifyPassword(req.body.password, config.passwordHash)) {
      if (++fails >= MAX_FAILS) {
        fails = 0; lockedUntil = Date.now() + LOCK_MS
        monitor.event('auth', `Khóa đăng nhập tạm thời sau ${MAX_FAILS} lần sai mật khẩu`, false)
      }
      throw new HttpError(401, 'Sai mật khẩu')
    }
    fails = 0
    const token = randomBytes(32).toString('hex')
    sessions.set(token, { expires: Date.now() + SESSION_MS, sockets: new Set() })
    monitor.event('auth', 'Đăng nhập dashboard', true)
    reply.setCookie(COOKIE, token, {
      httpOnly: true, sameSite: 'strict', path: '/', maxAge: SESSION_MS / 1000, secure: req.headers['x-forwarded-proto'] === 'https',
    })
    return { ok: true }
  })
  app.post('/api/logout', async (req, reply) => {
    endSession(req.cookies[COOKIE]!)
    reply.clearCookie(COOKIE, { path: '/' })
    return { ok: true }
  })

  app.get('/api/snapshot', async () => monitor.snapshot())
  app.get<{ Querystring: { range: HistoryRange } }>('/api/history', {
    schema: { querystring: obj({ range: { type: 'string', enum: ['1h', '24h', '7d'] } }) },
  }, async req => db.history(req.query.range))
  app.get('/api/events', async () => db.events())

  // VM operations. Destructive ones require the VM name, checked here and not only in the UI.
  const confirmed = (value: string | undefined) => { if (value !== config.vmName) throw new HttpError(400, 'Tên VPS xác nhận không khớp') }
  const launch = (reply: FastifyReply, label: string, work: () => Promise<void>, after?: { off?: boolean }) => {
    if (!monitor.runVmAction(label, work, after)) throw new HttpError(409, 'Đang có thao tác khác chạy, hãy đợi xong')
    reply.code(202)
    return { ok: true }
  }
  app.post<{ Body: { action: PowerAction; confirm?: string } }>('/api/vm/power',
    body({ action: { type: 'string', enum: Object.keys(POWER_LABEL) }, confirm: NAME }, ['action']), async (req, reply) => {
      const { action, confirm } = req.body
      if (action === 'turnoff') confirmed(confirm)
      return launch(reply, POWER_LABEL[action], () => hv.power(action), { off: action === 'shutdown' || action === 'turnoff' })
    })
  app.put<{ Body: VmConfig }>('/api/vm/config', body({
    cpuCount: { type: 'integer', minimum: 1, maximum: os.cpus().length },
    memoryMB: { type: 'integer', minimum: 512, maximum: Math.floor(os.totalmem() / 1024 ** 2), multipleOf: 2 },
    dynamicMemory: { type: 'boolean' }, autoStart: { type: 'string', enum: ['Start', 'StartIfRunning', 'Nothing'] },
  }), async (req, reply) => launch(reply, `Đổi cấu hình: ${req.body.cpuCount} vCPU, ${req.body.memoryMB} MB RAM`, () => hv.configure(req.body)))

  app.get('/api/checkpoints', async () => hv.checkpoints())
  app.post<{ Body: { name: string } }>('/api/checkpoints', body({ name: { type: 'string', minLength: 1, maxLength: 80, pattern: '\\S' } }),
    async (req, reply) => launch(reply, `Tạo checkpoint "${req.body.name}"`, () => hv.createCheckpoint(req.body.name)))
  for (const [op, label] of [['restore', 'Khôi phục'], ['delete', 'Xóa']] as const) {
    app.post<{ Params: { id: string }; Body: { confirm: string } }>(`/api/checkpoints/:id/${op}`, body({ confirm: NAME }), async (req, reply) => {
      confirmed(req.body.confirm)
      const cp = (await hv.checkpoints()).find(c => c.id === req.params.id)
      if (!cp) throw new HttpError(404, 'Không tìm thấy checkpoint')
      return op === 'restore'
        ? launch(reply, `${label} checkpoint "${cp.name}"`, () => hv.restoreCheckpoint(cp.id), { off: true })
        : launch(reply, `${label} checkpoint "${cp.name}"`, () => hv.deleteCheckpoint(cp.id))
    })
  }

  // Inside the VPS
  const logged = async (label: string, work: () => Promise<void>) => {
    try { await work(); monitor.event('action', label, true) } catch (e) {
      monitor.event('action', `${label}: ${(e as Error).message}`, false)
      throw e
    }
    return { ok: true }
  }
  type VerbBody = { Body: { name: string; verb: Verb } }
  type NameQuery = { Querystring: { name: string } }
  const nameQuery = { schema: { querystring: obj({ name: NAME }) } }
  app.get('/api/containers', async () => guest.containers(true))
  app.post<VerbBody>('/api/containers', body({ name: NAME, verb: VERB }), async req => {
    const { name, verb } = req.body
    monitor.expectContainer(name, verb === 'stop')
    return logged(`${VERB_LABEL[verb]} container ${name}`, () => guest.containerAction(name, verb))
  })
  app.get<NameQuery>('/api/containers/logs', nameQuery, async req => ({ text: await guest.containerLogs(req.query.name) }))
  app.get('/api/services', async () => guest.services())
  app.post<VerbBody>('/api/services', body({ name: NAME, verb: VERB }), async req =>
    logged(`${VERB_LABEL[req.body.verb]} service ${req.body.name}`, () => guest.serviceAction(req.body.name, req.body.verb)))
  app.get<NameQuery>('/api/services/logs', nameQuery, async req => ({ text: await guest.serviceLogs(req.query.name) }))
  app.get('/api/processes', async () => guest.processes())

  // Settings. The Telegram token is write-only.
  const settingsView = (): SettingsView => ({ ...db.settings(), hasTelegramToken: !!db.get('telegramToken'), hostKey: db.get('sshHostKey') })
  app.get('/api/settings', async () => settingsView())
  const percent = { type: 'integer', minimum: 10, maximum: 100 }
  app.put<{ Body: Settings & { telegramToken?: string | null } }>('/api/settings', body({
    cpuPercent: percent, memPercent: percent, diskPercent: percent, sustainMinutes: { type: 'integer', minimum: 1, maximum: 60 },
    telegramChatId: { type: 'string', maxLength: 64 }, sites: { type: 'array', maxItems: 50, items: { type: 'string', maxLength: 500, pattern: '^https?://[^\\s]+$' } },
    telegramToken: { anyOf: [{ type: 'null' }, { type: 'string', pattern: '^\\d+:[A-Za-z0-9_-]+$' }] },
  }, ['cpuPercent', 'memPercent', 'diskPercent', 'sustainMinutes', 'telegramChatId', 'sites']), async req => {
    const { telegramToken, ...s } = req.body
    if (s.sites.some(u => !URL.canParse(u))) throw new HttpError(400, 'Có địa chỉ web không hợp lệ')
    db.saveSettings({ ...s, sites: [...new Set(s.sites)] })
    if (telegramToken !== undefined) db.set('telegramToken', telegramToken)
    monitor.event('action', 'Lưu cài đặt', true)
    void monitor.checkSites()
    return settingsView()
  })
  app.post('/api/settings/telegram-test', async () => { await sendTelegram(db, `✅ [${config.vmName}] Tin nhắn thử từ dashboard`); return { ok: true } })
  app.post('/api/settings/forget-host-key', async () => {
    db.set('sshHostKey', null)
    monitor.event('action', 'Đặt lại SSH host key của VPS', true)
    return settingsView()
  })

  const track = (req: FastifyRequest, ws: WebSocket) => {
    const set = sessions.get(req.cookies[COOKIE]!)?.sockets
    set?.add(ws)
    ws.on('close', () => set?.delete(ws))
    ws.on('error', () => ws.close())
  }
  app.get('/ws/live', { websocket: true }, (ws, req) => {
    track(req, ws)
    const send = (s: unknown) => { if (ws.readyState === ws.OPEN) ws.send(JSON.stringify(s)) }
    send(monitor.snapshot())
    ws.on('close', monitor.subscribe(send))
  })
  app.get('/ws/terminal', { websocket: true }, (ws, req) => {
    track(req, ws)
    let term: TerminalHandle | null = null
    let opening = false
    let closed = false
    ws.on('close', () => { closed = true; term?.close(); if (term) monitor.event('action', 'Đóng terminal', true) })
    ws.on('message', async raw => {
      let m: { t?: string; d?: unknown; cols?: unknown; rows?: unknown }
      try { m = JSON.parse(String(raw)) } catch { return }
      const size = (v: unknown, max: number) => Math.min(max, Math.max(2, Math.floor(Number(v)) || 24))
      if (m.t === 'size') {
        const cols = size(m.cols, 500), rows = size(m.rows, 300)
        if (term) return term.resize(cols, rows)
        if (opening) return
        opening = true
        try {
          const opened = await guest.terminal(cols, rows, d => { if (ws.readyState === ws.OPEN) ws.send(d) }, () => ws.close(1000))
          if (closed) return opened.close()
          term = opened
          monitor.event('action', 'Mở terminal', true)
        } catch (e) {
          ws.send(Buffer.from(`\x1b[31m${(e as Error).message}\x1b[0m\r\n`))
          ws.close(1011)
        }
      } else if (m.t === 'data' && typeof m.d === 'string') term?.write(m.d)
    })
  })

  const dist = join(ROOT, 'web', 'dist')
  if (existsSync(dist)) await app.register(fastifyStatic, { root: dist })
  else app.get('/', async () => 'Chưa build giao diện. Hãy chạy: npm run build')
  return app
}
