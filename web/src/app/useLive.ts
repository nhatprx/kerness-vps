import { useEffect, useRef, useState } from 'react'
import { api, wsUrl } from '../lib.ts'
import type { Snapshot } from '../types.ts'
import { useToast } from '../ui/toast.tsx'

/** The newest snapshot, which the server sends by itself. `isOnline` is false while the connection is being made again. */
export function useLive() {
  const [snap, setSnap] = useState<Snapshot | null>(null)
  const [isOnline, setIsOnline] = useState(true)
  const toast = useToast()
  const seen = useRef<number | null | undefined>(undefined)

  useEffect(() => {
    let ws: WebSocket, retry: ReturnType<typeof setTimeout>, stop = false
    const connect = () => {
      ws = new WebSocket(wsUrl('/ws/live'))
      ws.onmessage = e => { setIsOnline(true); setSnap(JSON.parse(e.data) as Snapshot) }
      ws.onclose = () => {
        if (stop) return
        setIsOnline(false)
        // An expired session also closes the socket; this call then shows the login form.
        api('/snapshot').catch(() => {})
        retry = setTimeout(connect, 3000)
      }
    }
    connect()
    return () => { stop = true; clearTimeout(retry); ws.close() }
  }, [])

  // Announces outcomes that arrive after the first snapshot; earlier events are already in the log.
  const event = snap?.lastEvent
  useEffect(() => {
    if (!snap) return
    const isNew = seen.current !== undefined && event && event.id !== seen.current
    seen.current = event?.id ?? null
    // The page that asked for a failed action has shown the reason itself.
    const isSaidElsewhere = event?.kind === 'auth' || (event?.kind === 'action' && !event.ok) || /^(Opened|Closed) terminal/.test(event?.message ?? '')
    if (isNew && !isSaidElsewhere) toast(event.message, !event.ok)
  }, [event?.id, !snap])

  return { snap, isOnline }
}
