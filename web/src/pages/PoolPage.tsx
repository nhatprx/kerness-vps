import { useState } from 'react'
import { api, usePoll } from '../lib.ts'
import type { PoolState } from '../types.ts'
import { ActionMenu } from '../ui/ActionMenu.tsx'
import { Button, buttonClass } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Tabs } from '../ui/Tabs.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useCopy, useWhileShown } from '../ui/useAction.ts'
import { ConnectPool, InstallPool, RemovePool } from './PoolSetup.tsx'

/** The page of Agent Pool has a port of its own, on this computer and in the tunnel. */
const PAGE = `http://${location.hostname}:8788/`

export function PoolPage() {
  const { data, error, reload } = usePoll<PoolState>('/pool', 2_000)
  // Kept here, because the form is away during an installation. The VPS remembers the name only when that has worked.
  const [repository, setRepository] = useState<string | null>(null)
  if (!data) return <Loading error={error} />
  const { condition, step } = data
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {step && <Notice tone="info">{step}… You can leave this page. The VPS goes on by itself.</Notice>}
      {data.error && <Notice tone="danger">{data.error}.</Notice>}
      {condition === 'missing' ? !step && <InstallPool pool={data} repository={repository ?? data.repository} onRepository={setRepository} onChanged={reload} /> : <InstalledPool pool={data} onChanged={reload} />}
    </>
  )
}

const SERVICE = 'agent-pool.service'

function InstalledPool({ pool, onChanged }: { pool: PoolState; onChanged: () => Promise<void> }) {
  const { condition, version, newer, step, repository, isConnected } = pool
  const [open, setOpen] = useState<'key' | 'codex' | 'connect' | 'remove' | 'log' | null>(null)
  const { isPending, run } = useAction()
  const toast = useToast()
  const isRunning = condition === 'running'
  const act = (path: string, data: object) => run(async () => { await api(path, 'POST', data); await onChanged() })
  const check = () => run(async () => {
    const now = await api<PoolState>('/pool/check', 'POST', { repository })
    await onChanged()
    if (!now.newer) toast('You have the newest version')
  })
  const close = () => setOpen(null)
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3">
        <p className="min-w-0 text-mini text-text-secondary">Agent Pool {version}. Your accounts stay on the VPS, and all your devices share them.{isRunning && ' If the frame below stays empty, update vps-connect on this computer.'}</p>
        <div className="flex flex-wrap items-center gap-2">
          {isRunning && <>
            <a className={buttonClass()} href={PAGE} target="_blank" rel="noreferrer">Open in a new tab</a>
            <Button onClick={() => setOpen('codex')}>Finish Codex sign-in</Button>
            <Button look="primary" onClick={() => setOpen('key')}>Create key</Button>
          </>}
          <ActionMenu label="More for Agent Pool" actions={step || isPending ? [] : [
            { name: 'Check for updates', onSelect: () => { if (isConnected) void check(); else setOpen('connect') } },
            { name: 'View log', onSelect: () => setOpen('log') },
            { name: 'Remove', onSelect: () => setOpen('remove') },
          ]} />
        </div>
      </div>
      {newer && !step && <div className="flex shrink-0 flex-wrap items-center justify-between gap-3 rounded-frame border border-info-line bg-info-soft px-4 py-2 text-mini">
        <p>Agent Pool {newer} is out. Your accounts stay as they are. Agent Pool is off for a few seconds during the update.</p>
        <Button look="primary" disabled={isPending} onClick={() => act('/pool/install', { repository })}>Update</Button>
      </div>}
      {isRunning && <iframe key={version} title="Agent Pool" src={PAGE} allow="clipboard-write" className="min-h-120 w-full flex-1 rounded-frame border border-line" />}
      {condition === 'starting' && !step && <Notice tone="info">Agent Pool is starting. This takes a few seconds.</Notice>}
      {(condition === 'stopped' || condition === 'failing') && !step && (
        <Panel title={condition === 'stopped' ? 'Agent Pool is stopped' : 'Agent Pool does not start'} footer={<>
          <Button onClick={() => setOpen('log')}>View log</Button>
          <Button look="primary" disabled={isPending} onClick={() => act('/services', { name: SERVICE, verb: condition === 'stopped' ? 'start' : 'restart' })}>{condition === 'stopped' ? 'Start' : 'Restart'}</Button>
        </>}>
          <p className="text-mini text-text-secondary">{condition === 'stopped'
            ? 'It is installed, but somebody turned it off. Claude Code and Codex on your devices cannot use the shared accounts until you start it.'
            : 'It is installed, but it stops again right after each start. The log says why. Your accounts are safe.'}</p>
        </Panel>
      )}
      {open === 'key' && <AddKey onClose={close} />}
      {open === 'codex' && <FinishCodex onClose={close} />}
      {open === 'connect' && <ConnectPool pool={pool} onChanged={onChanged} onClose={close} />}
      {open === 'remove' && <RemovePool onChanged={onChanged} onClose={close} />}
      {open === 'log' && <LogModal name="agent-pool" path={`/services/logs?name=${SERVICE}`} onClose={close} />}
    </>
  )
}

function AddKey({ onClose }: { onClose: () => void }) {
  const [name, setName] = useState('')
  const [key, setKey] = useState('')
  const { isPending, run } = useAction()
  const add = () => run(async () => setKey((await api<{ key: string }>('/pool/keys', 'POST', { name: name.trim() })).key))
  if (key) return <NewKey name={name.trim()} value={key} onClose={onClose} />
  return (
    <Modal title="Create a key for a device" submitLabel="Create" isPending={isPending} onSubmit={add} onClose={onClose}>
      <p>Each computer needs its own key, so that Claude Code or Codex there can use your accounts. vps-connect must be running on that computer.</p>
      <LabelledField label="Device name" placeholder="MacBook" required maxLength={40} autoComplete="off" value={name} onChange={e => setName(e.target.value)} />
    </Modal>
  )
}

const API = 'http://localhost:8789'
const TOOLS = {
  claude: {
    name: 'Claude Code', where: 'Add this to ~/.claude/settings.json. Choose Yes if Claude Code asks whether to use the API key.',
    text: (key: string) => JSON.stringify({ env: { ANTHROPIC_BASE_URL: API, ANTHROPIC_API_KEY: key } }, null, 2),
  },
  vscode: {
    name: 'VS Code', where: 'Add this to settings.json of VS Code or Cursor, then reload the window.',
    text: (key: string) => `"claudeCode.environmentVariables": [
  { "name": "ANTHROPIC_BASE_URL", "value": "${API}" },
  { "name": "ANTHROPIC_API_KEY", "value": "${key}" }
]`,
  },
  codex: {
    name: 'Codex', where: 'Add this to ~/.codex/config.toml. The model_provider line goes at the top of the file.',
    text: (key: string) => `model_provider = "agentpool"

[model_providers.agentpool]
name = "Agent Pool"
base_url = "${API}/backend-api/codex"
wire_api = "responses"
http_headers = { "x-api-key" = "${key}" }`,
  },
}
type Tool = keyof typeof TOOLS

function NewKey({ name, value, onClose }: { name: string; value: string; onClose: () => void }) {
  const [tool, setTool] = useState<Tool>('claude')
  const copy = useCopy()
  const { where, text } = TOOLS[tool]
  return (
    <Modal title={`Key for ${name}`} size="medium" onClose={onClose} footer={<Button look="primary" onClick={() => copy(text(value))}>Copy</Button>}>
      <p>This key is shown only once. To remove it later, open Settings, then Connect, in Agent Pool.</p>
      <Tabs<Tool> label="Tool" active={tool} onSelect={setTool} tabs={(Object.keys(TOOLS) as Tool[]).map(id => ({ id, name: TOOLS[id].name }))} />
      <pre tabIndex={0} aria-label="Settings to copy" className="overflow-auto rounded-control border border-line bg-page p-3 font-mono text-micro">{text(value)}</pre>
      <p>{where}</p>
    </Modal>
  )
}

function FinishCodex({ onClose }: { onClose: () => void }) {
  const [address, setAddress] = useState('')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const send = async () => { if (await run(() => api('/pool/codex', 'POST', { address }), 'Sent. See the result in Agent Pool')) close() }
  return (
    <Modal title="Finish Codex sign-in" submitLabel="Send" isPending={isPending} onSubmit={send} onClose={onClose}>
      <p>In Agent Pool, click Add account, then Codex. Open the link and sign in. The browser ends on a localhost:1455 page that does not open. That is normal. Copy the address of that page and paste it here within 2 minutes.</p>
      <LabelledField label="Address" placeholder="http://localhost:1455/auth/callback?code=…" required autoComplete="off" spellCheck={false} value={address} onChange={e => setAddress(e.target.value)} />
    </Modal>
  )
}
