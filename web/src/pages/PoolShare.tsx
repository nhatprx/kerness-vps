import { useState, type ReactNode } from 'react'
import { api } from '../lib.ts'
import type { PoolState } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal } from '../ui/ConfirmModal.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Tabs } from '../ui/Tabs.tsx'
import { useAction, useCopy } from '../ui/useAction.ts'
import { CloudflareNotice, DomainField, hostOf, useCloudflare, useSetDomain } from './DomainParts.tsx'

/** How a program reaches Agent Pool. That depends on where it runs. */
interface Address { name: string; url: string }
const addressesOf = (domain: string): Address[] => [
  { name: 'A computer with vps-connect', url: 'http://localhost:8789' },
  { name: 'The terminal of this VPS', url: 'http://127.0.0.1:3466' },
  ...(domain ? [{ name: 'Any other device', url: `https://${domain}` }] : []),
]
const IN_PROJECT: Address = { name: 'The instance', url: 'http://localhost:3466' }

interface ShareProps { pool: PoolState; onAddKey: () => void; onChanged: () => Promise<void>; onClose: () => void }

export function ShareModal({ pool: { domain }, onAddKey, onChanged, onClose }: ShareProps) {
  const [name, setName] = useState('')
  const cloudflare = useCloudflare()
  const copy = useCopy()
  const { isPending: isRemoving, run } = useAction()
  const { isPending: isAdding, set, question, answer } = useSetDomain()
  const isPending = isRemoving || isAdding
  const add = async () => {
    const wanted = hostOf(name)
    await set({ name: wanted, path: `/pool/domains/${encodeURIComponent(wanted)}`, success: `${wanted} is set up. It can take a minute before it works.`, then: () => setName('') })
    // Also after an error: a part may be done.
    await onChanged()
  }
  const remove = async () => {
    await run(() => api(`/pool/domains/${domain}`, 'DELETE'), `${domain} is removed`)
    await onChanged()
  }
  if (question) return <ConfirmModal confirmation={question} onClose={() => { answer(); void onChanged() }} />
  const canSet = !domain && !cloudflare.isMissing
  return (
    <Modal title="Share Agent Pool with your devices" size="medium" onSubmit={() => { if (canSet) void add() }} onClose={onClose}
      footer={<Button look="primary" onClick={onAddKey}>Add device</Button>}>
      <p>Every device needs a key of its own. Add device makes one, and shows what to enter there. Here is where your devices find Agent Pool:</p>
      <ul className="divide-y divide-line rounded-frame border border-line">
        {addressesOf(domain).map(({ name, url }) => (
          <Row key={url} name={name} url={url}>
            {url === `https://${domain}` && <Button disabled={isPending} onClick={remove}>Remove</Button>}
            <Button onClick={() => copy(url)}>Copy</Button>
          </Row>
        ))}
      </ul>
      {domain
        ? <p>Without a key nobody gets in at {domain}. When you remove it, the keys stay and work at the other addresses. Cloudflare takes at most 100 MB in one request, and ends one that stays silent for 125 seconds.</p>
        : <>
          <p>A phone or a computer without vps-connect needs a domain name for Agent Pool. It is then reachable from the internet through Cloudflare, but only with a key.</p>
          <CloudflareNotice cloudflare={cloudflare} />
          {canSet && <div className="flex items-start gap-3">
            <div className="min-w-0 flex-1"><DomainField label="Domain" hint="A name you do not use yet. Its main domain must be at Cloudflare." placeholder="pool.example.com" required zones={cloudflare.zones} value={name} onChange={setName} /></div>
            {/* As far down as the field, below its label. */}
            <Button type="submit" disabled={isPending} className="mt-6">Set</Button>
          </div>}
        </>}
    </Modal>
  )
}

const Row = ({ name, url, children }: Address & { children: ReactNode }) => (
  <li className="flex items-center justify-between gap-3 px-3 py-2">
    <span className="min-w-0"><span className="block">{name}</span><code className="block font-mono text-micro wrap-anywhere text-text">{url}</code></span>
    <span className="flex shrink-0 gap-2">{children}</span>
  </li>
)

export function AddKey({ domain, onClose }: { domain: string; onClose: () => void }) {
  const [name, setName] = useState('')
  const [limit, setLimit] = useState('')
  const [key, setKey] = useState('')
  const { isPending, run } = useAction()
  const add = () => run(async () => setKey((await api<{ key: string }>('/pool/keys', 'POST', { name: name.trim(), weeklyUsd: limit === '' ? null : Number(limit) })).key))
  if (key) return <KeyModal title={`Key for ${name.trim()}`} value={key} addresses={addressesOf(domain)} onClose={onClose}
    footnote="To take the key back later, open Settings, then Connect, in Agent Pool." />
  return (
    <Modal title="Add device" submitLabel="Add" isPending={isPending} isKept={isPending} onSubmit={add} onClose={onClose}>
      <p>For Claude Code or Codex on one of your own devices. Do not give a key to other people: that breaks the terms of Anthropic and OpenAI.</p>
      <LabelledField label="Device name" placeholder="MacBook" required maxLength={40} autoComplete="off" value={name} onChange={e => setName(e.target.value)} />
      <LabelledField label="Limit per week, USD" hint="What the use would cost at the prices of the API. Leave it empty for no limit." type="number" min={0.01} step="any" value={limit} onChange={e => setLimit(e.target.value)} />
    </Modal>
  )
}

/** The key that a project got for its own. */
export const ProjectKeyModal = ({ project, value, onClose }: { project: string; value: string; onClose: () => void }) => (
  <KeyModal title={`Key for ${project}`} value={value} addresses={[IN_PROJECT]} onClose={onClose} footnote="Enter this inside the instance. The key ends when the instance stops using Agent Pool." />
)

const TOOLS = {
  claude: {
    name: 'Claude Code', where: 'Add this to ~/.claude/settings.json. Choose Yes if Claude Code asks whether to use the API key.',
    text: (url: string, key: string) => JSON.stringify({ env: { ANTHROPIC_BASE_URL: url, ANTHROPIC_API_KEY: key } }, null, 2),
  },
  vscode: {
    name: 'VS Code', where: 'Add this to settings.json of VS Code or Cursor, then reload the window.',
    text: (url: string, key: string) => `"claudeCode.environmentVariables": [
  { "name": "ANTHROPIC_BASE_URL", "value": "${url}" },
  { "name": "ANTHROPIC_API_KEY", "value": "${key}" }
]`,
  },
  codex: {
    name: 'Codex', where: 'Add this to ~/.codex/config.toml. The model_provider line goes at the top of the file.',
    text: (url: string, key: string) => `model_provider = "agentpool"

[model_providers.agentpool]
name = "Agent Pool"
base_url = "${url}/backend-api/codex"
wire_api = "responses"
http_headers = { "x-api-key" = "${key}" }`,
  },
}
type Tool = keyof typeof TOOLS

interface KeyProps { title: string; value: string; addresses: Address[]; footnote: string; onClose: () => void }

function KeyModal({ title, value, addresses, footnote, onClose }: KeyProps) {
  const [tool, setTool] = useState<Tool>('claude')
  const [url, setUrl] = useState(addresses[0]!.url)
  const copy = useCopy()
  const { where, text } = TOOLS[tool]
  return (
    <Modal title={title} size="medium" onClose={onClose} footer={<>
      <Button onClick={() => copy(value)}>Copy only the key</Button>
      <Button look="primary" onClick={() => copy(text(url, value))}>Copy</Button>
    </>}>
      <p className="text-text">The key is shown only once. Copy it now.</p>
      {addresses.length > 1 && <LabelledSelect label="Where the device is" options={addresses.map(({ name, url }) => ({ value: url, name }))} value={url} onChange={setUrl} />}
      <Tabs<Tool> label="Tool" active={tool} onSelect={setTool} tabs={(Object.keys(TOOLS) as Tool[]).map(id => ({ id, name: TOOLS[id].name }))} />
      <pre tabIndex={0} aria-label="Settings to copy" className="overflow-auto rounded-control border border-line bg-page p-3 font-mono text-micro">{text(url, value)}</pre>
      <p>{where} {footnote}</p>
    </Modal>
  )
}
