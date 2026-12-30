import { api } from '../lib.ts'
import { useAction } from '../ui/useAction.ts'

/** The address of a page outside the dashboard. The dashboard gives out a new one each time, because it opens only once. */
export const askAddress = async (path: string) => (await api<{ url: string }>(path, 'POST')).url

/** Opens such a page in a tab of its own. */
export function useOpenTab() {
  const { isPending, run } = useAction()
  const openTab = (path: string) => {
    // Opened before the address is known: a browser blocks a window that does not follow at once on a click.
    const tab = window.open('', '_blank')
    void run(async () => {
      if (!tab) throw new Error('The browser did not open a new tab')
      tab.opener = null
      try { tab.location.replace(await askAddress(path)) } catch (e) { tab.close(); throw e }
    })
  }
  return { isOpening: isPending, openTab }
}
