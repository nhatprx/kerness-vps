import { useState } from 'react'
import { PROJECT_NAME } from '../app/routes.ts'
import { api } from '../lib.ts'
import type { Project, ProjectLimits, ProjectList } from '../types.ts'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'

type Capacity = ProjectList['capacity']
/** As typed. */
type Draft = Record<keyof ProjectLimits, string>

const MIN_DISK = 5
const draftOf = ({ cpu, memoryGB, diskGB }: ProjectLimits): Draft => ({ cpu: String(cpu), memoryGB: String(memoryGB), diskGB: String(diskGB) })
const limitsOf = ({ cpu, memoryGB, diskGB }: Draft): ProjectLimits => ({ cpu: Number(cpu), memoryGB: Number(memoryGB), diskGB: Number(diskGB) })

function LimitFields({ draft, capacity, onChange }: { draft: Draft; capacity: Capacity; onChange: (draft: Draft) => void }) {
  const field = (key: keyof ProjectLimits, label: string, min: number) => (
    <LabelledField label={label} hint={`${min} đến ${capacity[key]}`} type="number" required min={min} max={capacity[key]} step={1}
      value={draft[key]} onChange={e => onChange({ ...draft, [key]: e.target.value })} />
  )
  return <div className="grid grid-cols-3 gap-4">{field('cpu', 'CPU', 1)}{field('memoryGB', 'RAM, GB', 1)}{field('diskGB', 'Ổ đĩa, GB', MIN_DISK)}</div>
}

interface NewProps { list: ProjectList; onCreate: (project: { name: string; image: string; limits: ProjectLimits }) => void; onClose: () => void }

export function NewProjectModal({ list: { projects, capacity, images }, onCreate, onClose }: NewProps) {
  const [name, setName] = useState('')
  const [image, setImage] = useState(images[0]?.id ?? '')
  const [draft, setDraft] = useState(() => draftOf({ cpu: Math.min(2, capacity.cpu), memoryGB: Math.min(2, capacity.memoryGB), diskGB: Math.min(20, capacity.diskGB) }))
  const toast = useToast()
  const submit = () => {
    if (!PROJECT_NAME.test(name)) toast('Tên phải bắt đầu bằng chữ thường không dấu, chỉ gồm chữ, số, gạch ngang và không kết thúc bằng gạch ngang.', true)
    else if (projects.some(project => project.name === name)) toast(`Đã có project tên ${name}.`, true)
    else onCreate({ name, image, limits: limitsOf(draft) })
  }
  return (
    <Modal title="Tạo project" size="medium" submitLabel="Tạo" onSubmit={submit} onClose={onClose}>
      <LabelledField label="Tên" hint="Chữ thường không dấu, số và dấu gạch ngang" placeholder="shop" required maxLength={30} autoComplete="off" autoCapitalize="none" spellCheck={false}
        value={name} onChange={e => setName(e.target.value)} />
      <LabelledSelect label="Hệ điều hành" options={images.map(({ id, label }) => ({ value: id, name: label }))} value={image} onChange={setImage} />
      <LimitFields draft={draft} capacity={capacity} onChange={setDraft} />
      <p>Đổi lại được sau này. Lần đầu dùng một hệ điều hành sẽ mất vài phút để tải về.</p>
    </Modal>
  )
}

interface LimitsProps { project: Project; capacity: Capacity; onSaved: () => void; onClose: () => void }

export function LimitsModal({ project: { name, limits }, capacity, onSaved, onClose }: LimitsProps) {
  const [draft, setDraft] = useState(() => draftOf(limits))
  const { isPending, run } = useAction()
  const save = async () => {
    if (!await run(() => api(`/projects/${name}`, 'PUT', limitsOf(draft)))) return
    onSaved()
    onClose()
  }
  return (
    <Modal title={`Đổi tài nguyên của ${name}`} size="medium" submitLabel="Lưu" isPending={isPending} onSubmit={save} onClose={onClose}>
      <p>Áp dụng ngay, không cần khởi động lại. Ổ đĩa không thể nhỏ hơn phần đang dùng.</p>
      <LimitFields draft={draft} capacity={capacity} onChange={setDraft} />
    </Modal>
  )
}
