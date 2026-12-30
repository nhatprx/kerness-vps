import { useState } from 'react'
import { api } from '../lib.ts'
import type { App, AppConfig } from '../types.ts'
import { Checkbox } from '../ui/Checkbox.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { repositoryOf } from './SiteForms.tsx'
import { useVariables, VariableRows } from './Variables.tsx'

const folderOf = (typed: string) => typed.trim().replace(/^(\.?\/)+/, '').replace(/\/+$/, '') || '.'

interface Props { project: string; app: App; onSaved: () => Promise<void>; onClose: () => void }

export function AppModal({ project, app, onSaved, onClose }: Props) {
  const isNew = app.repository === ''
  const [config, setConfig] = useState<AppConfig>(() => ({
    repository: app.repository, branch: app.branch || 'main', private: app.private, folder: app.folder || '.', kind: app.kind || 'auto', port: app.port || 3000, follow: isNew || app.follow,
  }))
  const variables = useVariables(app.env)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const toast = useToast()
  const set = (part: Partial<AppConfig>) => setConfig(old => ({ ...old, ...part }))
  const submit = async () => {
    const env = variables.read()
    if (!env) return toast('Two variables have the same name.', true)
    const body = { ...config, repository: repositoryOf(config.repository), branch: config.branch.trim(), folder: folderOf(config.folder), env }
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
      <LabelledSelect label="Who can see the repository" options={[{ value: 'public', name: 'Public: everybody' }, { value: 'private', name: 'Private: needs a deploy key, shown in the next step' }]}
        value={config.private ? 'private' : 'public'} onChange={value => set({ private: value === 'private' })} />
      <LabelledSelect label="Built with" options={[{ value: 'auto', name: 'compose.yaml if there is one, or the Dockerfile' }, { value: 'docker', name: 'Dockerfile' }, { value: 'compose', name: 'compose.yaml' }]}
        value={config.kind} onChange={value => set({ kind: value as AppConfig['kind'] })} />
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] items-start gap-4 max-sm:grid-cols-1">
        <LabelledField label="Folder" hint='With the Dockerfile or compose.yaml. "." is the whole repository.' required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.folder} onChange={e => set({ folder: e.target.value })} />
        <LabelledField label="Port of the app" hint="Also in the variable PORT" type="number" min={1} max={65535} required value={config.port || ''} onChange={e => set({ port: e.target.valueAsNumber || 0 })} />
      </div>
      <fieldset className="flex min-w-0 flex-col gap-2">
        <legend className="mb-1.5 text-mini leading-4.5 text-text-secondary">Variables of the app</legend>
        <VariableRows variables={variables} placeholder="API_KEY" />
        <p className="text-micro text-text-muted">Nobody can read the values in the dashboard again. Whoever can open a terminal in this project, or push to the repository, can.</p>
      </fieldset>
      <Checkbox isChecked={config.follow} onChange={follow => set({ follow })}>Deploy each push to this branch by itself</Checkbox>
      {isNew && <p>Whoever can push to this repository can run programs in this project, as you can.</p>}
    </Modal>
  )
}
