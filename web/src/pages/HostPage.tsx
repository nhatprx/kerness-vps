import { useState } from 'react'
import { api, ApiError, bytes, num, usePoll } from '../lib.ts'
import type { Host, HostConfig, HostStatus, Machine } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures } from '../ui/Figures.tsx'
import { KeyFileModal } from '../ui/KeyFileModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { SettingRow } from '../ui/SettingRow.tsx'
import { Status } from '../ui/Status.tsx'
import { useAction } from '../ui/useAction.ts'
import { MachineFigures } from './MachineFigures.tsx'
import { MemoryShare } from './MemoryShare.tsx'

const GB = 1024 ** 3

export function HostPage({ machine }: { machine: Machine | null }) {
  const { data, error, reload } = usePoll<Host>('/host', 10_000)
  if (!data) return <Loading error={error} />
  const { connected, status } = data
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {!status ? (connected ? <Loading error={null} /> : <SetupGuide />) : (
        <>
          {!connected && <Notice tone="warning">Máy Windows đang tắt hoặc vps-agent chưa chạy, nên chưa đổi được tài nguyên. Số liệu bên dưới là của lần kết nối cuối.</Notice>}
          {connected && !status.dynamicMemory && <Notice tone="info">VPS đang giữ toàn bộ RAM của nó. Bấm Lưu một lần để từ nay phần RAM không dùng tới được trả lại cho Windows.</Notice>}
          <HostFigures status={status} />
          {machine && <MachineFigures machine={machine} />}
          <div className="grid shrink-0 gap-3 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
            <ResourceForm status={status} isConnected={connected} onSaved={reload} />
            <Connection status={status} isConnected={connected} />
          </div>
        </>
      )}
    </>
  )
}

function HostFigures({ status: { cpu, maxGB, memoryAssigned, hostCPU } }: { status: HostStatus }) {
  return (
    <Figures label="Tài nguyên" figures={[
      { name: 'RAM VPS đang giữ', value: `${num(memoryAssigned / GB, 1)} / ${num(maxGB, 1)} GB`, percent: (memoryAssigned / GB / maxGB) * 100, detail: 'Trên mức tối đa được phép' },
      { name: 'vCPU của VPS', value: num(cpu), percent: (cpu / hostCPU) * 100, detail: `Trong ${hostCPU} luồng của máy Windows` },
    ]} />
  )
}

/** As typed. The server takes whole numbers only. */
type Draft = Record<keyof HostConfig, string>
const draftOf = ({ cpu, minGB, maxGB, dynamicMemory }: HostStatus): Draft => ({
  // Fixed memory has no minimum of its own. A low one is suggested, or saving would give nothing back.
  cpu: String(cpu), minGB: String(dynamicMemory ? Math.ceil(minGB) : Math.min(2, maxGB)), maxGB: String(Math.ceil(maxGB)),
})

function ResourceForm({ status, isConnected, onSaved }: { status: HostStatus; isConnected: boolean; onSaved: () => void }) {
  // Null while nothing is typed, so the fields follow the VPS.
  const [typed, setTyped] = useState<Draft | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isPending, run } = useAction()
  const current = draftOf(status)
  const draft = typed ?? current
  const isChanged = draft.cpu !== current.cpu || draft.minGB !== current.minGB || draft.maxGB !== current.maxGB
  const config: HostConfig = { cpu: Number(draft.cpu), minGB: Number(draft.minGB), maxGB: Number(draft.maxGB) }

  const send = async (restart: boolean) => {
    await api('/host', 'PUT', { ...config, restart })
    onSaved()
  }
  const save = () => run(async () => {
    try { await send(false) } catch (e) {
      if (!(e instanceof ApiError && e.status === 409)) throw e
      setConfirmation({
        title: 'Cần tắt rồi bật lại VPS', button: 'Tắt và bật lại', action: () => send(true),
        text: `${e.message.replace(/\.?$/, '.')} Mọi app trên VPS và cả dashboard này sẽ ngừng một đến hai phút, rồi tự chạy lại.`,
      })
    }
  })
  const field = (key: keyof HostConfig) => ({ type: 'number', required: true, min: 1, step: 1, disabled: !isConnected, value: draft[key], onChange: (value: string) => setTyped({ ...draft, [key]: value }) })
  return (
    <>
      <form className="contents" onSubmit={e => { e.preventDefault(); void save() }}>
        <Panel title="Tài nguyên cấp cho VPS" bodyClass="flex flex-col gap-5 p-4"
          footer={<>
            {isChanged && <Button disabled={isPending} onClick={() => setTyped(null)}>Hoàn tác</Button>}
            <Button type="submit" look="primary" className="min-w-20" disabled={!isConnected || isPending || (!isChanged && status.dynamicMemory)}>{isPending ? 'Đang lưu…' : 'Lưu'}</Button>
          </>}>
          <div className="flex flex-col gap-3">
            <SettingRow label="vCPU" hint={`Tối đa ${status.limitCPU}`} unit="CPU" max={status.limitCPU} {...field('cpu')} />
            <SettingRow label="RAM tối thiểu" hint="VPS luôn có sẵn ít nhất chừng này" unit="GB" {...field('minGB')} max={Math.min(config.maxGB || status.limitMemoryGB, status.limitMemoryGB)} />
            <SettingRow label="RAM tối đa" hint={`Tối đa ${status.limitMemoryGB} GB`} unit="GB" {...field('maxGB')} max={status.limitMemoryGB} />
          </div>
          <MemoryShare config={config} status={status} />
        </Panel>
      </form>
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

function Connection({ status, isConnected }: { status: HostStatus; isConnected: boolean }) {
  return (
    <Panel title="Máy Windows" bodyClass="flex flex-col gap-4 p-4" footer={<NewKeyButton isInUse />}
      actions={<Status tone={isConnected ? 'success' : 'danger'}>{isConnected ? 'Đã kết nối' : 'Mất kết nối'}</Status>}>
      <Facts facts={[
        ['Tên máy ảo', status.vmName],
        ['Phần cứng', `${status.hostCPU} luồng CPU, ${bytes(status.hostMemory, 0)} RAM`],
        ['vCPU cấp được nhiều nhất', num(status.limitCPU)],
        ['RAM cấp được nhiều nhất', `${num(status.limitMemoryGB)} GB`],
      ]} />
      <p className="text-mini text-text-muted">Hai mức nhiều nhất này được đặt trên máy Windows, để Windows luôn còn đủ tài nguyên. Không nâng được từ đây.</p>
      <p className="text-mini text-text-muted">Chương trình vps-agent trên máy Windows nhận thay đổi từ trang này. Nếu lộ hoặc mất file khóa của nó, hãy tạo file mới.</p>
    </Panel>
  )
}

const STEPS = [
  ['Chép thư mục', 'Chép thư mục bin/windows từ máy Mac sang máy Windows đang chạy VPS.'],
  ['Mở chương trình', 'Trên máy Windows, mở thư mục đó và bấm đúp vào vps-agent.exe.'],
  ['Cho phép', 'Khi Windows hỏi quyền quản trị viên, chọn Có. Trang này sẽ tự hiện tài nguyên sau vài giây.'],
] as const

function SetupGuide() {
  return (
    <Panel title="Kết nối với máy Windows" actions={<Status tone="neutral">Chưa kết nối</Status>} className="shrink-0"
      footer={<><p className="mr-auto text-micro text-text-muted">Không có file agent.conf trong thư mục đó? Tạo file mới rồi đặt cạnh vps-agent.exe.</p><NewKeyButton /></>}>
      <p className="max-w-180 text-mini text-text-secondary">Kết nối máy Windows đang chạy VPS để xem và đổi CPU, RAM của VPS ngay tại đây. Chỉ cần làm một lần.</p>
      <ol className="mt-4 grid gap-3 md:grid-cols-3">
        {STEPS.map(([title, text], i) => (
          <li key={title} className="flex gap-3 rounded-control border border-line p-4">
            <span aria-hidden className="grid size-6 shrink-0 place-items-center rounded-full bg-track text-micro">{i + 1}</span>
            <div><h3 className="text-small">{title}</h3><p className="mt-1 text-mini text-text-muted">{text}</p></div>
          </li>
        ))}
      </ol>
    </Panel>
  )
}

/** `isInUse`: a working key would stop working, so it asks first. */
function NewKeyButton({ isInUse = false }: { isInUse?: boolean }) {
  const [file, setFile] = useState<string | null>(null)
  const [isAsking, setIsAsking] = useState(false)
  const { isPending, run } = useAction()
  const create = async () => setFile((await api<{ file: string }>('/host/agent', 'POST')).file)
  return (
    <>
      <Button disabled={isPending} onClick={() => { if (isInUse) setIsAsking(true); else void run(create) }}>Tạo file khóa mới</Button>
      {isAsking && <ConfirmModal onClose={() => setIsAsking(false)} confirmation={{
        title: 'Tạo file khóa mới?', button: 'Tạo file', action: create,
        text: 'File khóa cũ ngừng hoạt động ngay. Máy Windows chỉ kết nối lại sau khi bạn chép file mới sang đó và mở lại vps-agent.exe.',
      }} />}
      {file !== null && <KeyFileModal title="File khóa của máy Windows" file={file} fileName="agent.conf" onClose={() => setFile(null)}
        text="File này là chìa khóa vào VPS và chỉ hiện một lần. Tải về, chép sang máy Windows vào cạnh vps-agent.exe thay cho file cũ, mở lại vps-agent.exe, rồi xóa bản trên máy này." />}
    </>
  )
}
