import { Archive, Boxes, ChartLine, Cloud, Cog, Container, Database, GitBranch, Globe, KeyRound, LayoutDashboard, MonitorSmartphone, ScrollText, Server, Settings, SquareTerminal, Users, UsersRound } from 'lucide-react'
import { useEffect, useState } from 'react'

/** The sidebar, from top to bottom. Pages are for the owner, unless they say `forMembers`. */
const GROUPS = [
  { name: 'Resources', pages: [
    { id: 'overview', name: 'Overview', icon: LayoutDashboard },
    { id: 'stats', name: 'Statistics', icon: ChartLine },
    { id: 'projects', name: 'Projects', icon: Boxes, forMembers: true },
    { id: 'sites', name: 'Sites', icon: Globe, forMembers: true },
    { id: 'storage', name: 'Storage', icon: Database },
    { id: 'backups', name: 'Backups', icon: Archive },
    { id: 'host', name: 'Host', icon: Server },
  ] },
  { name: 'Inside the VPS', pages: [
    { id: 'terminal', name: 'Terminal', icon: SquareTerminal },
    { id: 'docker', name: 'Docker', icon: Container },
    { id: 'services', name: 'Services', icon: Cog },
    { id: 'pool', name: 'Agent Pool', icon: UsersRound },
  ] },
  { name: 'Manage', pages: [
    { id: 'people', name: 'People', icon: Users },
    { id: 'devices', name: 'Devices', icon: MonitorSmartphone },
    { id: 'keys', name: 'Keys for agents', icon: KeyRound, forMembers: true },
    { id: 'events', name: 'Events', icon: ScrollText },
    { id: 'cloudflare', name: 'Cloudflare', icon: Cloud, forMembers: true },
    { id: 'github', name: 'GitHub', icon: GitBranch, forMembers: true },
    { id: 'settings', name: 'Settings', icon: Settings },
  ] },
] as const

export type Page = (typeof GROUPS)[number]['pages'][number]

/** Without `hasPool` the page Agent Pool is left out, for a version that comes without it. See usePool. */
export const groupsFor = (isOwner: boolean, hasPool = true) =>
  GROUPS.map(({ name, pages }) => ({ name, pages: (pages as readonly Page[]).filter(page => (isOwner || 'forMembers' in page) && (hasPool || page.id !== 'pool')) }))
    .filter(({ pages }) => pages.length > 0)

/** `project` is set for the terminal of a project, at `#terminal/NAME`, `site` for one site, at `#sites/NAME`, and `app` for the app of a project, at `#projects/NAME`. `stats` is set for the statistics of either, at `#projects/NAME/stats`. */
export interface Route { page: Page; project: string | null; site: string | null; app: string | null; stats: boolean }

function read(isOwner: boolean): Route {
  const [id, part, view] = location.hash.slice(1).split('/')
  const name = part && PROJECT_NAME.test(part) ? part : null
  const project = id === 'terminal' ? name : null
  const pages = groupsFor(isOwner || project !== null).flatMap(group => group.pages)
  const page = pages.find(one => one.id === id) ?? pages[0]!
  const site = page.id === 'sites' ? name : null
  const app = id === 'projects' ? name : null
  return { page, project, site, app, stats: view === 'stats' && (site ?? app) !== null }
}

const PLACE = 'place-before-cloudflare'

/** Goes to the page Cloudflare, and keeps in mind where from. It is kept by the browser, because signing in leaves the dashboard. */
export function goToCloudflare() {
  try { sessionStorage.setItem(PLACE, location.hash) } catch { /* The browser forbids storage: the owner finds the way back alone. */ }
  location.hash = 'cloudflare'
}

/** Where the owner was before, once: a page of the owner such as '#projects', or null. */
export function placeBefore(): string | null {
  try {
    const place = sessionStorage.getItem(PLACE)
    sessionStorage.removeItem(PLACE)
    const id = place?.startsWith('#') && place.slice(1).split('/')[0]
    return id && id !== 'cloudflare' && groupsFor(true).some(({ pages }) => pages.some(page => page.id === id)) ? place : null
  } catch { return null }
}

/** Sites follow the same rule. */
export const PROJECT_NAME = /^[a-z](?:[a-z0-9-]{0,28}[a-z0-9])?$/

export function useRoute(isOwner: boolean) {
  const [route, setRoute] = useState(() => read(isOwner))
  useEffect(() => {
    const follow = () => setRoute(read(isOwner))
    window.addEventListener('hashchange', follow)
    return () => window.removeEventListener('hashchange', follow)
  }, [isOwner])
  return route
}
