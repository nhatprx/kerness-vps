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
import { RepositoryPicker } from './GitHubParts.tsx'
import { repositoryOf } from './SiteForms.tsx'
/** The first folder of all paths in a form, "." for the whole repository. */
export const folderOf = (typed: string) => typed.trim().replace(/^(\.?\/)+/, '').replace(/\/+$/, '') || '.'
const MOST_EXTRA = 5

/** The other repositories in a form. */
export function useSources(stored: AppSource[]) {
  const [list, setList] = useState(() => stored.map((one, id) => ({ ...one, id })))
  const nextId = useRef(list.length)
  return {
    list,
    set: (id: number, part: Partial<AppSource>) => setList(all => all.map(one => one.id === id ? { ...one, ...part } : one)),
    add: () => setList(all => [...all, { id: nextId.current++, repository: '', branch: 'main', private: false, folder: '' }]),
    remove: (id: number) => setList(all => all.filter(one => one.id !== id)),
    read: (): AppSource[] => list.map(one => ({ repository: repositoryOf(one.repository), branch: one.branch.trim(), private: one.private, folder: folderOf(one.folder), via: one.via || undefined })),
  }
}

export const SourceFields = ({ sources: { list, set, add, remove } }: { sources: ReturnType<typeof useSources> }) => (
  <>
    {list.map(({ id, repository, branch, private: isPrivate, folder, via }, i) => (
      <fieldset key={id} className="flex min-w-0 flex-col gap-3 rounded-control border border-line p-3">
        <legend className="sr-only">Repository {i + 2}</legend>
        <div className="flex items-center justify-between gap-2">
          <p aria-hidden className="text-mini text-text-secondary">Repository {i + 2}</p>
          <IconButton label={`Remove ${repository || `repository ${i + 2}`}`} icon={Trash2} onClick={() => remove(id)} />
        </div>
        <RepositoryPicker labels={{ repository: 'Its name at GitHub', branch: 'Its branch', visible: 'Who can see it' }}
          value={{ repository, branch, private: isPrivate, via }} onChange={value => set(id, value)} />
        <LabelledField label="Folder for its files" hint="They go into this folder of the first repository, so that its Dockerfile or compose.yaml can use them." placeholder="web" required
          autoComplete="off" autoCapitalize="none" spellCheck={false} value={folder} onChange={e => set(id, { folder: e.target.value })} />
      </fieldset>
    ))}
    {list.length < MOST_EXTRA && <div><Button onClick={add}>Add another repository</Button></div>}
  </>
)

export const KINDS = [
  { value: 'auto', name: 'What the repository has, or Railpack' }, { value: 'railpack', name: 'Railpack, without a Dockerfile' }, { value: 'docker', name: 'Dockerfile' }, { value: 'compose', name: 'compose.yaml' },
]

/** What the server stores about an app and takes back, without what it only tells. */
export const configOf = ({ repository, branch, private: isPrivate, folder, kind, buildCommand, startCommand, version, port, follow, extra, via }: App): AppConfig =>
  ({ repository, branch, private: isPrivate, folder, kind, buildCommand, startCommand, version, port, follow, extra, via: via || undefined })
/** Keeps all variables as they are. */
export const sameEnv = (names: string[]): Record<string, null> => Object.fromEntries(names.map(name => [name, null]))

const typed = { autoComplete: 'off', autoCapitalize: 'none', spellCheck: false } as const
interface CommandProps { value: Pick<AppConfig, 'buildCommand' | 'startCommand' | 'version'>; hint: string; onChange: (part: Partial<AppConfig>) => void }

/** Only Railpack takes these: a Dockerfile says it all by itself. */
export const CommandFields = ({ value, hint, onChange }: CommandProps) => (
  <>
    <div className="grid grid-cols-2 items-start gap-4 max-sm:grid-cols-1">
      <LabelledField label="Build command" maxLength={1000} {...typed} value={value.buildCommand} onChange={e => onChange({ buildCommand: e.target.value })} />
      <LabelledField label="Start command" maxLength={1000} {...typed} value={value.startCommand} onChange={e => onChange({ startCommand: e.target.value })} />
    </div>
    <LabelledField label="Version of the language" hint={hint} placeholder="22" maxLength={40} {...typed} value={value.version} onChange={e => onChange({ version: e.target.value })} />
  </>
)

interface Props { project: string; app: App; onSaved: () => Promise<void>; onClose: () => void }

/** Changes where the code comes from and how it is built. The variables have a place of their own. */
export function AppModal({ project, app, onSaved, onClose }: Props) {
  const [config, setConfig] = useState<Omit<AppConfig, 'extra'>>(() => configOf(app))
  const sources = useSources(app.extra)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const toast = useToast()
  const isOne = sources.list.length === 0
  const set = (part: Partial<typeof config>) => setConfig(old => ({ ...old, ...part }))
  const submit = async () => {
    const body = { ...config, repository: repositoryOf(config.repository), branch: config.branch.trim(), folder: folderOf(config.folder), buildCommand: config.buildCommand.trim(), startCommand: config.startCommand.trim(), version: config.version.trim(),
      extra: sources.read(), via: config.via || undefined, env: sameEnv(app.env) }
    if ([body, ...body.extra].some(({ repository }) => !repository)) return toast('Choose a repository.', true)
    if (!await run(() => api(`/projects/${project}/app`, 'PUT', body), 'Saved')) return
    await onSaved()
    close()
  }
  return (
    <Modal title={`Change the app of ${project}`} size="medium" submitLabel="Save" isPending={isPending} onSubmit={submit} onClose={onClose}>
      <RepositoryPicker value={config} onChange={({ repository, branch, private: isPrivate, via }) => set({ repository, branch, private: isPrivate, via })} />
      <SourceFields sources={sources} />
      <LabelledSelect label="Built with" options={KINDS}
        value={config.kind} onChange={value => set({ kind: value as AppConfig['kind'] })} />
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] items-start gap-4 max-sm:grid-cols-1">
        <LabelledField label="Folder" hint='With the app, its Dockerfile or compose.yaml. "." is the whole repository.' required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.folder} onChange={e => set({ folder: e.target.value })} />
        <LabelledField label="Port of the app" hint="Also in the variable PORT" type="number" min={1} max={65535} required value={config.port || ''} onChange={e => set({ port: e.target.valueAsNumber || 0 })} />
      </div>
      {(config.kind === 'auto' || config.kind === 'railpack') && <CommandFields value={config} onChange={set} hint="Of Railpack. Leave a field empty, and Railpack finds it out by itself." />}
      <Checkbox isChecked={config.follow} onChange={follow => set({ follow })}>{isOne ? 'Deploy each push to this branch by itself' : 'Deploy each push to one of these branches by itself'}</Checkbox>
      <p>If the result can change, the app is built again.</p>
    </Modal>
  )
}
