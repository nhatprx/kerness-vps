import { useEffect, useState } from 'react'
import { api, bytes, dateTime, num, usePoll } from '../lib.ts'
import type { BackupItem, BackupState } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures } from '../ui/Figures.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { Tabs } from '../ui/Tabs.tsx'
import { useAction } from '../ui/useAction.ts'
import { useToast } from '../ui/toast.tsx'
import { PasswordModal, PlaceModal, RestoreModal, ScheduleModal } from './BackupForms.tsx'
import { OutsidePlace } from './BackupPlace.tsx'

const TABS = [{ id: 'items', name: 'Backups' }, { id: 'place', name: 'Outside the VPS' }] as const
type Tab = (typeof TABS)[number]['id']
type Open = { restore: BackupItem } | { password: string } | 'schedule' | 'place'

export function BackupsPage() {
  const { data, error, reload } = usePoll<BackupState>('/backups', 3000)
  const [tab, setTab] = useState<Tab>('items')
  const [open, setOpen] = useState<Open | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isPending, run } = useAction()
  const toast = useToast()
  // The VPS does not know where its owner lives, and 03:00 there may be a busy hour here.
  const unzoned = data?.settings.zone === '' ? data.settings : null
  const needsZone = unzoned !== null
  useEffect(() => {
    if (unzoned) api('/backups', 'PUT', { ...unzoned, zone: Intl.DateTimeFormat().resolvedOptions().timeZone }).then(reload, () => {}) // the next visit tries again
  }, [needsZone])
  if (!data) return <Loading error={error} />

  const { settings, items, place, working, nextRun, spaceFree, spaceTotal } = data
  const close = () => setOpen(null)
  /** Does not wait: the work can take long, and the page shows it. */
  const start = (path: string, method: string, body: unknown, success: string) => {
    void run(async () => {
      const { note } = await api<{ note?: string }>(path, method, body)
      if (note) toast(note)
    }, success).then(reload)
    setTimeout(reload, 500)
  }
  const showPassword = () => run(async () => {
    const { password } = await api<{ password: string }>('/backups/place/password', 'POST')
    setOpen({ password })
  })

  const actionsOf = (item: BackupItem): Action[] => [
    ...(item.kind === 'project' && item.exists ? [{ name: 'Take a snapshot', onSelect: () => start(`/projects/${item.name}/snapshots`, 'POST', undefined, `Took a snapshot of ${item.name}`) }] : []),
    ...(item.snapshots + item.copies > 0 ? [{ name: 'Restore', onSelect: () => setOpen({ restore: item }) }] : []),
    ...(item.kind === 'project' && !item.exists && item.copies > 0 ? [{ name: 'Delete outside copies', onSelect: () => setConfirmation({
      title: `Delete the copies of ${item.name}?`, button: 'Delete', isDanger: true, typeName: item.name,
      text: `All ${num(item.copies)} copies outside the VPS are deleted for good. The instance does not exist on this VPS any more, so its data is then gone.`,
      action: async () => { await api(`/projects/${item.name}/copies`, 'DELETE', { confirm: item.name }); await reload() },
    }) }] : []),
    ...(item.kind === 'folder' && !item.exists && item.copies > 0 ? [{ name: 'Delete outside copies', onSelect: () => setConfirmation({
      title: `Delete the copies of ${item.label}?`, button: 'Delete', isDanger: true, typeName: 'delete',
      text: `All ${num(item.copies)} copies outside the VPS are deleted for good. ${item.label} has nothing on this VPS any more, so its data is then gone.`
        + (item.name === 'pool' ? '\n\nThe sign-ins in them still work. If they must stop working, also end them at Anthropic and OpenAI.' : ''),
      action: async () => { await api(`/backups/folders/${item.name}/copies`, 'DELETE', { confirm: 'delete' }); await reload() },
    }) }] : []),
  ]
  // The size of a folder is never known, so it does not count here.
  const isSizeKnown = !items.some(({ kind, snapshots, snapshotSize }) => kind === 'project' && snapshots > 0 && snapshotSize === null)
  const snapshotSize = items.reduce((sum, item) => sum + (item.snapshotSize ?? 0), 0)
  const setUp = <button type="button" className="underline underline-offset-2" onClick={() => setOpen('place')}>Set it up</button>
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">A snapshot brings an instance back after a mistake or a broken app. It is on the same disk as the instance, so it does not help when the disk dies. Only a copy outside the VPS does.</p>
        <div className="flex flex-wrap gap-2">
          <Button onClick={() => setOpen('schedule')}>Schedule</Button>
          <Button look="primary" disabled={isPending} onClick={() => run(() => api('/backups/run', 'POST'), 'The backup starts now').then(reload)}>Back up now</Button>
        </div>
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      {!place && <Notice tone="warning">There is no copy outside the VPS yet. If the disk of the host computer dies, everything is lost. {setUp}.</Notice>}
      {place && !place.confirmed && <Notice tone="warning">
        Nothing is copied outside the VPS yet, because the password still has to be saved.{' '}
        <button type="button" className="underline underline-offset-2" onClick={showPassword}>Show the password</button>.
      </Notice>}
      {place?.waiting && <Notice tone="warning">
        This place has backups already, so nothing new is copied there yet. Restore them, or start new backups:{' '}
        <button type="button" className="underline underline-offset-2" onClick={() => setTab('place')}>Choose</button>.
      </Notice>}
      {place?.error && <Notice tone="danger">Copies outside the VPS: {place.error}</Notice>}
      {spaceTotal > 0 && spaceFree < spaceTotal / 10 && <Notice tone="danger">The disk for instances is nearly full. Until there is more space, no snapshots are taken, and the oldest automatic ones are deleted.</Notice>}
      {working && <Notice tone="info">{working.what}…{working.total > 0 && ` ${bytes(working.done)} of ${bytes(working.total)}`}</Notice>}
      <Figures label="Backups" figures={[
        { name: 'Next backup', value: dateTime(nextRun), detail: `Every day at ${settings.time}, ${settings.zone || 'in the time zone of the VPS'}. A missed one is made up for.` },
        { name: 'Snapshots', value: isSizeKnown ? bytes(snapshotSize) : '–', detail: `Kept for ${days(settings.snapshotDays)}. ${bytes(spaceFree)} of the disk is free.` },
        { name: 'Outside the VPS', value: !place?.confirmed ? 'Off' : place.waiting ? 'Waiting for you' : place.size > 0 ? bytes(place.size) : 'On', detail: place?.confirmed ? `Kept for ${days(settings.copyDays)}, encrypted` : 'Not set up yet' },
      ]} />
      <Tabs<Tab> label="Part of the backups" tabs={[...TABS]} active={tab} onSelect={setTab} />

      {tab === 'items' && <>
        <Table label="Backups" items={items} idOf={({ kind, name }) => `${kind} ${name}`} nameOf={({ label }) => label} actionsOf={actionsOf} isPaged={items.length > 25} empty="Nothing to back up yet."
          columns={[
            { name: 'What', show: item => <TwoLines main={item.label} sub={describe(item)} /> },
            { name: 'Last snapshot', width: 'w-44', show: ({ kind, name, exists, snapshots, lastSnapshot, snapshotSize: size }) =>
              snapshots > 0 ? <TwoLines main={dateTime(lastSnapshot)} sub={`${num(snapshots)} kept${size === null ? '' : `, ${bytes(size)}`}`} />
                : kind === 'folder' && name !== 'dashboard' ? 'Only outside' : exists ? 'None yet' : '–' },
            { name: 'Last outside copy', width: 'w-44', show: ({ copies, lastCopy, copySize }) =>
              copies > 0 ? <TwoLines main={dateTime(lastCopy)} sub={`${num(copies)} kept, ${bytes(copySize)}`} /> : !place?.confirmed ? '–' : place.listed ? 'None yet' : 'Loading…' },
            { name: 'Result', width: 'w-1/4', isWrapped: true, show: ({ exists, snapshotError, copyError, snapshots, copies }) =>
              snapshotError || copyError ? <span className="text-danger">{[snapshotError && `Snapshot: ${snapshotError}`, copyError && `Outside copy: ${copyError}`].filter(Boolean).join('. ')}</span>
                : !exists ? <Status tone="neutral">Only copies left</Status>
                  : snapshots + copies === 0 ? <Status tone="neutral">Waiting</Status> : <Status tone="success">OK</Status> },
          ]} />
        <p className="shrink-0 text-micro text-text-muted">
          A running database is saved as if the power had gone out at that moment. PostgreSQL, MySQL and SQLite recover from that by themselves when they start.
          Not included: the connection to Cloudflare, and the built files of static sites, which are built again.
        </p>
      </>}
      {tab === 'place' && <OutsidePlace place={place} days={settings.copyDays} isPending={isPending} onSetUp={() => setOpen('place')} onShowPassword={showPassword}
        onTest={() => run(() => api('/backups/place/test', 'POST'), 'The place works').then(reload)}
        onRestore={() => setConfirmation({
          title: 'Restore everything?', button: 'Restore',
          text: 'For a new VPS, after the old one is gone. The dashboard settings, people, static sites, Storage, Agent Pool with its sign-ins and device keys, and all instances that are not here come back from their last copies, also what was deleted on purpose. What exists here stays as it is. Do not do this while the old VPS still runs: both would then answer for the same domains.',
          action: async () => start('/backups/restore', 'POST', undefined, 'Everything is back. See the Events page for what is left to do'),
        })}
        onStart={() => setConfirmation({
          title: 'Start new backups here?', button: 'Start',
          text: `For when you do not need what is there. "Restore everything" then takes the new copies of this VPS. In a week, the first weekly check deletes copies that are more than ${days(settings.copyDays)} older than the newest one, and that can be all the ones from before. Is this a new VPS after the old one is lost? Then restore first.`,
          action: async () => { await api('/backups/place/start', 'POST'); await reload() },
        })}
        onDisconnect={() => setConfirmation({
          title: 'Disconnect this place?', button: 'Disconnect', isDanger: true,
          text: 'The VPS stops copying, and forgets the keys and the password. The copies stay where they are. To use them again you need the password, so make sure that you have it.',
          action: async () => { await api('/backups/place', 'DELETE'); await reload() },
        })} />}

      {open === 'schedule' && <ScheduleModal current={settings} onSaved={reload} onClose={close} />}
      {open === 'place' && <PlaceModal current={place} onSaved={reload} onDone={password => setOpen(password ? { password } : null)} onClose={close} />}
      {open && typeof open === 'object' && 'password' in open && <PasswordModal password={open.password} isConfirmed={!!place?.confirmed} onSaved={reload} onClose={close} />}
      {open && typeof open === 'object' && 'restore' in open && <RestoreModal item={open.restore} onStart={start} onDelete={(path, moment) => { close(); setConfirmation({
        title: 'Delete this snapshot?', button: 'Delete', isDanger: true, text: `${moment}. The instance itself stays as it is, but cannot go back to this moment any more.`,
        action: async () => { await api(path, 'DELETE'); await reload() },
      }) }} onClose={close} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

const days = (count: number) => `${num(count)} day${count === 1 ? '' : 's'}`

function describe({ kind, name, exists }: BackupItem) {
  if (kind === 'project') return exists ? 'Instance' : 'Deleted instance'
  return { dashboard: 'Settings, people, devices, domains and static sites', pool: 'Accounts, device keys and settings' }[name] ?? 'All buckets, files and keys'
}
