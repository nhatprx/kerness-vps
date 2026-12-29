import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import type { AutoStart, Checkpoint, Container, EventRow, HistoryPoint, HistoryRange, PowerAction, Process, Service, SettingsView, Snapshot, VmState } from '../../server/types.ts'
import { api, bytes, dateTime, duration, num, usePoll, wsUrl } from './lib.ts'
import { LineChart } from './chart.tsx'
import { Confirm, LogDialog, Notice, Status, useAction, type ConfirmSpec, type Tone } from './ui.tsx'

export const STATE: Record<VmState, [Tone, string]> = {
  Running: ['good', 'Đang chạy'], Off: ['idle', 'Đã tắt'], Saved: ['idle', 'Đã lưu trạng thái'], Paused: ['warning', 'Tạm dừng'],
  Starting: ['warning', 'Đang bật'], Stopping: ['warning', 'Đang tắt'], Saving: ['warning', 'Đang lưu'], Other: ['warning', 'Đang chuyển trạng thái'],
}
interface Page { snap: Snapshot }

function Meter({ label, percent, detail, limit = 90 }: { label: string; percent: number | null; detail: string; limit?: number }) {
  const p = percent ?? 0
  const tone = p >= limit ? 'critical' : p >= limit - 15 ? 'warning' : 'normal'
  return (
    <div className="meter">
      <div className="meter-label">{label}{tone !== 'normal' && <Status tone={tone}>{tone === 'critical' ? 'Rất cao' : 'Cao'}</Status>}</div>
      <div className="figure">{percent === null ? '–' : `${num(p)}%`}</div>
      <div className={`track ${tone}`} role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(p)}><span style={{ width: `${Math.min(100, p)}%` }} /></div>
      <small>{detail}</small>
    </div>
  )
}

export function Overview({ snap }: Page) {
  const { vm, guest: g, host: h, busy, vmName } = snap
  const [confirm, setConfirm] = useState<ConfirmSpec | null>(null)
  const { pending, run } = useAction()
  const [range, setRange] = useState<HistoryRange>('1h')
  const { data: points, error } = usePoll<HistoryPoint[]>(`/history?range=${range}`, 30_000)
  const power = (action: PowerAction, confirmName?: string) => api('/vm/power', 'POST', { action, ...(confirmName && { confirm: confirmName }) })
  const running = vm?.state === 'Running'
  const startable = vm && ['Off', 'Saved', 'Paused'].includes(vm.state)
  const locked = !vm || !!busy || !!pending
  const pts = points ?? []

  return (
    <>
      <section className="hero">
        <div>
          <h1>{vmName}</h1>
          <p className="state">{vm ? <Status tone={STATE[vm.state][0]}>{STATE[vm.state][1]}{running && `, ${duration(vm.uptimeSec)}`}</Status> : <Status tone="critical">Không đọc được trạng thái</Status>}</p>
          <p className="facts">{[g?.os, vm && `${vm.cpuCount} vCPU`, vm && `${bytes(vm.memoryAssigned || vm.memoryStartup)} RAM`, vm?.ips[0]].filter(Boolean).join('  ·  ')}</p>
        </div>
        <div className="power">
          {startable
            ? <button className="primary" disabled={locked} onClick={() => run('start', () => power('start'))}>Bật VPS</button>
            : <>
              <button disabled={locked || !running} onClick={() => setConfirm({ title: 'Khởi động lại VPS?', text: 'Mọi app trên VPS sẽ gián đoạn cho tới khi VPS chạy lại.', button: 'Khởi động lại', action: () => power('restart') })}>Khởi động lại</button>
              <button disabled={locked || !running} onClick={() => setConfirm({ title: 'Tắt VPS?', text: 'Khách hàng sẽ không truy cập được app cho tới khi bạn bật lại. Nếu hệ điều hành không tắt xong trong 5 phút, Hyper-V sẽ buộc tắt.', button: 'Tắt VPS', danger: true, action: () => power('shutdown') })}>Tắt</button>
              <button className="danger-text" disabled={locked} onClick={() => setConfirm({ title: 'Ngắt nguồn VPS?', text: 'Giống như rút điện: dữ liệu chưa ghi xuống ổ đĩa sẽ mất, database có thể hỏng. Chỉ dùng khi VPS bị treo.', button: 'Ngắt nguồn', danger: true, typeName: vmName, action: () => power('turnoff', vmName) })}>Ngắt nguồn</button>
            </>}
        </div>
      </section>

      {snap.vmError && <Notice tone="critical">{snap.vmError}</Notice>}
      {snap.guestError && !busy && <Notice tone="warning">Không lấy được số liệu bên trong VPS. {snap.guestError}</Notice>}
      {snap.activeAlerts.map(a => <Notice key={a} tone="critical">{a}</Notice>)}

      <section className="meters" aria-label="Tài nguyên VPS">
        <Meter label="CPU" percent={g ? g.cpu : null} detail={g ? `Tải ${g.load.map(l => num(l, 2)).join('  ')}` : ' '} />
        <Meter label="RAM" percent={g ? (g.memUsed / g.memTotal) * 100 : null} detail={g ? `${bytes(g.memUsed)} / ${bytes(g.memTotal)}` : ' '} />
        <Meter label="Ổ đĩa" percent={g ? (g.diskUsed / g.diskTotal) * 100 : null} detail={g ? `${bytes(g.diskUsed, 0)} / ${bytes(g.diskTotal, 0)}` : ' '} />
        <div className="meter">
          <div className="meter-label">Mạng</div>
          <div className="figure pair"><span>↓ {g ? `${bytes(g.rx)}/s` : '–'}</span><span>↑ {g ? `${bytes(g.tx)}/s` : '–'}</span></div>
          <small>Nhận và gửi</small>
        </div>
      </section>

      <div className="toolbar"><h2>Lịch sử</h2>
        <div className="segmented" role="group" aria-label="Khoảng thời gian">{([['1h', '1 giờ'], ['24h', '24 giờ'], ['7d', '7 ngày']] as const).map(([k, l]) =>
          <button key={k} aria-pressed={range === k} onClick={() => setRange(k)}>{l}</button>)}</div></div>
      {error && <Notice tone="critical">{error}</Notice>}
      <div className="charts">
        <LineChart title="CPU" range={range} points={pts} max={100} format={v => `${num(v)}%`} series={[{ key: 'cpu', label: 'VPS', color: 'blue' }, { key: 'hostCpu', label: 'Máy thật', color: 'orange' }]} />
        <LineChart title="RAM" range={range} points={pts} max={100} format={v => `${num(v)}%`} series={[{ key: 'mem', label: 'VPS', color: 'blue' }, { key: 'hostMem', label: 'Máy thật', color: 'orange' }]} />
        <LineChart title="Mạng" range={range} points={pts} format={v => `${bytes(v)}/s`} series={[{ key: 'rx', label: 'Nhận', color: 'blue' }, { key: 'tx', label: 'Gửi', color: 'orange' }]} />
        <LineChart title="Ổ đĩa đã dùng" range={range} points={pts} max={100} format={v => `${num(v)}%`} series={[{ key: 'disk', label: 'Đã dùng', color: 'blue' }]} />
      </div>
      <details className="data-table"><summary>Xem số liệu dạng bảng</summary>
        <div className="scroll"><table><thead><tr><th>Thời điểm</th><th>CPU VPS</th><th>CPU máy thật</th><th>RAM VPS</th><th>RAM máy thật</th><th>Ổ đĩa</th><th>Nhận</th><th>Gửi</th></tr></thead>
          <tbody>{[...pts].reverse().map(p => <tr key={p.ts}><td>{dateTime(p.ts)}</td>
            {[p.cpu, p.hostCpu, p.mem, p.hostMem, p.disk].map((v, i) => <td key={i}>{v === null ? '–' : `${num(v)}%`}</td>)}
            {[p.rx, p.tx].map((v, i) => <td key={i}>{v === null ? '–' : `${bytes(v)}/s`}</td>)}</tr>)}</tbody></table></div>
      </details>

      <div className="split">
        <section><h2>Máy thật</h2>
          <dl>
            <dt>CPU</dt><dd>{num(h.cpu)}% của {h.threads} luồng</dd>
            {vm && <><dt>VPS đang dùng</dt><dd>{num(vm.hostCpuUsage)}% CPU máy</dd></>}
            <dt>RAM</dt><dd>{bytes(h.memUsed)} / {bytes(h.memTotal)}</dd>
            <dt>Ổ chứa dashboard</dt><dd>còn {bytes(h.diskFree, 0)} / {bytes(h.diskTotal, 0)}</dd>
          </dl></section>
        <section><h2>Web đang theo dõi</h2>
          {snap.sites.length === 0 ? <p className="muted">Thêm địa chỉ web trong phần Cài đặt để được báo khi web không truy cập được.</p>
            : <ul className="sites">{snap.sites.map(s => <li key={s.url}>
              <Status tone={s.ok === null ? 'idle' : s.ok ? 'good' : 'critical'}><span className="wrap">{s.url}</span></Status>
              <small>{s.ok === null ? 'Đang kiểm tra' : s.ok ? `${s.latencyMs} ms` : s.status ?? s.error}</small></li>)}</ul>}
        </section>
      </div>
      {confirm && <Confirm spec={confirm} onClose={() => setConfirm(null)} />}
    </>
  )
}

const Loading = ({ error }: { error: string | null }) => error ? <Notice tone="critical">{error}</Notice> : <p className="muted">Đang tải…</p>

export function Containers() {
  const { data, error, reload } = usePoll<Container[]>('/containers', 10_000)
  const { pending, run } = useAction()
  const [log, setLog] = useState<string | null>(null)
  const [confirm, setConfirm] = useState<ConfirmSpec | null>(null)
  const act = async (name: string, verb: string) => { await api('/containers', 'POST', { name, verb }); await reload() }
  return (
    <>
      <h1>Docker</h1>
      {(!data || error) && <Loading error={error} />}
      {data?.length === 0 && <p className="muted">VPS chưa có container nào.</p>}
      {!!data?.length && <div className="scroll"><table className="cards">
        <thead><tr><th>Container</th><th>Trạng thái</th><th>CPU</th><th>RAM</th><th>Cổng</th><th><span className="sr">Thao tác</span></th></tr></thead>
        <tbody>{data.map(c => {
          const on = c.state === 'running'
          return <tr key={c.id}>
            <td><strong>{c.name}</strong><small className="wrap">{c.image}</small></td>
            <td><Status tone={!on ? 'idle' : c.status.includes('unhealthy') ? 'critical' : 'good'}>{c.status}</Status></td>
            <td data-label="CPU">{c.cpu ?? '–'}</td><td data-label="RAM">{c.mem?.split(' / ')[0] ?? '–'}</td><td data-label="Cổng" className="wrap">{c.ports || '–'}</td>
            <td className="actions">
              <button onClick={() => setLog(c.name)}>Log</button>
              {on ? <>
                <button disabled={!!pending} onClick={() => setConfirm({ title: `Khởi động lại ${c.name}?`, text: 'Dịch vụ này sẽ gián đoạn trong giây lát.', button: 'Khởi động lại', action: () => act(c.name, 'restart') })}>Khởi động lại</button>
                <button disabled={!!pending} onClick={() => setConfirm({ title: `Dừng ${c.name}?`, text: 'Container sẽ ngừng phục vụ cho tới khi bạn chạy lại.', button: 'Dừng', danger: true, action: () => act(c.name, 'stop') })}>Dừng</button>
              </> : <button disabled={!!pending} onClick={() => run(c.name, () => act(c.name, 'start'))}>Chạy</button>}
            </td></tr>
        })}</tbody></table></div>}
      {log && <LogDialog title={`Log: ${log}`} path={`/containers/logs?name=${encodeURIComponent(log)}`} onClose={() => setLog(null)} />}
      {confirm && <Confirm spec={confirm} onClose={() => setConfirm(null)} />}
    </>
  )
}

export function Services() {
  const { data, error, reload } = usePoll<Service[]>('/services', 15_000)
  const { data: procs } = usePoll<Process[]>('/processes', 10_000)
  const { pending, run } = useAction()
  const [q, setQ] = useState('')
  const [log, setLog] = useState<string | null>(null)
  const [confirm, setConfirm] = useState<ConfirmSpec | null>(null)
  const act = async (name: string, verb: string) => { await api('/services', 'POST', { name, verb }); await reload() }
  const rank = (s: Service) => (s.active === 'failed' ? 0 : s.sub === 'running' ? 1 : 2)
  const list = data?.filter(s => `${s.name} ${s.description}`.toLowerCase().includes(q.toLowerCase())).sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name))
  const warn = (n: string) => (/^(ssh|sshd|docker|cloudflared|tailscaled|systemd-networkd|NetworkManager)\.service$/.test(n) ? ' Đây là dịch vụ nền: dừng nó có thể làm mất kết nối hoặc làm app ngừng chạy.' : '')
  return (
    <>
      <div className="toolbar"><h1>Dịch vụ hệ thống</h1><input type="search" placeholder="Tìm dịch vụ" aria-label="Tìm dịch vụ" value={q} onChange={e => setQ(e.target.value)} /></div>
      {(!data || error) && <Loading error={error} />}
      {list && <div className="scroll"><table className="cards"><thead><tr><th>Dịch vụ</th><th>Trạng thái</th><th><span className="sr">Thao tác</span></th></tr></thead>
        <tbody>{list.map(s => <tr key={s.name}>
          <td><strong>{s.name.replace(/\.service$/, '')}</strong><small>{s.description}</small></td>
          <td><Status tone={s.active === 'failed' ? 'critical' : s.active === 'active' ? 'good' : 'idle'}>{s.active === 'failed' ? 'Lỗi' : s.sub === 'running' ? 'Đang chạy' : s.active === 'active' ? 'Đã chạy xong' : 'Không chạy'}</Status></td>
          <td className="actions"><button onClick={() => setLog(s.name)}>Log</button>
            {s.active === 'active' ? <>
              <button disabled={!!pending} onClick={() => setConfirm({ title: `Khởi động lại ${s.name}?`, text: `Dịch vụ sẽ gián đoạn trong giây lát.${warn(s.name)}`, button: 'Khởi động lại', action: () => act(s.name, 'restart') })}>Khởi động lại</button>
              <button disabled={!!pending} onClick={() => setConfirm({ title: `Dừng ${s.name}?`, text: `Dịch vụ sẽ ngừng cho tới khi bạn chạy lại.${warn(s.name)}`, button: 'Dừng', danger: true, action: () => act(s.name, 'stop') })}>Dừng</button>
            </> : <button disabled={!!pending} onClick={() => run(s.name, () => act(s.name, 'start'))}>Chạy</button>}</td></tr>)}</tbody></table></div>}
      {procs && <><h2>Tiến trình dùng nhiều CPU nhất</h2><div className="scroll"><table><thead><tr><th>Lệnh</th><th>PID</th><th>User</th><th>CPU</th><th>RAM</th></tr></thead>
        <tbody>{procs.map(p => <tr key={p.pid}><td>{p.command}</td><td>{p.pid}</td><td>{p.user}</td><td>{num(p.cpu, 1)}%</td><td>{bytes(p.rss)}</td></tr>)}</tbody></table></div></>}
      {log && <LogDialog title={`Log: ${log}`} path={`/services/logs?name=${encodeURIComponent(log)}`} onClose={() => setLog(null)} />}
      {confirm && <Confirm spec={confirm} onClose={() => setConfirm(null)} />}
    </>
  )
}

export function Terminal() {
  const box = useRef<HTMLDivElement>(null)
  const [session, setSession] = useState(0)
  const [open, setOpen] = useState(true)
  useEffect(() => {
    const term = new XTerm({ cursorBlink: true, fontSize: 14, fontFamily: '"Cascadia Mono", Consolas, Menlo, monospace', scrollback: 5000, theme: { background: '#14181d', foreground: '#dfe5ea' } })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(box.current!)
    fit.fit()
    const ws = new WebSocket(wsUrl('/ws/terminal'))
    ws.binaryType = 'arraybuffer'
    const send = (m: object) => { if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(m)) }
    const size = () => send({ t: 'size', cols: term.cols, rows: term.rows })
    let live = true
    ws.onopen = () => { size(); term.focus() }
    ws.onmessage = e => term.write(new Uint8Array(e.data as ArrayBuffer))
    ws.onclose = () => { if (live) { term.write('\r\n\x1b[33mPhiên terminal đã đóng.\x1b[0m\r\n'); setOpen(false) } }
    term.onData(d => send({ t: 'data', d }))
    term.onResize(size)
    const ro = new ResizeObserver(() => fit.fit())
    ro.observe(box.current!)
    return () => { live = false; ro.disconnect(); ws.close(); term.dispose() }
  }, [session])
  return (
    <div className="terminal-page">
      <div className="toolbar"><h1>Terminal</h1>{!open && <button className="primary" onClick={() => { setOpen(true); setSession(s => s + 1) }}>Kết nối lại</button>}</div>
      <div className="terminal" ref={box} />
    </div>
  )
}

export function Checkpoints({ snap }: Page) {
  const { data, error, reload } = usePoll<Checkpoint[]>('/checkpoints', 15_000)
  const { pending, run } = useAction()
  const [name, setName] = useState('')
  const [confirm, setConfirm] = useState<ConfirmSpec | null>(null)
  useEffect(() => { if (!snap.busy) void reload() }, [snap.busy])
  const create = async (e: FormEvent) => {
    e.preventDefault()
    if (await run('create', () => api('/checkpoints', 'POST', { name: name.trim() }))) setName('')
  }
  const locked = !!snap.busy || !!pending
  const op = (c: Checkpoint, kind: 'restore' | 'delete') => api(`/checkpoints/${c.id}/${kind}`, 'POST', { confirm: snap.vmName })
  return (
    <>
      <h1>Checkpoint</h1>
      <p className="muted">Lưu lại trạng thái VPS để quay về khi nâng cấp hỏng. Checkpoint nằm cùng ổ đĩa với VPS nên không thay thế được backup.</p>
      <form className="inline" onSubmit={create}><input aria-label="Tên checkpoint" placeholder="Tên, ví dụ: Trước khi nâng cấp" maxLength={80} value={name} onChange={e => setName(e.target.value)} />
        <button className="primary" disabled={locked || !name.trim()}>Tạo checkpoint</button></form>
      {(!data || error) && <Loading error={error} />}
      {data?.length === 0 && <p className="muted">Chưa có checkpoint nào.</p>}
      {!!data?.length && <div className="scroll"><table className="cards"><thead><tr><th>Tên</th><th>Tạo lúc</th><th><span className="sr">Thao tác</span></th></tr></thead>
        <tbody>{[...data].sort((a, b) => b.createdAt - a.createdAt).map(c => <tr key={c.id}><td><strong>{c.name}</strong></td><td>{dateTime(c.createdAt)}</td>
          <td className="actions">
            <button disabled={locked} onClick={() => setConfirm({ title: 'Khôi phục checkpoint?', text: `VPS quay về lúc ${dateTime(c.createdAt)}. Mọi dữ liệu khách hàng phát sinh sau thời điểm đó sẽ mất, kể cả trong database. VPS có thể ở trạng thái tắt sau khi khôi phục.`, button: 'Khôi phục', danger: true, typeName: snap.vmName, action: () => op(c, 'restore') })}>Khôi phục</button>
            <button disabled={locked} className="danger-text" onClick={() => setConfirm({ title: 'Xóa checkpoint?', text: `Bạn sẽ không thể quay về "${c.name}" nữa. Dữ liệu hiện tại của VPS không bị ảnh hưởng.`, button: 'Xóa', danger: true, typeName: snap.vmName, action: () => op(c, 'delete') })}>Xóa</button>
          </td></tr>)}</tbody></table></div>}
      {confirm && <Confirm spec={confirm} onClose={() => setConfirm(null)} />}
    </>
  )
}

function VmConfigForm({ snap }: Page) {
  const vm = snap.vm!
  const [cpu, setCpu] = useState(String(vm.cpuCount))
  const [gb, setGb] = useState(String(vm.memoryStartup / 1024 ** 3))
  const [dynamic, setDynamic] = useState(vm.dynamicMemory)
  const [auto, setAuto] = useState<AutoStart>(vm.autoStart)
  const { pending, run } = useAction()
  const off = vm.state === 'Off'
  const maxGb = Math.floor(snap.host.memTotal / 1024 ** 3)
  const save = (e: FormEvent) => {
    e.preventDefault()
    void run('save', () => api('/vm/config', 'PUT', { cpuCount: Number(cpu), memoryMB: Math.round(Number(gb) * 512) * 2, dynamicMemory: dynamic, autoStart: auto }))
  }
  return (
    <form className="panel" onSubmit={save}><h2>Cấu hình VPS</h2>
      {!off && <Notice tone="warning">Tắt VPS trước khi đổi cấu hình.</Notice>}
      <fieldset disabled={!off || !!snap.busy || !!pending}>
        <div className="fields">
          <label>vCPU (tối đa {snap.host.threads})<input type="number" required min={1} max={snap.host.threads} value={cpu} onChange={e => setCpu(e.target.value)} /></label>
          <label>RAM, GB (máy có {maxGb})<input type="number" required min={0.5} max={maxGb} step={0.5} value={gb} onChange={e => setGb(e.target.value)} /></label>
          <label>Khi máy thật khởi động<select value={auto} onChange={e => setAuto(e.target.value as AutoStart)}>
            <option value="Start">Luôn bật VPS</option><option value="StartIfRunning">Bật nếu trước đó đang chạy</option><option value="Nothing">Không tự bật</option></select></label>
        </div>
        <label className="check"><input type="checkbox" checked={dynamic} onChange={e => setDynamic(e.target.checked)} />Cho Hyper-V thu hồi bớt RAM khi VPS ít dùng</label>
        <button className="primary">Lưu cấu hình VPS</button>
      </fieldset></form>
  )
}

export function SettingsPage({ snap }: Page) {
  const [s, setS] = useState<SettingsView | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [token, setToken] = useState('')
  const [sites, setSites] = useState('')
  const [confirm, setConfirm] = useState<ConfirmSpec | null>(null)
  const { pending, run } = useAction()
  const apply = (v: SettingsView) => { setS(v); setSites(v.sites.join('\n')); setToken('') }
  useEffect(() => { api<SettingsView>('/settings').then(apply, e => setError(e.message)) }, [])
  if (!s) return <><h1>Cài đặt</h1><Loading error={error} /></>
  const save = (removeToken = false) => run('save', async () => {
    const { hasTelegramToken: _a, hostKey: _b, ...rest } = s
    apply(await api<SettingsView>('/settings', 'PUT', {
      ...rest, sites: sites.split('\n').map(x => x.trim()).filter(Boolean), ...(removeToken ? { telegramToken: null } : token.trim() && { telegramToken: token.trim() }),
    }))
  })
  const field = (key: 'cpuPercent' | 'memPercent' | 'diskPercent' | 'sustainMinutes', label: string, min: number, max: number) =>
    <label>{label}<input type="number" required min={min} max={max} value={s[key]} onChange={e => setS({ ...s, [key]: Number(e.target.value) })} /></label>
  return (
    <>
      <h1>Cài đặt</h1>
      {snap.vm && <VmConfigForm key={`${snap.vm.cpuCount}-${snap.vm.memoryStartup}-${snap.vm.autoStart}-${snap.vm.dynamicMemory}`} snap={snap} />}
      <form className="panel" onSubmit={e => { e.preventDefault(); void save() }}>
        <h2>Cảnh báo</h2>
        <div className="fields">{field('cpuPercent', 'CPU vượt, %', 10, 100)}{field('memPercent', 'RAM vượt, %', 10, 100)}{field('sustainMinutes', 'CPU, RAM kéo dài, phút', 1, 60)}{field('diskPercent', 'Ổ đĩa vượt, %', 10, 100)}</div>
        <label>Web cần theo dõi, mỗi dòng một địa chỉ<textarea rows={4} spellCheck={false} placeholder="https://" value={sites} onChange={e => setSites(e.target.value)} /></label>
        <h3>Telegram</h3>
        <div className="fields">
          <label>Bot token<input type="password" autoComplete="off" placeholder={s.hasTelegramToken ? 'Đã lưu, nhập để thay' : 'Lấy từ @BotFather'} value={token} onChange={e => setToken(e.target.value)} /></label>
          <label>Chat ID<input value={s.telegramChatId} onChange={e => setS({ ...s, telegramChatId: e.target.value })} /></label>
        </div>
        <div className="row"><button className="primary" disabled={!!pending}>Lưu cài đặt</button>
          {s.hasTelegramToken && <><button type="button" disabled={!!pending} onClick={() => run('test', () => api('/settings/telegram-test', 'POST'), 'Đã gửi tin nhắn thử')}>Gửi tin nhắn thử</button>
            <button type="button" className="danger-text" disabled={!!pending} onClick={() => save(true)}>Xóa token</button></>}</div>
      </form>
      <section className="panel"><h2>Khóa SSH của VPS</h2>
        <p className="muted">Dashboard ghi nhớ khóa ở lần kết nối đầu và từ chối nếu khóa đổi. Chỉ đặt lại khi bạn vừa cài lại VPS.</p>
        <p className="mono wrap">{s.hostKey ?? 'Chưa ghi nhận khóa nào.'}</p>
        {s.hostKey && <button onClick={() => setConfirm({ title: 'Đặt lại khóa SSH?', text: 'Dashboard sẽ tin khóa của máy chủ ở lần kết nối tiếp theo.', button: 'Đặt lại', danger: true, action: async () => apply(await api<SettingsView>('/settings/forget-host-key', 'POST')) })}>Đặt lại khóa</button>}
      </section>
      {confirm && <Confirm spec={confirm} onClose={() => setConfirm(null)} />}
    </>
  )
}

const KIND: Record<EventRow['kind'], string> = { action: 'Thao tác', alert: 'Cảnh báo', recovery: 'Phục hồi', auth: 'Đăng nhập' }
export function Events({ snap }: Page) {
  const { data, error, reload } = usePoll<EventRow[]>('/events', 60_000)
  useEffect(() => { void reload() }, [snap.lastEvent?.id])
  return (
    <>
      <h1>Nhật ký</h1>
      {(!data || error) && <Loading error={error} />}
      {data?.length === 0 && <p className="muted">Chưa có sự kiện nào.</p>}
      {!!data?.length && <div className="scroll"><table><thead><tr><th>Lúc</th><th>Loại</th><th>Nội dung</th></tr></thead>
        <tbody>{data.map(e => <tr key={e.id}><td className="nowrap">{dateTime(e.ts)}</td><td>{KIND[e.kind]}</td><td><Status tone={e.ok ? 'good' : 'critical'}><span className="wrap">{e.message}</span></Status></td></tr>)}</tbody></table></div>}
    </>
  )
}
