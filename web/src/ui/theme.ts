import { useSyncExternalStore } from 'react'

export type ThemeChoice = 'system' | 'light' | 'dark'

/** Shared with `public/theme.js`, which sets the theme before the first paint. */
const KEY = 'theme'
const systemIsLight = window.matchMedia('(prefers-color-scheme: light)')
const listeners = new Set<() => void>()

function stored(): ThemeChoice {
  try {
    const value = localStorage.getItem(KEY)
    return value === 'light' || value === 'dark' ? value : 'system'
  } catch {
    // The browser forbids storage: the choice then lasts until the page is closed.
    return 'system'
  }
}

let choice = stored()

const themeOf = (one: ThemeChoice) => (one === 'system' ? (systemIsLight.matches ? 'light' : 'dark') : one)

function apply() {
  document.documentElement.dataset.theme = themeOf(choice)
  for (const listener of listeners) listener()
}

export function chooseTheme(next: ThemeChoice) {
  choice = next
  try {
    if (next === 'system') localStorage.removeItem(KEY)
    else localStorage.setItem(KEY, next)
  } catch {
    // See `stored`.
  }
  apply()
}

systemIsLight.addEventListener('change', apply)
// Chosen in another tab.
window.addEventListener('storage', ({ key }) => {
  if (key !== KEY && key !== null) return
  choice = stored()
  apply()
})

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export const useThemeChoice = () => useSyncExternalStore(subscribe, () => choice)
