import { Menu, X } from 'lucide-react'
import { useEffect, useRef, type ReactNode } from 'react'
import { DevicesPage } from '../pages/DevicesPage.tsx'
import { DockerPage } from '../pages/DockerPage.tsx'
import { EventsPage } from '../pages/EventsPage.tsx'
import { HostPage } from '../pages/HostPage.tsx'
import { OverviewPage } from '../pages/OverviewPage.tsx'
import { PoolPage } from '../pages/PoolPage.tsx'
import { ProjectsPage } from '../pages/ProjectsPage.tsx'
import { ServicesPage } from '../pages/ServicesPage.tsx'
import { SettingsPage } from '../pages/SettingsPage.tsx'
import { SitePage } from '../pages/SitePage.tsx'
import { SitesPage } from '../pages/SitesPage.tsx'
import { TerminalPage } from '../pages/TerminalPage.tsx'
import type { Snapshot } from '../types.ts'
import { IconButton } from '../ui/IconButton.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import type { Tone } from '../ui/Status.tsx'
import { useRoute, type Route } from './routes.ts'
import { Sidebar } from './Sidebar.tsx'
import { useLive } from './useLive.ts'

function statusOf(snap: Snapshot | null, isOnline: boolean): { tone: Tone; text: string } {
  if (!isOnline) return { tone: 'danger', text: 'Connection lost' }
  if (!snap) return { tone: 'neutral', text: 'Connecting' }
  return snap.guest ? { tone: 'success', text: 'Running' } : { tone: 'warning', text: 'Loading figures' }
}

function pageOf({ page, project, site }: Route, snap: Snapshot): ReactNode {
  switch (page.id) {
    case 'overview': return <OverviewPage snap={snap} />
    case 'projects': return <ProjectsPage />
    case 'sites': return site ? <SitePage key={site} name={site} /> : <SitesPage />
    case 'host': return <HostPage machine={snap.machine} />
    case 'terminal': return <TerminalPage key={project} project={project} />
    case 'docker': return <DockerPage />
    case 'services': return <ServicesPage />
    case 'pool': return <PoolPage />
    case 'devices': return <DevicesPage />
    case 'events': return <EventsPage lastEventId={snap.lastEvent?.id} />
    case 'settings': return <SettingsPage />
  }
}

/** The frame of every page after signing in. On a wide screen a page fits the window, and only frames scroll. */
export function Shell({ onSignOut }: { onSignOut: () => void }) {
  const route = useRoute()
  const { snap, isOnline } = useLive()
  const drawer = useRef<HTMLDialogElement>(null)
  const { page, project, site } = route
  const trail = project ? <><a href="#projects" className="hover:text-text">Projects</a><span aria-hidden className="mx-2 text-text-faint">/</span>{project}
    <span aria-hidden className="mx-2 text-text-faint">/</span></>
    : site ? <><a href="#sites" className="hover:text-text">Sites</a><span aria-hidden className="mx-2 text-text-faint">/</span></> : null
  const part = project ?? site
  useEffect(() => { document.title = `${part ? `${part}: ` : ''}${page.name} | VPS Control` }, [page, part])

  const sidebar = <Sidebar vpsName={snap?.vmName ?? 'VPS Control'} status={statusOf(snap, isOnline)} page={page} onSignOut={onSignOut} onNavigate={() => drawer.current?.close()} />
  return (
    <div className="flex h-dvh overflow-hidden">
      <aside className="w-60 shrink-0 border-r border-line bg-panel max-lg:hidden">{sidebar}</aside>
      <dialog ref={drawer} aria-label="Menu" onClick={e => { if (e.target === e.currentTarget) e.currentTarget.close() }}
        className="m-0 h-dvh max-h-none w-68 border-r border-line bg-panel text-text backdrop:bg-scrim lg:hidden">
        {sidebar}
        <IconButton label="Close menu" icon={X} onClick={() => drawer.current?.close()} className="absolute top-3 right-3" />
      </dialog>
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-14 shrink-0 items-center gap-2 border-b border-line px-4 lg:px-6">
          <IconButton label="Open menu" icon={Menu} onClick={() => drawer.current?.showModal()} className="-ml-1 lg:hidden" />
          <h1 className="flex min-w-0 items-center text-small whitespace-nowrap text-text-muted">{trail}<span className="truncate text-text">{site ?? page.name}</span></h1>
        </header>
        <main className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-4 lg:p-6">
          {!isOnline && <Notice tone="danger">Connection to the dashboard lost. Trying again. The figures below may be old.</Notice>}
          {snap ? pageOf(route, snap) : <Loading error={null} />}
        </main>
      </div>
    </div>
  )
}
