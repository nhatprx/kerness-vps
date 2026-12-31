import { useState } from 'react'
import { goTo, placeOf } from '../app/routes.ts'
import { api } from '../lib.ts'
import type { DomainState, Me, Site } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import type { Tone } from '../ui/Status.tsx'
import { useToast } from '../ui/toast.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useAction } from '../ui/useAction.ts'
import { LOCAL } from './AddressParts.tsx'
import { useOpenTab } from './openTab.ts'
import { DeployKeyModal, SiteModal } from './SiteForms.tsx'

/** Without a domain, a site opens for the owner of the VPS at an address of vps-connect. The WireGuard apps do not have that. */
export const canPreview = () => location.hostname === 'localhost'
export const previewOf = (name: string) => `/sites/${name}/open`

export function siteStateOf({ live, error, deployments: [last] }: Site): { tone: Tone; text: string } {
  if (last?.state === 'waiting') return { tone: 'info', text: 'Waiting to build' }
  if (last?.state === 'building') return { tone: 'info', text: live ? 'Building a new version…' : 'Building…' }
  if (error) return { tone: 'warning', text: live ? 'Live, no access' : 'No access to the code' }
  if (!last) return { tone: 'info', text: 'Checking…' }
  if (last.state === 'failed') return live ? { tone: 'warning', text: 'Last deployment failed' } : { tone: 'danger', text: 'Deployment failed' }
  return { tone: 'success', text: 'Live' }
}

type Open = { kind: 'change' | 'key' | 'preview'; site: Site }
interface Props { me: Me; sites: Site[] | null; web: DomainState | null; reload: () => Promise<void>; reloadWeb: () => Promise<void>; onDeleted?: () => void }

/** What can be done with a site, the same in the list and on its own page. */
export function useSiteActions({ me: { isOwner, name: myName }, sites, reload, reloadWeb, onDeleted }: Props) {
  const { run } = useAction()
  const toast = useToast()
  const { openTab } = useOpenTab()
  const [open, setOpen] = useState<Open | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  /** The site that was just saved, with the deploy key it had before. */
  const [saved, setSaved] = useState<{ name: string; key: string } | null>(null)
  const needsKey = sites?.find(({ name, key, private: isPrivate }) => isPrivate && name === saved?.name && key !== saved.key)
  const close = () => setOpen(null)
  const onSaved = async (name: string, key = '') => { await reload(); setSaved({ name, key }) }

  const isOwn = ({ owner }: Site) => isOwner || owner === myName
  const mayPublish = ({ address, canPublish }: Site) => address !== '' && canPublish
  const publish = ({ name, address }: Site) => { void run(async () => {
    await api(`/sites/${name}/public`, 'PUT')
    toast(`Creating ${address}`)
    await Promise.all([reload(), reloadWeb()])
  }) }
  const unpublish = ({ name, address }: Site) => setConfirmation({
    title: `Unpublish ${name}?`, button: 'Unpublish', text: `${address} stops working right away. Domains that you added yourself stay. You can publish the site again at any time.`,
    action: async () => { await api(`/sites/${name}/public`, 'DELETE'); await Promise.all([reload(), reloadWeb()]) },
  })
  const deploy = ({ name }: Site) => { void run(() => api(`/sites/${name}/deploy`, 'POST'), `${name} is built from its newest commit`).then(reload) }
  // Also where it cannot work, or nobody would find out where it does.
  const preview = (site: Site) => { if (canPreview()) openTab(previewOf(site.name)); else setOpen({ kind: 'preview', site }) }
  const change = (site: Site) => setOpen({ kind: 'change', site })
  const showKey = (site: Site) => setOpen({ kind: 'key', site })
  const remove = ({ name }: Site) => setConfirmation({
    title: `Delete instance ${name}?`, button: 'Delete', isDanger: true, typeName: name,
    text: 'The site goes offline, and its deployments and domains are removed from the VPS. The repository at GitHub stays as it is.',
    action: async () => { await api(`/sites/${name}`, 'DELETE', { confirm: name }); await reload(); onDeleted?.() },
  })

  /** `isPage` leaves out what the tabs of its page have already. */
  const actionsOf = (site: Site, isPage = false): Action[] => {
    const tab = (id: string, text: string) => (isPage ? [] : [{ name: text, onSelect: () => goTo(placeOf({ kind: 'site', name: site.name }, id)) }])
    if (!site.canManage) return tab('stats', 'Statistics')
    return [
      ...(isOwner && site.live ? [{ name: 'Open preview', onSelect: () => preview(site) }] : []),
      { name: 'Deploy again', onSelect: () => deploy(site) },
      ...(mayPublish(site) ? [site.isPublic ? { name: 'Unpublish', onSelect: () => unpublish(site) } : { name: 'Publish', onSelect: () => publish(site) }] : []),
      ...tab('stats', 'Statistics'),
      ...(isOwner ? tab('domains', 'Domains') : []),
      { name: 'Change', onSelect: () => change(site) },
      ...(site.private && site.key ? [{ name: 'Deploy key', onSelect: () => showKey(site) }] : []),
      ...(isOwn(site) ? [{ name: 'Delete', onSelect: () => remove(site) }] : []),
    ]
  }
  const modals = (
    <>
      {open?.kind === 'change' && <SiteModal site={open.site} onClose={close} onSaved={name => onSaved(name, open.site.key)} />}

      {open?.kind === 'preview' && <PreviewModal name={open.site.name} onClose={close} />}
      {open?.kind === 'key' && <DeployKeyModal site={open.site} onReload={reload} onClose={close} />}
      {needsKey && <DeployKeyModal site={needsKey} onReload={reload} onClose={() => setSaved(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
  return { actionsOf, isOwn, mayPublish, publish, unpublish, deploy, preview, change, showKey, remove, modals }
}

const PreviewModal = ({ name, onClose }: { name: string; onClose: () => void }) => (
  <Modal title={`Open preview of ${name}`} onClose={onClose}>
    <p>A preview opens only on a computer that is connected with VPS Connect. Open the dashboard there at <span className="text-text">{LOCAL}</span>, and choose Open preview again.</p>
    <p>It does not work with the WireGuard app, such as on a phone, or at an address of the dashboard on the internet.</p>
  </Modal>
)
