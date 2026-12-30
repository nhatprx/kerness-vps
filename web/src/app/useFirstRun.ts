import { useEffect, useState } from 'react'
import { api } from '../lib.ts'
import type { Addresses, Me } from '../types.ts'
import { useAction } from '../ui/useAction.ts'

/** Whether to show the first run. null while that is asked: the pages wait, because one of them would take the answer of Cloudflare out of the address. */
export function useFirstRun({ isOwner, door }: Me) {
  const canShow = isOwner && !door
  const [isShown, setIsShown] = useState<boolean | null>(canShow ? null : false)
  const { run } = useAction()
  useEffect(() => { if (canShow) api<Addresses>('/addresses').then(({ isNew }) => setIsShown(isNew === true), () => setIsShown(false)) }, [canShow])
  // The VPS knows it first: whoever reloads the page right after closing would get it again. If that fails, it closes all the same.
  const close = () => { void run(() => api('/addresses/seen', 'POST')).finally(() => setIsShown(false)) }
  return { isShown, close }
}
