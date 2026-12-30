import { useEffect, useState } from 'react'
import { api, recall, remember, usePoll } from '../lib.ts'
import type { BackupState, PoolState } from '../types.ts'

const SHOWN = 'pool-in-menu'

/** Whether this version comes with Agent Pool, and whether its page is in the menu. */
export function usePool() {
  // Only an update can change that, and it loads the page again. Asked more than once, because the first answer can get lost.
  const { data: pool, error } = usePoll<PoolState>('/pool', 60_000)
  const isMissing = pool?.condition === 'missing'
  /** An earlier version had it, and its accounts are still there. Only the list of backups knows that. null while it is asked. */
  const [hasAccounts, setHasAccounts] = useState<boolean | null>(null)
  useEffect(() => {
    if (!isMissing) return
    let stop = false
    api<BackupState>('/backups').then(({ items }) => { if (!stop) setHasAccounts(items.some(({ kind, name, exists }) => kind === 'folder' && name === 'pool' && exists)) }, () => {})
    return () => { stop = true }
  }, [pool, isMissing])

  // Without it there is still a domain or an account to remove, and that works only on the page.
  const isShown = !pool ? null : !isMissing || pool.domain !== '' || hasAccounts
  useEffect(() => { if (isShown !== null) remember(SHOWN, isShown ? 'yes' : null) }, [isShown])
  // Until the answer is there it is as it was the last time, so that the menu does not jump at each load.
  return { hasPool: !!pool && !isMissing, isInMenu: isShown ?? (recall(SHOWN) !== null || (!pool && error !== null)) }
}
