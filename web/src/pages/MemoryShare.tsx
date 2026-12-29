import { num } from '../lib.ts'
import type { HostConfig, HostStatus } from '../types.ts'

/** What the typed memory leads to: the memory of the Windows machine as one bar, and the same in words. */
export function MemoryShare({ config: { minGB, maxGB }, status }: { config: HostConfig; status: HostStatus }) {
  if (!(minGB >= 1 && maxGB >= minGB && maxGB <= status.limitMemoryGB)) return null
  const total = status.hostMemory / 1024 ** 3
  const parts = [
    { name: 'VPS luôn có', size: minGB, look: 'bg-series-1' },
    { name: 'VPS lấy khi cần, trả khi thôi dùng', size: maxGB - minGB, look: 'bg-series-1/40' },
    { name: 'Luôn dành cho Windows', size: Math.max(0, total - maxGB), look: 'bg-text-faint' },
  ].filter(({ size }) => size > 0)
  return (
    <section className="flex flex-col gap-3 border-t border-line pt-4 text-mini">
      <h3 className="text-small text-text-secondary">RAM của máy Windows sẽ được chia thế nào</h3>
      <div aria-hidden className="flex h-3 gap-0.5 overflow-hidden rounded-full">
        {parts.map(({ name, size, look }) => <div key={name} className={look} style={{ width: `${(size / total) * 100}%` }} />)}
      </div>
      <ul className="flex flex-wrap gap-x-6 gap-y-1.5">
        {parts.map(({ name, size, look }) => (
          <li key={name} className="flex items-center gap-2 text-text-muted">
            <span aria-hidden className={`size-2.5 rounded-check ${look}`} />{name}<span className="text-text tabular-nums">{num(size, 1)} GB</span>
          </li>
        ))}
      </ul>
      <p className="text-text-secondary">
        {minGB === maxGB
          ? `VPS luôn giữ đúng ${num(maxGB)} GB và không trả lại. Đặt RAM tối thiểu thấp hơn để Windows lấy lại được phần không dùng.`
          : `Khi VPS dùng ít, RAM thừa tự trả về Windows. Khi cần nhiều hơn, VPS tự lấy thêm, đến ${num(maxGB)} GB.`}
      </p>
    </section>
  )
}
