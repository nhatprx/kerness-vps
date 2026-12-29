import { useState, type ReactNode } from 'react'
import { api } from '../lib.ts'
import type { PoolState } from '../types.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useCopy, useWhileShown } from '../ui/useAction.ts'

interface Props { pool: PoolState; onChanged: () => Promise<void> }

/** In place of Agent Pool as long as it is not on the VPS. */
export function InstallPool({ pool, repository, onRepository, onChanged }: Props & { repository: string; onRepository: (name: string) => void }) {
  const [isDeleting, setIsDeleting] = useState(false)
  const { isPending, run } = useAction()
  const install = () => run(async () => { await api('/pool/install', 'POST', { repository: repository.trim() }); await onChanged() })
  return (
    <>
      <Panel title="Install Agent Pool" className="max-w-180 shrink-0" footer={<Button look="primary" disabled={isPending} onClick={install}>Install</Button>}>
        <div className="flex flex-col gap-5 text-mini text-text-secondary">
          <p>Agent Pool lets all your computers share your Claude and Codex accounts. It is not on this VPS yet. The VPS downloads it from a private repository at GitHub, so GitHub has to know the VPS first.</p>
          <Steps publicKey={pool.publicKey} repository={repository} onRepository={onRepository} last="Come back here and click Install. It takes a few minutes the first time." />
        </div>
      </Panel>
      {pool.hasData && <div className="flex max-w-180 shrink-0 flex-wrap items-center justify-between gap-3">
        <p className="min-w-0 text-mini text-text-secondary">Accounts from an earlier Agent Pool are still on this VPS. The new one will use them.</p>
        <Button onClick={() => setIsDeleting(true)}>Delete accounts</Button>
      </div>}
      {isDeleting && <RemovePool isOnlyAccounts onChanged={onChanged} onClose={() => setIsDeleting(false)} />}
    </>
  )
}

/** For an Agent Pool that came to the VPS in another way, so that it can be updated from here. */
export function ConnectPool({ pool, onChanged, onClose }: Props & { onClose: () => void }) {
  const [repository, setRepository] = useState(pool.repository)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const toast = useToast()
  const check = () => run(async () => {
    const { newer } = await api<PoolState>('/pool/check', 'POST', { repository: repository.trim() })
    toast(newer ? `Agent Pool ${newer} is out` : 'You have the newest version')
    await onChanged()
    close()
  })
  return (
    <Modal title="Connect to GitHub" size="medium" submitLabel="Check" isPending={isPending} onSubmit={check} onClose={onClose}>
      <p>Updates come from a private repository at GitHub, so GitHub has to know the VPS first. This is needed only once.</p>
      <Steps publicKey={pool.publicKey} repository={repository} onRepository={setRepository} last="Come back here and click Check." />
    </Modal>
  )
}

const REPOSITORY = /^[A-Za-z0-9][A-Za-z0-9-]*\/[A-Za-z0-9_.-]+$/

function Steps({ publicKey, repository, onRepository, last }: { publicKey: string; repository: string; onRepository: (name: string) => void; last: string }) {
  const copy = useCopy()
  const name = repository.trim()
  return (
    <ol className="flex flex-col gap-5">
      <Step number={1}>
        <LabelledField label="Repository of Agent Pool" hint="You only change this if you moved it." required maxLength={140} autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={repository} onChange={e => onRepository(e.target.value)} />
      </Step>
      <Step number={2}>
        <p>Copy the key of this VPS. It is not a secret: it only lets GitHub recognise the VPS.</p>
        <div className="mt-2 flex items-start gap-2">
          <code className="min-w-0 flex-1 rounded-control border border-line bg-page px-3 py-1.5 font-mono text-micro wrap-anywhere text-text">{publicKey}</code>
          <Button onClick={() => copy(publicKey)}>Copy</Button>
        </div>
      </Step>
      <Step number={3}>
        <p>Add it at GitHub: enter any title, such as VPS, paste the key, and leave Allow write access off. Then the VPS can read this one repository and change nothing.</p>
        {REPOSITORY.test(name) && <a className={`mt-2 ${buttonClass()}`} href={`https://github.com/${name}/settings/keys/new`} target="_blank" rel="noreferrer">Open the page at GitHub</a>}
      </Step>
      <Step number={4}><p>{last}</p></Step>
    </ol>
  )
}

const Step = ({ number, children }: { number: number; children: ReactNode }) => (
  <li className="flex gap-3">
    <span aria-hidden className="flex size-5 shrink-0 items-center justify-center rounded-full border border-line-strong text-micro text-text tabular-nums">{number}</span>
    <div className="min-w-0 flex-1">{children}</div>
  </li>
)

export function RemovePool({ isOnlyAccounts = false, onChanged, onClose }: { isOnlyAccounts?: boolean; onChanged: () => Promise<void>; onClose: () => void }) {
  const [accounts, setAccounts] = useState(isOnlyAccounts ? 'delete' : 'keep')
  const [typed, setTyped] = useState('')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const deleteAccounts = accounts === 'delete'
  const remove = async () => {
    if (await run(async () => { await api('/pool/remove', 'POST', { deleteAccounts }); await onChanged() })) close()
  }
  return (
    <Modal title={isOnlyAccounts ? 'Delete the accounts?' : 'Remove Agent Pool?'} submitLabel={isOnlyAccounts ? 'Delete' : 'Remove'} isDanger
      isPending={isPending || (deleteAccounts && typed !== 'delete')} onSubmit={remove} onClose={onClose}>
      {!isOnlyAccounts && <>
        <p>Claude Code and Codex on your devices can no longer use the shared accounts. You can install Agent Pool again later, with a new key. Delete the old deploy key at GitHub afterwards.</p>
        <LabelledSelect label="Accounts and device keys" value={accounts} onChange={setAccounts} options={[
          { value: 'keep', name: 'Keep them on the VPS for later' },
          { value: 'delete', name: 'Delete them too' },
        ]} />
      </>}
      {deleteAccounts && <>
        <Notice tone="warning">All Claude and Codex sign-ins and all device keys in Agent Pool are deleted. This cannot be undone. You will have to sign in to every account again.</Notice>
        <LabelledField label={'Type "delete" to confirm'} autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} />
      </>}
    </Modal>
  )
}
