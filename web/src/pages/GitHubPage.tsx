import { useEffect, useState } from 'react'
import { api, dateTime } from '../lib.ts'
import type { GitHubState } from '../types.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Step } from '../ui/Step.tsx'
import { useAction } from '../ui/useAction.ts'
import { ConnectGitHub, InstallLink, PasteAddress, useGitHub } from './GitHubParts.tsx'

/** What GitHub sent the browser back with, once. It must not stay in the address, where it would be sent again. */
function takeAnswer(): string | null {
  const answer = /^#github\/return\?(.+)$/.exec(location.hash)?.[1]
  if (!answer) return null
  history.replaceState(null, '', '#github')
  return `${location.origin}/github?${answer}`
}

/** The GitHub App of the VPS, for the owner, and the account of the person who looks. */
export function GitHubPage({ isOwner = false }: { isOwner?: boolean }) {
  const { state, error, reload } = useGitHub()
  const [isFinishing, setIsFinishing] = useState(false)
  const [failure, setFailure] = useState('')
  /** Somebody has just come back from GitHub, in a tab that has nothing else to do. */
  const [hasReturned, setHasReturned] = useState(false)
  /** The page at GitHub where the owner deletes the App. */
  const [left, setLeft] = useState('')
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  useEffect(() => {
    const answer = takeAnswer()
    if (!answer) return
    setIsFinishing(true)
    api('/github/finish', 'POST', { address: answer })
      .then(async () => { await reload(); setHasReturned(true) }, (e: Error) => { setFailure(e.message) }).finally(() => setIsFinishing(false))
  }, [])

  if (isFinishing) return <p role="status" className="text-mini text-text-muted">Connecting with GitHub…</p>
  if (!state) return <Loading error={error} />
  const { account, app } = state
  const disconnect = () => setConfirmation({
    title: 'Disconnect GitHub?', button: 'Disconnect', isDanger: true,
    text: 'Your projects and sites that read a repository with this account keep running, but get no new commits until you connect again.\nThe App stays installed at GitHub. You can remove it there.',
    action: async () => { await api('/github', 'DELETE'); await reload() },
  })
  const remove = () => setConfirmation({
    title: 'Remove the GitHub App?', button: 'Remove', isDanger: true,
    text: 'All people have to connect GitHub again after you make another App. Projects and sites that use it keep running, but get no new commits until then.',
    action: async () => { setLeft((await api<{ page: string }>('/github/app', 'DELETE')).page); await reload() },
  })
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {failure && <Notice tone="danger">{failure}</Notice>}
      {state.error && <Notice tone="warning">{state.error}</Notice>}
      {left && <Notice tone="warning">The VPS has forgotten the App. <a className="underline underline-offset-2" href={left} target="_blank" rel="noreferrer">Delete it at GitHub too</a>, so that nobody can use it any more.</Notice>}
      {hasReturned && account && !account.ended && <Notice tone="info">
        GitHub is connected. <InstallLink state={state}>Choose the repositories</InstallLink> that the VPS may read, if you have not done so yet. If you began in another tab, close this one and go on there.
      </Notice>}

      {state.isReady && (
        <Panel title="Your GitHub account" className="max-w-180 shrink-0" bodyClass="flex flex-col gap-4 p-4 text-mini text-text-secondary"
          actions={account && <Status tone={account.ended ? 'warning' : 'success'}>{account.ended ? 'Connection ended' : 'Connected'}</Status>}
          footer={account && <Button onClick={disconnect}>Disconnect</Button>}>
          {account && <Facts facts={[['Account', account.login], ['Connected', dateTime(account.since)]]} />}
          <p>With it you choose the repositories of your projects from a list. The VPS can only read the code of those that you choose at GitHub, and nobody else on this VPS sees them.</p>
          {account && !account.ended ? <p><InstallLink state={state}>Choose what the App may read</InstallLink></p> : <ConnectGitHub state={state} onChanged={reload} />}
        </Panel>
      )}
      {!state.isReady && !isOwner && <Notice tone="info">The owner of the VPS has not set up GitHub yet. You can still type the name of a repository, and use a deploy key for a private one.</Notice>}
      {isOwner && (app ? <AppPanel state={state} app={app} onChanged={reload} onRemove={remove} /> : <MakePanel onChanged={async () => { setLeft(''); await reload() }} />)}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

function AppPanel({ state, app, onChanged, onRemove }: { state: GitHubState; app: NonNullable<GitHubState['app']>; onChanged: () => Promise<void>; onRemove: () => void }) {
  const { isPending, run } = useAction()
  const added = () => run(async () => { await api('/github/app/addresses', 'PUT'); await onChanged() }, 'Saved')
  return (
    <Panel title="GitHub App of the VPS" className="max-w-180 shrink-0" bodyClass="flex flex-col gap-4 p-4 text-mini text-text-secondary" footer={<Button onClick={onRemove}>Remove</Button>}>
      <Facts facts={[
        ['Name', <a className="underline underline-offset-2" href={app.page} target="_blank" rel="noreferrer">{state.name}</a>],
        ['Belongs to', app.owner],
        ['Made', dateTime(app.since)],
        ['People connected', String(app.people)],
      ]} />
      {app.missing.length > 0 && <>
        <p className="text-text">The addresses of the dashboard have changed. Until GitHub knows the new ones, people there have to copy an address when they connect. Open <a className="underline underline-offset-2" href={app.page} target="_blank" rel="noreferrer">the App at GitHub</a>, and add these as <em>Callback URL</em>:</p>
        <ul aria-label="Addresses to add" className="flex flex-col gap-1 font-mono text-text">{app.missing.map(one => <li key={one} className="wrap-anywhere">{one}</li>)}</ul>
        <div><Button disabled={isPending} onClick={added}>I have added them</Button></div>
      </>}
    </Panel>
  )
}

/** Every right with its reason. `MakeApp` in internal/github asks for the same ones. */
const RIGHTS: [string, string][] = [
  ['Contents: Read-only', 'Get the code of the repositories that somebody chooses'],
  ['Metadata: Read-only', 'List them. GitHub always asks for it'],
]

function MakePanel({ onChanged }: { onChanged: () => Promise<void> }) {
  const [organization, setOrganization] = useState('')
  const [start, setStart] = useState<{ url: string; manifest: string; returns: boolean } | null>(null)
  const { isPending, run } = useAction()
  const begin = () => run(async () => setStart(await api('/github/app', 'POST', { organization: organization.trim() })))
  return (
    <Panel title="GitHub App of the VPS" className="max-w-180 shrink-0" bodyClass="flex flex-col gap-5 p-4 text-mini text-text-secondary"
      footer={start ? <Button disabled={isPending} onClick={() => setStart(null)}>Back</Button> : <Button look="primary" disabled={isPending} onClick={begin}>Make the GitHub App</Button>}>
      {!start ? <>
        <p>Make a GitHub App once. After that, you and your developers connect GitHub with one click, and choose repositories from a list, also private ones. Without it, everybody types the name of a repository and adds a deploy key.</p>
        <Facts facts={RIGHTS} />
        <p>Everybody chooses at GitHub what the App may read. It cannot change anything there. Its key stays on this VPS, and is not in the backups.</p>
        <LabelledField label="Organization" hint="Only when the App should belong to an organization at GitHub instead of to you." autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={organization} onChange={e => setOrganization(e.target.value)} />
      </> : (
        <ol className="flex flex-col gap-5">
          <Step number={1}>
            <p>Open GitHub and press <em>Create GitHub App</em>. All is filled in. You may change the name.</p>
            {/* GitHub takes this only as a form that the browser sends. */}
            <form action={start.url} method="post" target="_blank" rel="noreferrer" className="mt-2">
              <input type="hidden" name="manifest" value={start.manifest} />
              <button type="submit" className={buttonClass()}>Open GitHub</button>
            </form>
          </Step>
          <Step number={2}>{start.returns ? <p>GitHub brings you back to the dashboard in that tab.</p> : <PasteAddress onFinished={onChanged} />}</Step>
        </ol>
      )}
    </Panel>
  )
}
