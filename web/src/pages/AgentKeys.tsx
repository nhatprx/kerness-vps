import { useState } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { AgentKey, FunctionList, Me, ProjectList, Site } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { Checkbox } from '../ui/Checkbox.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useCopy, useWhileShown } from '../ui/useAction.ts'
import { CopyForAgent } from './CopyForAgent.tsx'

interface Made { name: string; secret: string }

const LIVES = [7, 30, 90]
const reachOf = ({ all, projects }: AgentKey) => (all ? 'All that you manage' : projects.length > 0 ? projects.join(', ') : 'None yet')
const extrasOf = ({ mayCreate, mayReadGitHub }: AgentKey) =>
  [mayCreate && 'makes new ones', mayReadGitHub && 'reads your private repositories'].filter(Boolean).join(', ')

/** The keys with which AI coding agents deploy for a person. Everybody has their own, and sees only those. */
export function AgentKeys({ me }: { me: Me }) {
  const { data, error, reload } = usePoll<AgentKey[]>('/keys', 10_000)
  const [isAdding, setIsAdding] = useState(false)
  const [made, setMade] = useState<Made | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const toast = useToast()
  const askDelete = ({ id, name }: AgentKey) => setConfirmation({
    title: `Delete the key ${name}?`, button: 'Delete', isDanger: true, text: 'It stops working right away. What was deployed with it goes on.',
    action: async () => { await api(`/keys/${id}`, 'DELETE'); toast(`Deleted ${name}`); await reload() },
  })
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">With a key, an AI coding agent such as Claude Code or Cursor deploys your repositories to your instances. It cannot publish or delete anything. Give each agent a key of its own.</p>
        <div className="flex flex-wrap gap-2">
          <CopyForAgent />
          <Button look="primary" onClick={() => setIsAdding(true)}>Add key</Button>
        </div>
      </div>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="Keys for agents" items={data} idOf={({ id }) => id} nameOf={({ name }) => name} empty="No keys yet."
        actionsOf={key => [{ name: 'Delete', onSelect: () => askDelete(key) }]}
        columns={[
          { name: 'Key', show: ({ name }) => name },
          { name: 'Instances', width: 'w-2/5', show: key => <TwoLines main={reachOf(key)} sub={extrasOf(key)} /> },
          { name: 'Last used', width: 'w-40', isNumber: true, show: ({ usedAt }) => (usedAt ? dateTime(usedAt) : 'Never') },
          { name: 'Works until', width: 'w-40', isNumber: true, show: ({ until }) => dateTime(until) },
        ]} />}
      {isAdding && <AddKey me={me} onClose={() => setIsAdding(false)} onMade={one => { setMade(one); void reload() }} />}
      {made && <NewKey {...made} onClose={() => setMade(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

function AddKey({ me, onClose, onMade }: { me: Me; onClose: () => void; onMade: (made: Made) => void }) {
  const { data: list } = usePoll<ProjectList>('/projects', 10_000)
  const { data: sites } = usePoll<Site[]>('/sites', 10_000)
  const { data: functions } = usePoll<FunctionList>('/functions', 10_000)
  const canCreate = me.isOwner || (me.limits?.projects ?? 0) > 0 || (functions?.limits?.count ?? 0) > 0
  const [name, setName] = useState('')
  const [days, setDays] = useState('30')
  const [isForAll, setIsForAll] = useState(true)
  const [chosen, setChosen] = useState<string[]>([])
  const [mayCreate, setMayCreate] = useState(true)
  const [mayReadGitHub, setMayReadGitHub] = useState(false)
  const [password, setPassword] = useState('')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  // The owner may do everything, but their agents stay away from what belongs to others.
  const names = [
    ...(list?.projects ?? []).filter(one => (me.isOwner ? one.owner === me.name : me.rights[one.name] === 'manage')),
    ...(sites ?? []).filter(one => (me.isOwner ? one.owner === me.name : one.canManage)),
    ...(functions?.functions ?? []).filter(one => !me.isOwner || one.owner === me.name),
  ].map(one => one.name)
  const add = () => run(async () => {
    const { key } = await api<{ key: string }>('/keys', 'POST', { name: name.trim(), days: Number(days), all: isForAll, projects: isForAll ? [] : chosen, mayCreate: mayCreate && canCreate, mayReadGitHub, password })
    onMade({ name: name.trim(), secret: key })
    close()
  })
  const toggle = (one: string, isOn: boolean) => setChosen(old => (isOn ? [...old, one] : old.filter(other => other !== one)))
  return (
    <Modal title="Add key" submitLabel="Add" isPending={isPending || (!isForAll && chosen.length === 0 && !(mayCreate && canCreate))} onSubmit={add} onClose={onClose}>
      <LabelledField label="Name" hint="For which agent, and on which computer" placeholder="claude-laptop" required maxLength={30} pattern="[A-Za-z0-9][A-Za-z0-9 ._\-]*"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
      <LabelledSelect label="Works for" options={LIVES.map(n => ({ value: String(n), name: `${n} days` }))} value={days} onChange={setDays} />
      <LabelledSelect label="Instances" options={[{ value: 'all', name: 'All that I manage, also later ones' }, { value: 'some', name: 'Only those I choose' }]}
        value={isForAll ? 'all' : 'some'} onChange={value => setIsForAll(value === 'all')} />
      {!isForAll && <fieldset className="flex flex-col gap-2"><legend className="sr-only">Those of this key</legend>
        {names.length === 0 && <p>There are none yet.</p>}
        {names.map(one => <Checkbox key={one} isChecked={chosen.includes(one)} onChange={isOn => toggle(one, isOn)}>{one}</Checkbox>)}
      </fieldset>}
      <p>The agent can change the code of these instances. That code can read their variables, such as passwords, so the agent can too.</p>
      {canCreate && <Checkbox isChecked={mayCreate} onChange={setMayCreate}>It can make new ones{me.isOwner ? '' : ', within your limits'}</Checkbox>}
      <Checkbox isChecked={mayReadGitHub} onChange={setMayReadGitHub}>It can use every private repository that you have connected on the page GitHub</Checkbox>
      <LabelledField label="Your password" type="password" required autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} />
    </Modal>
  )
}

const code = 'rounded-control border border-line bg-page p-3 font-mono text-text wrap-anywhere'

/** The only time that the key can be seen. */
function NewKey({ name, secret, onClose }: Made & { onClose: () => void }) {
  const copy = useCopy()
  return (
    <Modal title={`Key ${name}`} size="medium" onClose={onClose} footer={<><CopyForAgent /><Button look="primary" onClick={() => copy(secret)}>Copy key</Button></>}>
      <p className={code}>{secret}</p>
      <Notice tone="warning">It is shown only once. Never put it into a repository or a chat: whoever has it can run programs in your instances.</Notice>
      <p>Your agent reads it from the environment variable KERNESS_KEY. In the terminal where you start the agent (Linux, macOS or Git Bash), enter this line, paste the key and press Enter:</p>
      <p className={code}>read -rs KERNESS_KEY; export KERNESS_KEY</p>
      <p>Then start the agent there, and give it the text of <em>Copy for your agent</em>.{location.hostname === 'localhost' && ' This address only works for agents on this computer.'}</p>
    </Modal>
  )
}
