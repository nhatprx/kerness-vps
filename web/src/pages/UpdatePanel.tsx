import { useState } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { UpdateRun, UpdateState } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'

const PROGRESS: Partial<Record<UpdateRun['stage'], string>> = {
  starting: 'Starting…',
  downloading: 'Downloading and checking the new version…',
  installing: 'Installing the programs around the dashboard…',
  switching: 'Starting the new dashboard…',
  checking: 'Checking that the new version works…',
}

export function UpdatePanel() {
  const [isRunning, setIsRunning] = useState(false)
  const { data, error, reload } = usePoll<UpdateState>('/update', isRunning ? 1500 : 60_000)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isPending, run } = useAction()
  const toast = useToast()
  if (data && data.isRunning !== isRunning) setIsRunning(data.isRunning)
  if (!data) return <Loading error={error} />

  const { current, offer, checkedAt, deployKey } = data
  const change = (path: string, method: string) => run(async () => { await api(`/update${path}`, method); await reload() })
  const askUpdate = (version: string) => setConfirmation({
    title: `Update to ${version}?`, button: 'Update',
    text: 'The dashboard stops, usually for less than a minute, and you sign in again afterwards. Open terminals close, and SSH and Agent Pool connections from your devices break off. '
      + 'Projects keep running. Their websites can pause for a few seconds. '
      + `If the new version does not work, the VPS goes back to ${current || 'the old one'} by itself. You cannot change anything in the dashboard until it is finished.`,
    action: async () => { await api('/update', 'POST', { version }); await reload() },
  })
  // Browsers offer the clipboard only to HTTPS and localhost, so not at the VPS's own address.
  const copyKey = async () => {
    try { await navigator.clipboard.writeText(deployKey); toast('Copied') } catch { toast('Could not copy. Select the key and copy it yourself', true) }
  }
  return (
    <>
      <Panel title="Version" className="shrink-0" bodyClass="flex flex-col gap-4 p-4"
        footer={<>
          <Button disabled={isPending || isRunning} onClick={() => change('/check', 'POST')}>Check now</Button>
          {offer && <Button look="primary" disabled={isPending || isRunning} onClick={() => askUpdate(offer.version)}>Update</Button>}
        </>}>
        <Facts facts={[
          ['This VPS has', current || 'A build for development'],
          ['Newest version', offer ? offer.version : checkedAt ? 'This is the newest one' : 'Not known yet'],
          ['Last checked', checkedAt ? dateTime(checkedAt) : '–'],
        ]} />
        {data.run && <Progress run={data.run} isRunning={isRunning} isAway={!!error} />}
        {data.error && !isRunning && <Notice tone="warning">{data.error}</Notice>}
        {offer && <section className="text-mini">
          <h3 className="mb-1 text-text-secondary">What is new</h3>
          <p className="whitespace-pre-line wrap-anywhere">{offer.notes}</p>
        </section>}
        <section className="flex flex-col items-start gap-2 text-mini">
          <h3 className="text-text-secondary">Access to new versions</h3>
          {deployKey ? <>
            <p className="text-text-muted">At GitHub, open the repository nhatprx/vps-setup, then Settings, Deploy keys, Add deploy key. Paste the key below and leave "Allow write access" off. The key can only read this one repository.</p>
            <code className="w-full rounded-control border border-line bg-panel p-3 text-micro wrap-anywhere select-all">{deployKey}</code>
            <div className="flex flex-wrap gap-2">
              <Button onClick={copyKey}>Copy key</Button>
              <Button disabled={isPending} onClick={() => setConfirmation({
                title: 'Delete the deploy key?', button: 'Delete', isDanger: true,
                text: 'While the repository is private, the VPS then finds no new versions until you add a new key. Delete the old one at GitHub too.',
                action: async () => { await api('/update/key', 'DELETE'); await reload() },
              })}>Delete key</Button>
            </div>
          </> : <>
            <p className="text-text-muted">New versions come from a repository at GitHub. While that is private, the VPS needs a key of its own to read it. If it is public, no key is needed.</p>
            <Button disabled={isPending} onClick={() => change('/key', 'POST')}>Create deploy key</Button>
          </>}
        </section>
      </Panel>
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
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
