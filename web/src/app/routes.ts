import { Boxes, Cog, Container, Database, LayoutDashboard, MonitorSmartphone, ScrollText, Server, Settings, SquareTerminal, UsersRound } from 'lucide-react'
import { useEffect, useState } from 'react'

/** The sidebar, from top to bottom. */
export const GROUPS = [
  { name: 'Resources', pages: [
    { id: 'overview', name: 'Overview', icon: LayoutDashboard },
    { id: 'projects', name: 'Projects', icon: Boxes },
    { id: 'storage', name: 'Storage', icon: Database },
    { id: 'host', name: 'Host', icon: Server },
  ] },
  { name: 'Inside the VPS', pages: [
    { id: 'terminal', name: 'Terminal', icon: SquareTerminal },
    { id: 'docker', name: 'Docker', icon: Container },
    { id: 'services', name: 'Services', icon: Cog },
    { id: 'pool', name: 'Agent Pool', icon: UsersRound },
  ] },
  { name: 'Manage', pages: [
    { id: 'devices', name: 'Devices', icon: MonitorSmartphone },
    { id: 'events', name: 'Events', icon: ScrollText },
    { id: 'settings', name: 'Settings', icon: Settings },
  ] },
] as const

const PAGES = GROUPS.flatMap(({ pages }) => [...pages])
export type Page = (typeof PAGES)[number]
/** `project` is set for the terminal of a project, at `#terminal/NAME`. */
export interface Route { page: Page; project: string | null }

function read(): Route {
  const [id, project] = location.hash.slice(1).split('/')
  const page = PAGES.find(one => one.id === id) ?? PAGES[0]!
  return { page, project: page.id === 'terminal' && project && PROJECT_NAME.test(project) ? project : null }
}

export const PROJECT_NAME = /^[a-z](?:[a-z0-9-]{0,28}[a-z0-9])?$/

export function useRoute() {
  const [route, setRoute] = useState(read)
  useEffect(() => {
    const follow = () => setRoute(read())
    window.addEventListener('hashchange', follow)
    return () => window.removeEventListener('hashchange', follow)
  }, [])
  return route
}
