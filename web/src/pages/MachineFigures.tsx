import { bytes, num } from '../lib.ts'
import type { Machine } from '../types.ts'
import { Figures } from '../ui/Figures.tsx'
import { usage } from '../ui/usage.ts'

/** How busy the Windows machine itself is right now. */
export function MachineFigures({ machine: { cpu, memTotal, memUsed, temperature, disks } }: { machine: Machine }) {
  return (
    <section className="flex shrink-0 flex-col gap-2">
      <h2 className="text-mini text-text-muted">Windows computer that runs the VPS</h2>
      <Figures label="In use on the Windows computer" figures={[
        usage('CPU', cpu, 'Including the VPS'),
        usage('RAM', (memUsed / memTotal) * 100, `${bytes(memUsed)} / ${bytes(memTotal)}`),
        temperature === null
          ? { name: 'Temperature', value: '–', detail: 'Not reported by the mainboard' }
          : usage('Temperature', temperature, 'Sensor on the mainboard', `${num(temperature)}°C`),
        ...disks.map(({ name, total, used }) => usage(`Disk ${name}`, (used / total) * 100, `${bytes(used, 0)} / ${bytes(total, 0)}`)),
      ]} />
    </section>
  )
}
