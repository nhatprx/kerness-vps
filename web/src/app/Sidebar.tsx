import { LogOut } from 'lucide-react'
import { api } from '../lib.ts'
import { DotStatus, type Tone } from '../ui/Status.tsx'
import { ThemeSwitch } from '../ui/ThemeSwitch.tsx'
import { Mark } from './Mark.tsx'
import { GROUPS, type Page } from './routes.ts'

interface Props { vpsName: string; status: { tone: Tone; text: string }; page: Page; onNavigate?: () => void; onSignOut: () => void }

const row = 'flex h-9 w-full items-center gap-2.5 rounded-control px-3 text-small transition-colors'
const quiet = 'text-text-secondary hover:bg-hover hover:text-text'

export function Sidebar({ vpsName, status, page, onNavigate, onSignOut }: Props) {
  return (
    <div className="flex h-full flex-col">
      <div className="flex h-14 shrink-0 items-center gap-3 border-b border-line px-5">
        <Mark />
        <div className="min-w-0">
          <p title={vpsName} className="truncate text-small leading-5">{vpsName}</p>
          <DotStatus tone={status.tone}>{status.text}</DotStatus>
        </div>
      </div>
      <nav aria-label="Điều hướng chính" className="min-h-0 flex-1 overflow-y-auto px-3 py-2">
        {GROUPS.map(({ name, pages }) => (
          <section key={name} aria-label={name}>
            <h2 className="h-8.5 pl-3 text-micro leading-10 text-text-muted">{name}</h2>
            {pages.map(({ id, name, icon: Icon }) => (
              <a key={id} href={`#${id}`} aria-current={id === page.id ? 'page' : undefined} onClick={onNavigate} className={`${row} ${id === page.id ? 'bg-selected text-text' : quiet}`}>
                <Icon aria-hidden size={16} className="shrink-0" />{name}
              </a>
            ))}
          </section>
        ))}
      </nav>
      <div className="shrink-0 border-t border-line px-3 py-2">
        <div className="flex h-9 items-center justify-between pl-3 text-small text-text-secondary">Giao diện<ThemeSwitch /></div>
        <button type="button" className={`${row} ${quiet}`} onClick={() => { void api('/logout', 'POST').catch(() => {}).then(onSignOut) }}>
          <LogOut aria-hidden size={16} />Đăng xuất
        </button>
      </div>
    </div>
  )
}
