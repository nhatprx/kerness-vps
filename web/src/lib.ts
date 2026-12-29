import { useCallback, useEffect, useRef, useState } from 'react'

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) { super(message); this.status = status }
}
export async function api<T = { ok: true }>(path: string, method = 'GET', data?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(`/api${path}`, { method, ...(data !== undefined && { headers: { 'content-type': 'application/json' }, body: JSON.stringify(data) }) })
  } catch { throw new ApiError(0, 'Connection to the dashboard lost') }
  const json = await res.json().catch(() => ({}))
  if (!res.ok) {
    // Everybody may ask for themselves, so a 403 to that means that the owner has disabled the person.
    if ((res.status === 401 && path !== '/login') || (res.status === 403 && path === '/me')) window.dispatchEvent(new Event('signed-out'))
    throw new ApiError(res.status, json.error ?? `Error ${res.status}`)
  }
  return json as T
}
/** Loads the page again when the dashboard now has another one, as after an update. Its script has a new name then. */
export async function reloadIfChanged() {
  const script = document.querySelector('script[type=module][src]')?.getAttribute('src')
  const page = await fetch('/', { cache: 'no-store' }).then(res => (res.ok ? res.text() : ''), () => '')
  if (page && script && !page.includes(script)) location.reload()
}
export const wsUrl = (path: string) => `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}${path}`

/** Loads data now and every `ms`; keeps the previous data while refreshing. */
export function usePoll<T>(path: string, ms: number) {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<string | null>(null)
  const latest = useRef(0)
  const reload = useCallback(async () => {
    const id = ++latest.current
    try {
      const d = await api<T>(path)
      if (id === latest.current) { setData(d); setError(null) }
    } catch (e) { if (id === latest.current) setError((e as Error).message) }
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
