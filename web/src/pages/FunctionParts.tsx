import { useState } from 'react'
import { goTo, placeOf } from '../app/routes.ts'
import { api } from '../lib.ts'
import type { DomainState, FunctionConfig, FunctionInstance, Progress } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import type { Tone } from '../ui/Status.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { hostOf } from './DomainParts.tsx'
import { RUNTIMES } from './FunctionForms.tsx'
import { DeployKeyModal } from './SiteForms.tsx'

export function functionStateOf({ state, live }: FunctionInstance): { tone: Tone; text: string } {
  if (state === 'deploying') return { tone: 'info', text: live ? 'Deploying a new version…' : 'Deploying…' }
  if (state === 'failed') return live ? { tone: 'warning', text: 'Last deployment failed' } : { tone: 'danger', text: 'Deployment failed' }
  return live ? { tone: 'success', text: 'Ready' } : { tone: 'neutral', text: 'Not deployed yet' }
}

/** Where everybody can open it. It is empty while it is private. */
export const namesOfFunction = ({ name, url, isPublic, progress }: FunctionInstance, web: DomainState | null): { name: string; progress?: Progress }[] => [
  ...(web?.domains ?? []).filter(one => one.function === name && !(isPublic && one.name === hostOf(url))), ...(isPublic && url ? [{ name: hostOf(url), progress }] : []),
]
export const aboutFunction = ({ runtime, repository, branch }: FunctionConfig) => [RUNTIMES[runtime].name, repository && `${repository}, ${branch}`].filter(Boolean).join(' · ')

/** What can be done with a function, the same in the list and on its own page. */
export function useFunctionActions({ reload, onDeleted }: { reload: () => Promise<void>; onDeleted?: () => void }) {
  const { run } = useAction()
  const toast = useToast()
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const [withKey, setWithKey] = useState<FunctionInstance | null>(null)

  const mayPublish = ({ url }: FunctionInstance) => url !== ''
  const publish = ({ name, url }: FunctionInstance) => { void run(async () => {
    await api(`/functions/${name}/publish`, 'POST')
    toast(`Creating ${hostOf(url)}`)
    await reload()
  }) }
  const unpublish = ({ name, url }: FunctionInstance) => setConfirmation({
    title: `Unpublish ${name}?`, button: 'Unpublish', text: `${hostOf(url)} stops working right away. Its schedules go on. You can publish it again at any time.`,
    action: async () => { await api(`/functions/${name}/publish`, 'DELETE'); await reload() },
  })
  const deploy = ({ name }: FunctionInstance) => { void run(() => api(`/functions/${name}/deploy`, 'POST'), `${name} is deployed again`).then(reload) }
  const remove = ({ name, config }: FunctionInstance) => setConfirmation({
    title: `Delete instance ${name}?`, button: 'Delete', isDanger: true, typeName: name,
    text: `Nobody can call it any more, its schedules end, and its variables and deployments are deleted. ${config.repository ? 'The repository at GitHub stays as it is.' : 'So is its code, which is only here.'}`,
    action: async () => { await api(`/functions/${name}`, 'DELETE', { confirm: name }); await reload(); onDeleted?.() },
  })

  /** `isPage` leaves out what the tabs of its page have already. */
  const actionsOf = (fn: FunctionInstance, isPage = false): Action[] => {
    const tab = (id: string, text: string) => (isPage ? [] : [{ name: text, onSelect: () => goTo(placeOf({ kind: 'function', name: fn.name }, id)) }])
    return [
      { name: 'Deploy again', onSelect: () => deploy(fn) },
      ...(fn.isPublic ? [{ name: 'Unpublish', onSelect: () => unpublish(fn) }] : mayPublish(fn) ? [{ name: 'Publish', onSelect: () => publish(fn) }] : []),
      ...tab('code', 'Code'), ...tab('output', 'Output'), ...tab('stats', 'Statistics'),
      ...(fn.config.private && fn.key ? [{ name: 'Deploy key', onSelect: () => setWithKey(fn) }] : []),
      { name: 'Delete', onSelect: () => remove(fn) },
    ]
  }
  const modals = (
    <>
      {withKey && <FunctionKeyModal fn={withKey} onReload={reload} onClose={() => setWithKey(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
  return { actionsOf, mayPublish, publish, remove, showKey: setWithKey, modals }
}

export const FunctionKeyModal = ({ fn: { name, key = '', config }, onReload, onClose }: { fn: FunctionInstance; onReload: () => Promise<void>; onClose: () => void }) =>
  <DeployKeyModal site={{ name, key, repository: config.repository ?? '' }} path={`/functions/${name}/deploy`} what="function" onReload={onReload} onClose={onClose} />
