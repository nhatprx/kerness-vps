import { useEffect, useRef, useState } from 'react'
import { api, openSocket } from '../lib.ts'
import type { Snapshot } from '../types.ts'
import { useToast } from '../ui/toast.tsx'

/** The server sends at least every 4 seconds. After this long without anything the connection is dead, even if it looks open. */
const MAX_SILENCE = 15_000

/** The newest snapshot, which the server sends by itself. `isOnline` is false while the connection is being made again. */
export function useLive() {
  const [snap, setSnap] = useState<Snapshot | null>(null)
  const [isOnline, setIsOnline] = useState(true)
  const toast = useToast()
  const seen = useRef<number | null | undefined>(undefined)

  useEffect(() => {
    let ws: WebSocket, silence: ReturnType<typeof setTimeout>, retry: ReturnType<typeof setTimeout>
    const end = () => {
      clearTimeout(silence)
      clearTimeout(retry)
      // Closing a dead connection can take the browser a minute, and it would be reported only then.
      ws.onclose = null
      ws.close()
    }
    const lose = () => {
      end()
      setIsOnline(false)
      retry = setTimeout(() => {
        // An expired session also closes the socket; this call then shows the login form. Not at once, because a new
        // password closes it too, a moment before the browser gets the cookie and the key of the new session.
        api('/snapshot').catch(() => {})
        connect()
      }, 3000)
    }
    const listen = () => { clearTimeout(silence); silence = setTimeout(lose, MAX_SILENCE) }
    const connect = () => {
      ws = openSocket('/ws/live')
      ws.onmessage = e => { listen(); setIsOnline(true); setSnap(JSON.parse(e.data) as Snapshot) }
      ws.onclose = lose
      listen()
    }
    connect()
    return end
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
