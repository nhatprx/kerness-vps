import { useState } from 'react'
import { api } from '../lib.ts'
import type { Bucket, StorageKey, StorageRight, StorageRights } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal } from '../ui/ConfirmModal.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useAction, useCopy, useWhileShown } from '../ui/useAction.ts'
import { CloudflareNotice, DomainField, hostOf, useCloudflare, useSetDomain } from './DomainParts.tsx'

interface BucketProps { bucket: Bucket | null; roomGB: number; onSaved: () => Promise<void>; onClose: () => void }

/** Without a bucket it makes a new one. */
export function BucketModal({ bucket, roomGB, onSaved, onClose }: BucketProps) {
  const [name, setName] = useState('')
  const [limit, setLimit] = useState(String(bucket?.limitGB ?? Math.max(1, Math.min(10, roomGB))))
  const [origins, setOrigins] = useState(bucket?.origins.join('\n') ?? '')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const save = async () => {
    const rest = { limitGB: Number(limit), origins: origins.split('\n').map(line => line.trim().toLowerCase().replace(/\/$/, '')).filter(Boolean) }
    const isDone = await run(() => bucket ? api(`/storage/buckets/${bucket.name}`, 'PUT', rest) : api('/storage/buckets', 'POST', { name, ...rest }))
    if (!isDone) return
    await onSaved()
    close()
  }
  return (
    <Modal title={bucket ? `Change ${bucket.name}` : 'Create bucket'} submitLabel={bucket ? 'Save' : 'Create'} isPending={isPending} onSubmit={save} onClose={onClose}>
      {!bucket && <LabelledField label="Name" hint="Lowercase letters, digits and hyphens. It cannot be changed later." placeholder="shop-photos" required minLength={3} maxLength={63} pattern="[a-z0-9][a-z0-9\-]*[a-z0-9]"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />}
      <LabelledField label="Size limit, GB" hint="Apps cannot store more than this. You can change it later." type="number" required min={1} step={1} value={limit} onChange={e => setLimit(e.target.value)} />
      <LabelledField label="Websites that upload or read from the browser, one per line" hint="Only needed when a web page uses signed links itself, for example to upload a photo. Usually empty."
        rows={3} spellCheck={false} placeholder="https://shop.example.com" value={origins} onChange={e => setOrigins(e.target.value)} />
    </Modal>
  )
}

export interface NewKey { name: string; id: string; secret: string; bucket: string }
interface KeyProps { current: StorageKey | null; buckets: Bucket[]; onSaved: () => Promise<void>; onCreated: (key: NewKey) => void; onClose: () => void }

const RIGHTS = [{ value: '', name: 'No access' }, { value: 'read', name: 'Read' }, { value: 'write', name: 'Read and write' }]

/** Without a key it makes a new one. */
export function KeyModal({ current, buckets, onSaved, onCreated, onClose }: KeyProps) {
  const [name, setName] = useState('')
  const [rights, setRights] = useState<StorageRights>(current?.rights ?? {})
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const change = (bucket: string, right: string) => {
    const { [bucket]: _, ...others } = rights
    setRights(right ? { ...others, [bucket]: right as StorageRight } : others)
  }
  const save = () => run(async () => {
    if (current) await api(`/storage/keys/${current.id}`, 'PUT', { rights })
    else {
      const made = await api<{ id: string; secret: string }>('/storage/keys', 'POST', { name: name.trim(), rights })
      onCreated({ ...made, name: name.trim(), bucket: Object.keys(rights).sort()[0] ?? '' })
    }
    await onSaved()
    if (current) close()
  })
  return (
    <Modal title={current ? `Rights of ${current.name}` : 'Create key'} submitLabel={current ? 'Save' : 'Create'} isPending={isPending} onSubmit={save} onClose={onClose}>
      {!current && <LabelledField label="Name" hint="Which app is it for?" placeholder="shop" required maxLength={40} autoComplete="off" value={name} onChange={e => setName(e.target.value)} />}
      <p>What the key may do in each bucket. Give an app no more than it needs.</p>
      {buckets.map(({ name }) => <LabelledSelect key={name} label={name} options={RIGHTS} value={rights[name] ?? ''} onChange={right => change(name, right)} />)}
    </Modal>
  )
}

const INSIDE = 'http://127.0.0.1:3900'

/** What an app needs to know, with the key if it was just made. */
export function AppSettingsModal({ created, region, addresses, onClose }: { created: NewKey | null; region: string; addresses: string[]; onClose: () => void }) {
  const copy = useCopy()
  const text = [
    `AWS_ENDPOINT_URL=${INSIDE}`, `AWS_REGION=${region}`, `AWS_DEFAULT_REGION=${region}`, `AWS_ACCESS_KEY_ID=${created?.id ?? 'ID_OF_THE_KEY'}`, `AWS_SECRET_ACCESS_KEY=${created?.secret ?? 'SECRET_OF_THE_KEY'}`,
    `S3_BUCKET=${created?.bucket || 'NAME_OF_THE_BUCKET'}`, 'S3_FORCE_PATH_STYLE=true',
    ...(addresses[0] ? [`S3_PUBLIC_URL=${addresses[0]}`] : []),
  ].join('\n')
  return (
    <Modal title={created ? `Key for ${created.name}` : 'App settings'} size="medium" onClose={onClose}
      footer={<Button look="primary" onClick={() => copy(text)}>Copy</Button>}>
      {created && <p className="text-text">The secret is shown only once. Copy it now.</p>}
      <pre tabIndex={0} aria-label="Settings to copy" className="overflow-auto rounded-control border border-line bg-page p-3 font-mono text-micro">{text}</pre>
      <p>Put these in the settings (.env) of your app. S3 libraries of Amazon read the names that start with AWS by themselves. Turn on path style in the library, often called forcePathStyle.</p>
      <p>The instance of the app must be connected on the Instances tab. An app in a Docker container uses http://172.17.0.1:3900 instead of {INSIDE}.</p>
      {addresses[0] && <p>To make signed links for browsers, use a second S3 client with the endpoint {addresses[0]}.</p>}
    </Modal>
  )
}

export function AddressModal({ onChanged, onClose }: { onChanged: () => Promise<void>; onClose: () => void }) {
  const [name, setName] = useState('')
  const cloudflare = useCloudflare()
  const { isPending, set, question, answer } = useSetDomain()
  const close = useWhileShown(onClose)
  const add = async () => {
    const domain = hostOf(name)
    await set({ name: domain, path: `/storage/domains/${encodeURIComponent(domain)}`, success: `${domain} is set up. It can take a minute before it works.`, then: close })
    // Also after an error: a part may be done.
    await onChanged()
  }
  if (question) return <ConfirmModal confirmation={question} onClose={() => { answer(); void onChanged() }} />
  return (
    <Modal title="Add public address" size="medium" submitLabel={cloudflare.isMissing ? undefined : 'Add'} isPending={isPending} onSubmit={add} onClose={onClose}>
      <p>Storage can then be reached from the internet, through Cloudflare. Nobody can open a file without a key or a link that your app has signed. Cloudflare's free plan accepts at most 100 MB in one request, so apps send larger files in parts.</p>
      <CloudflareNotice cloudflare={cloudflare} />
      {!cloudflare.isMissing && <DomainField label="Domain" hint="A name you do not use yet. Its main domain must be at Cloudflare." placeholder="files.example.com" required zones={cloudflare.zones} value={name} onChange={setName} />}
    </Modal>
  )
}
