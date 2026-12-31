import { useState } from 'react'
import { api } from '../lib.ts'
import type { Site, SiteConfig } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useCopy, useWhileShown } from '../ui/useAction.ts'
import { RepositoryPicker } from './GitHubParts.tsx'

/** Where the tools put their result unless told otherwise. */
export const KINDS = [
  { value: 'vite', name: 'Vite (React, Vue, Svelte)', command: 'npm run build', output: 'dist', singlePage: true },
  { value: 'astro', name: 'Astro', command: 'npm run build', output: 'dist', singlePage: false },
  { value: 'next', name: 'Next.js, static export', command: 'npm run build', output: 'out', singlePage: false },
  { value: 'docusaurus', name: 'Docusaurus', command: 'npm run build', output: 'build', singlePage: false },
  { value: 'eleventy', name: 'Eleventy', command: 'npx @11ty/eleventy', output: '_site', singlePage: false },
  { value: 'html', name: 'Plain HTML, no build', command: '', output: '.', singlePage: false },
]
export const OTHER = 'other'
const kindOf = ({ command, output, singlePage }: BuildConfig) =>
  KINDS.find(kind => kind.command === command && kind.output === output && kind.singlePage === singlePage)?.value ?? OTHER

/** People paste the whole address, or the one for SSH. */
export const repositoryOf = (typed: string) => typed.trim().replace(/^(https?:\/\/)?(www\.)?github\.com\//, '').replace(/^git@github\.com:/, '').replace(/[?#].*$/, '')
  .split('/').slice(0, 2).join('/').replace(/\.git$/, '')
export const outputOf = (typed: string) => typed.trim().replace(/^(\.?\/)+/, '').replace(/\/+$/, '') || '.'

type BuildConfig = Pick<SiteConfig, 'command' | 'output' | 'singlePage'>

/** How the files of a static site are made, and which of them are published. */
export function SiteBuildFields({ value: config, onChange }: { value: BuildConfig; onChange: (value: BuildConfig) => void }) {
  const kind = kindOf(config)
  /** Somebody chose "Something else", and has not changed anything yet. */
  const [isOther, setIsOther] = useState(false)
  const set = (part: Partial<BuildConfig>) => { setIsOther(true); onChange({ ...config, ...part }) }
  const choose = (value: string) => {
    const found = KINDS.find(one => one.value === value)
    setIsOther(!found)
    if (found) onChange({ command: found.command, output: found.output, singlePage: found.singlePage })
  }
  return (
    <>
      <LabelledSelect label="Made with" options={[...KINDS, { value: OTHER, name: 'Something else' }]} value={isOther ? OTHER : kind} onChange={choose} />
      <div className="grid grid-cols-[minmax(0,1fr)_10rem] gap-4 max-sm:grid-cols-1">
        <LabelledField label="Build command" hint="Packages from npm, pnpm or Yarn are installed first. Leave empty to publish the files as they are." autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.command} onChange={e => set({ command: e.target.value })} />
        <LabelledField label="Output folder" hint="Has the index.html" required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={config.output} onChange={e => set({ output: e.target.value })} />
      </div>
      <LabelledSelect label="Addresses without a file" options={[{ value: 'missing', name: 'Show "not found", or 404.html if there is one' }, { value: 'first', name: 'Show index.html, for apps with their own router' }]}
        value={config.singlePage ? 'first' : 'missing'} onChange={value => set({ singlePage: value === 'first' })} />
    </>
  )
}

interface Props { site: Site; onSaved: (name: string) => Promise<void>; onClose: () => void }

/** Changes where the code of a site comes from and how it is built. The variables have a place of their own. */
export function SiteModal({ site, onSaved, onClose }: Props) {
  const [config, setConfig] = useState<SiteConfig>(() => siteConfigOf(site))
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const toast = useToast()
  const set = (part: Partial<SiteConfig>) => setConfig(old => ({ ...old, ...part }))
  const submit = async () => {
    const typed = { ...config, repository: repositoryOf(config.repository), branch: config.branch.trim(), command: config.command.trim(), output: outputOf(config.output), via: config.via || undefined }
    if (!typed.repository) return toast('Choose a repository.', true)
    if (!await run(() => api(`/sites/${site.name}`, 'PUT', { ...typed, env: Object.fromEntries(site.env.map(name => [name, null])) }), `${site.name} is saved`)) return
    await onSaved(site.name)
    close()
  }
  return (
    <Modal title={`Change ${site.name}`} size="medium" submitLabel="Save" isPending={isPending} onSubmit={submit} onClose={onClose}>
      <RepositoryPicker value={config} onChange={({ repository, branch, private: isPrivate, via }) => set({ repository, branch, private: isPrivate, via })} />
      <SiteBuildFields value={config} onChange={set} />
      <p>If the result can change, the site is built again within a minute.</p>
    </Modal>
  )
}

export const siteConfigOf = ({ name, repository, branch, private: isPrivate, command, output, singlePage, via }: Site): SiteConfig =>
  ({ name, repository, branch, private: isPrivate, command, output, singlePage, via })

export type RepositoryKey = Pick<Site, 'repository' | 'key'>

const AddKeyAt = ({ repository, children }: { repository: string; children: string }) =>
  <a href={`https://github.com/${repository}/settings/keys/new`} target="_blank" rel="noreferrer" className="text-text underline underline-offset-2">{children}</a>

/** How one repository gets its key. `then` is the name of the button that comes after it. */
export function KeySteps({ repository, value, then }: { repository: string; value: string; then: string }) {
  const copy = useCopy()
  return (
    <>
      <p>With this key the VPS can read {repository}, and nothing else at GitHub. The secret half stays on the VPS.</p>
      <ol className="list-decimal space-y-1 pl-5">
        <li>Open <AddKeyAt repository={repository}>Add deploy key</AddKeyAt> at GitHub.</li>
        <li>Paste the key below into <em>Key</em>, and type any title.</li>
        <li>Leave <em>Allow write access</em> off, and press <em>Add key</em>.</li>
        <li>Come back here and press <em>{then}</em>.</li>
      </ol>
      <LabelledField label="Key" rows={4} readOnly value={value} onFocus={e => e.target.select()} className="font-mono" />
      <div><Button onClick={() => copy(value)}>Copy key</Button></div>
    </>
  )
}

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
            <AddKeyAt repository={one.repository}>{`Add deploy key to ${one.repository}`}</AddKeyAt>
          </div>
        </div>
      ))}
    </Modal>
  )
  return (
    <Modal title={`Deploy key of ${name}`} size="medium" submitLabel="Check and deploy" isPending={isPending} onSubmit={check} onClose={onClose}>
      <KeySteps repository={repository} value={key} then="Check and deploy" />
    </Modal>
  )
}
