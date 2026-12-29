import { useState } from 'react'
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
