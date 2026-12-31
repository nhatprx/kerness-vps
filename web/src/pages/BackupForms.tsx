import { useEffect, useMemo, useState } from 'react'
import { api, bytes, dateTime, usePoll } from '../lib.ts'
import type { BackupItem, BackupPlace, BackupSettings, BackupVersions } from '../types.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Notice } from '../ui/Notice.tsx'
import { SettingRow } from '../ui/SettingRow.tsx'
import { useAction, useCopy, useWhileShown } from '../ui/useAction.ts'

interface ScheduleProps { current: BackupSettings; onSaved: () => Promise<void>; onClose: () => void }

export function ScheduleModal({ current, onSaved, onClose }: ScheduleProps) {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
  const [time, setTime] = useState(current.time)
  const [snapshotDays, setSnapshotDays] = useState(String(current.snapshotDays))
  const [copyDays, setCopyDays] = useState(String(current.copyDays))
  const [uploadMbit, setUploadMbit] = useState(String(current.uploadMbit))
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const save = async () => {
    const next: BackupSettings = { time, zone, snapshotDays: Number(snapshotDays), copyDays: Number(copyDays), uploadMbit: Number(uploadMbit) }
    if (!await run(() => api('/backups', 'PUT', next), 'Saved')) return
    await onSaved()
    close()
  }
  return (
    <Modal title="Schedule" size="medium" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <SettingRow label="Every day at" hint={`In your time zone, ${zone}. Choose a quiet hour in which the host computer is on.`} type="time" required value={time} onChange={setTime} />
      <SettingRow label="Keep snapshots for" hint="More days need more space on the VPS. A snapshot only takes the space of what has changed since." unit="days" type="number" required min={1} max={90} value={snapshotDays} onChange={setSnapshotDays} />
      <SettingRow label="Keep outside copies for" hint="The last copy of each instance and of Agent Pool always stays, also after you delete them." unit="days" type="number" required min={1} max={3650} value={copyDays} onChange={setCopyDays} />
      <SettingRow label="Limit the upload to" hint="In Mbit/s, so that the internet at home does not get slow. 0 is no limit." type="number" required min={0} max={10000} value={uploadMbit} onChange={setUploadMbit} />
    </Modal>
  )
}

const SERVICES = [
  { value: 'r2', name: 'Cloudflare R2', endpoint: 'https://ACCOUNT_ID.r2.cloudflarestorage.com', hint: 'Shown as the S3 API in the settings of the bucket, without the name of the bucket at the end.' },
  { value: 'b2', name: 'Backblaze B2', endpoint: 'https://s3.us-west-004.backblazeb2.com', hint: 'Shown next to the bucket.' },
  { value: 'other', name: 'Other S3-compatible service', endpoint: 'https://s3.example.com', hint: 'Without the name of the bucket. For a NAS at home you can use its IP address with http://.' },
]

/** `onDone` gets the new password, or "" when the typed one stays. */
interface PlaceProps { current: BackupPlace | null; onSaved: () => Promise<void>; onDone: (password: string) => void; onClose: () => void }

export function PlaceModal({ current, onSaved, onDone, onClose }: PlaceProps) {
  const [service, setService] = useState(!current || current.endpoint.includes('.r2.') ? 'r2' : current.endpoint.includes('backblaze') ? 'b2' : 'other')
  const [endpoint, setEndpoint] = useState(current?.endpoint ?? '')
  const [region, setRegion] = useState(current?.region ?? '')
  const [bucket, setBucket] = useState(current?.bucket ?? '')
  const [folder, setFolder] = useState(current?.folder ?? 'vps')
  const [accessKey, setAccessKey] = useState('')
  const [secretKey, setSecretKey] = useState('')
  const [password, setPassword] = useState('')
  const { isPending, run } = useAction()
  const done = useWhileShown(onDone)
  const about = SERVICES.find(({ value }) => value === service)!
  const hasRegion = service === 'other'
  const text = { autoComplete: 'off', autoCapitalize: 'none', spellCheck: false }
  const save = () => run(async () => {
    const { password: made } = await api<{ password: string }>('/backups/place', 'PUT', { endpoint, region: hasRegion ? region : '', bucket, folder, accessKey, secretKey, password })
    await onSaved()
    done(made)
  })
  return (
    <Modal title={current ? 'Change the place' : 'Set up copies outside the VPS'} size="medium" submitLabel={isPending ? 'Testing…' : 'Connect'} isPending={isPending} onSubmit={save} onClose={onClose}>
      <LabelledSelect label="Service" options={SERVICES} value={service} onChange={setService} />
      <p>Create a private bucket there, and a key that can read and write in this bucket only.</p>
      <LabelledField label="Endpoint" hint={about.hint} placeholder={about.endpoint} required maxLength={300} {...text} value={endpoint} onChange={e => setEndpoint(e.target.value)} />
      <div className="grid grid-cols-2 gap-3">
        <LabelledField label="Bucket" placeholder="my-vps-backups" required {...text} value={bucket} onChange={e => setBucket(e.target.value)} />
        <LabelledField label="Folder" hint="One per VPS." required {...text} value={folder} onChange={e => setFolder(e.target.value)} />
      </div>
      {hasRegion && <LabelledField label="Region" hint="Leave it empty if your service does not mention one." {...text} value={region} onChange={e => setRegion(e.target.value)} />}
      <LabelledField label="Access key" hint={service === 'b2' ? 'Backblaze calls it keyID.' : undefined} required {...text} value={accessKey} onChange={e => setAccessKey(e.target.value)} />
      <LabelledField label="Secret key" hint={service === 'b2' ? 'Backblaze calls it applicationKey.' : undefined} type="password" required autoComplete="off" value={secretKey} onChange={e => setSecretKey(e.target.value)} />
      <LabelledField label="Password of existing backups" hint="Only if there are backups at this place already, for example those of an old VPS. Otherwise leave it empty, and you get a new password in the next step."
        {...text} value={password} onChange={e => setPassword(e.target.value)} />
    </Modal>
  )
}

interface PasswordProps { password: string; isConfirmed: boolean; onSaved: () => Promise<void>; onClose: () => void }

/** Before the first copy, the password has to come back from where the owner keeps it. */
export function PasswordModal({ password, isConfirmed, onSaved, onClose }: PasswordProps) {
  const [isAsking, setIsAsking] = useState(false)
  const [typed, setTyped] = useState('')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const copy = useCopy()
  const url = useMemo(() => URL.createObjectURL(new Blob([`Password for the backups of my VPS\n\n${password}\n\nWithout it, the backups cannot be read. Do not keep it only on the VPS or the host computer.\n`], { type: 'text/plain' })), [password])
  useEffect(() => () => URL.revokeObjectURL(url), [url])
  const confirm = async () => {
    if (!await run(() => api('/backups/place/confirm', 'POST', { password: typed }), 'Set up. The first copy starts soon.')) return
    await onSaved()
    close()
  }
  if (isAsking) return (
    <Modal title="Is the password safe?" size="medium" onSubmit={confirm} onClose={onClose}
      footer={<><Button onClick={() => setIsAsking(false)}>Back</Button><Button type="submit" look="primary" disabled={isPending}>{isPending ? 'Setting up…' : 'Confirm'}</Button></>}>
      <p>Open the place where you saved the password, and copy it from there. The copies start after this.</p>
      <LabelledField label="Password" required autoFocus autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} />
    </Modal>
  )
  return (
    <Modal title="Password of the backups" size="medium" onClose={onClose}
      footer={<>
        <a className={buttonClass()} href={url} download="vps-backup-password.txt">Download</a>
        <Button look={isConfirmed ? 'primary' : 'secondary'} onClick={() => copy(password)}>Copy</Button>
        {!isConfirmed && <Button look="primary" onClick={() => setIsAsking(true)}>I have saved it</Button>}
      </>}>
      <p className="rounded-control border border-line bg-page p-3 text-center font-mono text-small text-text">{password}</p>
      <Notice tone="warning">Without this password the copies are worthless after the host computer dies. Nobody can recover it, neither the service nor this program.</Notice>
      <p>Keep it in a password manager or on paper. Do not keep it only on the VPS or the host computer.</p>
    </Modal>
  )
}

interface RestoreProps {
  item: BackupItem
  onStart: (path: string, method: string, body: unknown, success: string) => void
  onDelete: (path: string, moment: string) => void
  onClose: () => void
}

export function RestoreModal({ item: { kind, name, label, exists }, onStart, onDelete, onClose }: RestoreProps) {
  const isProject = kind === 'project'
  const path = isProject ? `/projects/${name}` : `/backups/folders/${name}`
  const { data, error } = usePoll<BackupVersions>(isProject ? `${path}/backups` : path, 30_000)
  const [chosen, setChosen] = useState<string | null>(null)
  const [way, setWay] = useState('new')
  const [as, setAs] = useState(exists ? '' : name)
  const [typed, setTyped] = useState('')

  const versions = [
    ...(data?.snapshots.map(one => ({ value: `snapshot ${one.name}`, at: one.createdAt, text: one.automatic || !isProject ? 'snapshot' : 'snapshot, taken by hand' })) ?? []),
    ...(data?.copies.map(one => ({ value: `copy ${one.id}`, at: one.createdAt, text: `outside copy, ${bytes(one.size)}` })) ?? []),
  ].sort((a, b) => b.at - a.at).map(({ value, at, text }) => ({ value, name: `${dateTime(at)}, ${text}` }))
  // The newest one when they arrive, and then only what the owner chooses: a newer one, or one that is gone, must not change what comes back.
  if (chosen === null && versions[0]) setChosen(versions[0].value)
  const version = versions.find(({ value }) => value === chosen)?.value ?? ''
  const [source = '', id = ''] = version.split(' ')
  const isInPlace = isProject && exists && source === 'snapshot' && way === 'back'

  const restore = () => {
    const from = { [source]: id }
    if (isProject) onStart(`${path}/restore`, 'POST', { ...from, as: isInPlace ? name : as, confirm: isInPlace ? typed : '' }, `Restored ${isInPlace ? name : as}`)
    else onStart(`${path}/restore`, 'POST', from, `Restored ${label}`)
    onClose()
  }
  return (
    <Modal title={`Restore ${label}`} size="medium" onSubmit={restore} onClose={onClose} footer={<>
      {isProject && source === 'snapshot' && <Button className="mr-auto" onClick={() => onDelete(`${path}/snapshots/${id}`, versions.find(({ value }) => value === version)?.name ?? '')}>Delete this snapshot</Button>}
      <Button onClick={onClose}>Cancel</Button>
      <Button type="submit" look={isInPlace ? 'danger' : 'primary'} disabled={!version || (isInPlace && typed !== name)}>Restore</Button>
    </>}>
      {error && <Notice tone="danger">{error}</Notice>}
      {data && versions.length === 0 ? <p>There is nothing left to restore.</p> : <LabelledSelect label="Go back to" options={version ? versions : [{ value: '', name: data ? 'Choose a moment' : '' }, ...versions]} value={version} onChange={setChosen} />}
      {isProject && exists && source === 'snapshot' && <LabelledSelect label="How" value={way} onChange={setWay}
        options={[{ value: 'new', name: 'As a new instance, next to this one' }, { value: 'back', name: `Put ${name} back to that moment` }]} />}
      {isInPlace && <>
        <p>Everything that changed in {name} since then is lost, and so are the snapshots that are newer. The instance is off for a moment. This cannot be undone.</p>
        <LabelledField label={`Type "${name}" to confirm`} autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} />
      </>}
      {isProject && !isInPlace && <LabelledField label="Name of the instance" required maxLength={30} pattern="[a-z]([a-z0-9\-]{0,28}[a-z0-9])?" placeholder={`${name}-old`} autoComplete="off" autoCapitalize="none" spellCheck={false}
        hint={as === name ? 'It starts by itself, and its domains lead to it again.' : 'It stays off until you start it, and has no domains, so it cannot get in the way of the original.'}
        value={as} onChange={e => setAs(e.target.value)} />}
      {isProject && source === 'copy' && exists && <p>An outside copy comes back as a new instance. To replace {name}, delete it first and restore the copy under its name.</p>}
      {name === 'dashboard' && !isProject && <p>Alerts, the dynamic domain name, domains, missing people and missing static sites come back. People and static sites that exist stay as they are. Your password and devices do not change.</p>}
      {name === 'storage' && !isProject && <p>All buckets, files and keys come back. This only works while Storage has no buckets, so that no files are lost.</p>}
      {name === 'pool' && !isProject && <>
        <p>Settings, device keys, API keys and 1-year tokens come back. This only works while Agent Pool has no accounts, so that none are lost.</p>
        <p>Keys that you took back after this copy work again. Take them back once more in Agent Pool, under Settings, Connect.</p>
        <p>Ordinary sign-ins are renewed all the time, so some may be too old and ask you to sign in again. Do not restore them here while another VPS still uses them: that can end the sign-ins there.</p>
      </>}
    </Modal>
  )
}
