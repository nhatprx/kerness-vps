import type { ReactNode } from 'react'
import { placeOf, type InstanceId } from '../app/routes.ts'
import type { Health } from '../stats.ts'
import { Button } from '../ui/Button.tsx'
import { Notice } from '../ui/Notice.tsx'
import type { Tone } from '../ui/Status.tsx'
import { TabLinks } from '../ui/TabLinks.tsx'
import { HealthLine, StateChip, type Instance } from './InstanceParts.tsx'

/** All tabs of all kinds of instances, in their order. Each page shows those that fit. */
const TABS = {
  overview: 'Overview', deployments: 'Deployments', code: 'Code', schedules: 'Schedules', variables: 'Variables', output: 'Output', databases: 'Databases', domains: 'Domains',
  stats: 'Statistics', terminal: 'Terminal', snapshots: 'Snapshots', settings: 'Settings',
} as const
export type Tab = keyof typeof TABS

/** The tab in the address, if this instance has it, or else the overview. */
export const tabOf = (wanted: string, tabs: Tab[]): Tab => tabs.find(tab => tab === wanted) ?? 'overview'

interface FrameProps { instance: InstanceId; type: Instance['type']; state: { tone: Tone; text: string }; health: Health | undefined; tabs: Tab[]; tab: Tab; actions?: ReactNode; children: ReactNode }

/** The page of one instance: what it is and how it is, its tabs, and the tab that is open. */
export function InstanceFrame({ instance, type, state, health, tabs, tab, actions, children }: FrameProps) {
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div className="flex min-h-8 min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-mini text-text-secondary">{type}<StateChip state={state} /><HealthLine health={health} /></div>
        {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
      </div>
      <TabLinks label={`Parts of ${instance.name}`} tabs={tabs.map(id => ({ id, name: TABS[id] }))} active={tab} hrefOf={id => placeOf(instance, id)} />
      {children}
    </>
  )
}

export const NoInstance = ({ name }: { name: string }) =>
  <Notice tone="warning">There is no instance named {name}. <a href="#instances" className="underline underline-offset-2">See all instances</a></Notice>

/** One thing to change, with what it is now or what the change does. */
export const Setting = ({ title, children, action }: { title: string; children: ReactNode; action: ReactNode }) => (
  <section aria-label={title} className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 px-4 py-3 not-first:border-t not-first:border-line">
    <div className="min-w-0 flex-1 basis-60"><h2 className="text-mini text-text">{title}</h2><div className="text-mini text-text-muted wrap-anywhere">{children}</div></div>
    <div className="flex flex-wrap gap-2">{action}</div>
  </section>
)
export const Settings = ({ children }: { children: ReactNode }) => <div className="shrink-0 rounded-frame border border-line">{children}</div>

/** Publishing is a step of its own, after somebody has seen that it works. */
export const PublishHint = ({ what, onPublish }: { what: ReactNode; onPublish: () => void }) => (
  <section aria-label="Publish" className="flex shrink-0 flex-wrap items-center justify-between gap-3 rounded-frame border border-line bg-panel px-4 py-3">
    <p className="min-w-0 flex-1 basis-60 text-mini text-text-secondary">{what}</p>
    <Button look="primary" onClick={onPublish}>Publish</Button>
  </section>
)
