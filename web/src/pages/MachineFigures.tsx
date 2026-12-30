import { bytes, num } from '../lib.ts'
import type { Machine } from '../types.ts'
import { Figures } from '../ui/Figures.tsx'
import { usage } from '../ui/usage.ts'

/** Why there is no temperature, by what the agent says about it. */
const reasons: Record<string, string> = {
  '': 'Not measured. The programs on the computer that runs the VPS need an update',
  off: 'Not measured. To turn it on, run “vps temperature on” on the computer that runs the VPS',
  failed: 'Could not be read. On the computer that runs the VPS, “vps temperature” says why',
  unsupported: 'Not measured. This kind of CPU is not supported',
  unknown: 'Not measured. The computer that runs the VPS does not report it',
}

/** How busy the host computer itself is right now. */
export function MachineFigures({ machine: { cpu, memTotal, memUsed, temperature, temperatureOf, noTemperature, disks }, isVPS = false }: { machine: Machine; isVPS?: boolean }) {
  return (
    <section className="flex shrink-0 flex-col gap-2">
      <h2 className="text-mini text-text-muted">{isVPS ? 'This PC' : 'Host computer that runs the VPS'}</h2>
      <Figures label="In use on the host computer" figures={[
        usage('CPU', cpu, isVPS ? 'Of the whole PC' : 'Including the VPS'),
        usage('RAM', (memUsed / memTotal) * 100, `${bytes(memUsed)} / ${bytes(memTotal)}`),
        temperature === null || temperatureOf !== 'cpu'
          ? { name: 'CPU temperature', value: '–', detail: reasons[noTemperature ?? ''] ?? reasons.unknown }
          : usage('CPU temperature', temperature, 'Measured inside the CPU', `${num(temperature)}°C`),
        ...disks.map(({ name, total, used }) => usage(`Disk ${name}`, (used / total) * 100, `${bytes(used, 0)} / ${bytes(total, 0)}`)),
      ]} />
    </section>
  )
}
