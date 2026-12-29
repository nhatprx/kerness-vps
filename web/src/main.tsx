import '@fontsource/questrial'
import './main.css'
import { useCallback, useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { Login } from './app/Login.tsx'
import { ChoosePassword } from './app/Password.tsx'
import { Shell } from './app/Shell.tsx'
import { api, reloadIfChanged } from './lib.ts'
import type { Me } from './types.ts'
import { ToastProvider } from './ui/toast.tsx'

function App() {
  /** undefined: not known yet. null: nobody is signed in. */
  const [me, setMe] = useState<Me | null>()
  const load = useCallback(() => { api<Me>('/me').then(setMe, () => setMe(null)) }, [])
  useEffect(() => {
    load()
    // A new version of the dashboard knows no old sessions, so this is also where an update shows.
    const signOut = () => { setMe(null); void reloadIfChanged() }
    window.addEventListener('signed-out', signOut)
    return () => window.removeEventListener('signed-out', signOut)
  }, [load])
  if (me === undefined) return null
  if (!me) return <Login onDone={() => { load(); void reloadIfChanged() }} />
  return me.mustChoosePassword ? <ChoosePassword onDone={load} /> : <Shell me={me} onSignOut={() => setMe(null)} />
}

createRoot(document.getElementById('root')!).render(<ToastProvider><App /></ToastProvider>)
