import type { BackupPlace } from '../types.ts'
import { bytes, dateTime, num } from '../lib.ts'
import { Button } from '../ui/Button.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'

interface Props {
  place: BackupPlace | null
  /** How long copies are kept. */
  days: number
  isPending: boolean
  onSetUp: () => void
  onTest: () => void
  onShowPassword: () => void
  onRestore: () => void
  /** Makes new copies without restoring those that are there. */
  onStart: () => void
  onDisconnect: () => void
}

/** The S3-compatible bucket that the copies go to. */
export function OutsidePlace({ place, days, isPending, onSetUp, onTest, onShowPassword, onRestore, onStart, onDisconnect }: Props) {
  if (!place) return (
    <Panel title="Copies outside the VPS" className="shrink-0" bodyClass="flex flex-col gap-3 p-4 text-mini text-text-secondary" footer={<Button look="primary" onClick={onSetUp}>Set up</Button>}>
      <p>Every day the VPS encrypts what is new and sends it to a bucket that you choose, for example at Cloudflare R2, Backblaze B2 or any other S3-compatible service. Nobody there can read it.</p>
      <p>Is this a new VPS after the old one is lost? Set up the same bucket and folder with the password that you saved. Then everything can be restored here.</p>
    </Panel>
  )
  const { endpoint, bucket, folder, confirmed, waiting, size, checkedAt, error } = place
  const isOn = confirmed && !waiting
  return (
    <>
      <Panel title="Copies outside the VPS" className="shrink-0" actions={<Status tone={error ? 'danger' : isOn ? 'success' : 'warning'}>{error ? 'Not working' : isOn ? 'On' : confirmed ? 'Waiting for you' : 'Password not saved yet'}</Status>}
        footer={<>
          <Button disabled={isPending} onClick={onDisconnect}>Disconnect</Button>
          <Button disabled={isPending} onClick={onSetUp}>Change</Button>
          <Button disabled={isPending} onClick={onShowPassword}>Show password</Button>
          {confirmed && <Button look="primary" disabled={isPending} onClick={onTest}>Test</Button>}
        </>}>
        <Facts facts={[
          ['Service', endpoint],
          ['Bucket', `${bucket}, folder ${folder}`],
          ['Space used', size > 0 ? bytes(size) : 'Known after the first weekly check'],
          ['Last check', size > 0 ? `${dateTime(checkedAt)}. Every week, old copies are deleted and a part of the data is read back.` : 'Not yet. Every week, old copies are deleted and a part of the data is read back.'],
        ]} />
      </Panel>
      {confirmed && <Panel title="After the loss of a VPS" className="shrink-0" footer={<>
        {waiting && <Button disabled={isPending} onClick={onStart}>Start new backups here</Button>}
        <Button look={waiting ? 'primary' : 'secondary'} disabled={isPending} onClick={onRestore}>Restore everything</Button>
      </>}>
        <p className="text-mini text-text-secondary">Brings everything back that is at this place but not on this VPS. Only for a new VPS, when the old one is gone for good.</p>
      </Panel>}
      <Panel title="Protect the copies from the VPS" className="shrink-0" bodyClass="flex flex-col gap-3 p-4 text-mini text-text-secondary">
        <p>Whoever breaks into this VPS also gets its keys, and could delete the copies. Your service can prevent that:</p>
        <p>Cloudflare R2: in the settings of the bucket, add three lock rules of {num(days)} days, for the prefixes {folder}/data/, {folder}/snapshots/ and {folder}/keys/.</p>
        <p>Backblaze B2: use a key without the right deleteFiles, and let the bucket keep old versions for {num(days)} days. Deleted files are then only hidden.</p>
      </Panel>
    </>
  )
}
