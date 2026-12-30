import { KeyRound, LogOut } from 'lucide-react'
import { api, KEY, remember, type ApiError } from '../lib.ts'
import type { Me } from '../types.ts'
import { DotStatus, type Tone } from '../ui/Status.tsx'
import { ThemeSwitch } from '../ui/ThemeSwitch.tsx'
import { useToast } from '../ui/toast.tsx'
import { Mark } from './Mark.tsx'
import { groupsFor, type Page } from './routes.ts'

interface Props { me: Me; vpsName: string; status: { tone: Tone; text: string }; page: Page; hasPool?: boolean; newVersion?: string; onNavigate?: () => void; onChangePassword: () => void; onSignOut: () => void }

const row = 'flex h-9 w-full items-center gap-2.5 rounded-control px-3 text-small transition-colors'
const quiet = 'text-text-secondary hover:bg-hover hover:text-text'

export function Sidebar({ me, vpsName, status, page, hasPool, newVersion, onNavigate, onChangePassword, onSignOut }: Props) {
  const toast = useToast()
  const signOut = () => {
    const leave = () => { remember(KEY, null); onSignOut() }
    void api('/logout', 'POST').then(leave, ({ status, message }: ApiError) => {
      // The session may still work, so the page must not look as if it had ended.
      if (status === 401) leave()
      else toast(`Could not sign out. ${message}`, true)
    })
  }
  return (
    <div className="flex h-full flex-col">
      <div className="flex h-14 shrink-0 items-center gap-3 border-b border-line px-5">
        <Mark />
        <div className="min-w-0">
          <p title={vpsName} className="truncate text-small leading-5">{vpsName}</p>
          <DotStatus tone={status.tone}>{status.text}</DotStatus>
        </div>
      </div>
      <nav aria-label="Main navigation" className="min-h-0 flex-1 overflow-y-auto px-3 py-2">
        {groupsFor(me.isOwner, hasPool).map(({ name, pages }) => (
          <section key={name} aria-label={name}>
            <h2 className="h-8.5 pl-3 text-micro leading-10 text-text-muted">{name}</h2>
            {pages.map(({ id, name, icon: Icon }) => (
              <a key={id} href={`#${id}`} aria-current={id === page.id ? 'page' : undefined} onClick={onNavigate} className={`${row} ${id === page.id ? 'bg-selected text-text' : quiet}`}>
                <Icon aria-hidden size={16} className="shrink-0" />{name}
                {id === 'settings' && newVersion && <span role="img" aria-label={`Version ${newVersion} is available`} title={`Version ${newVersion} is available`} className="ml-auto size-2 shrink-0 rounded-full bg-info-mark" />}
              </a>
            ))}
          </section>
        ))}
      </nav>
      <div className="shrink-0 border-t border-line px-3 py-2">
        <div className="flex h-9 items-center justify-between pl-3 text-small text-text-secondary">Theme<ThemeSwitch /></div>
        <button type="button" className={`${row} ${quiet}`} onClick={onChangePassword}>
          <KeyRound aria-hidden size={16} />Change password
        </button>
        <button type="button" className={`${row} ${quiet}`} onClick={signOut}>
          <LogOut aria-hidden size={16} /><span className="truncate">Sign out{me.isOwner ? '' : ` ${me.name}`}</span>
        </button>
      </div>
    </div>
  )
}
