import { useState } from 'react'
import { PROJECT_NAME } from '../app/routes.ts'
import { api, num } from '../lib.ts'
import type { Allowance, Project, ProjectLimits, ProjectList } from '../types.ts'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Notice } from '../ui/Notice.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'

/** The most that one project may get. */
export type Capacity = ProjectLimits

/** What the projects of a person take together, also those that are stopped. */
export const sumOf = (projects: Project[]): Allowance => projects.reduce((sum, { limits: { cpu, memoryGB, diskGB } }) =>
  ({ projects: sum.projects + 1, cpu: sum.cpu + cpu, memoryGB: sum.memoryGB + memoryGB, diskGB: sum.diskGB + diskGB }), { projects: 0, cpu: 0, memoryGB: 0, diskGB: 0 })
/** What is left for one more project. */
export function leftOf(allowed: Allowance, used: Allowance): Allowance {
  const left = (key: keyof Allowance) => Math.max(0, allowed[key] - used[key])
  return { projects: left('projects'), cpu: left('cpu'), memoryGB: left('memoryGB'), diskGB: left('diskGB') }
}
export const isEnough = ({ projects, cpu, memoryGB, diskGB }: Allowance) => projects > 0 && cpu >= 1 && memoryGB >= 1 && diskGB >= MIN_DISK
/** What a project that is there may grow to. */
export const roomFor = ({ limits }: Project, left: Allowance): Capacity =>
  ({ cpu: limits.cpu + left.cpu, memoryGB: limits.memoryGB + left.memoryGB, diskGB: limits.diskGB + left.diskGB })

/** The first name with a number that is free. */
export function freeName(name: string, taken: string[]): string {
  for (let i = 2; ; i++) {
    const next = `${name.slice(0, 29 - String(i).length)}-${i}`
    if (!taken.includes(next)) return next
  }
}
/** As typed. */
type Draft = Record<keyof ProjectLimits, string>

const MIN_DISK = 5
const draftOf = ({ cpu, memoryGB, diskGB }: ProjectLimits): Draft => ({ cpu: String(cpu), memoryGB: String(memoryGB), diskGB: String(diskGB) })
const limitsOf = ({ cpu, memoryGB, diskGB }: Draft): ProjectLimits => ({ cpu: Number(cpu), memoryGB: Number(memoryGB), diskGB: Number(diskGB) })

/** Whether the VPS has clearly less RAM at this moment than it can have. A part is always missing, which Linux keeps. */
export const canGrow = ({ memoryGB, memoryNowGB }: ProjectList['capacity']) => memoryNowGB > 0 && memoryNowGB < memoryGB * 0.95 - 1

function LimitFields({ draft, capacity, vps, onChange }: { draft: Draft; capacity: Capacity; vps: ProjectList['capacity']; onChange: (draft: Draft) => void }) {
  const field = (key: keyof ProjectLimits, label: string, min: number) => (
    <LabelledField label={label} hint={`${min} to ${capacity[key]}`} type="number" required min={min} max={capacity[key]} step={1}
      value={draft[key]} onChange={e => onChange({ ...draft, [key]: e.target.value })} />
  )
  return (
    <>
      <div className="grid grid-cols-3 gap-4">{field('cpu', 'CPU', 1)}{field('memoryGB', 'RAM, GB', 1)}{field('diskGB', 'Disk, GB', MIN_DISK)}</div>
      {canGrow(vps) && Number(draft.memoryGB) > vps.memoryNowGB && (
        <Notice tone="warning">
          The VPS itself has {num(vps.memoryNowGB, 1)} GB of RAM now. It gets more from the host computer when it needs it, up to {num(vps.memoryGB)} GB, but that takes a moment. A build that needs a lot at once
          can fail before that. For heavy work, raise the minimum RAM of the VPS on the page Host.
        </Notice>
      )}
    </>
  )
}

interface NewProps { list: ProjectList; capacity: Capacity; onCreate: (project: { name: string; image: string; limits: ProjectLimits }) => void; onClose: () => void }

export function NewProjectModal({ list: { projects, images, capacity: vps }, capacity, onCreate, onClose }: NewProps) {
  const [name, setName] = useState('')
  const [image, setImage] = useState(images[0]?.id ?? '')
  const [draft, setDraft] = useState(() => draftOf({ cpu: Math.min(2, capacity.cpu), memoryGB: Math.min(2, capacity.memoryGB), diskGB: Math.min(20, capacity.diskGB) }))
  const toast = useToast()
  const submit = () => {
    if (!PROJECT_NAME.test(name)) toast('The name must start with a lowercase letter, use only lowercase letters, digits and hyphens, and not end with a hyphen.', true)
    else if (projects.some(project => project.name === name)) toast(`A project named ${name} already exists. ${freeName(name, projects.map(project => project.name))} is free.`, true)
    else onCreate({ name, image, limits: limitsOf(draft) })
  }
  return (
    <Modal title="Create project" size="medium" submitLabel="Create" onSubmit={submit} onClose={onClose}>
      <LabelledField label="Name" hint="Lowercase letters, digits and hyphens. It is also the first part of the address." placeholder="shop" required maxLength={30} autoComplete="off" autoCapitalize="none" spellCheck={false}
        value={name} onChange={e => setName(e.target.value)} />
      <LabelledSelect label="Operating system" options={images.map(({ id, label }) => ({ value: id, name: label }))} value={image} onChange={setImage} />
      <LimitFields draft={draft} capacity={capacity} vps={vps} onChange={setDraft} />
      <p>You can change the resources later. The first use of an operating system takes a few minutes to download it.</p>
    </Modal>
  )
}

interface LimitsProps { project: Project; capacity: Capacity; vps: ProjectList['capacity']; onSaved: () => void; onClose: () => void }

export function LimitsModal({ project: { name, limits }, capacity, vps, onSaved, onClose }: LimitsProps) {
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
      <LimitFields draft={draft} capacity={capacity} vps={vps} onChange={setDraft} />
    </Modal>
  )
}
