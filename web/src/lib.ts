import { useCallback, useEffect, useRef, useState } from 'react'

export class ApiError extends Error {
  status: number
  /** What else came with the error. */
  body: Record<string, unknown>
  constructor(status: number, message: string, body: Record<string, unknown> = {}) { super(message); this.status = status; this.body = body }
}
/** Longer than the slowest answer of the server, which waits up to 90 seconds for the host computer. */
const GET_TIMEOUT = 100_000

/** What the browser keeps for this address. Where it forbids that, this page keeps it until it is closed. */
const kept = new Map<string, string>()
export function recall(name: string): string | null {
  try { return kept.get(name) ?? localStorage.getItem(name) } catch { return null }
}
export function remember(name: string, value: string | null) {
  kept.delete(name)
  try {
    if (value === null) localStorage.removeItem(name)
    else localStorage.setItem(name, value)
  } catch { if (value !== null) kept.set(name, value) }
}

/** The second half of the session. Every program on localhost gets the cookie, because cookies do not know ports. This one stays at this address. */
export const KEY = 'vps-key'
/** Done when the sign-in or the new password that was just sent has its answer. */
let newSession: Promise<unknown> = Promise.resolve()

/** What still has to be done before there is a session, only at the addresses on the internet. */
export interface NextStep { next: 'code' | 'setup'; ticket: string }
/** `recovery` comes once, after the setup of the second step. */
interface Started { key?: string; next?: NextStep['next']; ticket?: string; recovery?: string[] }

/** Signs in, or changes the password. Both make a new session, unless the answer names a next step. */
export function startSession(path: '/login' | '/login/code' | '/me/password', method: 'POST' | 'PUT', data: object) {
  const work = api<Started>(path, method, data).then(answer => { if (answer.key !== undefined) remember(KEY, answer.key); return answer })
  newSession = work.catch(() => {})
  return work
}
export const nextStep = ({ next, ticket }: Started): NextStep | null => (next && ticket !== undefined ? { next, ticket } : null)
const isSignIn = (path: string) => path.split('/')[1] === 'login'

export async function api<T = { ok: true }>(path: string, method = 'GET', data?: unknown): Promise<T> {
  for (let key = recall(KEY); ;) {
    try { return await ask<T>(path, method, data, key) } catch (e) {
      const { status } = e as ApiError
      if (status === 401 && !isSignIn(path)) {
        if (path !== '/me/password') await newSession
        // Sent with a session that a new password has ended since, here or in another tab. The server did nothing, so it can be sent again.
        const now = recall(KEY)
        if (now !== null && now !== key) { key = now; continue }
        // Refused, so nothing needs it any more. The newer one of another tab stays.
        remember(KEY, null)
      }
      // Everybody may ask for themselves, so a 403 to that means that the owner has disabled the person.
      if ((status === 401 && !isSignIn(path)) || (status === 403 && path === '/me')) window.dispatchEvent(new Event('signed-out'))
      throw e
    }
  }
}

async function ask<T>(path: string, method: string, data: unknown, key: string | null): Promise<T> {
  const lost = () => new ApiError(0, 'Connection to the dashboard lost')
  let res: Response
  try {
    // A change has no limit: the server would go on with it, and it would only look as if it had failed.
    const limit = method === 'GET' && { signal: AbortSignal.timeout(GET_TIMEOUT) }
    const isFile = data instanceof Blob
    const headers = { ...(key !== null && { 'x-vps-key': key }), ...(data !== undefined && { 'content-type': isFile ? 'application/octet-stream' : 'application/json' }) }
    res = await fetch(`/api${path}`, { method, headers, ...limit, ...(data !== undefined && { body: isFile ? data : JSON.stringify(data) }) })
  } catch { throw lost() }
  // Something in between can answer with a page instead of JSON. Any other error means that only a part has arrived.
  const json = await res.json().catch((e: Error) => { if (e.name === 'SyntaxError') return {}; throw lost() })
  if (!res.ok) throw new ApiError(res.status, json.error ?? `Error ${res.status}`, json)
  return json as T
}
/** Loads the page again when the dashboard now has another one, as after an update. Its script has a new name then. */
export async function reloadIfChanged() {
  const script = document.querySelector('script[type=module][src]')?.getAttribute('src')
  const page = await fetch('/', { cache: 'no-store' }).then(res => (res.ok ? res.text() : ''), () => '')
  if (page && script && !page.includes(script)) location.reload()
}
/** A socket cannot send a header, so the key goes as the name of a protocol. In the address it would end up in logs. */
export const openSocket = (path: string) =>
  new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}${path}`, ['vps', `vps-key.${recall(KEY) ?? ''}`])

/** Loads data now and every `ms`; keeps the previous data while refreshing, but not that of another path. */
export function usePoll<T>(path: string, ms: number) {
  const [last, setLast] = useState<{ path: string; data: T | null; error: string | null }>({ path, data: null, error: null })
  const { data, error } = last.path === path ? last : { data: null, error: null }
  const latest = useRef(0)
  const reload = useCallback(async () => {
    const id = ++latest.current
    try {
      const d = await api<T>(path)
      if (id === latest.current) setLast({ path, data: d, error: null })
    } catch (e) {
      if (id === latest.current) setLast(old => ({ path, data: old.path === path ? old.data : null, error: (e as Error).message }))
    }
  }, [path])
  useEffect(() => {
    let stop = false
    let t: ReturnType<typeof setTimeout>
    const loop = async () => { await reload(); if (!stop) t = setTimeout(loop, ms) }
    void loop()
    return () => { stop = true; clearTimeout(t); latest.current++ }
  }, [reload, ms])
  return { data, error, reload }
}

const nf = (digits: number) => new Intl.NumberFormat('en-GB', { maximumFractionDigits: digits })
export const num = (v: number, digits = 0) => nf(digits).format(v)
export function bytes(v: number, digits = 1): string {
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++ }
  return `${num(v, i < 2 ? 0 : digits)} ${u[i]}`
}
const count = (n: number, unit: string) => `${n} ${unit}${n === 1 ? '' : 's'}`
export function duration(sec: number): string {
  const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60)
  if (d) return `${count(d, 'day')} ${count(h, 'hour')}`
  if (h) return `${count(h, 'hour')} ${count(m, 'minute')}`
  return m ? count(m, 'minute') : count(Math.floor(sec), 'second')
}
export const time = (ts: number) => new Date(ts).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })
export const dateTime = (ts: number) => new Date(ts).toLocaleString('en-GB', { day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' })
