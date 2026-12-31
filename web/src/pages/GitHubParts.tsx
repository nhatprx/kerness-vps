import { Lock } from 'lucide-react'
import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { BranchList, GitHubState, Repository, RepositoryPage, Via } from '../types.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { useAction } from '../ui/useAction.ts'

const link = 'underline underline-offset-2'

/** Calls `then` when somebody comes back to this tab, as after changing something at GitHub in another one. */
function useComingBack(then: () => void) {
  const latest = useRef(then)
  latest.current = then
  useEffect(() => {
    const come = () => { if (document.visibilityState !== 'hidden') latest.current() }
    window.addEventListener('focus', come)
    document.addEventListener('visibilitychange', come)
    return () => { window.removeEventListener('focus', come); document.removeEventListener('visibilitychange', come) }
  }, [])
}

/** The GitHub App of the VPS, and the account of this person. */
export function useGitHub() {
  const { data, error, reload } = usePoll<GitHubState>('/github', 30_000)
  useComingBack(() => void reload())
  return { state: data, error, reload }
}

/** For a browser that GitHub cannot send back to the dashboard. Not a form, because it can be inside of one. */
export function PasteAddress({ onFinished }: { onFinished: () => Promise<void> }) {
  const [address, setAddress] = useState('')
  const { isPending, run } = useAction()
  const finish = () => run(async () => { await api('/github/finish', 'POST', { address: address.trim() }); await onFinished() })
  return (
    <div className="flex flex-col items-start gap-3">
      <p>The last page at GitHub leads to an address that does not load. This is right: it is one of a computer with vps-connect. Copy the whole address of that page.</p>
      <LabelledField label="Address of the last page" className="w-full" autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder="http://localhost:8787/github?code=…"
        value={address} onChange={e => setAddress(e.target.value)} onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); if (address.trim()) void finish() } }} />
      <Button disabled={isPending || !address.trim()} onClick={finish}>Finish</Button>
    </div>
  )
}

/**
 * Connects the GitHub account of the person who is signed in. It opens GitHub in a tab of its own, so that a form around it keeps what is typed.
 * `onChanged` is called when it worked here. When it worked in the other tab, `useGitHub` finds out as soon as the person comes back.
 */
export function ConnectGitHub({ state, onChanged, look = 'primary' }: { state: GitHubState; onChanged: () => Promise<void>; look?: 'primary' | 'secondary' }) {
  const { isPending, run } = useAction()
  const [way, setWay] = useState<{ url: string; isOpen: boolean; returns: boolean } | null>(null)
  if (!state.isReady) return <p>The VPS has no GitHub App yet. The owner of the VPS makes it on the page GitHub.</p>
  const connect = () => {
    // Opened before the address is known: a browser blocks a window that does not follow at once on a click.
    const tab = window.open('', '_blank')
    if (tab) tab.opener = null
    void run(async () => {
      try {
        const { url, returns } = await api<{ url: string; returns: boolean }>('/github/sign-in', 'POST')
        tab?.location.replace(url)
        setWay({ url, returns, isOpen: !!tab })
      } catch (e) { tab?.close(); throw e }
    })
  }
  return (
    <div className="flex flex-col items-start gap-3">
      {state.account?.ended && <p className="text-text">GitHub ended the connection of {state.account.login}. Connect it again.</p>}
      <Button look={look} disabled={isPending} onClick={connect}>{way ? 'Start again' : state.account ? 'Connect again' : 'Connect GitHub'}</Button>
      {way && !way.isOpen && <a className={buttonClass()} href={way.url} target="_blank" rel="noreferrer">Open GitHub</a>}
      {way && (way.returns ? <p role="status">Go on in the other tab, then come back here.</p> : <PasteAddress onFinished={async () => { setWay(null); await onChanged() }} />)}
    </div>
  )
}

/** Where the code of an app or a site comes from. `via` is 'github' when it was chosen from the list. */
export interface RepositoryChoice { repository: string; branch: string; private: boolean; via?: Via }

interface PickerProps {
  value: RepositoryChoice
  onChange: (value: RepositoryChoice) => void
  /** For a second one in the same form. */
  labels?: { repository: string; branch: string; visible: string }
}

const LABELS = { repository: 'GitHub repository', branch: 'Branch', visible: 'Who can see the repository' }
const VISIBLE = [{ value: 'public', name: 'Public: everybody' }, { value: 'private', name: 'Private: needs a deploy key, shown in the next step' }]
const plain = { autoComplete: 'off', autoCapitalize: 'none', spellCheck: false } as const

/** Chooses a repository and its branch from those of the person, or takes a typed one. Without a GitHub App only the latter. */
export function RepositoryPicker({ value, onChange, labels = LABELS }: PickerProps) {
  const { state, reload } = useGitHub()
  const [isPasting, setIsPasting] = useState(false)
  const isChosen = value.via === 'github' && value.repository !== ''
  const set = (part: Partial<RepositoryChoice>) => onChange({ ...value, ...part })
  const paste = <Button onClick={() => { setIsPasting(true); set({ repository: '', via: '', private: false }) }}>Paste an address instead</Button>

  if (isChosen) return (
    <div className="grid grid-cols-[minmax(0,1fr)_10rem] items-start gap-4 max-sm:grid-cols-1">
      <div className="min-w-0">
        <p className="mb-1.5 text-mini leading-4.5 text-text-secondary">{labels.repository}</p>
        <div className="flex min-h-8 items-center gap-3 text-mini text-text">
          <span className="min-w-0 wrap-anywhere">{value.repository}</span>
          <Button aria-label={`Choose another repository than ${value.repository}`} onClick={() => { setIsPasting(false); set({ repository: '' }) }}>Change</Button>
        </div>
      </div>
      <BranchField label={labels.branch} repository={value.repository} value={value.branch} canAsk={!!state?.account && !state.account.ended} onChange={branch => set({ branch })} />
    </div>
  )
  // Also while nobody knows yet, and when somebody typed something before that.
  if (!state?.isReady || isPasting || (value.via !== 'github' && value.repository !== '')) return (
    <>
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] gap-4 max-sm:grid-cols-1">
        <LabelledField label={labels.repository} placeholder="owner/name" required {...plain} value={value.repository} onChange={e => set({ repository: e.target.value, via: '' })} />
        <LabelledField label={labels.branch} required {...plain} value={value.branch} onChange={e => set({ branch: e.target.value })} />
      </div>
      <LabelledSelect label={labels.visible} options={VISIBLE} value={value.private ? 'private' : 'public'} onChange={visible => set({ private: visible === 'private' })} />
      {state?.isReady && <div><Button onClick={() => { setIsPasting(false); set({ repository: '', via: 'github', private: false }) }}>Choose from GitHub</Button></div>}
    </>
  )
  return (
    <fieldset className="flex min-w-0 flex-col items-start gap-3">
      <legend className="mb-1.5 text-mini leading-4.5 text-text-secondary">{labels.repository}</legend>
      {!state.account || state.account.ended
        ? <><p>Connect your GitHub account to choose from your repositories, also the private ones.</p><ConnectGitHub state={state} onChanged={reload} /></>
        : <RepositoryList state={state} onChoose={({ name, branch }) => onChange({ repository: name, branch, private: false, via: 'github' })} />}
      {paste}
    </fieldset>
  )
}

/** Any name can be typed. The ones that GitHub knows are offered. */
function BranchField({ label, repository, value, canAsk, onChange }: { label: string; repository: string; value: string; canAsk: boolean; onChange: (branch: string) => void }) {
  const [branches, setBranches] = useState<BranchList | null>(null)
  const id = useId()
  useEffect(() => {
    setBranches(null)
    if (!canAsk) return
    let isOver = false
    // Without the list, the branch can still be typed.
    api<BranchList>(`/github/branches?repository=${encodeURIComponent(repository)}`).then(list => { if (!isOver) setBranches(list) }, () => {})
    return () => { isOver = true }
  }, [repository, canAsk])
  return (
    <div className="min-w-0">
      <LabelledField label={label} required {...plain} list={id} value={value} onChange={e => onChange(e.target.value)} hint={branches?.isPartial ? 'There are more than the list shows. Type the name of any.' : undefined} />
      <datalist id={id}>{branches?.names.map(name => <option key={name} value={name} />)}</datalist>
    </div>
  )
}

const WAIT = 300 // until somebody has stopped typing

function RepositoryList({ state, onChoose }: { state: GitHubState; onChoose: (repository: Repository) => void }) {
  const [asked, setAsked] = useState({ search: '', page: 1 })
  const [typed, setTyped] = useState('')
  const [found, setFound] = useState<RepositoryPage | null>(null)
  const [error, setError] = useState('')
  const latest = useRef(0)
  const load = async (isFresh: boolean) => {
    const id = ++latest.current
    try {
      const page = await api<RepositoryPage>(`/github/repositories?search=${encodeURIComponent(asked.search)}&page=${asked.page}${isFresh ? '&refresh=1' : ''}`)
      if (id === latest.current) { setFound(page); setError('') }
    } catch (e) { if (id === latest.current) setError((e as Error).message) }
  }
  useEffect(() => { void load(false); return () => { latest.current++ } }, [asked])
  useComingBack(() => void load(true))
  useEffect(() => {
    if (typed === asked.search) return
    const timer = setTimeout(() => setAsked({ search: typed, page: 1 }), WAIT)
    return () => clearTimeout(timer)
  }, [typed])
  const isEmpty = found?.total === 0
  return (
    <div className="flex w-full flex-col gap-3">
      <LabelledField label="Search" type="search" {...plain} value={typed} onChange={e => setTyped(e.target.value)} onKeyDown={e => { if (e.key === 'Enter') e.preventDefault() }} />
      {error && <p role="alert" className="text-danger">{error}</p>}
      {!found && !error && <p role="status">Asking GitHub…</p>}
      {found && !isEmpty && (
        <ul aria-label="Repositories" className="max-h-64 divide-y divide-line overflow-y-auto rounded-frame border border-line">
          {found.repositories.map(one => (
            <li key={one.name} className="flex items-center gap-3 px-3 py-1.5">
              <span className="min-w-0 flex-1 wrap-anywhere text-text">{one.name}{one.private && <Lock aria-label="private" role="img" size={12} className="ml-1.5 inline text-text-muted" />}</span>
              {one.pushedAt > 0 && <span className="shrink-0 text-micro text-text-muted max-sm:hidden">{dateTime(one.pushedAt)}</span>}
              <Button aria-label={`Choose ${one.name}`} onClick={() => onChoose(one)}>Choose</Button>
            </li>
          ))}
        </ul>
      )}
      {found && found.pages > 1 && (
        <div className="flex items-center justify-end gap-2">
          <span className="mr-auto text-micro text-text-muted">Page {found.page} of {found.pages}</span>
          <Button disabled={found.page === 1} onClick={() => setAsked({ ...asked, page: found.page - 1 })}>Previous</Button>
          <Button disabled={found.page === found.pages} onClick={() => setAsked({ ...asked, page: found.page + 1 })}>Next</Button>
        </div>
      )}
      {isEmpty && <p>{asked.search ? 'No repository fits.' : `${state.account?.login} has not chosen a repository for the App ${state.name} yet.`}</p>}
      {found?.isPartial && <p>You have more repositories than the VPS reads. If yours is missing, let the App read only some of them.</p>}
      <p>{isEmpty && !asked.search ? <InstallLink state={state} className={buttonClass('primary')}>Choose repositories at GitHub</InstallLink>
        : <>Is one missing? <InstallLink state={state}>Choose what the App may read</InstallLink>, then come back here.</>}</p>
    </div>
  )
}

export const InstallLink = ({ state, className = link, children }: { state: GitHubState; className?: string; children: ReactNode }) =>
  <a className={className} href={state.installPage} target="_blank" rel="noreferrer">{children}</a>
