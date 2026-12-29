import { useState } from 'react'
import { api, usePoll } from '../lib.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Tabs } from '../ui/Tabs.tsx'
import { useAction } from '../ui/useAction.ts'

/** The page of Agent Pool has a port of its own, on this computer and in the tunnel. */
const PAGE = `http://${location.hostname}:8788/`

export function PoolPage() {
  const { data, error } = usePoll<{ running: boolean }>('/pool', 5_000)
  const [open, setOpen] = useState<'key' | 'codex' | null>(null)
  if (!data) return <Loading error={error} />
  if (!data.running) return <Notice tone="info">Agent Pool is not running on the VPS. If it is installed, start <code>agent-pool</code> on the Services page. If not, see the Agent Pool part of the README.</Notice>
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3">
        <p className="text-mini text-text-secondary">Your accounts stay on the VPS, and all your devices share them. If the frame below stays empty, update vps-connect on this computer.</p>
        <div className="flex flex-wrap gap-2">
          <a className={buttonClass()} href={PAGE} target="_blank" rel="noreferrer">Open in a new tab</a>
          <Button onClick={() => setOpen('codex')}>Finish Codex sign-in</Button>
          <Button look="primary" onClick={() => setOpen('key')}>Create key</Button>
        </div>
      </div>
      <iframe title="Agent Pool" src={PAGE} allow="clipboard-write" className="min-h-120 w-full flex-1 rounded-frame border border-line" />
      {open === 'key' && <AddKey onClose={() => setOpen(null)} />}
      {open === 'codex' && <FinishCodex onClose={() => setOpen(null)} />}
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
  const { run } = useAction()
  const { where, text } = TOOLS[tool]
  const copy = () => run(() => navigator.clipboard.writeText(text(value)), 'Copied')
  return (
    <Modal title={`Key for ${name}`} size="medium" onClose={onClose} footer={<Button look="primary" onClick={copy}>Copy</Button>}>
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
  const send = async () => { if (await run(() => api('/pool/codex', 'POST', { address }), 'Sent. See the result in Agent Pool')) onClose() }
  return (
    <Modal title="Finish Codex sign-in" submitLabel="Send" isPending={isPending} onSubmit={send} onClose={onClose}>
      <p>In Agent Pool, click Add account, then Codex. Open the link and sign in. The browser ends on a localhost:1455 page that does not open. That is normal. Copy the address of that page and paste it here within 2 minutes.</p>
      <LabelledField label="Address" placeholder="http://localhost:1455/auth/callback?code=…" required autoComplete="off" spellCheck={false} value={address} onChange={e => setAddress(e.target.value)} />
    </Modal>
  )
}
