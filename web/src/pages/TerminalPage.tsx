import '@xterm/xterm/css/xterm.css'
import { FitAddon } from '@xterm/addon-fit'
import { Terminal } from '@xterm/xterm'
import { ArrowLeft } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { openSocket } from '../lib.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { Panel } from '../ui/Panel.tsx'
import { DotStatus } from '../ui/Status.tsx'

const STATES = {
  opening: { tone: 'info', text: 'Connecting' },
  open: { tone: 'success', text: 'Connected' },
  lost: { tone: 'warning', text: 'Connection lost. Trying again' },
  closed: { tone: 'neutral', text: 'Session closed' },
} as const

/** A long paste in parts, because the server takes at most 256 KB at once. No part ends inside a character. */
const partsOf = (text: string) => text.match(/.{1,16000}/gsu) ?? []

/** How long the server keeps a terminal whose connection was lost, and how long to wait between two tries, in milliseconds. */
const KEPT = 10 * 60_000
const RETRY = 2000
/** The server says something every 30 seconds. Without that, the connection is lost, which the browser may notice much later. */
const SILENCE = 50_000
/** Tells the server that the page has not left for good. */
const LOST = 4000

const randomId = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), one => one.toString(16).padStart(2, '0')).join('')
/** How the server ends a terminal: the program has ended, it did not start, the size did not come, or it is not there any more. */
const ENDINGS = [1000, 1008, 1011, 4404]

/** The terminal of the VPS, or of one project. It goes on when the connection is lost for a while. */
export function TerminalPage({ project }: { project: string | null }) {
  const box = useRef<HTMLDivElement>(null)
  const [session, setSession] = useState(0)
  const [state, setState] = useState<keyof typeof STATES>('opening')
  useEffect(() => {
    const token = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name)
    const term = new Terminal({
      cursorBlink: true, fontSize: 14, fontFamily: token('--font-mono'), scrollback: 5000,
      theme: { background: token('--color-terminal'), foreground: token('--color-terminal-text') },
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(box.current!)
    fit.fit()
    const id = randomId()
    let ws: WebSocket
    /** How much output has arrived, so that the server goes on from there. */
    let at = 0
    let isLive = true, wasOpen = false, lostAt = 0
    let next: ReturnType<typeof setTimeout>, silence: ReturnType<typeof setTimeout>
    const send = (message: object) => { if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(message)) }
    const size = () => send({ t: 'size', cols: term.cols, rows: term.rows })
    const connect = () => {
      const mine = openSocket(`${project ? `/ws/projects/${project}/terminal` : '/ws/terminal'}?id=${id}${wasOpen ? `&at=${at}` : ''}`)
      ws = mine
      mine.binaryType = 'arraybuffer'
      let isDone = false
      const heard = () => {
        clearTimeout(silence)
        silence = setTimeout(() => { mine.close(LOST); ended() }, SILENCE)
      }
      const ended = (code?: number) => {
        if (!isLive || isDone) return
        isDone = true
        clearTimeout(silence)
        lostAt ||= Date.now()
        if (wasOpen && !ENDINGS.includes(code ?? 0) && Date.now() - lostAt < KEPT) {
          setState('lost')
          next = setTimeout(connect, RETRY)
          return
        }
        // The browser does not tell why a terminal was refused. The usual reason is the limit of the server.
        term.write(`\r\n\x1b[33m${wasOpen ? 'The terminal session is closed.' : 'The terminal did not open. Each person can have 10 open at a time.'}\x1b[0m\r\n`)
        setState('closed')
      }
      mine.onopen = () => {
        const isFirst = !wasOpen
        wasOpen = true
        lostAt = 0
        setState('open')
        heard()
        size()
        if (isFirst) term.focus()
      }
      mine.onmessage = ({ data }: MessageEvent<ArrayBuffer | string>) => {
        heard()
        if (typeof data !== 'string') {
          at += data.byteLength
          term.write(new Uint8Array(data))
          return
        }
        // After a connection that was lost. Some of the output may be gone, and then what is on the screen does not fit any more.
        const start = (JSON.parse(data) as { at: number }).at
        if (start !== at) term.reset()
        at = start
      }
      mine.onclose = e => ended(e.code)
    }
    connect()
    term.onData(text => { for (const d of partsOf(text)) send({ t: 'data', d }) })
    term.onResize(size)
    const observer = new ResizeObserver(() => fit.fit())
    observer.observe(box.current!)
    return () => { isLive = false; clearTimeout(next); clearTimeout(silence); observer.disconnect(); ws.close(); term.dispose() }
  }, [session, project])
  const { tone, text } = STATES[state]
  return (
    <Panel title={project ? `Inside project ${project}` : 'Inside the VPS'} className="min-h-80 flex-1" bodyClass="bg-terminal p-3"
      actions={<div className="flex items-center gap-3">
        <span role="status"><DotStatus tone={tone}>{text}</DotStatus></span>
        {state === 'closed' && <Button look="primary" onClick={() => { setState('opening'); setSession(n => n + 1) }}>Reconnect</Button>}
        {project && <a href="#projects" className={buttonClass()}><ArrowLeft aria-hidden size={16} />Back to Projects</a>}
      </div>}>
      <div ref={box} className="h-full" />
    </Panel>
  )
}
