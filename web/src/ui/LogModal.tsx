import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../lib.ts'
import { Button } from './Button.tsx'
import { Modal } from './Modal.tsx'
import { Notice } from './Notice.tsx'

export function LogModal({ name, path, onClose }: { name: string; path: string; onClose: () => void }) {
  const [text, setText] = useState<string | null>(null)
  const [error, setError] = useState('')
  const box = useRef<HTMLPreElement>(null)
  const load = useCallback(() => api<{ text: string }>(path).then(r => { setText(r.text); setError('') }, (e: Error) => setError(e.message)), [path])
  useEffect(() => { void load() }, [load])
  useEffect(() => { if (box.current) box.current.scrollTop = box.current.scrollHeight }, [text])
  return (
    <Modal title={`Log of ${name}`} size="large" onClose={onClose} footer={<Button onClick={load}>Reload</Button>}>
      {error && <Notice tone="danger">{error}</Notice>}
      <pre ref={box} tabIndex={0} aria-label="Log text" className="h-[60dvh] overflow-auto rounded-control border border-line bg-page p-3 font-mono text-micro wrap-anywhere whitespace-pre-wrap">
        {text === null ? !error && 'Loading…' : text || 'The log is empty.'}
      </pre>
    </Modal>
  )
}
