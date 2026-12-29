import { useState } from 'react'
import { api, bytes, num, usePoll } from '../lib.ts'
import type { DomainState, Project, ProjectLimits, ProjectList, Verb } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures, Meter, toneOf } from '../ui/Figures.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'
import { DomainLink, DomainsModal } from './ProjectDomains.tsx'
import { LimitsModal, NewProjectModal } from './ProjectForms.tsx'

const STATES = {
  running: { tone: 'success', text: 'Đang chạy' },
  stopped: { tone: 'neutral', text: 'Đã dừng' },
  other: { tone: 'warning', text: 'Không rõ' },
} as const

export function ProjectsPage() {
  const { data, error, reload } = usePoll<ProjectList>('/projects', 5000)
  const { data: web, error: webError, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const { run } = useAction()
  const [isCreating, setIsCreating] = useState(false)
  const [changing, setChanging] = useState<Project | null>(null)
  const [publishing, setPublishing] = useState<string | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  if (!data) return <Loading error={error} />

  /** Does not wait: the work can take minutes, and the list shows it as `busy`. */
  const start = (path: string, method: string, body: unknown) => {
    void run(() => api(path, method, body)).then(reload)
    // The server has marked the project as busy by then.
    setTimeout(reload, 500)
  }
  const setState = (name: string, verb: Verb) => start(`/projects/${name}/state`, 'POST', { verb })
  const ask = (rest: Omit<Confirmation, 'action'>, action: () => void) => setConfirmation({ ...rest, action: async () => action() })

  const actionsOf = (project: Project): Action[] => {
    const { name, state, busy } = project
    if (busy) return []
    const limits = { name: 'Đổi tài nguyên', onSelect: () => setChanging(project) }
    const domains = { name: 'Domains', onSelect: () => setPublishing(name) }
    const remove = { name: 'Xóa', onSelect: () => ask({
      title: `Xóa project ${name}?`, button: 'Xóa', isDanger: true, typeName: name,
      text: 'Máy Linux này và toàn bộ dữ liệu bên trong sẽ mất hẳn, không lấy lại được.',
    }, () => start(`/projects/${name}`, 'DELETE', { confirm: name })) }
    if (state === 'stopped') return [limits, domains, { name: 'Chạy', onSelect: () => setState(name, 'start') }, remove]
    return [
      ...(state === 'running' ? [{ name: 'Terminal', onSelect: () => { location.hash = `terminal/${name}` } }] : []),
      limits,
      domains,
      { name: 'Khởi động lại', onSelect: () => ask({ title: `Khởi động lại ${name}?`, text: 'Mọi app trong project này sẽ gián đoạn trong giây lát.', button: 'Khởi động lại' }, () => setState(name, 'restart')) },
      { name: 'Dừng', onSelect: () => ask({ title: `Dừng ${name}?`, text: 'Mọi app trong project này sẽ ngừng cho tới khi bạn chạy lại. Dữ liệu vẫn còn.', button: 'Dừng' }, () => setState(name, 'stop')) },
      remove,
    ]
  }
  const lost = web?.domains.filter(({ project }) => !data.projects.some(({ name }) => name === project)) ?? []
  const create = <Button look="primary" onClick={() => setIsCreating(true)}>Tạo project</Button>
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">Mỗi project là một máy Linux nhỏ riêng, có CPU, RAM, ổ đĩa và mạng của nó, và không với tới được project khác.</p>
        {data.projects.length > 0 && create}
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      {(web?.error ?? webError) && <Notice tone="warning">Domains: {web?.error ?? webError}</Notice>}
      {lost.map(({ name, project }) => (
        <Notice key={name} tone="warning">
          {name} leads to the project {project}, which does not exist any more.{' '}
          <button type="button" className="underline underline-offset-2" onClick={() => run(() => api(`/domains/${name}`, 'DELETE')).then(reloadWeb)}>Remove this domain</button>
        </Notice>
      ))}
      <Promised data={data} />
      <Table label="Project" items={data.projects} idOf={({ name }) => name} nameOf={({ name }) => name} actionsOf={actionsOf}
        empty={<div className="flex flex-col items-center gap-3">
          <p className="text-small text-text">Chưa có project nào</p>
          <p className="max-w-110">Tạo một project cho mỗi app để chúng không ảnh hưởng nhau. Một project hỏng thì các project khác vẫn chạy.</p>
          {create}
        </div>}
        columns={[
          { name: 'Project', show: ({ name, image }) => <TwoLines main={name} sub={data.images.find(({ id }) => id === image)?.label ?? image} /> },
          { name: 'Trạng thái', width: 'w-44', show: ({ state, busy }) => <Status tone={busy ? 'info' : STATES[state].tone}>{busy ? `${busy}…` : STATES[state].text}</Status> },
          { name: 'Domains', width: 'w-44', show: ({ name }) => {
            const mine = web?.domains.filter(({ project }) => project === name) ?? []
            return mine.length > 0 ? <div className="flex min-w-0 flex-col">{mine.map(domain => <DomainLink key={domain.name} domain={domain} />)}</div> : '–'
          } },
          { name: 'CPU', width: 'w-34', show: ({ limits, usage }) => <Share label="CPU" percent={usage?.cpu} text={usage ? `${num(usage.cpu)}% của ${limits.cpu} CPU` : `${limits.cpu} CPU`} /> },
          { name: 'RAM', width: 'w-34', show: ({ limits, usage }) => <Size label="RAM" used={usage?.memory} limitGB={limits.memoryGB} /> },
          { name: 'Ổ đĩa', width: 'w-34', show: ({ limits, usage }) => <Size label="Ổ đĩa" used={usage?.disk} limitGB={limits.diskGB} /> },
          { name: 'Địa chỉ IP', width: 'w-32', show: ({ ip }) => ip ?? '–' },
        ]} />
      {isCreating && <NewProjectModal list={data} onClose={() => setIsCreating(false)} onCreate={project => { setIsCreating(false); start('/projects', 'POST', project) }} />}
      {changing && <LimitsModal project={changing} capacity={data.capacity} onClose={() => setChanging(null)} onSaved={reload} />}
      {publishing && web && <DomainsModal project={publishing} state={web} onChanged={reloadWeb} onClose={() => setPublishing(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

/** What a project uses of its own limit. Only the limit while it is not running. */
function Share({ label, percent, text }: { label: string; percent: number | undefined; text: string }) {
  return (
    <div className="flex flex-col gap-1 tabular-nums @max-3xl:w-34">
      <span>{text}</span>
      {percent !== undefined && <Meter label={label} percent={percent} tone={toneOf(percent)} />}
    </div>
  )
}

function Size({ label, used, limitGB }: { label: string; used: number | null | undefined; limitGB: number }) {
  const limit = limitGB * 1024 ** 3
  return used == null ? <Share label={label} percent={undefined} text={`${limitGB} GB`} />
    : <Share label={label} percent={(used / limit) * 100} text={`${used < 1024 ** 3 ? bytes(used, 0) : num(used / 1024 ** 3, 1)} / ${limitGB} GB`} />
}

/** How much has been promised to all projects together. */
function Promised({ data: { projects, capacity } }: { data: ProjectList }) {
  const sum = (key: keyof ProjectLimits) => projects.reduce((total, { limits }) => total + limits[key], 0)
  const isOver = (key: keyof ProjectLimits) => sum(key) > capacity[key]
  const figure = (name: string, key: keyof ProjectLimits, unit: string, detail: string) => {
    return {
      name, detail, percent: (sum(key) / capacity[key]) * 100, value: `${num(sum(key))} / ${num(capacity[key])} ${unit}`,
      ...(isOver(key) && { note: { tone: key === 'diskGB' ? 'warning' as const : 'info' as const, text: 'Nhiều hơn đang có' } }),
    }
  }
  const notes = [
    (isOver('cpu') || isOver('memoryGB')) && 'Chia nhiều hơn CPU, RAM đang có vẫn được vì các project dùng chung; chúng chỉ chậm lại hoặc thiếu RAM khi cùng chạy nặng.',
    isOver('diskGB') && 'Ổ đĩa đã chia nhiều hơn phần đang có: khi hết chỗ trống thật, không project nào ghi thêm được dữ liệu.',
  ].filter(Boolean)
  return (
    <>
      <Figures label="Tài nguyên đã chia cho project" figures={[
        figure('CPU đã chia', 'cpu', 'CPU', `Cho ${projects.length} project`),
        figure('RAM đã chia', 'memoryGB', 'GB', 'Project chỉ chiếm phần nó thật sự dùng'),
        figure('Ổ đĩa đã chia', 'diskGB', 'GB', `Còn trống thật ${num(capacity.diskFreeGB)} GB`),
      ]} />
      {notes.length > 0 && <Notice tone={isOver('diskGB') ? 'warning' : 'info'}>{notes.join(' ')}</Notice>}
    </>
  )
}
