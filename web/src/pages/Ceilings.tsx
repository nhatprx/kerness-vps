import { num } from '../lib.ts'
import type { ProjectLimits, ProjectList } from '../types.ts'
import { Notice } from '../ui/Notice.tsx'

type Vps = ProjectList['capacity']

export const plus = (a: ProjectLimits, b: ProjectLimits): ProjectLimits => ({ cpu: a.cpu + b.cpu, memoryGB: a.memoryGB + b.memoryGB, diskGB: a.diskGB + b.diskGB })
const listOf = (parts: string[]) => parts.join(', ').replace(/, ([^,]*)$/, ' and $1')

/** What of the limits together is more than the VPS has, such as "6 CPU and 12 GB of RAM", or ''. */
export function overOf(sum: ProjectLimits, vps: Vps): string {
  return listOf([
    ...(sum.cpu > vps.cpu ? [`${num(sum.cpu)} CPU`] : []),
    ...(sum.memoryGB > vps.memoryGB ? [`${num(sum.memoryGB)} GB of RAM`] : []),
    ...(sum.diskGB > vps.diskGB ? [`${num(sum.diskGB)} GB of disk`] : []),
  ])
}

/** Says that limits keep nothing free, and what the VPS really has. Without `vps.cpu`, as for a developer, only the first. */
export function Ceilings({ what, sum, vps }: { what: string; sum: ProjectLimits; vps: Vps }) {
  const over = vps.cpu > 0 ? overOf(sum, vps) : ''
  return (
    <>
      <p>
        This is the most that {what} can use. Nothing is kept aside for it: RAM and disk that stay unused are free for others.
        {vps.cpu > 0 && ` The VPS has ${num(vps.cpu)} CPU, ${num(vps.memoryGB)} GB of RAM, and ${num(vps.diskGB)} GB of disk for instances, of which ${num(vps.diskFreeGB)} GB are free now.`}
      </p>
      {over && <Notice tone="info">With this, up to {over} are promised in all, which is more than the VPS has. That works as long as not everybody needs it at the same time.</Notice>}
    </>
  )
}
