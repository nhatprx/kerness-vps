import { useState } from 'react'
import { goTo, placeOf } from '../app/routes.ts'
import { api } from '../lib.ts'
import type { DomainState, Me, Project, ProjectList, Site, Verb } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { OpenPortModal } from './OpenPort.tsx'
import { ProjectKeyModal } from './PoolShare.tsx'
import { leftOf, LimitsModal, roomFor, sumOf } from './ProjectForms.tsx'
import { PublishModal } from './Publish.tsx'
import { UploadModal } from './Upload.tsx'

/** What a developer may use, uses and has left, or null for everybody else. From the lists and not from `used` of the person, which is older right after something was made. */
export function allowanceOf({ isOwner, name, limits }: Me, projects: Project[], sites: Site[] | null) {
  if (isOwner || !limits || limits.projects === 0) return null
  const used = sumOf(projects.filter(({ owner }) => owner === name), sites?.filter(({ owner }) => owner === name))
  return { allowed: limits, used, left: leftOf(limits, used) }
}

type Open = { kind: 'limits' | 'publish' | 'browser' | 'upload'; name: string; port?: number | undefined }
interface Props { me: Me; hasPool: boolean; list: ProjectList | null; sites: Site[] | null; web: DomainState | null; reload: () => Promise<void>; reloadWeb: () => Promise<void> }

/** What can be done with a machine, with or without an app, the same in the list and on its own page. */
export function useProjectActions({ me, hasPool, list, sites, reload, reloadWeb }: Props) {
  const { isOwner, name: myName, rights } = me
  const { run } = useAction()
  const toast = useToast()
  const [open, setOpen] = useState<Open | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  /** Of a machine that just got Agent Pool. The server shows it only once. */
  const [poolKey, setPoolKey] = useState<{ project: string; value: string } | null>(null)

  // The rights of the person are a little older than the list, so something new of their own may not be in there yet.
  const isOwn = ({ owner }: Project) => isOwner || (owner !== '' && owner === myName)
  const mayManage = (project: Project) => isOwn(project) || rights[project.name] === 'manage'
  const mayPublish = ({ canPublish, address }: Project) => canPublish && (isOwner || address !== '')

  /** Does not wait: the work can take minutes, and the list shows it as `busy`. */
  const start = (path: string, method: string, body: unknown) => {
    void run(async () => {
      const { note } = await api<{ note?: string }>(path, method, body)
      if (note) toast(note)
    }).then(reload)
    // The server has marked it as busy by then.
    setTimeout(reload, 500)
  }
  const setState = (name: string, verb: Verb) => start(`/projects/${name}/state`, 'POST', { verb })
  const ask = (rest: Omit<Confirmation, 'action'>, action: () => void) => setConfirmation({ ...rest, action: async () => action() })

  const changePool = ({ name, pool }: Project) => setConfirmation(pool ? {
    title: `Stop using Agent Pool in ${name}?`, button: 'Stop using it',
    text: 'Programs in the instance can no longer use your accounts, and its key ends.',
    action: async () => { await api(`/projects/${name}/pool`, 'PUT', { on: false }); await reload() },
  } : {
    title: `Use Agent Pool in ${name}?`, button: 'Use it',
    text: 'Programs in the instance can then use your Claude and Codex accounts, with a key made for it. Everybody who can open the instance can read that key, so this only works for one that you share with nobody.',
    action: async () => {
      const { key } = await api<{ key: string }>(`/projects/${name}/pool`, 'PUT', { on: true })
      setPoolKey({ project: name, value: key })
      await reload()
    },
  })
  const remove = ({ name }: Project) => ask({
    title: `Delete instance ${name}?`, button: 'Delete', isDanger: true, typeName: name,
    text: 'This Linux machine and all data in it, also its app and databases, are deleted for good. This cannot be undone.',
  }, () => { start(`/projects/${name}`, 'DELETE', { confirm: name }); goTo('#instances') })
  const change = ({ name }: Project) => setOpen({ kind: 'limits', name })
  const publish = ({ name, app }: Project) => setOpen({ kind: 'publish', name, port: app?.port })
  const openInBrowser = ({ name, app }: Project) => setOpen({ kind: 'browser', name, port: app?.port })

  /** `isPage` leaves out what the tabs of its page have already. */
  const actionsOf = (project: Project, isPage = false): Action[] => {
    const { name, state, busy, pool } = project
    if (busy) return []
    const tab = (id: string, text: string) => (isPage ? [] : [{ name: text, onSelect: () => goTo(placeOf({ kind: 'project', name }, id)) }])
    if (!mayManage(project)) return tab('stats', 'Statistics')
    const isOff = state === 'stopped'
    return [
      ...(state === 'running' ? [...tab('terminal', 'Terminal'), { name: 'Upload files', onSelect: () => setOpen({ kind: 'upload', name }) }] : []),
      ...tab('stats', 'Statistics'),
      ...(isOwner && state === 'running' ? [{ name: 'Open in browser', onSelect: () => openInBrowser(project) }] : []),
      ...(mayPublish(project) ? [{ name: 'Publish', onSelect: () => publish(project) }] : []),
      ...(isOwn(project) ? [{ name: 'Change resources', onSelect: () => change(project) }, ...tab('domains', 'Domains')] : []),
      ...(isOwner && (pool || hasPool) ? [{ name: pool ? 'Stop using Agent Pool' : 'Use Agent Pool', onSelect: () => changePool(project) }] : []),
      ...(isOff ? [{ name: 'Start', onSelect: () => setState(name, 'start') }] : [
        { name: 'Restart', onSelect: () => ask({ title: `Restart ${name}?`, text: 'Everything in this instance is interrupted for a moment.', button: 'Restart' }, () => setState(name, 'restart')) },
        { name: 'Stop', onSelect: () => ask({ title: `Stop ${name}?`, text: 'Everything in this instance stops until you start it again. The data is kept.', button: 'Stop' }, () => setState(name, 'stop')) },
      ]),
      ...(isOwn(project) ? [{ name: 'Delete', onSelect: () => remove(project) }] : []),
    ]
  }

  /** As it is now, because its ports change while the form is open. */
  const shown = list?.projects.find(({ name }) => name === open?.name)
  const left = list && allowanceOf(me, list.projects, sites)?.left
  const close = () => setOpen(null)
  const modals = (
    <>
      {open?.kind === 'limits' && shown && list && <LimitsModal project={shown} capacity={left ? roomFor(shown, left) : list.capacity} list={list} onClose={close} onSaved={reload} />}
      {open?.kind === 'publish' && shown && <PublishModal project={shown} port={open.port} onChanged={async () => { await Promise.all([reload(), reloadWeb()]) }} onClose={close} />}
      {open?.kind === 'browser' && <OpenPortModal project={open.name} port={open.port} onClose={close} />}
      {open?.kind === 'upload' && <UploadModal project={open.name} onClose={close} />}
      {/* The question before is still open when the key comes. */}
      {poolKey && !confirmation && <ProjectKeyModal {...poolKey} onClose={() => setPoolKey(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
  return { actionsOf, isOwn, mayManage, mayPublish, change, changePool, remove, publish, openInBrowser, start: (name: string) => setState(name, 'start'), modals }
}
