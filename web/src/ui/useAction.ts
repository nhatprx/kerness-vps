import { useLayoutEffect, useRef, useState } from 'react'
import { useToast } from './toast.tsx'

/** Runs an API call, reporting failures as a toast. Resolves to true on success. */
export function useAction() {
  const toast = useToast()
  const [isPending, setIsPending] = useState(false)
  const run = async (work: () => Promise<unknown>, success?: string) => {
    setIsPending(true)
    try {
      await work()
      if (success) toast(success)
      return true
    } catch (e) {
      toast((e as Error).message, true)
      return false
    } finally { setIsPending(false) }
  }
  return { isPending, run }
}

/** `then`, but only while the component is on the page. A modal can be closed while its action runs, and must not close the next one afterwards. */
export function useWhileShown<A extends unknown[]>(then: (...args: A) => void) {
  const isShown = useRef(false)
  useLayoutEffect(() => { isShown.current = true; return () => { isShown.current = false } }, [])
  return (...args: A) => { if (isShown.current) then(...args) }
}

/** Copies a text and says how it went. */
export function useCopy() {
  const toast = useToast()
  return async (text: string) => {
    // Browsers offer the clipboard only to HTTPS and localhost, so not at the VPS's own address.
    try { await navigator.clipboard.writeText(text); toast('Copied') } catch { toast('Could not copy. Select the text and copy it yourself.', true) }
  }
}
