import { useState } from 'react'
import { api, ApiError, bytes, num, usePoll } from '../lib.ts'
import type { Host, HostConfig, HostStatus, HostSystem, Machine } from '../types.ts'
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

/** What the host computer gives to the VPS, and the connection with it. */
export function VpsResources({ machine }: { machine: Machine | null }) {
  const { data, error, reload } = usePoll<Host>('/host', 10_000)
  if (!data) return <Loading error={error} />
  const { connected, status } = data
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {!status ? (connected ? <Loading error={null} /> : <SetupGuide />) : (
        <>
          {!connected && <Notice tone="warning">{status.whole ? 'The program vps-agent is not running on this PC, so its figures are missing now.' : 'The host computer is off or vps-agent is not running there, so you cannot change resources now. The figures below are from the last connection.'}</Notice>}
          {connected && !status.whole && !status.dynamicMemory && !status.fixedMemory && <Notice tone="info">The VPS is holding all of its RAM. Click Save once, and from then on it gives unused RAM back to the host computer.</Notice>}
          {!status.whole && <HostFigures status={status} />}
          {machine && <MachineFigures machine={machine} isVPS={status.whole} />}
          <div className={status.whole ? 'contents' : 'grid shrink-0 gap-3 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]'}>
            {!status.whole && <ResourceForm status={status} isConnected={connected} onSaved={reload} />}
            <Connection status={status} isConnected={connected} />
          </div>
        </>
      )}
    </>
  )
}

function HostFigures({ status: { cpu, maxGB, memoryAssigned, hostCPU, fixedMemory } }: { status: HostStatus }) {
  return (
    <Figures label="Resources" figures={[
      { name: 'RAM held by the VPS', value: `${num(memoryAssigned / GB, 1)} / ${num(maxGB, 1)} GB`, percent: (memoryAssigned / GB / maxGB) * 100, detail: fixedMemory ? 'It always has all of its RAM' : 'Out of its maximum RAM' },
      { name: 'vCPU of the VPS', value: num(cpu), percent: (cpu / hostCPU) * 100, detail: `Out of ${hostCPU} CPU threads on the host computer` },
    ]} />
  )
}

/** As typed. The server takes whole numbers only. */
type Draft = Record<keyof HostConfig, string>
const draftOf = ({ cpu, minGB, maxGB, dynamicMemory, fixedMemory }: HostStatus): Draft => ({
  // Hyper-V has no minimum while the memory is not dynamic. One below the maximum is suggested, or saving would give nothing back.
  cpu: String(cpu), minGB: String(dynamicMemory || fixedMemory ? Math.ceil(minGB) : Math.min(4, maxGB)), maxGB: String(Math.ceil(maxGB)),
})

function ResourceForm({ status, isConnected, onSaved }: { status: HostStatus; isConnected: boolean; onSaved: () => Promise<void> }) {
  // Null while nothing is typed, so the fields follow the VPS.
  const [typed, setTyped] = useState<Draft | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isPending, run } = useAction()
  const { limitCPU, limitMemoryGB, fixedMemory } = status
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
  const field = (...keys: (keyof HostConfig)[]) => ({
    type: 'number', required: true, min: 1, step: 1, disabled: !isConnected, value: draft[keys[0]!],
    onChange: (value: string) => setTyped(keys.reduce((all, key) => ({ ...all, [key]: value }), draft)),
  })
  return (
    <>
      <form className="contents" onSubmit={e => { e.preventDefault(); void save() }}>
        <Panel title="Resources for the VPS" bodyClass="flex flex-col gap-5 p-4"
          footer={<>
            {isChanged && <Button disabled={isPending} onClick={() => setTyped(null)}>Undo</Button>}
            <Button type="submit" look="primary" className="min-w-20" disabled={!isConnected || isPending || (!isChanged && (status.dynamicMemory || fixedMemory))}>{isPending ? 'Saving…' : 'Save'}</Button>
          </>}>
          <div className="flex flex-col gap-3">
            <SettingRow label="vCPU" hint={`At most ${limitCPU}`} unit="CPU" max={limitCPU} {...field('cpu')} />
            {fixedMemory ? <SettingRow label="RAM" hint={`At most ${limitMemoryGB} GB`} unit="GB" {...field('maxGB', 'minGB')} max={limitMemoryGB} /> : <>
              <SettingRow label="Minimum RAM" hint="The VPS always has at least this much" unit="GB" {...field('minGB')} max={Math.min(config.maxGB || limitMemoryGB, limitMemoryGB)} />
              <SettingRow label="Maximum RAM" hint={`At most ${limitMemoryGB} GB`} unit="GB" {...field('maxGB')} max={limitMemoryGB} />
            </>}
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
    <Panel title={status.whole ? 'This PC is the VPS' : 'Host computer'} bodyClass="flex flex-col gap-4 p-4" footer={<NewKeyButton isInUse system={status.os ?? 'windows'} />}
      actions={<Status tone={isConnected ? 'success' : 'danger'}>{isConnected ? 'Connected' : 'Connection lost'}</Status>}>
      <Facts facts={[
        [status.whole ? 'Name' : 'Virtual machine', status.vmName],
        ['Hardware', `${status.hostCPU} CPU threads, ${bytes(status.hostMemory, 0)} RAM`],
        ...(status.whole ? [] : [
          ['Most vCPU you can give', num(status.limitCPU)],
          ['Most RAM you can give', `${num(status.limitMemoryGB)} GB`],
        ] satisfies [string, string][]),
      ]} />
      {status.whole
        ? <p className="text-mini text-text-muted">There is no virtual machine, so the VPS uses all of the CPU and RAM of this PC. The program vps-agent reads the temperature and updates the command vps. If its key file is lost or someone else may have seen it, create a new one.</p>
        : <>
          <p className="text-mini text-text-muted">These two limits are set on the host computer, so that it always has enough resources left. You cannot raise them here.</p>
          <p className="text-mini text-text-muted">The program vps-agent on the host computer makes the changes from this page. If its key file is lost or someone else may have seen it, create a new one.</p>
        </>}
    </Panel>
  )
}

/** How vps-agent gets another key file. */
const PLACES: Record<HostSystem, string> = {
  windows: 'On Windows, copy vps-agent.exe from C:\\Program Files\\VPS Agent next to the file, open that copy, and choose Yes when Windows asks for administrator rights.',
  linux: 'On Linux, run in the folder with the file:\nsudo install -m 400 -o vps-agent -g vps-agent agent.conf /etc/vps-host/agent.conf\nsudo systemctl restart vps-agent',
  macos: 'On macOS, run in the folder with the file:\nsudo install -m 600 agent.conf "/Library/Application Support/VPS Control/agent.conf"\nsudo launchctl kickstart -k system/vps-control.agent',
}

const STEPS = [
  ['Wait a moment', 'The installer connects the host computer by itself. That takes a minute after the first start of the VPS.'],
  ['Create a key file', 'Does this page stay as it is? Then create a new key file here, and bring it to the host computer.'],
  ['Give it to vps-agent', 'What to do with the file is shown together with it. This page shows the resources by itself a few seconds later.'],
] as const

function SetupGuide() {
  return (
    <Panel title="Connect the host computer" actions={<Status tone="neutral">Not connected</Status>} className="shrink-0"
      footer={<NewKeyButton />}>
      <p className="max-w-180 text-mini text-text-secondary">The host computer is the one that runs the VPS. Once it is connected, you see and change the CPU and RAM of the VPS here.</p>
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

/** `isInUse`: a working key would stop working, so it asks first. `system`: of the host computer, when it is known. */
function NewKeyButton({ isInUse = false, system }: { isInUse?: boolean; system?: HostSystem }) {
  const [file, setFile] = useState<string | null>(null)
  const [isAsking, setIsAsking] = useState(false)
  const { isPending, run } = useAction()
  const create = async () => setFile((await api<{ file: string }>('/host/agent', 'POST')).file)
  return (
    <>
      <Button disabled={isPending} onClick={() => { if (isInUse) setIsAsking(true); else void run(create) }}>Create new key file</Button>
      {isAsking && <ConfirmModal onClose={() => setIsAsking(false)} confirmation={{
        title: 'Create a new key file?', button: 'Create file', action: create,
        text: 'The old key file stops working right away. The host computer connects again only after you bring the new file to it.',
      }} />}
      {file !== null && <KeyFileModal title="Key file of the host computer" file={file} fileName="agent.conf" onClose={() => setFile(null)}
        text={['This file is a key to your VPS and is shown only once. Download it and bring it to the host computer.', ...(system ? [PLACES[system]] : Object.values(PLACES)), 'Then delete the copies that are left.'].join('\n\n')} />}
    </>
  )
}
