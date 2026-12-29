import '@xterm/xterm/css/xterm.css'
import { FitAddon } from '@xterm/addon-fit'
import { Terminal } from '@xterm/xterm'
import { ArrowLeft } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { wsUrl } from '../lib.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { Panel } from '../ui/Panel.tsx'
import { DotStatus } from '../ui/Status.tsx'

const STATES = {
  opening: { tone: 'info', text: 'Connecting' },
  open: { tone: 'success', text: 'Connected' },
  closed: { tone: 'neutral', text: 'Session closed' },
} as const

/** A long paste in parts, because the server takes at most 256 KB at once. No part ends inside a character. */
const partsOf = (text: string) => text.match(/.{1,16000}/gsu) ?? []

/** The terminal of the VPS, or of one project. */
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
    const ws = new WebSocket(wsUrl(project ? `/ws/projects/${project}/terminal` : '/ws/terminal'))
    ws.binaryType = 'arraybuffer'
    const send = (message: object) => { if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(message)) }
    const size = () => send({ t: 'size', cols: term.cols, rows: term.rows })
    let isLive = true, wasOpen = false
    ws.onopen = () => { wasOpen = true; setState('open'); size(); term.focus() }
    ws.onmessage = e => term.write(new Uint8Array(e.data as ArrayBuffer))
    // The browser does not tell why a terminal was refused. The usual reason is the limit of the server.
    const ending = () => (wasOpen ? 'The terminal session is closed.' : 'The terminal did not open. Each person can have 10 open at a time.')
    ws.onclose = () => { if (isLive) { term.write(`\r\n\x1b[33m${ending()}\x1b[0m\r\n`); setState('closed') } }
    term.onData(text => { for (const d of partsOf(text)) send({ t: 'data', d }) })
    term.onResize(size)
    const observer = new ResizeObserver(() => fit.fit())
    observer.observe(box.current!)
    return () => { isLive = false; observer.disconnect(); ws.close(); term.dispose() }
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
