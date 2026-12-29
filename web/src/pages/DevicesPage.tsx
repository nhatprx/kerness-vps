import { useEffect, useState } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { Device, DynDNS } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { KeyFileModal } from '../ui/KeyFileModal.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'

interface NewKey { name: string; file: string }

export function DevicesPage() {
  const { data, error, reload } = usePoll<Device[]>('/devices', 10_000)
  const [isAdding, setIsAdding] = useState(false)
  const [isEditingAddress, setIsEditingAddress] = useState(false)
  const [isFollowing, setIsFollowing] = useState(false)
  const [created, setCreated] = useState<NewKey | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const toast = useToast()
  const askRemove = ({ name, agent }: Device) => setConfirmation({
    title: `Xóa ${name}?`, button: 'Xóa', isDanger: true, typeName: name,
    text: agent ? 'Dashboard sẽ không đổi được tài nguyên của VPS nữa, cho tới khi bạn tạo file khóa mới ở trang Máy chủ.'
      : 'Thiết bị này mất kết nối ngay và file của nó không dùng được nữa.',
    action: async () => { await api(`/devices/${name}`, 'DELETE'); toast(`Đã xóa ${name}`); await reload() },
  })
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="text-mini text-text-secondary">Chỉ những thiết bị dưới đây kết nối được tới dashboard. Xóa ngay thiết bị bị mất hoặc không dùng nữa.</p>
        <div className="flex shrink-0 gap-2">
          <Button onClick={() => setIsEditingAddress(true)}>Địa chỉ VPS</Button>
          <Button onClick={() => setIsFollowing(true)}>Tự cập nhật IP</Button>
          <Button look="primary" onClick={() => setIsAdding(true)}>Thêm thiết bị</Button>
        </div>
      </div>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="Thiết bị" items={data} idOf={({ name }) => name} nameOf={({ name }) => name} empty="Chưa có thiết bị nào."
        actionsOf={device => (device.current ? [] : [{ name: 'Xóa', onSelect: () => askRemove(device) }])}
        columns={[
          { name: 'Thiết bị', show: ({ name, agent, current, ip }) => <TwoLines main={name} sub={agent ? `Máy Windows chạy VPS · ${ip}` : current ? `Thiết bị này · ${ip}` : ip} /> },
          { name: 'Trạng thái', width: 'w-36', show: ({ online, lastSeen }) => <Status tone={online ? 'success' : 'neutral'}>{online ? 'Đang kết nối' : lastSeen ? 'Ngoại tuyến' : 'Chưa kết nối'}</Status> },
          { name: 'Kết nối lần cuối', width: 'w-44', isNumber: true, show: ({ lastSeen }) => (lastSeen ? dateTime(lastSeen) : '–') },
          { name: 'Thêm lúc', width: 'w-44', isNumber: true, show: ({ createdAt }) => dateTime(createdAt) },
        ]} />}
      {isEditingAddress && <EditAddress onClose={() => setIsEditingAddress(false)} />}
      {isFollowing && <FollowAddress onClose={() => setIsFollowing(false)} />}
      {isAdding && <AddDevice onClose={() => setIsAdding(false)} onAdded={key => { setCreated(key); void reload() }} />}
      {created && <KeyFileModal title={`File của ${created.name}`} file={created.file} fileName={`${created.name}.conf`} onClose={() => setCreated(null)}
        text="File này là chìa khóa vào VPS và chỉ hiện một lần. Tải về, chép sang thiết bị đó, rồi xóa bản trên máy này." />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

function AddDevice({ onClose, onAdded }: { onClose: () => void; onAdded: (key: NewKey) => void }) {
  const [name, setName] = useState('')
  const { isPending, run } = useAction()
  const add = () => run(async () => {
    const { file } = await api<{ file: string }>('/devices', 'POST', { name })
    onAdded({ name, file })
    onClose()
  })
  return (
    <Modal title="Thêm thiết bị" submitLabel="Thêm" isPending={isPending} onSubmit={add} onClose={onClose}>
      <LabelledField label="Tên thiết bị" hint="Chữ thường không dấu, số và dấu gạch ngang" placeholder="ipad" required maxLength={31} pattern="[a-z0-9][a-z0-9\-]*"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
    </Modal>
  )
}

function EditAddress({ onClose }: { onClose: () => void }) {
  const [endpoint, setEndpoint] = useState('')
  const { isPending, run } = useAction()
  useEffect(() => { void run(async () => setEndpoint((await api<{ endpoint: string }>('/endpoint')).endpoint)) }, [])
  const save = () => run(async () => { await api('/endpoint', 'PUT', { endpoint }); onClose() })
  return (
    <Modal title="Địa chỉ gọi tới VPS" submitLabel="Lưu" isPending={isPending} onSubmit={save} onClose={onClose}>
      <LabelledField label="Địa chỉ" hint="IP hoặc tên miền, cách nhau bằng dấu phẩy. Thiết bị thử lần lượt từ trái sang, và tự nhận danh sách mới ở lần kết nối sau. Địa chỉ trong mạng nhà được tự thêm vào."
        placeholder="203.0.113.5, vps.example.com" required autoComplete="off" autoCapitalize="none" spellCheck={false} value={endpoint} onChange={e => setEndpoint(e.target.value)} />
    </Modal>
  )
}

function FollowAddress({ onClose }: { onClose: () => void }) {
  const [state, setState] = useState<DynDNS | null>(null)
  const [name, setName] = useState('')
  const [token, setToken] = useState('')
  const { isPending, run } = useAction()
  useEffect(() => { void run(async () => { const now = await api<DynDNS>('/dyndns'); setState(now); setName(now.name) }) }, [])
  const save = () => run(async () => { await api('/dyndns', 'PUT', { name: name.trim(), token: token.trim() }); onClose() }, name.trim() ? 'Đã bật tự cập nhật IP' : 'Đã tắt tự cập nhật IP')
  return (
    <Modal title="Tự cập nhật IP" submitLabel="Lưu" isPending={isPending} onSubmit={save} onClose={onClose}>
      <p className="text-mini text-text-secondary">Nhà mạng có thể đổi IP của nhà bạn. VPS sẽ ghi IP mới vào một tên miền trên Cloudflare, để thiết bị đang ở ngoài vẫn tìm thấy VPS.</p>
      {state?.name && <p role="status" className="text-mini text-text-secondary">{state.error ?? (state.ip ? `Đang trỏ tới ${state.ip}` : 'Đang kiểm tra…')}</p>}
      <LabelledField label="Tên miền" hint="Một tên chưa dùng cho việc khác. Để trống để tắt." placeholder="vps.example.com"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
      <LabelledField label="Token Cloudflare" type="password" hint={state?.hasToken ? 'Đã lưu. Để trống để giữ nguyên.' : 'Tạo ở Cloudflare → My Profile → API Tokens, với quyền Zone:Read và DNS:Edit cho đúng tên miền này.'}
        autoComplete="off" value={token} onChange={e => setToken(e.target.value)} />
    </Modal>
  )
}
