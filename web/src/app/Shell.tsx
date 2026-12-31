import { Menu, X } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { usePoll } from '../lib.ts'
import { AgentKeys } from '../pages/AgentKeys.tsx'
import { AppPage } from '../pages/AppPage.tsx'
import { BackupsPage } from '../pages/BackupsPage.tsx'
import { CloudflarePage } from '../pages/CloudflarePage.tsx'
import { DevicesPage } from '../pages/DevicesPage.tsx'
import { DockerPage } from '../pages/DockerPage.tsx'
import { EventsPage } from '../pages/EventsPage.tsx'
import { GitHubPage } from '../pages/GitHubPage.tsx'
import { HostPage } from '../pages/HostPage.tsx'
import { InstanceStats, SiteStats } from '../pages/InstanceStats.tsx'
import { MyCloudflarePage } from '../pages/MyCloudflarePage.tsx'
import { OverviewPage } from '../pages/OverviewPage.tsx'
import { PeoplePage } from '../pages/PeoplePage.tsx'
import { PoolPage } from '../pages/PoolPage.tsx'
import { ProjectsPage } from '../pages/ProjectsPage.tsx'
import { ServicesPage } from '../pages/ServicesPage.tsx'
import { SettingsPage } from '../pages/SettingsPage.tsx'
import { SitePage } from '../pages/SitePage.tsx'
import { SitesPage } from '../pages/SitesPage.tsx'
import { StoragePage } from '../pages/StoragePage.tsx'
import { TerminalPage } from '../pages/TerminalPage.tsx'
import { VpsStats } from '../pages/VpsStats.tsx'
import type { Me, Snapshot } from '../types.ts'
import { IconButton } from '../ui/IconButton.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import type { Tone } from '../ui/Status.tsx'
import { FirstRun } from './FirstRun.tsx'
import { PasswordModal } from './Password.tsx'
import { useRoute, type Route } from './routes.ts'
import { Sidebar } from './Sidebar.tsx'
import { useFirstRun } from './useFirstRun.ts'
import { useLive } from './useLive.ts'
import { usePool } from './usePool.ts'

function statusOf(snap: Snapshot | null, isOnline: boolean): { tone: Tone; text: string } {
  if (!isOnline) return { tone: 'danger', text: 'Connection lost' }
  if (!snap) return { tone: 'neutral', text: 'Connecting' }
  return snap.guest ? { tone: 'success', text: 'Running' } : { tone: 'warning', text: 'Loading figures' }
}

function pageOf({ page, project, site, app, stats }: Route, snap: Snapshot, me: Me, hasPool: boolean): ReactNode {
  switch (page.id) {
    case 'overview': return <OverviewPage snap={snap} />
    case 'stats': return <VpsStats />
    case 'projects': return app && stats ? <InstanceStats project={app} isOwner /> : app ? <AppPage key={app} project={app} isOwner /> : <ProjectsPage me={me} hasPool={hasPool} />
    case 'sites': return site && stats ? <SiteStats site={site} isOwner /> : site ? <SitePage key={site} name={site} me={me} /> : <SitesPage me={me} />
    case 'storage': return <StoragePage />
    case 'backups': return <BackupsPage />
    case 'host': return <HostPage machine={snap.machine} />
    case 'terminal': return <TerminalPage key={project} project={project} />
    case 'docker': return <DockerPage />
    case 'services': return <ServicesPage />
    // Its page is a frame, which is only there on connected devices.
    case 'pool': return me.door ? <Notice tone="info">Agent Pool opens only on your connected devices, at http://localhost:8787.</Notice> : <PoolPage />
    case 'people': return <PeoplePage />
    case 'devices': return <DevicesPage />
    case 'keys': return <AgentKeys me={me} />
    case 'events': return <EventsPage lastEventId={snap.lastEvent?.id} />
    case 'cloudflare': return <CloudflarePage isAtDoor={me.door === 'owner'} />
    case 'github': return <GitHubPage isOwner />
    case 'settings': return <SettingsPage />
  }
}

interface ShellProps { me: Me; onSignOut: () => void }

/** Developers get nothing about the VPS itself, so theirs works without the live figures. */
export const Shell = ({ me, onSignOut }: ShellProps) => (me.isOwner ? <OwnersShell me={me} onSignOut={onSignOut} /> : <MembersShell me={me} onSignOut={onSignOut} />)

function OwnersShell({ me, onSignOut }: ShellProps) {
  const route = useRoute(true)
  const { snap, isOnline } = useLive()
  const pool = usePool()
  const { hasPool, isInMenu } = me.door ? { hasPool: false, isInMenu: false } : pool
  const firstRun = useFirstRun(me)
  if (firstRun.isShown) return <FirstRun onClose={firstRun.close} />
  return (
    <Frame me={me} route={route} vpsName={snap?.vmName ?? 'Kerness'} status={statusOf(snap, isOnline)} isOnline={isOnline} hasPool={isInMenu} newVersion={snap?.newVersion} onSignOut={onSignOut}>
      {snap && firstRun.isShown !== null ? pageOf(route, snap, me, hasPool) : <Loading error={null} />}
    </Frame>
  )
}

function MembersShell({ me: before, onSignOut }: ShellProps) {
  const route = useRoute(false)
  // Asked again and again, because the owner can change the rights at any time.
  const { data, error } = usePoll<Me>('/me', 10_000)
  const me = data ?? before
  return (
    <Frame me={me} route={route} vpsName="Kerness" status={error ? { tone: 'danger', text: 'Connection lost' } : { tone: 'success', text: 'Connected' }} isOnline={!error} onSignOut={onSignOut}>
      {route.project ? <TerminalPage key={route.project} project={route.project} /> : route.app && route.stats ? <InstanceStats project={route.app} isOwner={false} /> : route.app ? <AppPage key={route.app} project={route.app} />
        : route.site && route.stats ? <SiteStats site={route.site} isOwner={false} /> : route.site ? <SitePage key={route.site} name={route.site} me={me} /> : route.page.id === 'sites' ? <SitesPage me={me} />
        : route.page.id === 'github' ? <GitHubPage /> : route.page.id === 'cloudflare' ? <MyCloudflarePage /> : route.page.id === 'keys' ? <AgentKeys me={me} /> : <ProjectsPage me={me} />}
    </Frame>
  )
}

interface FrameProps extends ShellProps { route: Route; vpsName: string; status: { tone: Tone; text: string }; isOnline: boolean; hasPool?: boolean; newVersion?: string; children: ReactNode }

/** The frame of every page after signing in. On a wide screen a page fits the window, and only frames scroll. */
function Frame({ me, route: { page, project, site, app }, vpsName, status, isOnline, hasPool, newVersion, onSignOut, children }: FrameProps) {
  const drawer = useRef<HTMLDialogElement>(null)
  const [isChanging, setIsChanging] = useState(false)
  const trail = project ? <><a href="#projects" className="hover:text-text">Projects</a><span aria-hidden className="mx-2 text-text-faint">/</span>{project}
    <span aria-hidden className="mx-2 text-text-faint">/</span></>
    : site ? <><a href="#sites" className="hover:text-text">Sites</a><span aria-hidden className="mx-2 text-text-faint">/</span></>
    : app ? <><a href="#projects" className="hover:text-text">Projects</a><span aria-hidden className="mx-2 text-text-faint">/</span></> : null
  const part = project ?? site ?? app
  useEffect(() => { document.title = `${part ? `${part}: ` : ''}${page.name} | Kerness` }, [page, part])

  // On a wide screen the menu is hidden, but as an open modal it would still block the page. The width is that of `lg:hidden`.
  useEffect(() => {
    const wide = matchMedia('(min-width: 64rem)')
    const close = () => drawer.current?.close()
    wide.addEventListener('change', close)
    return () => wide.removeEventListener('change', close)
  }, [])

  const sidebar = <Sidebar me={me} vpsName={vpsName} status={status} page={page} hasPool={hasPool} newVersion={newVersion} onSignOut={onSignOut} onChangePassword={() => setIsChanging(true)} onNavigate={() => drawer.current?.close()} />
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
          <h1 className="flex min-w-0 items-center text-small whitespace-nowrap text-text-muted">{trail}<span className="truncate text-text">{site ?? app ?? page.name}</span></h1>
        </header>
        <main className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-4 lg:p-6">
          {!isOnline && <Notice tone="danger">Connection to the dashboard lost. Trying again. The figures below may be old.</Notice>}
          {children}
        </main>
      </div>
      {/* Not in the sidebar, which can get hidden when the window changes: an open modal in there would block the page unseen. */}
      {isChanging && <PasswordModal me={me} onClose={() => setIsChanging(false)} />}
    </div>
  )
}
