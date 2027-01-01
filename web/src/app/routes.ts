import { Archive, Boxes, Cloud, Cog, Container, Database, GitBranch, KeyRound, LayoutDashboard, MonitorSmartphone, ScrollText, Settings, SquareTerminal, Users, UsersRound } from 'lucide-react'
import { useEffect, useState } from 'react'

/** The sidebar, from top to bottom. Pages are for the owner, unless they say `forMembers`. */
const GROUPS = [
  { name: 'Resources', pages: [
    { id: 'overview', name: 'Overview', icon: LayoutDashboard },
    { id: 'instances', name: 'Instances', icon: Boxes, forMembers: true },
    { id: 'storage', name: 'Storage', icon: Database },
    { id: 'backups', name: 'Backups', icon: Archive },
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

/** One instance. The server keeps machines and apps as projects, and static sites and functions apart from them. A project and a site can have the same name. */
export interface InstanceId { kind: 'project' | 'site' | 'function'; name: string }

/**
 * `instance` is set at `#projects/NAME/TAB`, `#sites/NAME/TAB` and `#functions/NAME/TAB`. The first two are older than the page Instances and stay, because links to them are everywhere.
 * The page Settings has tabs too, at `#settings/TAB`.
 * `isNew` is set at `#instances/new`, and with `draft` at `#instances/new/NAME`, where the setup of an app in a machine that exists goes on.
 */
export interface Route { page: Page; instance: InstanceId | null; tab: string; isNew: boolean; draft: string | null }

/** Pages that became a part of another one. Links to them are still around. */
const MOVED: Record<string, [id: string, part?: string]> = { stats: ['overview'], host: ['settings', 'resources'] }

/** What is in front of the name of an instance. The first two had lists of their own before there was one of instances. */
const KINDS: Record<string, InstanceId['kind']> = { projects: 'project', sites: 'site', functions: 'function' }

function read(isOwner: boolean): Route {
  const given = location.hash.slice(1).split('/')
  const [id = '', part, view] = Object.hasOwn(MOVED, given[0]!) ? MOVED[given[0]!]! : given
  const nameOf = (text: string | undefined) => (text && PROJECT_NAME.test(text) ? text : null)
  const name = nameOf(part)
  const isTerminal = id === 'terminal' && name !== null
  const kind = isTerminal ? 'project' : Object.hasOwn(KINDS, id) ? KINDS[id] : undefined
  const pages = groupsFor(isOwner).flatMap(group => group.pages)
  const wanted = kind ? 'instances' : id
  const page = pages.find(one => one.id === wanted) ?? pages[0]!
  const isNew = id === 'instances' && part === 'new'
  return {
    page, isNew, draft: isNew ? nameOf(view) : null, tab: isTerminal ? 'terminal' : (id === 'settings' ? part : view) || 'overview',
    instance: name && kind ? { kind, name } : null,
  }
}

/** The address of an instance, or of one of its tabs. */
export const placeOf = ({ kind, name }: InstanceId, tab?: string) => `#${kind}s/${name}${tab && tab !== 'overview' ? `/${tab}` : ''}`
export const goTo = (place: string) => { location.hash = place }

const PLACE = 'place-before-cloudflare'

/** Goes to the page Cloudflare, and keeps in mind where from. It is kept by the browser, because signing in leaves the dashboard. */
export function goToCloudflare() {
  try { sessionStorage.setItem(PLACE, location.hash) } catch { /* The browser forbids storage: the owner finds the way back alone. */ }
  location.hash = 'cloudflare'
}

/** Where the owner was before, once: a page of the owner such as '#instances', or null. */
export function placeBefore(): string | null {
  try {
    const place = sessionStorage.getItem(PLACE)
    sessionStorage.removeItem(PLACE)
    const id = place?.startsWith('#') && place.slice(1).split('/')[0]
    return id && id !== 'cloudflare' && (Object.hasOwn(KINDS, id) || groupsFor(true).some(({ pages }) => pages.some(page => page.id === id))) ? place : null
  } catch { return null }
}

/** Sites and functions follow the same rule. */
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
