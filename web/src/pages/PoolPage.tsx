import { useEffect, useState } from 'react'
import { api, usePoll } from '../lib.ts'
import type { PoolState } from '../types.ts'
import { ActionMenu } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal } from '../ui/ConfirmModal.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { useAction } from '../ui/useAction.ts'
import { askAddress, useOpenTab } from './openTab.ts'
import { AddKey, ShareModal } from './PoolShare.tsx'

const TERMS = 'https://code.claude.com/docs/en/legal-and-compliance'
const SERVICE = 'vps-control-pool.service'

export function PoolPage() {
  const { data, error, reload } = usePoll<PoolState>('/pool', 2_000)
  if (!data) return <Loading error={error} />
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      <Pool pool={data} onChanged={reload} />
    </>
  )
}

const PAGE = '/pool/open'

/**
 * Its page has an address of its own, and may do there what a page needs: also open the sign-in page of a provider, which must
 * work like any other. It may not lead the tab of the dashboard away, for example to a copy of the sign-in page.
 *
 * This alone does not stop it in Firefox: a page that the frame opens leads that tab away through its `opener`. So the server sends
 * Cross-Origin-Opener-Policy with the dashboard, which leaves such a page no way back. See canFrame for where that does not work.
 */
const FRAME_MAY = 'allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-modals allow-downloads'

/**
 * Browsers ignore Cross-Origin-Opener-Policy at an address like http://10.213.77.1, which phones use. Without a frame nothing leads
 * back to the dashboard, so Agent Pool has only a tab of its own there.
 */
const canFrame = () => window.isSecureContext

function Pool({ pool, onChanged }: { pool: PoolState; onChanged: () => Promise<void> }) {
  const { condition, domain } = pool
  const [open, setOpen] = useState<'share' | 'key' | 'erase' | 'log' | null>(null)
  const { isPending, run } = useAction()
  const { isOpening, openTab } = useOpenTab()
  const turn = (way: 'on' | 'off') => run(async () => { await api(`/pool/${way}`, 'POST'); await onChanged() })
  const close = () => setOpen(null)
  const log = { name: 'View log', onSelect: () => setOpen('log') }
  const turnOff = { name: 'Turn off', onSelect: () => { void turn('off') } }
  const erase = { name: 'Delete everything', onSelect: () => setOpen('erase') }
  const isRunnable = !['missing', 'incomplete', 'off'].includes(condition)
  const menu = <ActionMenu label="More for Agent Pool" actions={isPending ? [] : [...(isRunnable ? [log, turnOff] : []), erase]} />
  return (
    <>
      {condition === 'running' && <>
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-3">
          <p className="min-w-0 text-mini text-text-secondary">{describe(pool)}</p>
          <div className="flex flex-wrap items-center gap-2">
            <Button disabled={isOpening} onClick={() => openTab(PAGE)}>Open in a new tab</Button>
            <Button look="primary" onClick={() => setOpen('share')}>Share</Button>
            {menu}
          </div>
        </div>
        {canFrame() ? <PoolFrame /> : (
          <p className="max-w-180 shrink-0 text-mini text-text-secondary">Click Open in a new tab to see and change your accounts. At this address the browser cannot keep the page of Agent Pool apart from the dashboard, so it is not shown in here.</p>
        )}
      </>}
      {condition === 'starting' && <div className="flex shrink-0 items-center gap-3"><div className="min-w-0 flex-1"><Notice tone="info">Agent Pool is starting. This takes a few seconds.</Notice></div>{menu}</div>}
      {condition === 'failed' && (
        <Panel title="Agent Pool does not start" actions={menu} className="max-w-180 shrink-0" footer={<>
          <Button disabled={isPending} onClick={() => turn('off')}>Turn off</Button>
          <Button look="primary" onClick={() => setOpen('log')}>View log</Button>
        </>}>
          <p className="text-mini text-text-secondary">It stops again right after each start. The VPS keeps trying, and the log says why it does not work. Your accounts are safe.</p>
        </Panel>
      )}
      {condition === 'off' && (
        <Panel title="Agent Pool is off" actions={menu} className="max-w-180 shrink-0" bodyClass="flex flex-col gap-3 p-4 text-mini text-text-secondary"
          footer={<Button look="primary" disabled={isPending} onClick={() => turn('on')}>Turn on</Button>}>
          <p>Agent Pool puts your Claude and Codex accounts behind one address, for all your computers and for programs on this VPS. It spreads the work over the accounts, and moves on when one runs out of quota.</p>
          <p>Your accounts stay on the VPS. Each device gets a key of its own, which you can take back at any time. The rest of the dashboard works the same without Agent Pool.</p>
          <Notice tone="warning">
            Only for the accounts and devices of one person. The <a href={TERMS} target="_blank" rel="noreferrer" className="underline underline-offset-2">terms of Anthropic</a> and
            those of OpenAI apply to every account. Sharing a personal subscription with other people breaks them, and a provider can end an account because of Agent Pool.
          </Notice>
        </Panel>
      )}
      {condition === 'missing' && (
        <Panel title="This version comes without Agent Pool" actions={menu} className="max-w-180 shrink-0">
          <p className="text-mini text-text-secondary">If an earlier version had it, its accounts and device keys are still on this VPS, and work again when a later version brings it back. You can delete them here.</p>
        </Panel>
      )}
      {condition === 'incomplete' && (
        <Panel title="Agent Pool is not complete" actions={menu} className="max-w-180 shrink-0">
          <p className="text-mini text-text-secondary">It needs Node.js, and that could not be downloaded when the VPS was installed or updated. The next update tries again. Until then Agent Pool cannot run. Everything else works, and accounts from before are safe.</p>
        </Panel>
      )}
      {domain && condition !== 'running' && condition !== 'starting' && (
        <p className="max-w-180 shrink-0 text-mini text-text-secondary">
          {domain} still leads to Agent Pool, so devices get an error there until it runs again.{' '}
          <button type="button" className="underline underline-offset-2" disabled={isPending} onClick={() => run(async () => { await api(`/pool/domains/${domain}`, 'DELETE'); await onChanged() }, `${domain} is removed`)}>Remove this domain</button>
        </p>
      )}
      {open === 'share' && <ShareModal pool={pool} onAddKey={() => setOpen('key')} onChanged={onChanged} onClose={close} />}
      {open === 'key' && <AddKey domain={domain} onClose={close} />}
      {open === 'log' && <LogModal name="Agent Pool" path={`/services/logs?name=${SERVICE}`} onClose={close} />}
      {open === 'erase' && <ConfirmModal onClose={close} confirmation={{
        title: 'Delete everything in Agent Pool?', button: 'Delete', isDanger: true, typeName: 'delete',
        text: `All Claude and Codex sign-ins, device keys and settings of Agent Pool are deleted from this VPS${domain && `, and ${domain} no longer leads here`}. Devices and instances cannot use your accounts any more. Without a copy outside the VPS, this cannot be undone.\n\n`
          // Deleting looks like the way out when somebody got hold of the VPS or a device, and it is not.
          + 'Copies outside the VPS keep the sign-ins and device keys, and "Restore everything" on the Backups page brings them back. The last copy stays until you choose "Delete outside copies" there. '
          + 'If the sign-ins must stop working, also end them at Anthropic and OpenAI.',
        action: async () => {
          try {
            if (condition !== 'off') await api('/pool/off', 'POST')
            await api('/pool/erase', 'POST', { confirm: 'delete' })
          } finally { await onChanged() } // it may be off, but not deleted
        },
      }} />}
    </>
  )
}

function describe({ accounts, proxy }: PoolState) {
  if (accounts === 0) return 'There is no account yet. Click Add account in Agent Pool.'
  const count = `${accounts} account${accounts === 1 ? '' : 's'}`
  return proxy ? `${count}, ready for your devices. Share says how they connect.` : `${count}, but the proxy is off, so no device can use ${accounts === 1 ? 'it' : 'them'}. Start it in Agent Pool.`
}

function PoolFrame() {
  const [url, setUrl] = useState('')
  const [error, setError] = useState('')
  const load = () => { setError(''); askAddress(PAGE).then(setUrl, (e: Error) => setError(e.message)) }
  useEffect(load, [])
  if (error) return <Notice tone="danger">{error}. <button type="button" className="underline underline-offset-2" onClick={load}>Try again</button></Notice>
  if (!url) return <Loading error={null} />
  return <iframe title="Agent Pool" src={url} sandbox={FRAME_MAY} allow="clipboard-write" className="min-h-120 w-full flex-1 rounded-frame border border-line" />
}
