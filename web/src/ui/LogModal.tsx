import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api } from '../lib.ts'
import { Button } from './Button.tsx'
import { Modal } from './Modal.tsx'
import { Notice } from './Notice.tsx'

const LIVE = 2000 // milliseconds between two looks at a log that grows

/** A log that somebody can read. While `isLive`, it is asked for again and again. */
function useLog(path: string, isLive: boolean) {
  const [text, setText] = useState<string | null>(null)
  const [error, setError] = useState('')
  const load = useCallback(() => api<{ text: string }>(path).then(r => { setText(r.text); setError('') }, (e: Error) => setError(e.message)), [path])
  useEffect(() => {
    let isOver = false
    let next: ReturnType<typeof setTimeout>
    const loop = async () => { await load(); if (isLive && !isOver) next = setTimeout(loop, LIVE) }
    void loop()
    return () => { isOver = true; clearTimeout(next) }
  }, [load, isLive])
  return { text, error, load }
}

function LogText({ text, error, className }: { text: string | null; error: string; className: string }) {
  const box = useRef<HTMLPreElement>(null)
  /** Whoever scrolled up to read something stays there. */
  const isAtEnd = useRef(true)
  useLayoutEffect(() => { if (box.current && isAtEnd.current) box.current.scrollTop = box.current.scrollHeight }, [text])
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      <pre ref={box} tabIndex={0} aria-label="Log text" onScroll={({ currentTarget: at }) => { isAtEnd.current = at.scrollHeight - at.scrollTop - at.clientHeight < 24 }}
        className={`overflow-auto bg-page p-3 font-mono text-micro wrap-anywhere whitespace-pre-wrap ${className}`}>
        {text === null ? !error && 'Loading…' : text || 'The log is empty.'}
      </pre>
    </>
  )
}

export function LogModal({ name, path, isLive = false, onClose }: { name: string; path: string; isLive?: boolean; onClose: () => void }) {
  const { load, ...log } = useLog(path, isLive)
  return (
    <Modal title={`Log of ${name}`} size="large" onClose={onClose} footer={<Button onClick={load}>Reload</Button>}>
      <LogText {...log} className="h-[60dvh] rounded-control border border-line" />
    </Modal>
  )
}

/** The log of something that goes on right now, on a page. */
export function LiveLog({ path }: { path: string }) {
  const { text, error } = useLog(path, true)
  return <LogText text={text} error={error} className="h-72" />
}
