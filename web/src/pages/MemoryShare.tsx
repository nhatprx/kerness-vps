import { num } from '../lib.ts'
import type { HostConfig, HostStatus } from '../types.ts'

/** What the typed memory leads to: the memory of the host computer as one bar, and the same in words. */
export function MemoryShare({ config: { minGB, maxGB }, status }: { config: HostConfig; status: HostStatus }) {
  if (!(minGB >= 1 && maxGB >= minGB && maxGB <= status.limitMemoryGB)) return null
  const total = status.hostMemory / 1024 ** 3
  const parts = [
    { name: 'Always for the VPS', size: minGB, look: 'bg-series-1' },
    { name: 'For the VPS when it needs it, given back after', size: maxGB - minGB, look: 'bg-series-1/40' },
    { name: 'Always for the host computer', size: Math.max(0, total - maxGB), look: 'bg-text-faint' },
  ].filter(({ size }) => size > 0)
  return (
    <section className="flex flex-col gap-3 border-t border-line pt-4 text-mini">
      <h3 className="text-small text-text-secondary">How the RAM of the host computer will be shared</h3>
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
          ? `The VPS always holds exactly ${num(maxGB)} GB and gives nothing back.${status.fixedMemory ? '' : ' Set a lower minimum RAM, so that the host computer can get back what is not used.'}`
          : `When the VPS uses little, the spare RAM goes back to the host computer. When it needs more, it takes more by itself, up to ${num(maxGB)} GB.`}
      </p>
    </section>
  )
}
