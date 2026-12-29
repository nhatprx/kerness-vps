import { Monitor, Moon, Sun } from 'lucide-react'
import { chooseTheme, useThemeChoice } from './theme.ts'

const choices = [
  { id: 'system', name: 'Same as computer', icon: Monitor },
  { id: 'light', name: 'Light', icon: Sun },
  { id: 'dark', name: 'Dark', icon: Moon },
] as const

/** Kept in this browser. */
export function ThemeSwitch() {
  const choice = useThemeChoice()
  return (
    <div role="group" aria-label="Theme" className="flex w-fit rounded-control bg-track p-0.5">
      {choices.map(({ id, name, icon: Icon }) => (
        <button key={id} type="button" aria-label={name} aria-pressed={id === choice} title={name} onClick={() => chooseTheme(id)}
          className={`flex h-6 w-8 items-center justify-center rounded-mark -outline-offset-2 transition-colors ${
            id === choice ? 'bg-page text-text' : 'text-text-muted hover:text-text'}`}>
          <Icon aria-hidden size={16} />
        </button>
      ))}
    </div>
  )
}
