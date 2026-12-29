import { useCallback, useEffect, useRef, useState } from 'react'

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) { super(message); this.status = status }
}
export async function api<T = { ok: true }>(path: string, method = 'GET', data?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(`/api${path}`, { method, ...(data !== undefined && { headers: { 'content-type': 'application/json' }, body: JSON.stringify(data) }) })
  } catch { throw new ApiError(0, 'Mất kết nối tới dashboard') }
  const json = await res.json().catch(() => ({}))
  if (!res.ok) {
    if (res.status === 401 && path !== '/login') window.dispatchEvent(new Event('signed-out'))
    throw new ApiError(res.status, json.error ?? `Lỗi ${res.status}`)
  }
  return json as T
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

const nf = (digits: number) => new Intl.NumberFormat('vi-VN', { maximumFractionDigits: digits })
export const num = (v: number, digits = 0) => nf(digits).format(v)
export function bytes(v: number, digits = 1): string {
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++ }
  return `${num(v, i < 2 ? 0 : digits)} ${u[i]}`
}
export function duration(sec: number): string {
  const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60)
  if (d) return `${d} ngày ${h} giờ`
  if (h) return `${h} giờ ${m} phút`
  return m ? `${m} phút` : `${Math.floor(sec)} giây`
}
export const time = (ts: number) => new Date(ts).toLocaleTimeString('vi-VN', { hour: '2-digit', minute: '2-digit' })
export const dateTime = (ts: number) => new Date(ts).toLocaleString('vi-VN', { day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' })
