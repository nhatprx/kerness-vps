import '@fontsource/questrial'
import './main.css'
import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { Login } from './app/Login.tsx'
import { Shell } from './app/Shell.tsx'
import { api } from './lib.ts'
import { ToastProvider } from './ui/toast.tsx'

function App() {
  const [isSignedIn, setIsSignedIn] = useState<boolean | null>(null)
  useEffect(() => {
    api('/snapshot').then(() => setIsSignedIn(true), () => setIsSignedIn(false))
    const signOut = () => setIsSignedIn(false)
    window.addEventListener('signed-out', signOut)
    return () => window.removeEventListener('signed-out', signOut)
  }, [])
  if (isSignedIn === null) return null
  return isSignedIn ? <Shell onSignOut={() => setIsSignedIn(false)} /> : <Login onDone={() => setIsSignedIn(true)} />
}

createRoot(document.getElementById('root')!).render(<ToastProvider><App /></ToastProvider>)
