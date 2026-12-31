import { Trash2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { api } from '../lib.ts'
import type { App, AppConfig, AppSource } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { Checkbox } from '../ui/Checkbox.tsx'
import { IconButton } from '../ui/IconButton.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { repositoryOf } from './SiteForms.tsx'
import { useVariables, VariableRows } from './Variables.tsx'

const folderOf = (typed: string) => typed.trim().replace(/^(\.?\/)+/, '').replace(/\/+$/, '') || '.'
const MOST_EXTRA = 5

/** The other repositories in a form. */
function useSources(stored: AppSource[]) {
  const [list, setList] = useState(() => stored.map((one, id) => ({ ...one, id })))
  const nextId = useRef(list.length)
  return {
    list,
    set: (id: number, part: Partial<AppSource>) => setList(all => all.map(one => one.id === id ? { ...one, ...part } : one)),
    add: () => setList(all => [...all, { id: nextId.current++, repository: '', branch: 'main', private: false, folder: '' }]),
    remove: (id: number) => setList(all => all.filter(one => one.id !== id)),
    read: (): AppSource[] => list.map(one => ({ repository: repositoryOf(one.repository), branch: one.branch.trim(), private: one.private, folder: folderOf(one.folder) })),
  }
}

const SourceFields = ({ sources: { list, set, add, remove } }: { sources: ReturnType<typeof useSources> }) => (
  <>
    {list.map(({ id, repository, branch, private: isPrivate, folder }, i) => (
      <fieldset key={id} className="flex min-w-0 flex-col gap-3 rounded-control border border-line p-3">
        <legend className="sr-only">Repository {i + 2}</legend>
        <div className="flex items-center justify-between gap-2">
          <p aria-hidden className="text-mini text-text-secondary">Repository {i + 2}</p>
          <IconButton label={`Remove ${repository || `repository ${i + 2}`}`} icon={Trash2} onClick={() => remove(id)} />
        </div>
        <div className="grid grid-cols-[minmax(0,1fr)_10rem] gap-4 max-sm:grid-cols-1">
          <LabelledField label="Its name at GitHub" placeholder="owner/web" required autoComplete="off" autoCapitalize="none" spellCheck={false}
            value={repository} onChange={e => set(id, { repository: e.target.value })} />
          <LabelledField label="Its branch" required autoComplete="off" autoCapitalize="none" spellCheck={false} value={branch} onChange={e => set(id, { branch: e.target.value })} />
        </div>
        <LabelledSelect label="Who can see it" options={VISIBLE} value={isPrivate ? 'private' : 'public'} onChange={value => set(id, { private: value === 'private' })} />
        <LabelledField label="Folder for its files" hint="They go into this folder of the first repository, so that its Dockerfile or compose.yaml can use them." placeholder="web" required
          autoComplete="off" autoCapitalize="none" spellCheck={false} value={folder} onChange={e => set(id, { folder: e.target.value })} />
      </fieldset>
    ))}
    {list.length < MOST_EXTRA && <div><Button onClick={add}>Add another repository</Button></div>}
  </>
)

const VISIBLE = [{ value: 'public', name: 'Public: everybody' }, { value: 'private', name: 'Private: needs a deploy key, shown in the next step' }]

interface Props { project: string; app: App; onSaved: () => Promise<void>; onClose: () => void }

export function AppModal({ project, app, onSaved, onClose }: Props) {
  const isNew = app.repository === ''
  const [config, setConfig] = useState<Omit<AppConfig, 'extra'>>(() => ({
    repository: app.repository, branch: app.branch || 'main', private: app.private, folder: app.folder || '.', kind: app.kind || 'auto',
    buildCommand: app.buildCommand, startCommand: app.startCommand, version: app.version, port: app.port || 3000, follow: isNew || app.follow,
  }))
  const sources = useSources(app.extra)
  const variables = useVariables(app.env)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const toast = useToast()
  const isOne = sources.list.length === 0
  const set = (part: Partial<typeof config>) => setConfig(old => ({ ...old, ...part }))
  const submit = async () => {
    const env = variables.read()
    if (!env) return toast('Two variables have the same name.', true)
    const body = { ...config, repository: repositoryOf(config.repository), branch: config.branch.trim(), folder: folderOf(config.folder), extra: sources.read(), env }
    if (!await run(() => api(`/projects/${project}/app`, 'PUT', body), isNew ? undefined : 'Saved')) return
    await onSaved()
    close()
  }
  return (
    <Modal title={isNew ? `Connect ${project} with GitHub` : `Change the app of ${project}`} size="medium" submitLabel={isNew ? 'Connect' : 'Save'} isPending={isPending} onSubmit={submit} onClose={onClose}>
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] gap-4 max-sm:grid-cols-1">
        <LabelledField label="GitHub repository" placeholder="owner/shop" required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.repository} onChange={e => set({ repository: e.target.value })} />
        <LabelledField label="Branch" required autoComplete="off" autoCapitalize="none" spellCheck={false} value={config.branch} onChange={e => set({ branch: e.target.value })} />
      </div>
      <LabelledSelect label="Who can see the repository" options={VISIBLE}
        value={config.private ? 'private' : 'public'} onChange={value => set({ private: value === 'private' })} />
      <SourceFields sources={sources} />
      <LabelledSelect label="Built with" options={[{ value: 'auto', name: 'What the repository has, or Railpack' }, { value: 'railpack', name: 'Railpack, without a Dockerfile' }, { value: 'docker', name: 'Dockerfile' }, { value: 'compose', name: 'compose.yaml' }]}
        value={config.kind} onChange={value => set({ kind: value as AppConfig['kind'] })} />
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] items-start gap-4 max-sm:grid-cols-1">
        <LabelledField label="Folder" hint='With the app, its Dockerfile or compose.yaml. "." is the whole repository.' required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.folder} onChange={e => set({ folder: e.target.value })} />
        <LabelledField label="Port of the app" hint="Also in the variable PORT" type="number" min={1} max={65535} required value={config.port || ''} onChange={e => set({ port: e.target.valueAsNumber || 0 })} />
      </div>
      <fieldset className="flex min-w-0 flex-col gap-2">
        <legend className="mb-1.5 text-mini leading-4.5 text-text-secondary">Variables of the app</legend>
        <VariableRows variables={variables} placeholder="API_KEY" />
        <p className="text-micro text-text-muted">Nobody can read the values in the dashboard again. Whoever can open a terminal in this project, or push to {isOne ? 'the repository' : 'one of the repositories'}, can.</p>
      </fieldset>
      <Checkbox isChecked={config.follow} onChange={follow => set({ follow })}>{isOne ? 'Deploy each push to this branch by itself' : 'Deploy each push to one of these branches by itself'}</Checkbox>
      {isNew && <p>Whoever can push to {isOne ? 'this repository' : 'one of these repositories'} can run programs in this project, as you can.</p>}
    </Modal>
  )
}
