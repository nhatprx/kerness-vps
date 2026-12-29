import { Boxes, Cog, Container, LayoutDashboard, MonitorSmartphone, ScrollText, Server, Settings, SquareTerminal, UsersRound } from 'lucide-react'
import { useEffect, useState } from 'react'

/** The sidebar, from top to bottom. */
export const GROUPS = [
  { name: 'Tài nguyên', pages: [
    { id: 'overview', name: 'Tổng quan', icon: LayoutDashboard },
    { id: 'projects', name: 'Project', icon: Boxes },
    { id: 'host', name: 'Máy chủ', icon: Server },
  ] },
  { name: 'Bên trong VPS', pages: [
    { id: 'terminal', name: 'Terminal', icon: SquareTerminal },
    { id: 'docker', name: 'Docker', icon: Container },
    { id: 'services', name: 'Dịch vụ', icon: Cog },
    { id: 'pool', name: 'Agent Pool', icon: UsersRound },
  ] },
  { name: 'Quản lý', pages: [
    { id: 'devices', name: 'Thiết bị', icon: MonitorSmartphone },
    { id: 'events', name: 'Nhật ký', icon: ScrollText },
    { id: 'settings', name: 'Cài đặt', icon: Settings },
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
