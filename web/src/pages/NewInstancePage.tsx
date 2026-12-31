import { useEffect, useRef, useState, type ReactNode } from 'react'
import { goTo, placeOf, PROJECT_NAME } from '../app/routes.ts'
import { api, usePoll } from '../lib.ts'
import type { App, AppConfig, Detected, Me, Project, ProjectList, Site, SiteConfig } from '../types.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { Checkbox } from '../ui/Checkbox.tsx'
import { ConfirmModal } from '../ui/ConfirmModal.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { useToast } from '../ui/toast.tsx'
import { CommandFields, folderOf, KINDS, sameEnv, SourceFields, useSources } from './AppForms.tsx'
import { DATABASES, type DatabaseKind } from './AppParts.tsx'
import { RepositoryPicker, type RepositoryChoice } from './GitHubParts.tsx'
import { NoInstance } from './InstanceFrame.tsx'
import { createMachine, createSite, Found, Hint, isAboutName, lookInto, nameFor, Progress, WhatField, type StepId, type What, type Work } from './NewInstanceParts.tsx'
import { allowanceOf } from './ProjectActions.tsx'
import { draftOf, freeName, isEnough, LimitFields, limitsOf, startOf, sumOf } from './ProjectForms.tsx'
import { DeployKeyModal, KeySteps, outputOf, repositoryOf, SiteBuildFields } from './SiteForms.tsx'
import { useVariables, VariableRows } from './Variables.tsx'

/** Makes a new instance, or goes on with the app in the machine `draft`. */
export function NewInstancePage({ me, draft = null }: { me: Me; draft?: string | null }) {
  const { data: list, error } = usePoll<ProjectList>('/projects', 10_000)
  const { data: sites, error: sitesError } = usePoll<Site[]>('/sites', 10_000)
  if (!list || !sites) return <Loading error={error ?? sitesError} />
  if (draft === null) return <Wizard me={me} list={list} sites={sites} />
  const project = list.projects.find(({ name }) => name === draft)
  return project ? <Continued me={me} list={list} sites={sites} project={project} /> : <NoInstance name={draft} />
}

interface WizardProps { me: Me; list: ProjectList; sites: Site[]; /** A machine that is there already, with what is stored about its app. */ existing?: { project: Project; app: App } }

function Continued({ project, ...rest }: WizardProps & { project: Project }) {
  const { data, error } = usePoll<App>(`/projects/${project.name}/app`, 60_000)
  /** As it was at first: the form is for what is typed since. */
  const first = useRef<App | null>(null)
  first.current ??= data
  const app = first.current
  if (!app) return <Loading error={error} />
  if (app.repository && !app.draft) return <Notice tone="info">{project.name} runs an app from {app.repository} already. <a href={placeOf({ kind: 'project', name: project.name }, 'settings')} className="underline underline-offset-2">Change it in its settings</a></Notice>
  return <Wizard {...rest} existing={{ project, app }} />
}

type Build = Pick<AppConfig, 'kind' | 'buildCommand' | 'startCommand' | 'version' | 'port' | 'follow'>
type SiteBuild = Pick<SiteConfig, 'command' | 'output' | 'singlePage'>
/** `key` waits until GitHub knows the deploy key, because nothing can read the code before that. */
type Phase = 'code' | 'key' | 'settings'

const BAD_NAME = 'Use lowercase letters, digits and hyphens. Start with a letter, and do not end with a hyphen.'
const NOTHING_FOUND: Detected = { kind: '', technology: '', version: '', buildCommand: '', startCommand: '', output: '', port: 0, variables: [] }
/** They have a router of their own, so every address has to show index.html. */
const HAS_ROUTER = /vite|react|vue|svelte|angular/i

function Wizard({ me, list, sites, existing }: WizardProps) {
  const app = existing?.app
  const [what, setWhat] = useState<What | null>(existing ? 'app' : null)
  const [phase, setPhase] = useState<Phase>(() => (app?.draft && app.private && !app.via ? 'key' : 'code'))
  const [source, setSource] = useState<RepositoryChoice>(() => ({ repository: app?.repository ?? '', branch: app?.branch || 'main', private: app?.private ?? false, via: app?.via }))
  const [folder, setFolder] = useState(app?.folder || '.')
  const [detected, setDetected] = useState<Detected | null>(null)
  const [lookError, setLookError] = useState('')
  const [build, setBuild] = useState<Build>(() => ({ kind: app?.kind || 'auto', buildCommand: app?.buildCommand ?? '', startCommand: app?.startCommand ?? '', version: app?.version ?? '', port: app?.port || 3000, follow: app?.draft ? app.follow : true }))
  const [siteBuild, setSiteBuild] = useState<SiteBuild>({ command: 'npm run build', output: 'dist', singlePage: true })
  const sources = useSources(app?.extra ?? [])
  const variables = useVariables(app?.env)
  const [databases, setDatabases] = useState<DatabaseKind[]>([])
  const [name, setName] = useState(existing?.project.name ?? '')
  /** Nobody has typed one, so it follows the repository. */
  const [isNameOurs, setIsNameOurs] = useState(true)
  const [nameError, setNameError] = useState('')
  const [image, setImage] = useState(list.images[0]?.id ?? '')
  const allowance = allowanceOf(me, list.projects, sites)
  const [limits, setLimits] = useState(() => draftOf(startOf(allowance?.left ?? list.capacity, allowance?.left)))
  const [key, setKey] = useState(app?.key ?? '')
  const [isLooking, setIsLooking] = useState(false)
  /** Counts the looks into a repository. Only the newest one counts, and none after the repository has changed. */
  const looks = useRef(0)
  const toast = useToast()
  const [isDeleting, setIsDeleting] = useState(false)
  /** The site whose deploy key has to go to GitHub. */
  const [siteWithKey, setSiteWithKey] = useState<Site | null>(null)

  /** What is being made, and how far it is. null while the form is open. */
  const [work, setWork] = useState<{ steps: Work[]; error: string } | null>(null)
  const [done, setDone] = useState<StepId[]>(existing ? ['machine'] : [])

  const isShown = useRef(true)
  useEffect(() => { isShown.current = true; return () => { isShown.current = false } }, [])
  const isMade = done.includes('machine')
  const isWorking = work !== null && work.error === ''
  // The VPS goes on by itself with one step, but the page has to ask for the next one.
  useEffect(() => {
    if (!isWorking) return
    const warn = (e: Event) => e.preventDefault()
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [isWorking])

  const isApp = what === 'app', isSite = what === 'site'
  const isKeyed = source.private && !source.via
  const isMaker = me.isOwner || !!allowance
  const noRoom = 'You have no room left for it. Make another instance smaller, delete one, or ask the owner of the VPS.'
  const machineRefused = !isMaker ? 'Only for people who got room for instances from the owner of the VPS.' : allowance && !isEnough(allowance.left) ? noRoom : ''
  const siteRefused = !isMaker ? machineRefused : allowance && (allowance.left.projects < 1 || allowance.left.diskGB < 1) ? noRoom : ''
  const taken = isSite ? sites.map(one => one.name) : list.projects.map(one => one.name)
  const place = `/projects/${name}/app`

  const stopLooking = () => { looks.current++; setIsLooking(false); setLookError('') }
  const changeSource = (value: RepositoryChoice) => {
    setSource(value)
    stopLooking()
    if (phase !== 'key') setPhase('code')
    if (isNameOurs && !isMade) setName(nameFor(value.repository, taken))
  }
  const chooseWhat = (next: What) => { setWhat(next); setNameError(''); setPhase('code'); stopLooking() }
  /** Says what is wrong with the name at its field. */
  const isNameGood = () => {
    if (isMade) return true
    const error = !PROJECT_NAME.test(name) ? BAD_NAME : taken.includes(name) ? `The name ${name} is taken. ${freeName(name, taken)} is free.` : ''
    setNameError(error)
    return error === ''
  }

  const take = (found: Detected) => {
    setDetected(found)
    // What somebody saved before counts more than what is found now.
    setBuild(old => ({ ...old, buildCommand: app?.buildCommand || found.buildCommand, startCommand: app?.startCommand || found.startCommand, version: app?.version || found.version, port: app?.draft ? app.port : found.port || 3000 }))
    if (found.kind === 'static') setSiteBuild({ command: found.buildCommand, output: found.output || '.', singlePage: HAS_ROUTER.test(found.technology) })
    variables.suggest(found.variables)
    setPhase('settings')
  }
  const look = async () => {
    const mine = ++looks.current
    const isWanted = () => mine === looks.current && isShown.current
    setLookError('')
    setIsLooking(true)
    try {
      const found = await lookInto({ repository: repositoryOf(source.repository), branch: source.branch.trim(), folder: folderOf(folder), private: source.private, via: source.via || undefined, ...(isMade && { project: name }) }, isWanted)
      if (found && isWanted()) take(found)
    } catch (e) { if (isWanted()) setLookError((e as Error).message) }
    if (isWanted()) setIsLooking(false)
  }

  /** What is the same as the VPS found stays empty, so that it follows the code when that changes. */
  const unlessFound = (value: string, found: string | undefined) => (value.trim() === (found ?? '') ? '' : value.trim())
  const configFrom = (draft: boolean): AppConfig => ({
    repository: repositoryOf(source.repository), branch: source.branch.trim(), private: source.private, via: source.via || undefined, folder: folderOf(folder), kind: build.kind, port: build.port, follow: build.follow, extra: sources.read(), draft,
    ...(build.kind === 'auto' || build.kind === 'railpack'
      ? { buildCommand: unlessFound(build.buildCommand, detected?.buildCommand), startCommand: unlessFound(build.startCommand, detected?.startCommand), version: unlessFound(build.version, detected?.version) }
      : { buildCommand: '', startCommand: '', version: '' }),
  })

  /** Does what is not done yet. Whatever fails stays on the page, with all that was typed. */
  const start = async (steps: Work[], before: StepId[], then: () => void, left = `${name} is set up`) => {
    const now = [...before]
    setDone(now)
    setWork({ steps, error: '' })
    for (const step of steps) {
      if (now.includes(step.id)) continue
      try { await step.run() } catch (e) {
        if (!isShown.current) return toast(`${name}: ${(e as Error).message}`, true)
        if ((step.id === 'machine' || step.id === 'site') && isAboutName(e)) { setNameError(e.message); setWork(null) } else setWork({ steps, error: (e as Error).message })
        return
      }
      now.push(step.id)
      setDone([...now])
    }
    if (isShown.current) then()
    else toast(left)
  }

  const machineStep: Work = {
    id: 'machine', name: 'Create the machine', hint: 'Usually under a minute. The first use of an operating system takes a few minutes to download it.',
    run: async () => { const { note } = await createMachine({ name, image, limits: limitsOf(limits) }); if (note) toast(note) },
  }
  const createEmpty = () => { if (isNameGood()) void start([machineStep], [], () => goTo(placeOf({ kind: 'project', name }))) }
  /** For a repository that only a key can open: the key is made for an app, and an app needs its machine. */
  const createForKey = () => {
    if (!isNameGood()) return
    const save: Work = { id: 'setup', name: 'Make the deploy key', run: async () => {
      const env = variables.read() ?? {}
      await api(place, 'PUT', { ...configFrom(true), env })
      setKey((await api<App>(place)).key)
    } }
    void start([machineStep, save], isMade ? ['machine'] : [], () => { setWork(null); setDone(['machine']); setPhase('key') }, `${name} has its deploy key. Go on with its setup in the list of instances`)
  }
  const deployApp = () => {
    const env = variables.read()
    if (!env) return toast('Two variables have the same name.', true)
    if (!isNameGood()) return
    if (configFrom(true).extra.some(({ repository }) => !repository)) return toast('Choose a repository.', true)
    const steps: Work[] = [
      machineStep,
      // First as a draft: whatever happens after this, the setup can go on later, and nothing is built with half of it.
      { id: 'setup', name: 'Save the repository and the variables', run: () => api(place, 'PUT', { ...configFrom(true), env }) },
      ...(databases.length > 0 ? [{ id: 'databases' as const, name: `Add ${databases.map(kind => DATABASES[kind].name).join(' and ')}`, run: async () => {
        // The step can be a second try, after an answer that got lost.
        const there = (await api<App>(place)).databases.filter(({ state }) => state !== 'failed').map(({ kind }) => kind)
        for (const kind of databases) if (!there.includes(kind)) await api(`${place}/databases/${kind}`, 'PUT')
      } }] : []),
      { id: 'deploy', name: 'Start the first deployment', run: () => api(place, 'PUT', { ...configFrom(false), env: sameEnv(Object.keys(env)) }) },
    ]
    void start(steps, isMade ? ['machine'] : [], () => goTo(placeOf({ kind: 'project', name }, 'deployments')))
  }
  const deploySite = () => {
    const env = variables.read()
    if (!env) return toast('Two variables have the same name.', true)
    if (!isNameGood()) return
    const body = { name, repository: repositoryOf(source.repository), branch: source.branch.trim(), private: source.private, via: source.via || undefined, command: siteBuild.command.trim(), output: outputOf(siteBuild.output), singlePage: siteBuild.singlePage, env }
    const step: Work = { id: 'site', name: 'Create the site', run: async () => { const { note } = await createSite(body); if (note) toast(note) } }
    void start([step], [], () => {
      const open = () => goTo(placeOf({ kind: 'site', name }, 'deployments'))
      if (!isKeyed) return open()
      void api<Site[]>('/sites').then(all => { const made = all.find(one => one.name === name); if (made?.key) setSiteWithKey(made); else open() }, open)
    })
  }

  if (work) return (
    <Panel title={work.error ? `${name} is not ready` : `Creating ${name}`} className="w-full max-w-180 shrink-0" footer={work.error ? <>
      {isMade && <Button className="mr-auto" onClick={() => setIsDeleting(true)}>Delete {name}</Button>}
      {isMade && <a href={placeOf({ kind: 'project', name })} className={buttonClass()}>Open {name}</a>}
      <Button onClick={() => setWork(null)}>Change something</Button>
      <Button look="primary" onClick={() => { if (what === 'machine') createEmpty(); else if (isSite) deploySite(); else if (work.steps.length === 2) createForKey(); else deployApp() }}>Try again</Button>
    </> : undefined}>
      <div className="flex flex-col gap-4 text-mini text-text-secondary">
        <Progress steps={work.steps} done={done} isFailed={work.error !== ''} />
        {work.error ? <>
          <div role="alert" className="wrap-anywhere text-danger">{work.error}</div>
          <p>{isMade ? <>The machine {name} is there, and nothing of its app runs yet. Go on from here, or find it later in the list of instances.</> : 'Nothing was made. What you typed is still here.'}</p>
        </> : <p>Stay on this page until it is done. Then you see the log.</p>}
      </div>
      {isDeleting && <ConfirmModal onClose={() => setIsDeleting(false)} confirmation={{
        title: `Delete instance ${name}?`, button: 'Delete', isDanger: true, typeName: name, text: 'This Linux machine and all data in it are deleted for good.',
        action: async () => { await api(`/projects/${name}`, 'DELETE', { confirm: name }); goTo('#instances') },
      }} />}
      {siteWithKey && <DeployKeyModal site={siteWithKey} onReload={async () => {}} onClose={() => goTo(placeOf({ kind: 'site', name }, 'deployments'))} />}
    </Panel>
  )

  const nameField = !isMade && (
    <LabelledField label="Name" hint="It is also the first part of the address." error={nameError || undefined} placeholder="shop" required maxLength={30} autoComplete="off" autoCapitalize="none" spellCheck={false}
      value={name} onChange={e => { setName(e.target.value); setIsNameOurs(false); setNameError('') }} />
  )
  const limitFields = !isMade && <LimitFields draft={limits} capacity={allowance?.left ?? list.capacity} vps={list.capacity} others={sumOf(list.projects)} onChange={setLimits} />
  const imageField = !isMade && <LabelledSelect label="Operating system" options={list.images.map(({ id, label }) => ({ value: id, name: label }))} value={image} onChange={setImage} />
  const size = `${limits.cpu} CPU, ${limits.memoryGB} GB of RAM, ${limits.diskGB} GB of disk`
  const isStatic = detected?.kind === 'static'
  const isServer = detected !== null && detected.kind !== '' && !isStatic
  /** A site can do without a look at the code, because the VPS cannot read it before the site has its key. */
  const isReady = phase === 'settings'
  const canSkip = isSite && isKeyed

  return (
    <div className="flex w-full max-w-180 shrink-0 flex-col gap-4">
      {existing ? <p className="text-mini text-text-secondary">An app from GitHub for {name}. Each push is built and started in this machine.</p>
        : isMade ? <Notice tone="info">The machine {name} is there. Finish the setup of its app here, or later from its page.</Notice>
        : <WhatField value={what} refused={{ app: machineRefused, machine: machineRefused, site: siteRefused }} onChange={chooseWhat} />}

      {what === 'machine' && <Form title="Machine" button="Create instance" onSubmit={createEmpty}>
        {nameField}{imageField}{limitFields}
        <Hint>You can change the resources later, without a restart.</Hint>
      </Form>}

      {(isApp || isSite) && phase !== 'key' && <Form title="Code" isPending={isLooking} button={isReady ? undefined : isLooking ? 'Looking at the code…' : canSkip ? 'Continue' : isApp && isKeyed && !isMade ? 'Create it and show the key' : lookError ? 'Try again' : 'Continue'}
        onSubmit={() => {
          if (!repositoryOf(source.repository)) return toast('Choose a repository.', true)
          if (isSite && isKeyed) { setDetected(null); setPhase('settings') } else if (isApp && isKeyed) createForKey(); else void look()
        }}>
        <RepositoryPicker value={source} onChange={changeSource} />
        {!canSkip && <LabelledField label="Folder" hint={isSite ? 'With the website, if the repository has more than one thing in it. "." is the whole repository.' : 'With the app, its Dockerfile or compose.yaml. "." is the whole repository.'} required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={folder} onChange={e => { setFolder(e.target.value); stopLooking(); setPhase('code') }} />}
        {isApp && isKeyed && !isReady && <>
          <Notice tone="info">The VPS needs a deploy key to read this repository, and the key belongs to a machine. So the machine comes first. With the GitHub App, private repositories need no key.</Notice>
          {nameField}
          {!isMade && <Advanced summary={size}>{imageField}{limitFields}</Advanced>}
        </>}
        <LookFailed error={lookError} onSkip={() => take(NOTHING_FOUND)} />
      </Form>}

      {isApp && phase === 'key' && <Form title="Deploy key" isPending={isLooking} button={isLooking ? 'Looking at the code…' : lookError ? 'Try again' : 'Check the key'} onSubmit={() => void look()}>
        <KeySteps repository={repositoryOf(source.repository)} value={key} then="Check the key" />
        <div><Button onClick={() => { stopLooking(); setPhase('code') }}>Choose another repository</Button></div>
        <LookFailed error={lookError} onSkip={() => take(NOTHING_FOUND)} />
      </Form>}

      {isReady && isSite && <Form title="Website" button="Deploy" onSubmit={deploySite}>
        {detected && <Found detected={detected} />}
        {isServer && <Notice tone="warning">
          This looks like an app with a server of its own. As a static site only its files would be published.{!machineRefused && <>{' '}<button type="button" className="underline underline-offset-2" onClick={() => setWhat('app')}>Make it an app instead</button></>}
        </Notice>}
        {nameField}
        <SiteBuildFields value={siteBuild} onChange={setSiteBuild} />
        <Group title="Variables for the build">
          <VariableRows variables={variables} placeholder="VITE_API_URL" />
          <Hint>The build puts some of them into the website, for example those that start with VITE_. Everybody can read those, so never use them for a password.</Hint>
        </Group>
        <Hint>The site stays private until you publish it.</Hint>
      </Form>}

      {isReady && isApp && <Form title="App" button="Deploy" onSubmit={deployApp}>
        {detected && <Found detected={detected} />}
        {isStatic && <Notice tone="info">
          This is a website without a server. {isMade || siteRefused ? 'It works here too, but a static site needs no machine. To use one, make a new instance and delete this one.'
            : <>As a static site it needs no machine, RAM or restarts. <button type="button" className="underline underline-offset-2" onClick={() => setWhat('site')}>Make it a static site</button></>}
        </Notice>}
        {detected?.kind === '' && <Notice tone="warning">Say below how to build and start it, choose another folder above, or put a Dockerfile into the repository.</Notice>}
        {nameField}
        {(build.kind === 'railpack' || (build.kind === 'auto' && detected?.kind !== 'docker' && detected?.kind !== 'compose')) && <CommandFields value={build} onChange={part => setBuild(old => ({ ...old, ...part }))}
          hint="What you leave as it is follows the code when that changes." />}
        <LabelledField label="Port of the app" hint="Where it listens. The app also gets it in the variable PORT." type="number" min={1} max={65535} required value={build.port || ''} onChange={e => setBuild(old => ({ ...old, port: e.target.valueAsNumber || 0 }))} />
        <Group title="Variables of the app">
          <VariableRows variables={variables} placeholder="API_KEY" />
          <Hint>Nobody can read the values in the dashboard again. Whoever can open a terminal in this instance, or push to the repository, can.</Hint>
        </Group>
        <Group title="Databases">
          {(Object.keys(DATABASES) as DatabaseKind[]).map(kind => existing?.app.databases.some(one => one.kind === kind) ? <p key={kind}>{DATABASES[kind].name} is there already, in the variable {DATABASES[kind].variable}.</p>
            : <Checkbox key={kind} isChecked={databases.includes(kind)} onChange={isOn => setDatabases(all => (isOn ? [...all, kind] : all.filter(one => one !== kind)))}>{DATABASES[kind].name}, in the variable {DATABASES[kind].variable}</Checkbox>)}
          <Hint>Only this app can reach them. More can be added later.</Hint>
        </Group>
        <Advanced summary={isMade ? 'how it is built, more repositories' : size}>
          {imageField}{limitFields}
          <LabelledSelect label="Built with" options={KINDS} value={build.kind} onChange={kind => setBuild(old => ({ ...old, kind: kind as AppConfig['kind'] }))} />
          <Checkbox isChecked={build.follow} onChange={follow => setBuild(old => ({ ...old, follow }))}>Deploy each push to this branch by itself</Checkbox>
          <SourceFields sources={sources} />
        </Advanced>
        <Hint>Whoever can push to this repository can run programs in this instance, as you can. The app stays private until you publish it.</Hint>
      </Form>}
    </div>
  )
}

/** One part of the way, with the button that leads on. */
function Form({ title, button, isPending = false, onSubmit, children }: { title: string; button: string | undefined; isPending?: boolean; onSubmit: () => void; children: ReactNode }) {
  return (
    <form aria-label={title} onSubmit={e => { e.preventDefault(); if (button && !isPending) onSubmit() }}>
      <Panel title={title} footer={button && <Button type="submit" look="primary" disabled={isPending}>{button}</Button>}>
        <div className="flex flex-col gap-4 text-mini text-text-secondary">{children}</div>
      </Panel>
    </form>
  )
}

const Group = ({ title, children }: { title: string; children: ReactNode }) => (
  <fieldset className="flex min-w-0 flex-col gap-2"><legend className="mb-1.5 text-mini leading-4.5 text-text-secondary">{title}</legend>{children}</fieldset>
)

/** What is good as it is for most. It opens by itself when something in it is wrong, or nobody would see why nothing happens. */
function Advanced({ summary, children }: { summary: string; children: ReactNode }) {
  const [isOpen, setIsOpen] = useState(false)
  return (
    <details open={isOpen} onToggle={e => setIsOpen(e.currentTarget.open)} onInvalidCapture={() => setIsOpen(true)} className="rounded-control border border-line">
      <summary className="cursor-pointer px-3 py-2 text-mini text-text-secondary hover:text-text">Advanced: {summary}</summary>
      <div className="flex flex-col gap-4 border-t border-line p-3">{children}</div>
    </details>
  )
}

const LookFailed = ({ error, onSkip }: { error: string; onSkip: () => void }) => error !== '' && (
  <div role="alert" className="flex flex-wrap items-center justify-between gap-3"><p className="min-w-0 flex-1 basis-60 wrap-anywhere text-danger">{error}</p><Button onClick={onSkip}>Go on without looking</Button></div>
)
