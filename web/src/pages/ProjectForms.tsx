import { useState } from 'react'
import { PROJECT_NAME } from '../app/routes.ts'
import { api, num } from '../lib.ts'
import type { Allowance, Project, ProjectLimits, ProjectList, Site } from '../types.ts'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Notice } from '../ui/Notice.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { Ceilings, plus } from './Ceilings.tsx'

/** The most that one project may get. */
export type Capacity = ProjectLimits

const none: ProjectLimits = { cpu: 0, memoryGB: 0, diskGB: 0 }
/** What projects and sites may use together, also those that are stopped. */
export function sumOf(projects: Project[], sites: Site[] = []): Allowance {
  const all = projects.reduce((sum, { limits }) => plus(sum, limits), none)
  return { projects: projects.length + sites.length, ...all, diskGB: sites.reduce((sum, { diskGB }) => sum + diskGB, all.diskGB) }
}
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

/** `others` is what all other projects of the VPS may use together. */
function LimitFields({ draft, capacity, vps, others, onChange }: { draft: Draft; capacity: Capacity; vps: ProjectList['capacity']; others: ProjectLimits; onChange: (draft: Draft) => void }) {
  const field = (key: keyof ProjectLimits, label: string, min: number) => (
    <LabelledField label={label} hint={`${min} to ${capacity[key]}`} type="number" required min={min} max={capacity[key]} step={1}
      value={draft[key]} onChange={e => onChange({ ...draft, [key]: e.target.value })} />
  )
  return (
    <>
      <div className="grid grid-cols-3 gap-4">{field('cpu', 'CPU', 1)}{field('memoryGB', 'RAM, GB', 1)}{field('diskGB', 'Disk, GB', MIN_DISK)}</div>
      <Ceilings what="the project" sum={plus(others, limitsOf(draft))} vps={vps} />
      {canGrow(vps) && Number(draft.memoryGB) > vps.memoryNowGB && (
        <Notice tone="warning">
          The VPS itself has {num(vps.memoryNowGB, 1)} GB of RAM now. It gets more from the host computer when it needs it, up to {num(vps.memoryGB)} GB, but that takes a moment. A build that needs a lot at once
          can fail before that. For heavy work, raise the minimum RAM of the VPS on the page Host.
        </Notice>
      )}
    </>
  )
}

/** A start for one more project. `left` is of a developer, and leaves something for the projects that they can still make. */
export function startOf(capacity: Capacity, left?: Allowance): ProjectLimits {
  const share = (key: keyof ProjectLimits, usual: number, least: number) =>
    Math.max(Math.min(least, capacity[key]), Math.min(usual, capacity[key], left && left.projects > 0 ? Math.floor(left[key] / left.projects) : usual))
  return { cpu: share('cpu', 2, 1), memoryGB: share('memoryGB', 2, 1), diskGB: share('diskGB', 20, MIN_DISK) }
}

interface NewProps { list: ProjectList; capacity: Capacity; left?: Allowance; onCreate: (project: { name: string; image: string; limits: ProjectLimits }) => void; onClose: () => void }

export function NewProjectModal({ list: { projects, images, capacity: vps }, capacity, left, onCreate, onClose }: NewProps) {
  const [name, setName] = useState('')
  const [image, setImage] = useState(images[0]?.id ?? '')
  const [draft, setDraft] = useState(() => draftOf(startOf(capacity, left)))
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
      <LimitFields draft={draft} capacity={capacity} vps={vps} others={sumOf(projects)} onChange={setDraft} />
      <p>You can change the resources later. The first use of an operating system takes a few minutes to download it.</p>
    </Modal>
  )
}

interface LimitsProps { project: Project; capacity: Capacity; list: ProjectList; onSaved: () => void; onClose: () => void }

export function LimitsModal({ project: { name, limits }, capacity, list, onSaved, onClose }: LimitsProps) {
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
      <LimitFields draft={draft} capacity={capacity} vps={list.capacity} others={sumOf(list.projects.filter(one => one.name !== name))} onChange={setDraft} />
    </Modal>
  )
}
