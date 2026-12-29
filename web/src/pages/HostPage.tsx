import { useState } from 'react'
import { api, ApiError, bytes, num, usePoll } from '../lib.ts'
import type { Host, HostConfig, HostStatus, Machine } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures } from '../ui/Figures.tsx'
import { KeyFileModal } from '../ui/KeyFileModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { SettingRow } from '../ui/SettingRow.tsx'
import { Status } from '../ui/Status.tsx'
import { useAction } from '../ui/useAction.ts'
import { MachineFigures } from './MachineFigures.tsx'
import { MemoryShare } from './MemoryShare.tsx'

const GB = 1024 ** 3

export function HostPage({ machine }: { machine: Machine | null }) {
  const { data, error, reload } = usePoll<Host>('/host', 10_000)
  if (!data) return <Loading error={error} />
  const { connected, status } = data
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {!status ? (connected ? <Loading error={null} /> : <SetupGuide />) : (
        <>
          {!connected && <Notice tone="warning">The Windows computer is off or vps-agent is not running, so you cannot change resources now. The figures below are from the last connection.</Notice>}
          {connected && !status.dynamicMemory && <Notice tone="info">The VPS is holding all of its RAM. Click Save once, and from then on it gives unused RAM back to Windows.</Notice>}
          <HostFigures status={status} />
          {machine && <MachineFigures machine={machine} />}
          <div className="grid shrink-0 gap-3 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
            <ResourceForm status={status} isConnected={connected} onSaved={reload} />
            <Connection status={status} isConnected={connected} />
          </div>
        </>
      )}
    </>
  )
}

function HostFigures({ status: { cpu, maxGB, memoryAssigned, hostCPU } }: { status: HostStatus }) {
  return (
    <Figures label="Resources" figures={[
      { name: 'RAM held by the VPS', value: `${num(memoryAssigned / GB, 1)} / ${num(maxGB, 1)} GB`, percent: (memoryAssigned / GB / maxGB) * 100, detail: 'Out of its maximum RAM' },
      { name: 'vCPU of the VPS', value: num(cpu), percent: (cpu / hostCPU) * 100, detail: `Out of ${hostCPU} CPU threads on the Windows computer` },
    ]} />
  )
}

/** As typed. The server takes whole numbers only. */
type Draft = Record<keyof HostConfig, string>
const draftOf = ({ cpu, minGB, maxGB, dynamicMemory }: HostStatus): Draft => ({
  // Fixed memory has no minimum of its own. A low one is suggested, or saving would give nothing back.
  cpu: String(cpu), minGB: String(dynamicMemory ? Math.ceil(minGB) : Math.min(2, maxGB)), maxGB: String(Math.ceil(maxGB)),
})

function ResourceForm({ status, isConnected, onSaved }: { status: HostStatus; isConnected: boolean; onSaved: () => Promise<void> }) {
  // Null while nothing is typed, so the fields follow the VPS.
  const [typed, setTyped] = useState<Draft | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isPending, run } = useAction()
  const current = draftOf(status)
  const draft = typed ?? current
  const isChanged = draft.cpu !== current.cpu || draft.minGB !== current.minGB || draft.maxGB !== current.maxGB
  const config: HostConfig = { cpu: Number(draft.cpu), minGB: Number(draft.minGB), maxGB: Number(draft.maxGB) }

  const send = async (restart: boolean) => {
    await api('/host', 'PUT', { ...config, restart })
    await onSaved()
    // Unless something else was typed in the meantime.
    setTyped(now => now === typed ? null : now)
  }
  const save = () => run(async () => {
    try { await send(false) } catch (e) {
      if (!(e instanceof ApiError && e.status === 409)) throw e
      setConfirmation({
        title: 'Shut down the VPS and start it again?', button: 'Shut down and start', action: () => send(true),
        text: `${e.message.replace(/\.?$/, '.')} All apps on the VPS and this dashboard will stop for one to two minutes, then start again by themselves.`,
      })
    }
  })
  const field = (key: keyof HostConfig) => ({ type: 'number', required: true, min: 1, step: 1, disabled: !isConnected, value: draft[key], onChange: (value: string) => setTyped({ ...draft, [key]: value }) })
  return (
    <>
      <form className="contents" onSubmit={e => { e.preventDefault(); void save() }}>
        <Panel title="Resources for the VPS" bodyClass="flex flex-col gap-5 p-4"
          footer={<>
            {isChanged && <Button disabled={isPending} onClick={() => setTyped(null)}>Undo</Button>}
            <Button type="submit" look="primary" className="min-w-20" disabled={!isConnected || isPending || (!isChanged && status.dynamicMemory)}>{isPending ? 'Saving…' : 'Save'}</Button>
          </>}>
          <div className="flex flex-col gap-3">
            <SettingRow label="vCPU" hint={`At most ${status.limitCPU}`} unit="CPU" max={status.limitCPU} {...field('cpu')} />
            <SettingRow label="Minimum RAM" hint="The VPS always has at least this much" unit="GB" {...field('minGB')} max={Math.min(config.maxGB || status.limitMemoryGB, status.limitMemoryGB)} />
            <SettingRow label="Maximum RAM" hint={`At most ${status.limitMemoryGB} GB`} unit="GB" {...field('maxGB')} max={status.limitMemoryGB} />
          </div>
          <MemoryShare config={config} status={status} />
        </Panel>
      </form>
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

function Connection({ status, isConnected }: { status: HostStatus; isConnected: boolean }) {
  return (
    <Panel title="Windows computer" bodyClass="flex flex-col gap-4 p-4" footer={<NewKeyButton isInUse />}
      actions={<Status tone={isConnected ? 'success' : 'danger'}>{isConnected ? 'Connected' : 'Connection lost'}</Status>}>
      <Facts facts={[
        ['Virtual machine', status.vmName],
        ['Hardware', `${status.hostCPU} CPU threads, ${bytes(status.hostMemory, 0)} RAM`],
        ['Most vCPU you can give', num(status.limitCPU)],
        ['Most RAM you can give', `${num(status.limitMemoryGB)} GB`],
      ]} />
      <p className="text-mini text-text-muted">These two limits are set on the Windows computer, so that Windows always has enough resources left. You cannot raise them here.</p>
      <p className="text-mini text-text-muted">The program vps-agent on the Windows computer makes the changes from this page. If its key file is lost or someone else may have seen it, create a new one.</p>
    </Panel>
  )
}

const STEPS = [
  ['Copy the folder', 'Copy the folder bin/windows from the Mac to the Windows computer that runs the VPS.'],
  ['Open the program', 'On the Windows computer, open that folder and double-click vps-agent.exe.'],
  ['Allow it', 'When Windows asks for administrator rights, choose Yes. This page shows the resources by itself after a few seconds.'],
] as const

function SetupGuide() {
  return (
    <Panel title="Connect the Windows computer" actions={<Status tone="neutral">Not connected</Status>} className="shrink-0"
      footer={<><p className="mr-auto text-micro text-text-muted">No agent.conf in that folder? Create a new key file and put it next to vps-agent.exe.</p><NewKeyButton /></>}>
      <p className="max-w-180 text-mini text-text-secondary">Connect the Windows computer that runs the VPS, to see and change the CPU and RAM of the VPS here. You only need to do this once.</p>
      <ol className="mt-4 grid gap-3 md:grid-cols-3">
        {STEPS.map(([title, text], i) => (
          <li key={title} className="flex gap-3 rounded-control border border-line p-4">
            <span aria-hidden className="grid size-6 shrink-0 place-items-center rounded-full bg-track text-micro">{i + 1}</span>
            <div><h3 className="text-small">{title}</h3><p className="mt-1 text-mini text-text-muted">{text}</p></div>
          </li>
        ))}
      </ol>
    </Panel>
  )
}

/** `isInUse`: a working key would stop working, so it asks first. */
function NewKeyButton({ isInUse = false }: { isInUse?: boolean }) {
  const [file, setFile] = useState<string | null>(null)
  const [isAsking, setIsAsking] = useState(false)
  const { isPending, run } = useAction()
  const create = async () => setFile((await api<{ file: string }>('/host/agent', 'POST')).file)
  return (
    <>
      <Button disabled={isPending} onClick={() => { if (isInUse) setIsAsking(true); else void run(create) }}>Create new key file</Button>
      {isAsking && <ConfirmModal onClose={() => setIsAsking(false)} confirmation={{
        title: 'Create a new key file?', button: 'Create file', action: create,
        text: 'The old key file stops working right away. The Windows computer connects again only after you copy the new file to it and open vps-agent.exe again.',
      }} />}
      {file !== null && <KeyFileModal title="Key file of the Windows computer" file={file} fileName="agent.conf" onClose={() => setFile(null)}
        text="This file is the key to your VPS and is shown only once. Download it and copy it to the Windows computer, next to vps-agent.exe, in place of the old file. Open vps-agent.exe again, then delete the copy on this computer." />}
    </>
  )
}
