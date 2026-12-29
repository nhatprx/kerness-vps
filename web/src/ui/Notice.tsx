import { CircleAlert, Info, TriangleAlert } from 'lucide-react'
import type { ReactNode } from 'react'

const looks = {
  info: { Icon: Info, box: 'border-info-line bg-info-soft', mark: 'text-info-mark' },
  warning: { Icon: TriangleAlert, box: 'border-warning-line bg-warning-soft', mark: 'text-warning-mark' },
  danger: { Icon: CircleAlert, box: 'border-danger-line bg-danger-soft', mark: 'text-danger-mark' },
}

/** Something about the whole page that stays true until it is dealt with. What passes is a toast. */
export function Notice({ tone, children }: { tone: keyof typeof looks; children: ReactNode }) {
  const { Icon, box, mark } = looks[tone]
  return (
    <div role="status" className={`flex shrink-0 gap-2.5 rounded-frame border px-4 py-2.5 text-mini text-text ${box}`}>
      <Icon aria-hidden size={16} className={`mt-0.5 shrink-0 ${mark}`} />
      <p className="min-w-0 wrap-anywhere">{children}</p>
    </div>
  )
}

/** In place of a page that has nothing to show yet. */
export const Loading = ({ error }: { error: string | null }) =>
  error ? <Notice tone="danger">{error}</Notice> : <p className="text-mini text-text-muted">Đang tải…</p>
