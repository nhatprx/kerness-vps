import { Check, CircleAlert, LoaderCircle } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { api, ApiError } from '../lib.ts'
import type { Detected, FunctionConfig, FunctionList, ProjectLimits, ProjectList, Site } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { repositoryOf } from './SiteForms.tsx'
import { freeName } from './ProjectForms.tsx'
import { isLost } from './Upload.tsx'

export type What = 'app' | 'site' | 'function' | 'machine'
export const WHATS: { value: What; name: string; text: string }[] = [
  { value: 'app', name: 'App from GitHub', text: 'Has a server of its own, such as Next.js, Express, Django or a Dockerfile. Each push is built and started.' },
  { value: 'site', name: 'Static site', text: 'Only files, such as Vite, Astro or plain HTML. Light: it needs no machine.' },
  { value: 'function', name: 'Function', text: 'A small piece of code for a webhook, a bot or a nightly task. It only takes RAM while somebody calls it.' },
  { value: 'machine', name: 'Empty machine', text: 'A Linux machine with a terminal, for everything that you set up yourself.' },
]

/** `refused` says why a kind cannot be chosen now, or is ''. */
export const WhatField = ({ value, refused, onChange }: { value: What | null; refused: Record<What, string>; onChange: (what: What) => void }) => (
  <fieldset className="shrink-0">
    <legend className="mb-2 text-small text-text">What do you want to make?</legend>
    <div className="grid grid-cols-2 gap-3 max-md:grid-cols-1">
      {WHATS.map(({ value: one, name, text }) => (
        <label key={one} className={`flex cursor-pointer items-start gap-2.5 rounded-frame border p-4 transition-colors has-focus-visible:outline-2 has-focus-visible:outline-focus has-disabled:cursor-not-allowed has-disabled:opacity-60 ${
          one === value ? 'border-line-hover bg-selected' : 'border-line bg-panel hover:border-line-strong'}`}>
          <input type="radio" name="what" className="mt-0.5 size-4 shrink-0 accent-brand outline-none" aria-label={name} disabled={refused[one] !== ''} checked={one === value} onChange={() => onChange(one)} />
          <span className="min-w-0"><span className="block text-small text-text">{name}</span><span className="mt-1 block text-mini text-text-muted">{refused[one] || text}</span></span>
        </label>
      ))}
    </div>
  </fieldset>
)

export type StepId = 'machine' | 'setup' | 'databases' | 'deploy' | 'site'
export interface Work { id: StepId; name: string; hint?: string; run: () => Promise<unknown> }

/** What is being made, one step after the other. */
export const Progress = ({ steps, done, isFailed }: { steps: Work[]; done: StepId[]; isFailed: boolean }) => {
  const now = steps.find(({ id }) => !done.includes(id))?.id
  return (
    <ol aria-label="Steps" className="flex flex-col gap-3">
      {steps.map(({ id, name, hint }) => {
        const isDone = done.includes(id), isNow = id === now
        const [Icon, look, word] = isDone ? [Check, 'text-success-mark', 'Done'] : !isNow ? [null, '', 'Waits'] : isFailed ? [CircleAlert, 'text-danger-mark', 'Failed'] : [LoaderCircle, 'text-info-mark motion-safe:animate-spin', 'Working…']
        return (
          <li key={id} aria-current={isNow ? 'step' : undefined} className="flex items-start gap-3">
            <span className="flex size-5 shrink-0 items-center justify-center">{Icon ? <Icon aria-hidden size={16} className={look} /> : <span aria-hidden className="size-1.5 rounded-full bg-text-faint" />}</span>
            <span className={`min-w-0 flex-1 ${isDone || isNow ? 'text-text' : 'text-text-muted'}`}>{name}{isNow && !isFailed && hint && <span className="block text-micro text-text-muted">{hint}</span>}</span>
            <span className="sr-only">{word}</span>
          </li>
        )
      })}
    </ol>
  )
}

/** Like https://github.com/someone/My.Shop-API to my-shop-api, with a number if there is one already. */
export function nameFor(repository: string, taken: string[]) {
  const name = (repositoryOf(repository).split('/')[1] ?? '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^[^a-z]+/, '').slice(0, 30).replace(/-+$/, '')
  return name && taken.includes(name) ? freeName(name, taken) : name
}

export const BAD_NAME = 'Use lowercase letters, digits and hyphens. Start with a letter, and do not end with a hyphen.'

/** Whether an error is about the name, so that it belongs to that field. */
export const isAboutName = (e: unknown): e is ApiError => e instanceof ApiError && (e.status === 400 || e.status === 409) && /\bname|taken\b/i.test(e.message) && !/variable/i.test(e.message)

const LOOK = 3000, PATIENCE = 200 // looks, so 10 minutes
const wait = (ms: number) => new Promise(resolve => setTimeout(resolve, ms))

/**
 * Creates a machine. The first time with an operating system takes minutes, and something between the browser and the VPS can give up before that,
 * while the VPS goes on. Then the list says how it went.
 */
export async function createMachine(body: { name: string; image: string; limits: ProjectLimits }): Promise<{ note?: string }> {
  try { return await api('/projects', 'POST', body) } catch (e) {
    if (!isLost(e)) throw e
    for (let looks = 0; looks < PATIENCE; looks++) {
      await wait(LOOK)
      const list = await api<ProjectList>('/projects').catch(() => null)
      if (!list) continue // still no connection
      const found = list.projects.find(({ name }) => name === body.name)
      if (!found) throw e
      if (!found.busy) return {}
    }
    throw e
  }
}

/** Creates a site. When the answer gets lost, the list says whether it is there. */
export async function createSite(body: { name: string; repository: string }): Promise<{ note?: string }> {
  try { return await api('/sites', 'POST', body) } catch (e) {
    if (!isLost(e)) throw e
    await wait(LOOK)
    const sites = await api<Site[]>('/sites').catch(() => [])
    if (sites.some(({ name, repository }) => name === body.name && repository === body.repository)) return {}
    throw e
  }
}

/** Creates a function, in the same way. */
export async function createFunction(body: { name: string; config: FunctionConfig; env: Record<string, string | null> }): Promise<void> {
  try { await api('/functions', 'POST', body) } catch (e) {
    if (!isLost(e)) throw e
    await wait(LOOK)
    const list = await api<FunctionList>('/functions').catch(() => null)
    if (!list?.functions.some(({ name, config }) => name === body.name && config.code === body.config.code && config.repository === body.config.repository)) throw e
  }
}

/** The look that runs, or the last one. */
let lastLook: Promise<unknown> = Promise.resolve()

/**
 * Asks the VPS what is in a repository, or gives null when nobody wants to know any more. The VPS looks into one repository of a person at a time and refuses the next,
 * and a look that somebody has turned away from goes on there. So each one waits for the one before.
 */
export function lookInto(body: object, isWanted: () => boolean): Promise<Detected | null> {
  const look = lastLook.then(() => (isWanted() ? api<Detected>('/detect', 'POST', body) : null))
  lastLook = look.catch(() => {})
  return look
}

const BUILDERS = { railpack: 'built by Railpack', docker: 'built from its Dockerfile', compose: 'started with its compose.yaml', static: 'only files, without a server' } as const

/** What the VPS has found in the repository. */
export const Found = ({ detected: { kind, technology } }: { detected: Detected }) => (
  <p className="flex flex-wrap items-center gap-2 text-mini text-text-secondary">
    {kind ? <><Status tone="success">Found</Status><span><span className="text-text">{technology || 'An app'}</span>, {BUILDERS[kind]}</span></> : <><Status tone="warning">Not known</Status>Nothing in this folder says how to build it.</>}
  </p>
)

export const Hint = ({ children }: { children: ReactNode }) => <p className="text-micro text-text-muted">{children}</p>

/** One part of the way, with the button that leads on. */
export function Form({ title, button, isPending = false, onSubmit, children }: { title: string; button: string | undefined; isPending?: boolean; onSubmit: () => void; children: ReactNode }) {
  return (
    <form aria-label={title} onSubmit={e => { e.preventDefault(); if (button && !isPending) onSubmit() }}>
      <Panel title={title} footer={button && <Button type="submit" look="primary" disabled={isPending}>{button}</Button>}>
        <div className="flex flex-col gap-4 text-mini text-text-secondary">{children}</div>
      </Panel>
    </form>
  )
}

export const Group = ({ title, children }: { title: string; children: ReactNode }) => (
  <fieldset className="flex min-w-0 flex-col gap-2"><legend className="mb-1.5 text-mini leading-4.5 text-text-secondary">{title}</legend>{children}</fieldset>
)

/** What is good as it is for most. It opens by itself when something in it is wrong, or nobody would see why nothing happens. */
export function Advanced({ summary, children }: { summary: string; children: ReactNode }) {
  const [isOpen, setIsOpen] = useState(false)
  return (
    <details open={isOpen} onToggle={e => setIsOpen(e.currentTarget.open)} onInvalidCapture={() => setIsOpen(true)} className="rounded-control border border-line">
      <summary className="cursor-pointer px-3 py-2 text-mini text-text-secondary hover:text-text">Advanced: {summary}</summary>
      <div className="flex flex-col gap-4 border-t border-line p-3">{children}</div>
    </details>
  )
}
