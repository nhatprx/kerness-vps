import { useState } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { HostPrograms, UpdateRun, UpdateState } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'

const PROGRESS: Partial<Record<UpdateRun['stage'], string>> = {
  starting: 'Starting…',
  downloading: 'Downloading and checking the new version…',
  installing: 'Installing the new programs…',
  switching: 'Starting the new dashboard…',
  checking: 'Checking that the new version works…',
}

/** An update is followed closely, and the host is looked at more often while its programs are behind: what it does shows up a moment later. */
const SLOW = 60_000
const pauseOf = ({ isRunning, programs, current }: UpdateState) =>
  isRunning || (programs && isOnTheWay(programs)) ? 1500 : programs?.isConnected && isBehind(programs, current) ? 5000 : SLOW

export function UpdatePanel() {
  const [pause, setPause] = useState(SLOW)
  const { data, error, reload } = usePoll<UpdateState>('/update', pause)
  const [isChecking, setIsChecking] = useState(false)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isPending, run } = useAction()
  const toast = useToast()
  const wanted = data ? pauseOf(data) : pause
  if (wanted !== pause) setPause(wanted)
  if (!data) return <Loading error={error} />

  const { current, offer, checkedAt, isRunning, programs } = data
  const check = async () => {
    setIsChecking(true)
    await run(async () => {
      const found = await api<UpdateState>('/update/check', 'POST')
      await reload()
      // What went wrong stays on the page, and so does a newer version.
      if (!found.offer && !found.error) toast(found.current ? 'You have the newest version' : 'A build for development gets no updates')
    })
    setIsChecking(false)
  }
  const askUpdate = (version: string) => setConfirmation({
    title: `Update to ${version}?`, button: 'Update',
    text: 'The dashboard stops, usually for less than a minute, and you sign in again afterwards. Open terminals close, and SSH and Agent Pool connections from your devices break off. '
      + 'Instances keep running. Their websites can pause for a few seconds. '
      + `If the new version does not work, the VPS goes back to ${current || 'the old one'} by itself. You cannot change anything in the dashboard until it is finished.`,
    action: async () => { await api('/update', 'POST', { version }); await reload() },
  })
  return (
    <>
      <Panel title="Version" className="shrink-0" bodyClass="flex flex-col gap-4 p-4"
        footer={<>
          <Button disabled={isPending || isRunning} onClick={check}>{isChecking ? 'Checking…' : 'Check for updates'}</Button>
          {offer && <Button look="primary" disabled={isPending || isRunning} onClick={() => askUpdate(offer.version)}>Update</Button>}
        </>}>
        <Facts facts={[
          ['This VPS has', current || 'A build for development'],
          ['Newest version', offer ? offer.version : !checkedAt ? 'Not known yet' : current ? 'This is the newest one' : 'Not offered to a build for development'],
          ['Last checked', checkedAt ? dateTime(checkedAt) : '–'],
          ...(programs ? [['Programs on the host computer', describe(programs, current)] as [string, string]] : []),
        ]} />
        {data.run && <Progress run={data.run} isRunning={isRunning} isAway={!!error} />}
        {data.error && !isRunning && <Notice tone="warning">{data.error}</Notice>}
        {offer && <section className="text-mini">
          <h3 className="mb-1 text-text-secondary">What is new</h3>
          <p className="whitespace-pre-line wrap-anywhere">{offer.notes}</p>
        </section>}
        {programs && !isRunning && <Programs programs={programs} current={current} isPending={isPending} onUpdate={() => run(async () => { await api('/update/programs', 'POST'); await reload() }, 'The host computer looks for the new version')} />}
      </Panel>
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

/** What counts for the order, as numbers: as texts, 1.10.0 would be older than 1.9.0. A build before a release, such as 1.2.0-dev.202701020304, is older than that release. */
const parse = (version: string) => {
  const [numbers, build] = version.split('-dev.')
  return [...numbers.split('.'), build ?? Infinity].map(Number)
}
const isOlder = (version: string, other: string) => {
  const a = parse(version), b = parse(other), at = a.findIndex((number, i) => number !== b[i])
  return at >= 0 && a[at] < b[at]
}
/** They can also be newer than the VPS: the installer brings them up to date without it. A build for development has no version to compare with. */
const isBehind = ({ version }: HostPrograms, current: string) => current !== '' && (version === '' || isOlder(version, current))
/** Also while they are not connected: they restart in the middle of it. One that says nothing more for longer than it may take was cut off. */
const isOnTheWay = ({ run }: HostPrograms) =>
  !!run && !['done', 'refused', 'undone'].includes(run.stage) && Date.now() - run.at < 20 * 60_000

function describe(programs: HostPrograms, current: string) {
  const { version, isConnected } = programs
  const compared = !current || isBehind(programs, current) ? '' : version === current ? 'up to date' : 'newer than the VPS'
  return [version || 'Version not known', compared, isConnected ? '' : 'not connected now'].filter(Boolean).join(', ')
}

/** The programs on the computer that the VPS runs on. They get their new version themselves, and the VPS can only ask them to look for it. */
function Programs({ programs, current, isPending, onUpdate }: { programs: HostPrograms; current: string; isPending: boolean; onUpdate: () => void }) {
  const { isConnected, canUpdate, run } = programs
  if (isOnTheWay(programs)) return <Notice tone="info">The programs on the host computer are being updated. {PROGRESS[run!.stage]} The VPS keeps running.</Notice>
  if (!isBehind(programs, current)) return null
  const reason = run?.error && `${run.error.replace(/\.$/, '')}.`
  return (
    <>
      {run?.stage === 'undone' && <Notice tone="danger">The update of the programs on the host computer on {dateTime(run.at)} did not work, so the old ones are back. {reason}</Notice>}
      {run?.stage === 'refused' && <Notice tone="warning">The programs on the host computer were not updated on {dateTime(run.at)}. {reason}</Notice>}
      {isConnected && <section className="flex flex-wrap items-center justify-between gap-3 text-mini">
        {canUpdate ? <>
          <p className="min-w-0 flex-1 basis-60 text-text-muted">The programs on the host computer are older than those on the VPS. They update themselves, and the VPS keeps running.</p>
          <Button disabled={isPending} onClick={onUpdate}>Update host programs</Button>
        </> : <p className="text-text-muted">The programs on the host computer are too old to update themselves. Open the newest installer once on that computer. After that it works from here.</p>}
      </section>}
    </>
  )
}

function Progress({ run, isRunning, isAway }: { run: UpdateRun; isRunning: boolean; isAway: boolean }) {
  const { stage, version, from, error, at } = run
  const reason = error && `${error.replace(/\.$/, '')}.`
  if (isRunning) return <Notice tone="info">Updating to {version}. {isAway ? 'The dashboard is starting again…' : PROGRESS[stage]}</Notice>
  const when = dateTime(at)
  switch (stage) {
    case 'done': return <p className="text-mini text-text-muted">Updated from {from} to {version} on {when}.</p>
    case 'undone': return <Notice tone="danger">The update to {version} on {when} did not work, so the VPS went back to {from}. {reason}</Notice>
    case 'refused': return <Notice tone="warning">The update to {version} on {when} did not start, and nothing was changed. {reason}</Notice>
    default: return <Notice tone="danger">The update to {version} on {when} did not end. The log of vps-control-update on the Services page says why.</Notice>
  }
}
