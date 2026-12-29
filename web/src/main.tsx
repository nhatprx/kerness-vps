import '@fontsource/questrial'
import './main.css'
import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { Login } from './app/Login.tsx'
import { Shell } from './app/Shell.tsx'
import { api, reloadIfChanged } from './lib.ts'
import { ToastProvider } from './ui/toast.tsx'

function App() {
  const [isSignedIn, setIsSignedIn] = useState<boolean | null>(null)
  useEffect(() => {
    api('/snapshot').then(() => setIsSignedIn(true), () => setIsSignedIn(false))
    // A new version of the dashboard knows no old sessions, so this is also where an update shows.
    const signOut = () => { setIsSignedIn(false); void reloadIfChanged() }
    window.addEventListener('signed-out', signOut)
    return () => window.removeEventListener('signed-out', signOut)
  }, [])
  if (isSignedIn === null) return null
  return isSignedIn ? <Shell onSignOut={() => setIsSignedIn(false)} /> : <Login onDone={() => { setIsSignedIn(true); void reloadIfChanged() }} />
}

createRoot(document.getElementById('root')!).render(<ToastProvider><App /></ToastProvider>)
