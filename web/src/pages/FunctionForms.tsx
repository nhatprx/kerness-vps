import { Trash2 } from 'lucide-react'
import { useId } from 'react'
import type { FunctionConfig, Schedule } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { IconButton } from '../ui/IconButton.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { folderOf } from './AppForms.tsx'
import { isZone, lookAtCron, ownZone, USUAL_SCHEDULES } from './cron.ts'
import { RepositoryPicker, type RepositoryChoice } from './GitHubParts.tsx'
import { repositoryOf } from './SiteForms.tsx'

// The fields of a function, for a new one and for its page.

type Runtime = FunctionConfig['runtime']
const plain = { autoComplete: 'off', autoCapitalize: 'none', spellCheck: false } as const

/** `sample` works as it is, so that the first function answers without any typing. */
export const RUNTIMES: Record<Runtime, { name: string; entry: string; hint: string; sample: string }> = {
  node: {
    name: 'Node.js', entry: 'index.mjs', hint: 'Exports one function by default. It gets a Request and returns a Response, a text, or anything that can be JSON.',
    sample: `export default async function handler(request) {
  const name = new URL(request.url).searchParams.get('name') ?? 'world'
  console.log(\`Said hello to \${name}\`) // you find this under Output
  return { message: \`Hello, \${name}!\` }
}
`,
  },
  python: {
    name: 'Python', entry: 'main.py', hint: 'Has a function named handler. It gets the request and returns a text, bytes, or anything that can be JSON. An app for WSGI, such as Flask, works too.',
    sample: `def handler(request):
    name = request.query.get("name", "world")
    print(f"Said hello to {name}")  # you find this under Output
    return {"message": f"Hello, {name}!"}
`,
  },
}
const MOST_CODE = 256 * 1024 // bytes

/** What the function runs, as typed. */
export interface Code { runtime: Runtime; isTyped: boolean; code: string; source: RepositoryChoice; folder: string; entry: string }
export const newCode: Code = { runtime: 'node', isTyped: true, code: RUNTIMES.node.sample, source: { repository: '', branch: 'main', private: false }, folder: '.', entry: RUNTIMES.node.entry }
export const codeOf = ({ runtime, code, repository = '', branch, folder, private: isPrivate = false, via, entry }: FunctionConfig): Code =>
  ({ runtime, isTyped: !repository, code: code ?? RUNTIMES[runtime].sample, source: { repository, branch: branch || 'main', private: isPrivate, via }, folder: folder || '.', entry })

type Source = Pick<FunctionConfig, 'runtime' | 'entry'> & Partial<Pick<FunctionConfig, 'code' | 'repository' | 'branch' | 'folder' | 'private' | 'via'>>
/** What the server gets: either the code or the repository. Everything in it takes the place of what was there. */
export const sourceOf = ({ runtime, isTyped, code, source, folder, entry }: Code): Source => isTyped
  ? { runtime, entry: RUNTIMES[runtime].entry, code, repository: undefined, branch: undefined, folder: undefined, private: undefined, via: undefined }
  : { runtime, entry: entry.trim().replace(/^(\.?\/)+/, ''), code: undefined, repository: repositoryOf(source.repository), branch: source.branch.trim(), folder: folderOf(folder), private: source.private, via: source.via || undefined }

/** What is wrong with it and no field says by itself, or ''. */
export function wrongWithCode({ isTyped, code, source }: Code): string {
  if (!isTyped) return repositoryOf(source.repository) ? '' : 'Choose a repository.'
  return !code.trim() ? 'Type some code first.' : isTooLong(code) ? 'The code is too long. Put it into a repository at GitHub.' : ''
}
const isTooLong = (code: string) => new TextEncoder().encode(code).length > MOST_CODE

export function CodeFields({ value, onChange }: { value: Code; onChange: (value: Code) => void }) {
  const { runtime, isTyped, code, source, folder, entry } = value
  const set = (part: Partial<Code>) => onChange({ ...value, ...part })
  const { hint, entry: usual } = RUNTIMES[runtime]
  /** What nobody has changed follows the language. */
  const choose = (next: Runtime) => set({ runtime: next, ...(code === RUNTIMES[runtime].sample && { code: RUNTIMES[next].sample }), ...(entry === usual && { entry: RUNTIMES[next].entry }) })
  return (
    <>
      <div className="grid grid-cols-2 gap-4 max-sm:grid-cols-1">
        <LabelledSelect label="Language" options={(Object.keys(RUNTIMES) as Runtime[]).map(one => ({ value: one, name: RUNTIMES[one].name }))} value={runtime} onChange={next => choose(next as Runtime)} />
        <LabelledSelect label="Where the code is" options={[{ value: 'here', name: 'Typed here' }, { value: 'github', name: 'In a GitHub repository' }]} value={isTyped ? 'here' : 'github'} onChange={where => set({ isTyped: where === 'here' })} />
      </div>
      {isTyped ? <LabelledField label="Code" rows={16} wrap="off" {...plain} className="[&_textarea]:resize-y [&_textarea]:font-mono" value={code} onChange={e => set({ code: e.target.value })}
        hint={`${hint} For packages, use a repository.`} error={isTooLong(code) ? 'This is more than 256 KB. Put it into a repository at GitHub.' : undefined} />
        : <>
          <RepositoryPicker value={source} onChange={next => set({ source: next })} />
          <div className="grid grid-cols-2 gap-4 max-sm:grid-cols-1">
            <LabelledField label="Folder" hint={`With the function and its ${runtime === 'node' ? 'package.json' : 'requirements.txt'}. "." is the whole repository.`} required {...plain} value={folder} onChange={e => set({ folder: e.target.value })} />
            <LabelledField label="File" hint="With the function, inside the folder." placeholder={usual} required {...plain} value={entry} onChange={e => set({ entry: e.target.value })} />
          </div>
          <p className="text-micro text-text-muted">{hint}</p>
        </>}
    </>
  )
}

export type RunLimits = Pick<FunctionConfig, 'memoryMB' | 'timeout' | 'concurrency'>
/** As typed. */
export type TypedRunLimits = Record<keyof RunLimits, string>
export const USUAL_LIMITS: RunLimits = { memoryMB: 128, timeout: 30, concurrency: 10 }
export const typedLimits = ({ memoryMB, timeout, concurrency }: RunLimits): TypedRunLimits => ({ memoryMB: String(memoryMB), timeout: String(timeout), concurrency: String(concurrency) })
export const readLimits = ({ memoryMB, timeout, concurrency }: TypedRunLimits): RunLimits => ({ memoryMB: Number(memoryMB), timeout: Number(timeout), concurrency: Number(concurrency) })
export const limitsText = ({ memoryMB, timeout, concurrency }: RunLimits) => `${memoryMB} MB of RAM, ${timeout} s for each run, ${concurrency} at the same time`

/** `memoryGB` is what all functions of the person may use together. */
export function RunLimitFields({ value, memoryGB, onChange }: { value: TypedRunLimits; memoryGB?: number | undefined; onChange: (value: TypedRunLimits) => void }) {
  const field = (key: keyof RunLimits, label: string, hint: string, min: number, max: number) =>
    <LabelledField label={label} hint={hint} type="number" required min={min} max={max} step={1} value={value[key]} onChange={e => onChange({ ...value, [key]: e.target.value })} />
  return (
    <div className="grid grid-cols-3 gap-4 max-sm:grid-cols-1">
      {field('memoryMB', 'RAM, MB', 'Only taken while it runs.', 64, Math.min(1024, (memoryGB || 1) * 1024))}
      {field('timeout', 'Longest run, seconds', 'After that it is stopped.', 1, 300)}
      {field('concurrency', 'Runs at the same time', 'More callers than that get the answer 429.', 1, 100)}
    </div>
  )
}

/** What is wrong with them, or ''. Each field says the details. */
export const wrongWithSchedules = (schedules: Schedule[]) =>
  (schedules.some(({ cron, zone }) => lookAtCron(cron).error || !isZone(zone)) ? 'One of the schedules is not right yet.' : '')
export const cleanSchedules = (schedules: Schedule[]): Schedule[] => schedules.map(({ cron, zone, path }) => ({ cron: cron.trim().split(/\s+/).join(' '), zone, path: `/${path.trim().replace(/^\/+/, '')}` }))

const OWN = 'own'

export function ScheduleFields({ value, onChange }: { value: Schedule[]; onChange: (value: Schedule[]) => void }) {
  const zones = useId()
  const set = (at: number, part: Partial<Schedule>) => onChange(value.map((one, i) => (i === at ? { ...one, ...part } : one)))
  return (
    <>
      {value.map(({ cron, zone, path }, i) => {
        const { text, error } = lookAtCron(cron)
        const isUsual = USUAL_SCHEDULES.some(one => one.value === cron)
        return (
          <fieldset key={i} className="flex min-w-0 flex-col gap-3 rounded-control border border-line p-3">
            <legend className="sr-only">Schedule {i + 1}</legend>
            <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_2rem] items-start gap-3 max-sm:grid-cols-[minmax(0,1fr)_2rem]">
              <LabelledSelect label="When" options={[...USUAL_SCHEDULES, ...(isUsual ? [] : [{ value: OWN, name: 'As in the cron line' }])]} value={isUsual ? cron : OWN} onChange={next => { if (next !== OWN) set(i, { cron: next }) }} />
              <LabelledField label="Cron line" required {...plain} className="max-sm:col-span-full [&_input]:font-mono" value={cron} onChange={e => set(i, { cron: e.target.value })}
                hint={text} error={error || undefined} />
              <div className="pt-6 max-sm:col-start-2 max-sm:row-start-1"><IconButton label={`Remove schedule ${i + 1}`} icon={Trash2} onClick={() => onChange(value.filter((_, at) => at !== i))} /></div>
              <LabelledField label="Time zone" required className="max-sm:col-span-full" list={zones} {...plain} value={zone} onChange={e => set(i, { zone: e.target.value })} error={isZone(zone) ? undefined : 'No time zone has this name. Use one like Europe/Berlin.'} />
              <LabelledField label="Path" hint="What it is called with." className="max-sm:col-span-full" placeholder="/" {...plain} value={path} onChange={e => set(i, { path: e.target.value })} />
            </div>
          </fieldset>
        )
      })}
      {value.length > 0 && <datalist id={zones}>{Intl.supportedValuesOf('timeZone').map(zone => <option key={zone} value={zone} />)}</datalist>}
      <div><Button onClick={() => onChange([...value, { cron: '0 3 * * *', zone: value.at(-1)?.zone ?? ownZone(), path: '/' }])}>Add schedule</Button></div>
    </>
  )
}
