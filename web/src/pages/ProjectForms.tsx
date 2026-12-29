import { useState } from 'react'
import { PROJECT_NAME } from '../app/routes.ts'
import { api } from '../lib.ts'
import type { Project, ProjectLimits, ProjectList } from '../types.ts'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'

type Capacity = ProjectList['capacity']
/** As typed. */
type Draft = Record<keyof ProjectLimits, string>

const MIN_DISK = 5
const draftOf = ({ cpu, memoryGB, diskGB }: ProjectLimits): Draft => ({ cpu: String(cpu), memoryGB: String(memoryGB), diskGB: String(diskGB) })
const limitsOf = ({ cpu, memoryGB, diskGB }: Draft): ProjectLimits => ({ cpu: Number(cpu), memoryGB: Number(memoryGB), diskGB: Number(diskGB) })

function LimitFields({ draft, capacity, onChange }: { draft: Draft; capacity: Capacity; onChange: (draft: Draft) => void }) {
  const field = (key: keyof ProjectLimits, label: string, min: number) => (
    <LabelledField label={label} hint={`${min} to ${capacity[key]}`} type="number" required min={min} max={capacity[key]} step={1}
      value={draft[key]} onChange={e => onChange({ ...draft, [key]: e.target.value })} />
  )
  return <div className="grid grid-cols-3 gap-4">{field('cpu', 'CPU', 1)}{field('memoryGB', 'RAM, GB', 1)}{field('diskGB', 'Disk, GB', MIN_DISK)}</div>
}

interface NewProps { list: ProjectList; onCreate: (project: { name: string; image: string; limits: ProjectLimits }) => void; onClose: () => void }

export function NewProjectModal({ list: { projects, capacity, images }, onCreate, onClose }: NewProps) {
  const [name, setName] = useState('')
  const [image, setImage] = useState(images[0]?.id ?? '')
  const [draft, setDraft] = useState(() => draftOf({ cpu: Math.min(2, capacity.cpu), memoryGB: Math.min(2, capacity.memoryGB), diskGB: Math.min(20, capacity.diskGB) }))
  const toast = useToast()
  const submit = () => {
    if (!PROJECT_NAME.test(name)) toast('The name must start with a lowercase letter, use only lowercase letters, digits and hyphens, and not end with a hyphen.', true)
    else if (projects.some(project => project.name === name)) toast(`A project named ${name} already exists.`, true)
    else onCreate({ name, image, limits: limitsOf(draft) })
  }
  return (
    <Modal title="Create project" size="medium" submitLabel="Create" onSubmit={submit} onClose={onClose}>
      <LabelledField label="Name" hint="Lowercase letters, digits and hyphens" placeholder="shop" required maxLength={30} autoComplete="off" autoCapitalize="none" spellCheck={false}
        value={name} onChange={e => setName(e.target.value)} />
      <LabelledSelect label="Operating system" options={images.map(({ id, label }) => ({ value: id, name: label }))} value={image} onChange={setImage} />
      <LimitFields draft={draft} capacity={capacity} onChange={setDraft} />
      <p>You can change the resources later. The first use of an operating system takes a few minutes to download it.</p>
    </Modal>
  )
}

interface LimitsProps { project: Project; capacity: Capacity; onSaved: () => void; onClose: () => void }

export function LimitsModal({ project: { name, limits }, capacity, onSaved, onClose }: LimitsProps) {
  const [draft, setDraft] = useState(() => draftOf(limits))
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const save = async () => {
    if (!await run(() => api(`/projects/${name}`, 'PUT', limitsOf(draft)))) return
    onSaved()
    close()
  }
  return (
    <Modal title={`Resources of ${name}`} size="medium" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <p>Takes effect at once, without a restart. The disk cannot be smaller than what is in use.</p>
      <LimitFields draft={draft} capacity={capacity} onChange={setDraft} />
    </Modal>
  )
}
