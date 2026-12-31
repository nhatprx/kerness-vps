import { useState } from 'react'
import { api, dateTime, num, bytes, usePoll } from '../lib.ts'
import type { BackupState } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { RestoreModal } from './BackupForms.tsx'

/** What there is of one machine to go back to. Only for the owner of the VPS, as the page Backups. */
export function SnapshotsTab({ project }: { project: string }) {
  const { data, error, reload } = usePoll<BackupState>('/backups', 5000)
  const { run } = useAction()
  const toast = useToast()
  const [isRestoring, setIsRestoring] = useState(false)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  if (!data) return <Loading error={error} />
  const item = data.items.find(({ kind, name }) => kind === 'project' && name === project)
  /** Does not wait: the work can take minutes, and the page shows it. */
  const start = (path: string, method: string, body?: unknown, success?: string) => {
    void run(async () => {
      const { note } = await api<{ note?: string }>(path, method, body)
      if (note) toast(note)
    }, success).then(reload)
    setTimeout(reload, 500)
  }
  const { snapshots = 0, copies = 0, lastSnapshot = 0, lastCopy = 0, snapshotSize = null, copySize = 0, snapshotError = '', copyError = '' } = item ?? {}
  return (
    <>
      {data.working && <Notice tone="info">{data.working.what}…</Notice>}
      {snapshotError && <Notice tone="danger">The last snapshot failed: {snapshotError}</Notice>}
      {copyError && <Notice tone="danger">The last copy outside the VPS failed: {copyError}</Notice>}
      <Panel title="Snapshots" className="shrink-0" actions={<div className="flex gap-2">
        <Button onClick={() => start(`/projects/${project}/snapshots`, 'POST', undefined, `Took a snapshot of ${project}`)}>Take a snapshot</Button>
        <Button disabled={!item || snapshots + copies === 0} onClick={() => setIsRestoring(true)}>Restore</Button>
      </div>}>
        <div className="flex max-w-180 flex-col gap-4">
          <Facts facts={[
            ['On this VPS', snapshots > 0 ? `${num(snapshots)}, the last one at ${dateTime(lastSnapshot)}${snapshotSize === null ? '' : `, ${bytes(snapshotSize)}`}` : 'None yet'],
            ['Outside the VPS', copies > 0 ? `${num(copies)}, the last one at ${dateTime(lastCopy)}, ${bytes(copySize)}` : 'None yet'],
          ]} />
          <p className="text-mini text-text-muted">A snapshot has the whole machine with its databases. One is taken every day at {data.settings.time}, see the page <a href="#backups" className="text-text underline underline-offset-2">Backups</a>. Take one before something that could go wrong.</p>
        </div>
      </Panel>
      {isRestoring && item && <RestoreModal item={item} onStart={start} onDelete={(path, moment) => { setIsRestoring(false); setConfirmation({
        title: 'Delete this snapshot?', button: 'Delete', isDanger: true, text: `${moment}. The instance itself stays as it is, but cannot go back to this moment any more.`,
        action: async () => { await api(path, 'DELETE'); await reload() },
      }) }} onClose={() => setIsRestoring(false)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}
