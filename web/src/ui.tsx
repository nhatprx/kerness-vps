import { createContext, useContext, useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { api } from './lib.ts'

export type Tone = 'good' | 'warning' | 'critical' | 'idle'
const ICON: Record<Tone, string> = { good: '●', warning: '▲', critical: '✕', idle: '○' }
export const Status = ({ tone, children }: { tone: Tone; children: ReactNode }) =>
  <span className="status"><span className={`mark ${tone}`} aria-hidden="true">{ICON[tone]}</span>{children}</span>

export const Notice = ({ tone, children }: { tone: 'warning' | 'critical'; children: ReactNode }) =>
  <div className={`notice ${tone}`} role="status"><span className={`mark ${tone}`} aria-hidden="true">{ICON[tone]}</span><div>{children}</div></div>

export const Toasts = createContext<(message: string, ok: boolean) => void>(() => {})
export const useToast = () => useContext(Toasts)

/** Runs an API call, reporting failures as a toast. Resolves to true on success. */
export function useAction() {
  const toast = useToast()
  const [pending, setPending] = useState<string | null>(null)
  const run = async (key: string, work: () => Promise<unknown>, success?: string) => {
    setPending(key)
    try { await work(); if (success) toast(success, true); return true } catch (e) { toast((e as Error).message, false); return false } finally { setPending(null) }
  }
  return { pending, run }
}

export function Dialog({ title, onClose, wide, children }: { title: string; onClose: () => void; wide?: boolean; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  const id = useId()
  useEffect(() => {
    ref.current?.showModal()
    // showModal() focuses the close button; a confirmation field should win.
    ref.current?.querySelector('input')?.focus()
  }, [])
  return (
    <dialog ref={ref} className={wide ? 'wide' : ''} aria-labelledby={id} onCancel={e => { e.preventDefault(); onClose() }}
      onMouseDown={e => { if (e.target === ref.current) onClose() }}>
      <div className="dialog-body">
        <header><h2 id={id}>{title}</h2><button className="quiet" onClick={onClose} aria-label="Đóng">✕</button></header>
        {children}
      </div>
    </dialog>
  )
}

export interface ConfirmSpec { title: string; text: string; button: string; danger?: boolean; typeName?: string; action: () => Promise<unknown> }
export function Confirm({ spec, onClose }: { spec: ConfirmSpec; onClose: () => void }) {
  const [typed, setTyped] = useState('')
  const { pending, run } = useAction()
  const submit = async (e: FormEvent) => { e.preventDefault(); await run('go', spec.action); onClose() }
  return (
    <Dialog title={spec.title} onClose={onClose}>
      <form onSubmit={submit}>
        <p>{spec.text}</p>
        {spec.typeName && <label><span>Gõ <strong>{spec.typeName}</strong> để xác nhận</span>
          <input autoComplete="off" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} /></label>}
        <footer>
          <button type="button" onClick={onClose}>Hủy</button>
          <button className={spec.danger ? 'danger' : 'primary'} disabled={!!pending || (!!spec.typeName && typed !== spec.typeName)}>{spec.button}</button>
        </footer>
      </form>
    </Dialog>
  )
}

export function LogDialog({ title, path, onClose }: { title: string; path: string; onClose: () => void }) {
  const [text, setText] = useState<string | null>(null)
  const [error, setError] = useState('')
  const box = useRef<HTMLPreElement>(null)
  const load = () => api<{ text: string }>(path).then(r => { setText(r.text); setError('') }, e => setError(e.message))
  useEffect(() => { void load() }, [path])
  useEffect(() => { if (box.current) box.current.scrollTop = box.current.scrollHeight }, [text])
  return (
    <Dialog title={title} onClose={onClose} wide>
      {error && <Notice tone="critical">{error}</Notice>}
      <pre className="log" ref={box} tabIndex={0}>{text === null ? (error ? '' : 'Đang tải…') : text || 'Chưa có log.'}</pre>
      <footer><button onClick={load}>Tải lại</button></footer>
    </Dialog>
  )
}
