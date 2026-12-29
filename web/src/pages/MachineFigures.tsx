import { bytes, num } from '../lib.ts'
import type { Machine } from '../types.ts'
import { Figures } from '../ui/Figures.tsx'
import { usage } from '../ui/usage.ts'

/** How busy the Windows machine itself is right now. */
export function MachineFigures({ machine: { cpu, memTotal, memUsed, temperature, disks } }: { machine: Machine }) {
  return (
    <section className="flex shrink-0 flex-col gap-2">
      <h2 className="text-mini text-text-muted">Máy Windows đang chạy VPS</h2>
      <Figures label="Máy Windows đang dùng" figures={[
        usage('CPU', cpu, 'Cả máy, gồm phần của VPS'),
        usage('RAM', (memUsed / memTotal) * 100, `${bytes(memUsed)} / ${bytes(memTotal)}`),
        temperature === null
          ? { name: 'Nhiệt độ', value: '–', detail: 'Bo mạch chủ không báo cho Windows' }
          : usage('Nhiệt độ', temperature, 'Cảm biến trên bo mạch chủ', `${num(temperature)}°C`),
        ...disks.map(({ name, total, used }) => usage(`Ổ ${name}`, (used / total) * 100, `${bytes(used, 0)} / ${bytes(total, 0)}`)),
      ]} />
    </section>
  )
}
