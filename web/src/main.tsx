import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { createRoot } from 'react-dom/client'
import type { Snapshot } from '../../server/types.ts'
import { api, wsUrl } from './lib.ts'
import { Checkpoints, Containers, Events, Overview, Services, SettingsPage, STATE, Terminal } from './pages.tsx'
import { Notice, Status, Toasts } from './ui.tsx'
import './style.css'

const PAGES = { overview: 'Tổng quan', terminal: 'Terminal', docker: 'Docker', services: 'Dịch vụ', checkpoints: 'Checkpoint', events: 'Nhật ký', settings: 'Cài đặt' }
type PageKey = keyof typeof PAGES
const fromHash = (): PageKey => { const k = location.hash.slice(1); return k in PAGES ? (k as PageKey) : 'overview' }

function Login({ onDone }: { onDone: () => void }) {
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    try { await api('/login', 'POST', { password }); onDone() } catch (err) { setError((err as Error).message); setPassword('') } finally { setBusy(false) }
  }
  return (
    <main className="login"><form onSubmit={submit}>
      <h1>VPS Control</h1>
      <input type="text" name="username" autoComplete="username" value="admin" readOnly hidden />
      <label>Mật khẩu<input type="password" autoFocus autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} /></label>
      {error && <p className="error" role="alert">{error}</p>}
      <button className="primary" disabled={busy || !password}>Đăng nhập</button>
    </form></main>
  )
}

function Dashboard({ onSignOut }: { onSignOut: () => void }) {
  const [page, setPage] = useState<PageKey>(fromHash)
  const [snap, setSnap] = useState<Snapshot | null>(null)
  const [online, setOnline] = useState(true)
  const [toasts, setToasts] = useState<{ id: number; message: string; ok: boolean }[]>([])
  const seen = useRef<number | null | undefined>(undefined)
  const toast = useCallback((message: string, ok: boolean) => {
    const id = Date.now() + Math.random()
    setToasts(t => [...t.slice(-3), { id, message, ok }])
    setTimeout(() => setToasts(t => t.filter(x => x.id !== id)), ok ? 4000 : 9000)
  }, [])

  useEffect(() => {
    const f = () => setPage(fromHash())
    window.addEventListener('hashchange', f)
    return () => window.removeEventListener('hashchange', f)
  }, [])
  useEffect(() => {
    document.title = `${PAGES[page]} | VPS Control`
    document.querySelector('.links [aria-current]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [page])
  useEffect(() => {
    let ws: WebSocket, retry: ReturnType<typeof setTimeout>, stop = false
    const connect = () => {
      ws = new WebSocket(wsUrl('/ws/live'))
      ws.onmessage = e => { setOnline(true); setSnap(JSON.parse(e.data)) }
      ws.onclose = () => {
        if (stop) return
        setOnline(false)
        // An expired session also closes the socket; this call then shows the login form.
        api('/snapshot').catch(() => {})
        retry = setTimeout(connect, 3000)
      }
    }
    connect()
    return () => { stop = true; clearTimeout(retry); ws.close() }
  }, [])
  // Announce outcomes that arrive after the first snapshot; earlier events are already in the log.
  useEffect(() => {
    if (!snap) return
    const ev = snap.lastEvent
    if (seen.current !== undefined && ev && ev.id !== seen.current && ev.kind !== 'auth' && !/^(Mở|Đóng) terminal$/.test(ev.message)) toast(ev.message, ev.ok)
    seen.current = ev?.id ?? null
  }, [snap?.lastEvent?.id, !!snap])

  return (
    <Toasts.Provider value={toast}>
      <div className="shell">
        <nav aria-label="Điều hướng chính">
          <div className="brand"><strong>{snap?.vmName ?? 'VPS Control'}</strong>
            {snap && <Status tone={snap.vm ? STATE[snap.vm.state][0] : 'critical'}>{snap.vm ? STATE[snap.vm.state][1] : 'Lỗi'}</Status>}</div>
          <div className="links">{Object.entries(PAGES).map(([k, l]) => <a key={k} href={`#${k}`} aria-current={page === k ? 'page' : undefined}>{l}</a>)}</div>
          <button className="quiet signout" onClick={() => api('/logout', 'POST').finally(onSignOut)}>Đăng xuất</button>
        </nav>
        <main>
          {snap?.demo && <Notice tone="warning">Chế độ demo: mọi số liệu và thao tác đều là giả lập.</Notice>}
          {!online && <Notice tone="critical">Mất kết nối tới dashboard, đang thử lại. Số liệu bên dưới có thể đã cũ.</Notice>}
          {snap?.busy && <div className="busy" role="status"><span className="spinner" />{snap.busy}…</div>}
          {!snap ? <p className="muted">Đang tải…</p>
            : page === 'overview' ? <Overview snap={snap} /> : page === 'terminal' ? <Terminal /> : page === 'docker' ? <Containers />
            : page === 'services' ? <Services /> : page === 'checkpoints' ? <Checkpoints snap={snap} /> : page === 'events' ? <Events snap={snap} /> : <SettingsPage snap={snap} />}
        </main>
      </div>
      <div className="toasts" aria-live="polite">{toasts.map(t => <div key={t.id} className="toast"><Status tone={t.ok ? 'good' : 'critical'}><span className="wrap">{t.message}</span></Status></div>)}</div>
    </Toasts.Provider>
  )
}

function App() {
  const [signedIn, setSignedIn] = useState<boolean | null>(null)
  useEffect(() => {
    api('/snapshot').then(() => setSignedIn(true), () => setSignedIn(false))
    const out = () => setSignedIn(false)
    window.addEventListener('signed-out', out)
    return () => window.removeEventListener('signed-out', out)
  }, [])
  if (signedIn === null) return null
  return signedIn ? <Dashboard onSignOut={() => setSignedIn(false)} /> : <Login onDone={() => setSignedIn(true)} />
}

createRoot(document.getElementById('root')!).render(<App />)
