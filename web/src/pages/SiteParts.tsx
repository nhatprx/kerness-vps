import { useState } from 'react'
import { api } from '../lib.ts'
import type { DomainState, Me, Site } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Status } from '../ui/Status.tsx'
import { useToast } from '../ui/toast.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useAction } from '../ui/useAction.ts'
import { LOCAL } from './AddressParts.tsx'
import { useOpenTab } from './openTab.ts'
import { DomainsModal } from './ProjectDomains.tsx'
import { otherName, type Given } from './Publish.tsx'
import { DeployKeyModal, SiteModal } from './SiteForms.tsx'

/** Without a domain, a site opens for the owner of the VPS at an address of vps-connect. The WireGuard apps do not have that. */
export const canPreview = () => location.hostname === 'localhost'
export const previewOf = (name: string) => `/sites/${name}/open`

export function SiteState({ site: { live, error, deployments: [last] } }: { site: Site }) {
  if (last?.state === 'waiting') return <Status tone="info">Waiting to build</Status>
  if (last?.state === 'building') return <Status tone="info">Building…</Status>
  if (error) return <Status tone="warning">{live ? 'Live, no access' : 'No access'}</Status>
  if (!last) return <Status tone="info">Checking…</Status>
  if (last.state === 'failed') return <Status tone={live ? 'warning' : 'danger'}>{live ? 'Live, last one failed' : 'Failed'}</Status>
  return <Status tone="success">Live</Status>
}

type Open = { kind: 'change' | 'domains' | 'key' | 'preview'; site: Site }
interface Props { me: Me; sites: Site[] | null; web: DomainState | null; reload: () => Promise<void>; reloadWeb: () => Promise<void>; onDeleted?: () => void }

/** What can be done with a site, the same in the list and on its own page. */
export function useSiteActions({ me: { isOwner, name: myName }, sites, web, reload, reloadWeb, onDeleted }: Props) {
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

  const actionsOf = (site: Site): Action[] => {
    const { name, address, isPublic, owner, canManage, canPublish } = site
    if (!canManage) return []
    const isOwn = isOwner || owner === myName
    const path = `/sites/${name}/public`
    const publish = { name: 'Publish', onSelect: () => { void run(async () => {
      const given = await api<Given>(path, 'PUT')
      toast(`${otherName(given) || `${given.address} is set up.`} It can take a minute before it opens.`)
      await Promise.all([reload(), reloadWeb()])
    }) } }
    const unpublish = { name: 'Unpublish', onSelect: () => setConfirmation({
      title: `Unpublish ${name}?`, button: 'Unpublish', text: `${address} stops working right away. Domains that you added yourself stay. You can publish the site again at any time.`,
      action: async () => { await api(path, 'DELETE'); await Promise.all([reload(), reloadWeb()]) },
    }) }
    return [
      // Also where it cannot work, or nobody would find out where it does.
      ...(isOwner && site.live ? [{ name: 'Open preview', onSelect: () => { if (canPreview()) openTab(previewOf(name)); else setOpen({ kind: 'preview', site }) } }] : []),
      { name: 'Deploy again', onSelect: () => { void run(() => api(`/sites/${name}/deploy`, 'POST'), `${name} is built from its newest commit`).then(reload) } },
      ...(address && canPublish ? [isPublic ? unpublish : publish] : []),
      ...(isOwner ? [{ name: 'Domains', onSelect: () => setOpen({ kind: 'domains', site }) }] : []),
      { name: 'Change', onSelect: () => setOpen({ kind: 'change', site }) },
      ...(site.private ? [{ name: 'Deploy key', onSelect: () => setOpen({ kind: 'key', site }) }] : []),
      ...(isOwn ? [{ name: 'Delete', onSelect: () => setConfirmation({
        title: `Delete site ${name}?`, button: 'Delete', isDanger: true, typeName: name,
        text: 'The site goes offline, and its deployments and domains are removed from the VPS. The repository at GitHub stays as it is.',
        action: async () => { await api(`/sites/${name}`, 'DELETE', { confirm: name }); await reload(); onDeleted?.() },
      }) }] : []),
    ]
  }
  const modals = (
    <>
      {open?.kind === 'change' && <SiteModal site={open.site} onClose={close} onSaved={name => onSaved(name, open.site.key)} />}
      {open?.kind === 'domains' && web && <DomainsModal target={{ site: open.site.name }} state={web} onChanged={reloadWeb} onClose={close} />}
      {open?.kind === 'preview' && <PreviewModal name={open.site.name} onClose={close} />}
      {open?.kind === 'key' && <DeployKeyModal site={open.site} onReload={reload} onClose={close} />}
      {needsKey && <DeployKeyModal site={needsKey} onReload={reload} onClose={() => setSaved(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
  return { actionsOf, onSaved, modals }
}

const PreviewModal = ({ name, onClose }: { name: string; onClose: () => void }) => (
  <Modal title={`Open preview of ${name}`} onClose={onClose}>
    <p>A preview opens only on a computer that is connected with VPS Connect. Open the dashboard there at <span className="text-text">{LOCAL}</span>, and choose Open preview again.</p>
    <p>It does not work with the WireGuard app, such as on a phone, or at an address of the dashboard on the internet.</p>
  </Modal>
)
