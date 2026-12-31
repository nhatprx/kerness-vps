import { useState } from 'react'
import { PROJECT_NAME } from '../app/routes.ts'
import { api } from '../lib.ts'
import type { Site, SiteConfig } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useCopy, useWhileShown } from '../ui/useAction.ts'
import { otherName, type Given } from './Publish.tsx'
import { useVariables, VariableRows } from './Variables.tsx'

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
export const repositoryOf = (typed: string) => typed.trim().replace(/^(https?:\/\/)?(www\.)?github\.com\//, '').replace(/^git@github\.com:/, '').replace(/[?#].*$/, '')
  .split('/').slice(0, 2).join('/').replace(/\.git$/, '')
const outputOf = (typed: string) => typed.trim().replace(/^(\.?\/)+/, '').replace(/\/+$/, '') || '.'

interface Props { site?: Site; onSaved: (name: string) => Promise<void>; onClose: () => void }

export function SiteModal({ site, onSaved, onClose }: Props) {
  const [config, setConfig] = useState<SiteConfig>(() => site ? configOf(site) : NEW)
  const [kind, setKind] = useState(() => kindOf(config))
  const variables = useVariables(site?.env)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const toast = useToast()
  const set = (part: Partial<SiteConfig>) => setConfig(old => ({ ...old, ...part }))
  const choose = (value: string) => {
    setKind(value)
    const found = KINDS.find(one => one.value === value)
    if (found) set({ command: found.command, output: found.output, singlePage: found.singlePage })
  }
  const submit = async () => {
    const typed = { ...config, repository: repositoryOf(config.repository), branch: config.branch.trim(), command: config.command.trim(), output: outputOf(config.output) }
    if (!PROJECT_NAME.test(typed.name)) return toast('The name must start with a lowercase letter, use only lowercase letters, digits and hyphens, and not end with a hyphen.', true)
    const env = variables.read()
    if (!env) return toast('Two variables have the same name.', true)
    const body = { ...typed, env }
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
        <VariableRows variables={variables} placeholder="VITE_API_URL" />
        <p className="text-micro text-text-muted">The build puts some of them into the website, for example those that start with VITE_. Everybody can read those, so never use them for a password.</p>
      </fieldset>
      {site && <p>If the result can change, the site is built again within a minute.</p>}
    </Modal>
  )
}

const configOf = ({ name, repository, branch, private: isPrivate, command, output, singlePage }: Site): SiteConfig =>
  ({ name, repository, branch, private: isPrivate, command, output, singlePage })

export type RepositoryKey = Pick<Site, 'repository' | 'key'>
interface DeployKeyProps { site: RepositoryKey & { name: string }; more?: RepositoryKey[]; path?: string; what?: string; onReload: () => Promise<void>; onClose: () => void }

/** Shows the owner how to let the VPS read a private repository. With `more`, each has a key of its own, as GitHub wants it. */
export function DeployKeyModal({ site: { name, repository, key }, more = [], path = `/sites/${name}/deploy`, what = 'site', onReload, onClose }: DeployKeyProps) {
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const copy = useCopy()
  const check = async () => {
    const isDone = await run(() => api(path, 'POST'), `GitHub accepts the key${more.length > 0 ? 's' : ''}. The ${what} is being built.`)
    await onReload()
    if (isDone) close()
  }
  const addAt = (one: string, text: string) =>
    <a href={`https://github.com/${one}/settings/keys/new`} target="_blank" rel="noreferrer" className="text-text underline underline-offset-2">{text}</a>
  if (more.length > 0) return (
    <Modal title={`Deploy keys of ${name}`} size="medium" submitLabel="Check and deploy" isPending={isPending} onSubmit={check} onClose={onClose}>
      <p>With these keys the VPS can read these repositories, and nothing else at GitHub. Each key is for one of them. The secret halves stay on the VPS.</p>
      <ol className="list-decimal space-y-1 pl-5">
        <li>For each repository, open <em>Add deploy key</em> at GitHub, paste its key into <em>Key</em>, and type any title.</li>
        <li>Leave <em>Allow write access</em> off, and press <em>Add key</em>.</li>
        <li>When all are added, come back here and press <em>Check and deploy</em>.</li>
      </ol>
      {[{ repository, key }, ...more].map(one => (
        <div key={one.repository} className="flex flex-col gap-2">
          <LabelledField label={`Key for ${one.repository}`} rows={3} readOnly value={one.key} onFocus={e => e.target.select()} className="font-mono" />
          <div className="flex items-center gap-3 text-mini">
            <Button aria-label={`Copy key for ${one.repository}`} onClick={() => copy(one.key)}>Copy key</Button>
            {addAt(one.repository, `Add deploy key to ${one.repository}`)}
          </div>
        </div>
      ))}
    </Modal>
  )
  return (
    <Modal title={`Deploy key of ${name}`} size="medium" submitLabel="Check and deploy" isPending={isPending} onSubmit={check} onClose={onClose}>
      <p>With this key the VPS can read {repository}, and nothing else at GitHub. The secret half stays on the VPS.</p>
      <ol className="list-decimal space-y-1 pl-5">
        <li>Open {addAt(repository, 'Add deploy key')} at GitHub.</li>
        <li>Paste the key below into <em>Key</em>, and type any title.</li>
        <li>Leave <em>Allow write access</em> off, and press <em>Add key</em>.</li>
        <li>Come back here and press <em>Check and deploy</em>.</li>
      </ol>
      <LabelledField label="Key" rows={4} readOnly value={key} onFocus={e => e.target.select()} className="font-mono" />
      <div><Button onClick={() => copy(key)}>Copy key</Button></div>
    </Modal>
  )
}
