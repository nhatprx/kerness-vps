import { useState, type ReactNode } from 'react'
import { api, bytes, num, usePoll } from '../lib.ts'
import type { Bucket, Domain, DomainState, Project, ProjectList, StorageKey, StorageRights, StorageState } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures, Meter, toneOf } from '../ui/Figures.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { Tabs } from '../ui/Tabs.tsx'
import { useAction } from '../ui/useAction.ts'
import { DomainLink } from './ProjectDomains.tsx'
import { AddressModal, AppSettingsModal, BucketModal, KeyModal, type NewKey } from './StorageForms.tsx'

const GB = 1024 ** 3
const TABS = [{ id: 'buckets', name: 'Buckets' }, { id: 'keys', name: 'Keys' }, { id: 'projects', name: 'Projects' }, { id: 'public', name: 'Public' }] as const
type Tab = (typeof TABS)[number]['id']
type Open = { bucket: Bucket | null } | { key: StorageKey | null } | { settings: NewKey | null } | 'address'

export function StoragePage() {
  const { data, error, reload } = usePoll<StorageState>('/storage', 5000)
  const { data: projects, error: projectsError, reload: reloadProjects } = usePoll<ProjectList>('/projects', 5000)
  const { data: web, error: webError, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const [tab, setTab] = useState<Tab>('buckets')
  const [open, setOpen] = useState<Open | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isPending, run } = useAction()
  if (!data) return <Loading error={error} />

  const { buckets, keys, roomGB, paused, region } = data
  const domains = web?.domains.filter(({ storage }) => storage) ?? []
  const addresses = domains.map(({ name }) => `https://${name}`)

  const bucketActions = (bucket: Bucket): Action[] => [
    { name: 'Change', onSelect: () => setOpen({ bucket }) },
    { name: 'Delete', onSelect: () => setConfirmation({
      title: `Delete bucket ${bucket.name}?`, button: 'Delete', isDanger: true, typeName: bucket.name,
      text: bucket.objects > 0
        ? `This bucket is not empty. ${files(bucket.objects)} with ${bytes(bucket.bytes)} are deleted for good, which can take a few minutes. This cannot be undone.`
        : 'The bucket is empty. Apps that use it stop working.',
      action: async () => { await api(`/storage/buckets/${bucket.name}`, 'DELETE', { confirm: bucket.name, withFiles: bucket.objects > 0 }); await reload() },
    }) },
  ]
  const keyActions = (key: StorageKey): Action[] => [
    { name: 'Change rights', onSelect: () => setOpen({ key }) },
    { name: 'Delete', onSelect: () => setConfirmation({
      title: `Delete key ${key.name}?`, button: 'Delete', isDanger: true,
      text: 'Apps that use this key lose access right away. The files are kept.',
      action: async () => { await api(`/storage/keys/${key.id}`, 'DELETE'); await reload() },
    }) },
  ]
  const connect = (name: string, on: boolean) => run(() => api(`/projects/${name}/storage`, 'PUT', { on }), on ? `${name} can use Storage now` : `${name} cannot use Storage any more`).then(reloadProjects)
  const projectActions = ({ name, storage, busy }: Project): Action[] =>
    busy || isPending ? [] : [{ name: storage ? 'Disconnect' : 'Connect', onSelect: () => { void connect(name, !storage) } }]
  const domainActions = ({ name }: Domain): Action[] => [{ name: 'Remove', onSelect: () => setConfirmation({
    title: `Remove ${name}?`, button: 'Remove', text: 'Links to files at this address stop working. The files are kept.',
    action: async () => { await api(`/storage/domains/${name}`, 'DELETE').finally(reloadWeb) },
  }) }]

  const createBucket = <Button look="primary" onClick={() => setOpen({ bucket: null })}>Create bucket</Button>
  const createKey = <Button look="primary" onClick={() => setOpen({ key: null })}>Create key</Button>
  const addAddress = <Button look="primary" disabled={!web} onClick={() => setOpen('address')}>Add address</Button>
  const isEmpty = { buckets: buckets.length === 0, keys: keys.length === 0 || buckets.length === 0, projects: true, public: domains.length === 0 }[tab]
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">Your own S3. Apps keep files such as photos and documents here, in buckets, with any S3 library.</p>
        <div className="flex flex-wrap gap-2">
          {buckets.length > 0 && <Button onClick={() => setOpen({ settings: null })}>App settings</Button>}
          {!isEmpty && { buckets: createBucket, keys: createKey, projects: null, public: addAddress }[tab]}
        </div>
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      {paused && <Notice tone="danger">The disk of the VPS is nearly full. Apps can read their files but not write, until there is more space.</Notice>}
      {tab === 'projects' && projectsError && <Notice tone="danger">{projectsError}</Notice>}
      {tab === 'public' && (web?.error ?? webError) && <Notice tone="warning">{web?.error ?? webError}</Notice>}
      <Room buckets={buckets} roomGB={roomGB} />
      <Tabs<Tab> label="Part of Storage" tabs={[...TABS]} active={tab} onSelect={setTab} />

      {tab === 'buckets' && <Table label="Buckets" items={buckets} idOf={({ name }) => name} actionsOf={bucketActions} isPaged={buckets.length > 25}
        empty={<Empty title="No buckets yet" text="A bucket is a place for the files of one app. Storage only runs once there is one." action={createBucket} />}
        columns={[
          { name: 'Bucket', show: ({ name, origins }) => <TwoLines main={name} sub={origins.length > 0 ? `Open to pages of ${origins.join(', ')}` : 'Only for apps'} /> },
          { name: 'Used', width: 'w-44', show: bucket => <Used bucket={bucket} /> },
          { name: 'Files', width: 'w-28', isNumber: true, show: ({ objects }) => num(objects) },
        ]} />}
      {tab === 'keys' && <Table label="Keys" items={keys} idOf={({ id }) => id} nameOf={({ name }) => name} actionsOf={keyActions} isPaged={keys.length > 25}
        empty={buckets.length === 0 ? <Empty title="No keys yet" text="Create a bucket first." action={createBucket} />
          : <Empty title="No keys yet" text="An app needs a key to use a bucket. Give each app its own." action={createKey} />}
        columns={[
          { name: 'Key', show: ({ id, name }) => <TwoLines main={name} sub={id} /> },
          { name: 'Rights', width: 'w-1/2', isWrapped: true, show: ({ rights }) => describe(rights) },
        ]} />}
      {tab === 'projects' && <Table label="Projects" items={projects?.projects ?? []} idOf={({ name }) => name} actionsOf={projectActions}
        empty={projects ? 'No projects yet.' : 'Loading…'}
        columns={[
          { name: 'Project', show: ({ name }) => name },
          { name: 'Storage', width: 'w-1/2', show: ({ storage, busy }) => busy ? <Status tone="info">{`${busy}…`}</Status>
            : <Status tone={storage ? 'success' : 'neutral'}>{storage ? 'Connected' : 'Not connected'}</Status> },
        ]} />}
      {tab === 'public' && <Table label="Public addresses" items={domains} idOf={({ name }) => name} actionsOf={domainActions}
        empty={<Empty title="No public address" text="With an address, an app can hand out signed links that open in any browser. Without one, Storage is only for your projects." action={addAddress} />}
        columns={[
          { name: 'Address', show: domain => <DomainLink domain={domain} /> },
          { name: 'State', width: 'w-1/2', show: () => <Status tone={web?.connected ? 'success' : 'info'}>{web?.connected ? 'Connected' : 'Connecting…'}</Status> },
        ]} />}

      {open === 'address' && web && <AddressModal hasToken={web.hasToken} onChanged={reloadWeb} onClose={() => setOpen(null)} />}
      {open && open !== 'address' && 'bucket' in open && <BucketModal bucket={open.bucket} roomGB={roomGB} onSaved={reload} onClose={() => setOpen(null)} />}
      {open && open !== 'address' && 'key' in open && <KeyModal current={open.key} buckets={buckets} onSaved={reload} onCreated={settings => setOpen({ settings })} onClose={() => setOpen(null)} />}
      {open && open !== 'address' && 'settings' in open && <AppSettingsModal created={open.settings} region={region} addresses={addresses} onClose={() => setOpen(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

const files = (count: number) => `${num(count)} file${count === 1 ? '' : 's'}`

const describe = (rights: StorageRights) =>
  Object.entries(rights).sort().map(([bucket, right]) => `${bucket}: ${right === 'write' ? 'read and write' : 'read'}`).join(' · ') || 'None'

const Empty = ({ title, text, action }: { title: string; text: string; action: ReactNode }) => (
  <div className="flex flex-col items-center gap-3"><p className="text-small text-text">{title}</p><p className="max-w-110">{text}</p>{action}</div>
)

function Used({ bucket: { bytes: used, limitGB } }: { bucket: Bucket }) {
  const percent = (used / (limitGB * GB)) * 100
  return (
    <div className="flex flex-col gap-1 tabular-nums @max-3xl:w-44">
      <span>{bytes(used)} / {limitGB} GB</span>
      <Meter label="Used" percent={percent} tone={toneOf(percent)} />
    </div>
  )
}

function Room({ buckets, roomGB }: { buckets: Bucket[]; roomGB: number }) {
  const used = buckets.reduce((sum, bucket) => sum + bucket.bytes, 0)
  const limit = buckets.reduce((sum, bucket) => sum + bucket.limitGB, 0)
  return <Figures label="Space for Storage" figures={[
    { name: 'Used', value: bytes(used), percent: limit > 0 ? (used / (limit * GB)) * 100 : 0, detail: limit > 0 ? `Of ${num(limit)} GB given to buckets` : 'Nothing given to buckets yet' },
    { name: 'Room left', value: `${num(roomGB)} GB`, detail: 'For new buckets or higher limits. Space that projects may still need is not counted.' },
  ]} />
}
