import { useState, type ReactNode } from 'react'
import { goTo } from '../app/routes.ts'
import { api, dateTime, duration, num, usePoll } from '../lib.ts'
import { millis } from '../stats.ts'
import type { DomainState, FunctionConfig, FunctionDeployment, FunctionInstance, FunctionList, FunctionRun, Me, Schedule } from '../types.ts'
import { ActionMenu, type Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { LiveLog, LogModal } from '../ui/LogModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Table } from '../ui/Table.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { Going, RepositoryLink } from './AppParts.tsx'
import { lookAtCron } from './cron.ts'
import { hostOf, Names, ProgressNotes } from './DomainParts.tsx'
import { cleanSchedules, CodeFields, codeOf, limitsText, readLimits, RunLimitFields, RUNTIMES, ScheduleFields, sourceOf, typedLimits, wrongWithCode, wrongWithSchedules, type Code, type TypedRunLimits } from './FunctionForms.tsx'
import { functionStateOf, namesOfFunction, useFunctionActions } from './FunctionParts.tsx'
import { InstanceFrame, NoInstance, PublishHint, Setting, Settings, tabOf, type Tab } from './InstanceFrame.tsx'
import { useHealth } from './InstanceParts.tsx'
import { FunctionStats } from './InstanceStats.tsx'
import { DomainsPanel } from './ProjectDomains.tsx'
import { VariablesPanel } from './VariablesPanel.tsx'

const tabsOf = (isOwner: boolean): Tab[] => ['overview', 'deployments', 'code', 'schedules', 'variables', 'output', ...(isOwner ? ['domains'] as const : []), 'stats', 'settings']
const DEPLOYMENTS = { deploying: { tone: 'info', text: 'Deploying…' }, ready: { tone: 'neutral', text: 'Ready' }, failed: { tone: 'danger', text: 'Failed' } } as const
const scheduleText = ({ cron, zone }: Schedule) => `${lookAtCron(cron).text || cron} (${zone})`

/** What somebody typed and has not saved. It stays while they look at another tab. */
interface Drafts { code?: Code; limits?: TypedRunLimits; schedules?: Schedule[] }

/** A function, at `#functions/NAME`. It only runs while somebody calls it, so nothing here starts or stops it. */
export function FunctionPage({ name, tab: wanted, me: { isOwner } }: { name: string; tab: string; me: Me }) {
  const { data, error, reload } = usePoll<FunctionList>('/functions', 3000)
  const { data: web, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const health = useHealth()?.find(one => one.kind === 'function' && one.name === name)?.health
  const [logOf, setLogOf] = useState<number | null>(null)
  const [drafts, setDrafts] = useState<Drafts>({})
  const { isPending, run } = useAction()
  const toast = useToast()
  const actions = useFunctionActions({ reload, onDeleted: () => goTo('#instances') })
  if (!data) return <Loading error={error} />
  const fn = data.functions.find(one => one.name === name)
  if (!fn) return <NoInstance name={name} />

  const { config, live, url, deployments: [last], lastRuns } = fn
  const names = namesOfFunction(fn, web)
  const tabs = tabsOf(isOwner), tab = tabOf(wanted, tabs)
  const draft = (part: Drafts) => setDrafts(old => ({ ...old, ...part }))
  const save = (part: keyof Drafts, problem: string, change: () => Partial<FunctionConfig>) => {
    if (problem) return toast(problem, true)
    void run(async () => {
      await api(`/functions/${name}`, 'PUT', { config: { ...config, ...change() } })
      await reload()
      draft({ [part]: undefined })
    }, 'Saved. The new version takes over when it is ready.')
  }
  const code = drafts.code ?? codeOf(config), limits = drafts.limits ?? typedLimits(config), schedules = drafts.schedules ?? config.schedules
  const saveButton = (part: keyof Drafts) => <Button type="submit" look="primary" disabled={isPending || !drafts[part]}>Save and deploy</Button>
  return (
    <InstanceFrame instance={{ kind: 'function', name }} type="Function" state={functionStateOf(fn)} health={health} tabs={tabs} tab={tab} actions={<ActionMenu label={`Actions for ${name}`} actions={actions.actionsOf(fn, true)} />}>
      {error && <Notice tone="danger">{error}</Notice>}
      {config.private && fn.key && !live && <Notice tone="warning">The VPS needs a deploy key to read {config.repository}. <button type="button" className="underline underline-offset-2" onClick={() => actions.showKey(fn)}>Show the deploy key</button></Notice>}
      {fn.error && <Notice tone="warning">Cannot look for new commits: {fn.error}</Notice>}
      {last?.state === 'failed' && (tab === 'overview' || tab === 'deployments') && <Notice tone="danger">
        Deployment {last.number} failed{last.error && `: ${last.error}`}.{live ? ` Callers still get the answers of deployment ${live}.` : ''}{' '}
        <button type="button" className="underline underline-offset-2" onClick={() => setLogOf(last.number)}>Open its log</button>
      </Notice>}
      {(tab === 'overview' || tab === 'deployments') && live > 0 && names.length === 0 && actions.mayPublish(fn)
        && <PublishHint what={<>The function is ready. Nobody can call it from the internet yet. Try it first, and publish it at <span className="text-text wrap-anywhere">{hostOf(url)}</span> when it is right.</>} onPublish={() => actions.publish(fn)} />}
      {tab === 'overview' && <>
        <Panel title="Overview" className="shrink-0">
          <Facts facts={[
            ['Address', names.length > 0 ? <Names key="names" names={names} /> : 'Private. Only its schedules and Try it call it.'],
            ['Code', config.repository ? <RepositoryLink key="repository" repository={config.repository} branch={config.branch ?? ''} /> : 'Typed here'],
            ['Runs with', `${RUNTIMES[config.runtime].name}, ${config.entry}`],
            ['At most', limitsText(config)],
            ['Schedules', config.schedules.length > 0 ? <ul key="schedules">{config.schedules.map((one, i) => <li key={i}>{scheduleText(one)}</li>)}</ul> : 'None'],
            ['Last deployment', last ? dateTime(last.at) : 'None yet'],
            ...(isOwner && fn.owner ? [['Person', fn.owner === 'owner' ? 'You' : fn.owner] satisfies [string, ReactNode]] : []),
          ]} />
        </Panel>
        <ProgressNotes names={names} />
        <TryIt name={name} isReady={live > 0} onDone={reload} />
        <Runs runs={lastRuns} />
      </>}
      {tab === 'deployments' && <Deployments fn={fn} onLog={setLogOf} reload={reload} />}
      {tab === 'code' && <form aria-label="Code" className="shrink-0" onSubmit={e => { e.preventDefault(); save('code', wrongWithCode(code), () => sourceOf(code)) }}>
        <Panel title="Code" footer={saveButton('code')}>
          <div className="flex flex-col gap-4 text-mini text-text-secondary"><CodeFields value={code} onChange={next => draft({ code: next })} /></div>
        </Panel>
      </form>}
      {tab === 'schedules' && <form aria-label="Schedules" className="shrink-0" onSubmit={e => { e.preventDefault(); save('schedules', wrongWithSchedules(schedules), () => ({ schedules: cleanSchedules(schedules) })) }}>
        <Panel title="Schedules" footer={saveButton('schedules')}>
          <div className="flex max-w-180 flex-col gap-3 text-mini text-text-secondary">
            {schedules.length === 0 && <p>None yet. With a schedule, the VPS calls the function by itself, also while it is private.</p>}
            <ScheduleFields value={schedules} onChange={next => draft({ schedules: next })} />
            <p className="text-micro text-text-muted">A run is left out while the one before is not done. What was missed while the VPS was off is not made up for. Such a call has the header kerness-trigger: schedule.</p>
          </div>
        </Panel>
      </form>}
      {tab === 'variables' && <FunctionVariables name={name} onSaved={reload} />}
      {tab === 'domains' && web && <DomainsPanel target={{ fn: name }} state={web} onChanged={reloadWeb} />}
      {tab === 'output' && <Panel title="Output" className="shrink-0" bodyClass=""><LiveLog path={`/functions/${name}/output`} /></Panel>}
      {tab === 'stats' && <FunctionStats name={name} isOwner={isOwner} />}
      {tab === 'settings' && <>
        <form aria-label="Limits" className="shrink-0" onSubmit={e => { e.preventDefault(); save('limits', '', () => readLimits(limits)) }}>
          <Panel title="Limits" footer={saveButton('limits')}>
            <div className="max-w-180 text-mini text-text-secondary"><RunLimitFields value={limits} memoryGB={data.limits?.memoryGB} onChange={next => draft({ limits: next })} /></div>
          </Panel>
        </form>
        <Settings>
          {config.private && fn.key && <Setting title="Deploy key" action={<Button onClick={() => actions.showKey(fn)}>Show the deploy key</Button>}>With it, the VPS can read {config.repository}.</Setting>}
          <Setting title="Delete" action={<Button look="danger" onClick={() => actions.remove(fn)}>Delete instance</Button>}>Nobody can call it any more, and its variables and deployments are deleted.</Setting>
        </Settings>
      </>}
      {logOf !== null && <LogModal name={`deployment ${logOf}`} path={`/functions/${name}/log?number=${logOf}`} isLive={last?.number === logOf && last.state === 'deploying'} onClose={() => setLogOf(null)} />}
      {actions.modals}
    </InstanceFrame>
  )
}

function FunctionVariables({ name, onSaved }: { name: string; onSaved: () => Promise<void> }) {
  const { data, error, reload } = usePoll<{ env: string[] }>(`/functions/${name}/env`, 60_000)
  if (!data) return <Loading error={error} />
  return <VariablesPanel stored={data.env} placeholder="API_KEY" hint="The function gets them in its environment, from its next run on. Nobody can read the values in the dashboard again."
    onSave={async env => { await api(`/functions/${name}/env`, 'PUT', { env }); await Promise.all([reload(), onSaved()]) }} />
}

const Answer = ({ status }: { status: number }) => (status === 0 ? <Status tone="danger">No answer</Status> : <Status tone={status < 400 ? 'success' : status < 500 ? 'warning' : 'danger'}>{String(status)}</Status>)

const Runs = ({ runs }: { runs: FunctionRun[] }) => (
  <Table label="Recent runs" items={runs.map((one, id) => ({ ...one, id }))} idOf={({ id }) => id} empty="No schedule and no try has called it yet."
    columns={[
      { name: 'Recent runs', width: 'w-44', show: ({ at }) => dateTime(at) },
      { name: 'Answer', width: 'w-32', show: ({ status }) => <Answer status={status} /> },
      { name: 'Took', width: 'w-28', show: ({ ms }) => millis(ms) },
      { name: 'Error', isWrapped: true, show: ({ error }) => error || '–' },
    ]} />
)

const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map(value => ({ value, name: value }))

/** Calls the function once, as somebody on the internet would. */
function TryIt({ name, isReady, onDone }: { name: string; isReady: boolean; onDone: () => Promise<void> }) {
  const [call, setCall] = useState({ method: 'GET', path: '/', body: '' })
  const [answer, setAnswer] = useState<{ status: number; body: string; ms: number } | null>(null)
  const { isPending, run } = useAction()
  const hasBody = call.method !== 'GET'
  const submit = () => run(async () => {
    setAnswer(null)
    setAnswer(await api(`/functions/${name}/try`, 'POST', { method: call.method, path: `/${call.path.trim().replace(/^\/+/, '')}`, body: hasBody ? call.body : '' }))
    await onDone()
  })
  return (
    <form aria-label="Try it" className="shrink-0" onSubmit={e => { e.preventDefault(); void submit() }}>
      <Panel title="Try it" footer={<Button type="submit" disabled={isPending || !isReady}>{isPending ? 'Calling…' : 'Call it'}</Button>}>
        <div className="flex flex-col gap-4 text-mini text-text-secondary">
          <div className="grid grid-cols-[8rem_minmax(0,1fr)] gap-4">
            <LabelledSelect label="Method" options={METHODS} value={call.method} onChange={method => setCall({ ...call, method })} />
            <LabelledField label="Path" placeholder="/?name=Ada" autoComplete="off" autoCapitalize="none" spellCheck={false} value={call.path} onChange={e => setCall({ ...call, path: e.target.value })} />
          </div>
          {hasBody && <LabelledField label="Body" rows={4} autoComplete="off" autoCapitalize="none" spellCheck={false} className="[&_textarea]:font-mono" value={call.body} onChange={e => setCall({ ...call, body: e.target.value })} />}
          {!isReady ? <p>It can be called after its first deployment.</p> : !answer && <p>This is a real call: whatever the code does, it does now.</p>}
          {answer && <section aria-label="Answer" role="status" className="flex flex-col gap-2">
            <p className="flex items-center gap-2"><Answer status={answer.status} /> after {millis(answer.ms)}</p>
            <pre tabIndex={0} aria-label="Text of the answer" className="max-h-72 overflow-auto rounded-control border border-line bg-page p-3 font-mono text-micro text-text wrap-anywhere whitespace-pre-wrap">{answer.body || 'The answer is empty.'}</pre>
          </section>}
        </div>
      </Panel>
    </form>
  )
}

function Deployments({ fn: { name, live, deployments }, onLog, reload }: { fn: FunctionInstance; onLog: (number: number) => void; reload: () => Promise<void> }) {
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const going = deployments.find(({ state }) => state === 'deploying')
  const actionsFor = ({ number, state, isKept }: FunctionDeployment): Action[] => [
    { name: 'Log', onSelect: () => onLog(number) },
    ...(state === 'ready' && isKept && number !== live ? [{ name: 'Make live', onSelect: () => setConfirmation({
      title: `Go to deployment ${number}?`, button: 'Make live', text: 'The next calls get this version. Your variables stay as they are now. The next deployment replaces it.',
      action: async () => { await api(`/functions/${name}/back`, 'POST', { number }); await reload() },
    }) }] : []),
  ]
  return (
    <>
      {going && <Going key={going.number} number={going.number} state="building" path={`/functions/${name}/log?number=${going.number}`} />}
      <Table label="Deployments" items={deployments} idOf={({ number }) => number} nameOf={({ number }) => `deployment ${number}`} actionsOf={actionsFor} empty="The first deployment starts in a moment."
        columns={[
          { name: 'Deployment', show: ({ number }) => `Deployment ${num(number)}` },
          { name: 'State', width: 'w-32', show: ({ number, state }) => (number === live ? <Status tone="success">Live</Status> : <Status tone={DEPLOYMENTS[state].tone}>{DEPLOYMENTS[state].text}</Status>) },
          { name: 'Started', width: 'w-40', show: ({ at }) => dateTime(at) },
          { name: 'Took', width: 'w-32', show: ({ state, ms }) => (state === 'deploying' ? '–' : duration(Math.max(1, ms / 1000))) },
        ]} />
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}
