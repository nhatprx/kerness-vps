import '@fontsource/questrial'
import './main.css'
import { useCallback, useEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { NoAnswer } from './app/Entrance.tsx'
import { Login } from './app/Login.tsx'
import { ChoosePassword } from './app/Password.tsx'
import { Shell } from './app/Shell.tsx'
import { api, KEY, reloadIfChanged, type ApiError } from './lib.ts'
import type { Me } from './types.ts'
import { ToastProvider } from './ui/toast.tsx'

function App() {
  /** undefined: not known yet. null: nobody is signed in. */
  const [me, setMe] = useState<Me | null>()
  const [error, setError] = useState('')
  const retry = useRef<ReturnType<typeof setTimeout>>(undefined)
  const load = useCallback(() => {
    clearTimeout(retry.current)
    api<Me>('/me').then(setMe, (e: ApiError) => {
      if (e.status === 401) return setMe(null)
      // This says nothing about the session, so nobody has to sign in for it.
      setError(e.message)
      retry.current = setTimeout(load, 3000)
    })
  }, [])
  useEffect(() => {
    load()
    // A new version of the dashboard knows no old sessions, so this is also where an update shows.
    const signOut = () => { setMe(null); void reloadIfChanged() }
    // Signed in in another tab, which has the same session. This one may be waiting at the sign-in page.
    const follow = ({ key, newValue }: StorageEvent) => { if (key === KEY && newValue) load() }
    window.addEventListener('signed-out', signOut)
    window.addEventListener('storage', follow)
    return () => { window.removeEventListener('signed-out', signOut); window.removeEventListener('storage', follow) }
  }, [load])
  if (me === undefined) return error ? <NoAnswer error={error} /> : null
  if (!me) return <Login onDone={() => { load(); void reloadIfChanged() }} />
  return me.mustChoosePassword ? <ChoosePassword onDone={load} /> : <Shell me={me} onSignOut={() => setMe(null)} />
}

createRoot(document.getElementById('root')!).render(<ToastProvider><App /></ToastProvider>)
