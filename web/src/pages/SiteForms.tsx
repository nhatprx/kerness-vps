import { Trash2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { PROJECT_NAME } from '../app/routes.ts'
import { api } from '../lib.ts'
import type { Site, SiteConfig } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { IconButton } from '../ui/IconButton.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useCopy, useWhileShown } from '../ui/useAction.ts'
import { otherName, type Given } from './Publish.tsx'

/** Where the tools put their result unless told otherwise. */
const KINDS = [
  { value: 'vite', name: 'Vite (React, Vue, Svelte)', command: 'npm run build', output: 'dist', singlePage: true },
  { value: 'astro', name: 'Astro', command: 'npm run build', output: 'dist', singlePage: false },
  { value: 'next', name: 'Next.js, static export', command: 'npm run build', output: 'out', singlePage: false },
  { value: 'docusaurus', name: 'Docusaurus', command: 'npm run build', output: 'build', singlePage: false },
  { value: 'eleventy', name: 'Eleventy', command: 'npx @11ty/eleventy', output: '_site', singlePage: false },
  { value: 'html', name: 'Plain HTML, no build', command: '', output: '.', singlePage: false },
]
const OTHER = 'other'
const kindOf = ({ command, output, singlePage }: SiteConfig) =>
  KINDS.find(kind => kind.command === command && kind.output === output && kind.singlePage === singlePage)?.value ?? OTHER

const NEW: SiteConfig = { name: '', repository: '', branch: 'main', private: false, command: 'npm run build', output: 'dist', singlePage: true }

/** People paste the whole address, or the one for SSH. */
const repositoryOf = (typed: string) => typed.trim().replace(/^(https?:\/\/)?(www\.)?github\.com\//, '').replace(/^git@github\.com:/, '').replace(/[?#].*$/, '')
  .split('/').slice(0, 2).join('/').replace(/\.git$/, '')
const outputOf = (typed: string) => typed.trim().replace(/^(\.?\/)+/, '').replace(/\/+$/, '') || '.'

/** `value` is null for a stored one that stays as it is. */
interface Variable { id: number; name: string; value: string | null }

interface Props { site?: Site; onSaved: (name: string) => Promise<void>; onClose: () => void }

export function SiteModal({ site, onSaved, onClose }: Props) {
  const [config, setConfig] = useState<SiteConfig>(() => site ? configOf(site) : NEW)
  const [kind, setKind] = useState(() => kindOf(config))
  const [env, setEnv] = useState<Variable[]>(() => site?.env.map((name, id) => ({ id, name, value: null })) ?? [])
  const nextId = useRef(env.length)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const toast = useToast()
  const set = (part: Partial<SiteConfig>) => setConfig(old => ({ ...old, ...part }))
  const setVariable = (id: number, part: Partial<Variable>) => setEnv(all => all.map(one => one.id === id ? { ...one, ...part } : one))
  const choose = (value: string) => {
    setKind(value)
    const found = KINDS.find(one => one.value === value)
    if (found) set({ command: found.command, output: found.output, singlePage: found.singlePage })
  }
  const submit = async () => {
    const typed = { ...config, repository: repositoryOf(config.repository), branch: config.branch.trim(), command: config.command.trim(), output: outputOf(config.output) }
    const names = env.map(({ name }) => name.trim())
    if (!PROJECT_NAME.test(typed.name)) return toast('The name must start with a lowercase letter, use only lowercase letters, digits and hyphens, and not end with a hyphen.', true)
    if (new Set(names).size < names.length) return toast('Two variables have the same name.', true)
    const body = { ...typed, env: Object.fromEntries(env.map(({ name, value }) => [name.trim(), value])) }
    const isDone = await run(async () => {
      if (site) return api(`/sites/${site.name}`, 'PUT', body)
      // The site is there also when its address is not.
      const { address = '', wanted = '', problem } = await api<Partial<Given> & { problem?: string }>('/sites', 'POST', body)
      if (problem) toast(`${typed.name} is added, but has no address yet: ${problem}`, true)
      else if (address !== wanted) toast(otherName({ address, wanted }))
    }, site ? `${site.name} is saved` : undefined)
    if (!isDone) return
    await onSaved(typed.name)
    close()
  }
  return (
    <Modal title={site ? `Change ${site.name}` : 'Add site'} size="medium" submitLabel={site ? 'Save' : 'Add'} isPending={isPending} onSubmit={submit} onClose={onClose}>
      {!site && <LabelledField label="Name" hint="Lowercase letters, digits and hyphens" placeholder="blog" required maxLength={30} autoComplete="off" autoCapitalize="none" spellCheck={false}
        value={config.name} onChange={e => set({ name: e.target.value })} />}
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] gap-4 max-sm:grid-cols-1">
        <LabelledField label="GitHub repository" placeholder="owner/blog" required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.repository} onChange={e => set({ repository: e.target.value })} />
        <LabelledField label="Branch" required autoComplete="off" autoCapitalize="none" spellCheck={false} value={config.branch} onChange={e => set({ branch: e.target.value })} />
      </div>
      <LabelledSelect label="Who can see the repository" options={[{ value: 'public', name: 'Public: everybody' }, { value: 'private', name: 'Private: needs a deploy key, shown in the next step' }]}
        value={config.private ? 'private' : 'public'} onChange={value => set({ private: value === 'private' })} />
      <LabelledSelect label="Made with" options={[...KINDS, { value: OTHER, name: 'Something else' }]} value={kind} onChange={choose} />
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] gap-4 max-sm:grid-cols-1">
        <LabelledField label="Build command" hint="Packages from npm, pnpm or Yarn are installed first. Leave empty to publish the files as they are." autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.command} onChange={e => { set({ command: e.target.value }); setKind(OTHER) }} />
        <LabelledField label="Output folder" hint="Has the index.html" required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.output} onChange={e => { set({ output: e.target.value }); setKind(OTHER) }} />
      </div>
      <LabelledSelect label="Addresses without a file" options={[{ value: 'missing', name: 'Show "not found", or 404.html if there is one' }, { value: 'first', name: 'Show index.html, for apps with their own router' }]}
        value={config.singlePage ? 'first' : 'missing'} onChange={value => { set({ singlePage: value === 'first' }); setKind(OTHER) }} />
      <fieldset className="flex min-w-0 flex-col gap-2">
        <legend className="mb-1.5 text-mini leading-4.5 text-text-secondary">Variables for the build</legend>
        {env.map(({ id, name, value }) => (
          <div key={id} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_2rem] gap-2">
            <input aria-label="Name of the variable" placeholder="VITE_API_URL" required autoComplete="off" autoCapitalize="none" spellCheck={false} disabled={value === null}
              className="field h-8 w-full px-3 text-mini" value={name} onChange={e => setVariable(id, { name: e.target.value })} />
            <input aria-label={`Value of ${name || 'the variable'}`} placeholder={value === null ? 'Saved. Type to replace it.' : 'Value'} autoComplete="off" autoCapitalize="none" spellCheck={false}
              className="field h-8 w-full px-3 text-mini" value={value ?? ''} onChange={e => setVariable(id, { value: e.target.value || (site?.env.includes(name) ? null : '') })} />
            <IconButton label={`Remove ${name || 'the variable'}`} icon={Trash2} onClick={() => setEnv(all => all.filter(one => one.id !== id))} />
          </div>
        ))}
        <div><Button onClick={() => setEnv(all => [...all, { id: nextId.current++, name: '', value: '' }])}>Add variable</Button></div>
        <p className="text-micro text-text-muted">The build puts some of them into the website, for example those that start with VITE_. Everybody can read those, so never use them for a password.</p>
      </fieldset>
      {site && <p>If the result can change, the site is built again within a minute.</p>}
    </Modal>
  )
}

const configOf = ({ name, repository, branch, private: isPrivate, command, output, singlePage }: Site): SiteConfig =>
  ({ name, repository, branch, private: isPrivate, command, output, singlePage })

/** Shows the owner how to let the VPS read a private repository. */
export function DeployKeyModal({ site: { name, repository, key }, onReload, onClose }: { site: Site; onReload: () => Promise<void>; onClose: () => void }) {
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const copy = useCopy()
  const check = async () => {
    const isDone = await run(() => api(`/sites/${name}/deploy`, 'POST'), 'GitHub accepts the key. The site is being built.')
    await onReload()
    if (isDone) close()
  }
  return (
    <Modal title={`Deploy key of ${name}`} size="medium" submitLabel="Check and deploy" isPending={isPending} onSubmit={check} onClose={onClose}>
      <p>With this key the VPS can read {repository}, and nothing else at GitHub. The secret half stays on the VPS.</p>
      <ol className="list-decimal space-y-1 pl-5">
        <li>Open <a href={`https://github.com/${repository}/settings/keys/new`} target="_blank" rel="noreferrer" className="text-text underline underline-offset-2">Add deploy key</a> at GitHub.</li>
        <li>Paste the key below into <em>Key</em>, and type any title.</li>
        <li>Leave <em>Allow write access</em> off, and press <em>Add key</em>.</li>
        <li>Come back here and press <em>Check and deploy</em>.</li>
      </ol>
      <LabelledField label="Key" rows={4} readOnly value={key} onFocus={e => e.target.select()} className="font-mono" />
      <div><Button onClick={() => copy(key)}>Copy key</Button></div>
    </Modal>
  )
}
