import { useEffect, useState, type ReactNode } from 'react'
import { api } from '../lib.ts'
import type { Machine, Settings, SettingsView } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { SettingRow } from '../ui/SettingRow.tsx'
import { TabLinks } from '../ui/TabLinks.tsx'
import { useAction } from '../ui/useAction.ts'
import { UpdatePanel } from './UpdatePanel.tsx'
import { VpsResources } from './VpsResources.tsx'

const LIMITS = [
  { key: 'cpuPercent', label: 'CPU above', unit: '%', min: 10, max: 100 },
  { key: 'memPercent', label: 'RAM above', unit: '%', min: 10, max: 100 },
  { key: 'diskPercent', label: 'Disk above', unit: '%', min: 10, max: 100 },
  { key: 'sustainMinutes', label: 'CPU, RAM high for', unit: 'min', min: 1, max: 60, hint: 'A short peak is normal, so it gives no alert.' },
] as const

type Draft = Record<(typeof LIMITS)[number]['key'], string> & { telegramChatId: string; sites: string }
const draftOf = (s: Settings): Draft => ({
  cpuPercent: String(s.cpuPercent), memPercent: String(s.memPercent), diskPercent: String(s.diskPercent), sustainMinutes: String(s.sustainMinutes),
  telegramChatId: s.telegramChatId, sites: s.sites.join('\n'),
})
const settingsOf = (d: Draft): Settings => ({
  cpuPercent: Number(d.cpuPercent), memPercent: Number(d.memPercent), diskPercent: Number(d.diskPercent), sustainMinutes: Number(d.sustainMinutes),
  telegramChatId: d.telegramChatId.trim(), sites: d.sites.split('\n').map(site => site.trim()).filter(Boolean),
})

const TABS = [{ id: 'general', name: 'Updates and alerts' }, { id: 'resources', name: 'VPS resources' }] as const

/** `machine` is the computer that runs the VPS, while it is connected. */
export function SettingsPage({ tab: wanted, machine }: { tab: string; machine: Machine | null }) {
  const tab = wanted === 'resources' ? wanted : 'general'
  return (
    <>
      <TabLinks label="Parts of Settings" tabs={[...TABS]} active={tab} hrefOf={id => (id === 'general' ? '#settings' : `#settings/${id}`)} />
      {tab === 'resources' ? <VpsResources machine={machine} /> : <><UpdatePanel /><AlertSettings /></>}
    </>
  )
}

function AlertSettings() {
  const [draft, setDraft] = useState<Draft | null>(null)
  const [stored, setStored] = useState<SettingsView | null>(null)
  const [token, setToken] = useState('')
  const [error, setError] = useState<string | null>(null)
  const { isPending, run } = useAction()
  const apply = (view: SettingsView) => { setDraft(draftOf(view)); setStored(view); setToken('') }
  useEffect(() => { api<SettingsView>('/settings').then(apply, (e: Error) => setError(e.message)) }, [])
  if (!draft || !stored) return <Loading error={error} />

  const change = (part: Partial<Draft>) => setDraft({ ...draft, ...part })
  const { hasTelegramToken: hasToken, ...settings } = stored
  // Without `telegramToken` the server keeps the stored one, and null removes it.
  const save = (telegramToken?: string) => run(async () => apply(await api<SettingsView>('/settings', 'PUT', { ...settingsOf(draft), telegramToken })))
  // Saves nothing of what is typed, and leaves it there.
  const deleteToken = () => run(async () => setStored(await api<SettingsView>('/settings', 'PUT', { ...settings, telegramToken: null })))
  return (
    <form onSubmit={e => { e.preventDefault(); void save(token.trim() || undefined) }}>
      <Panel title="Alerts" bodyClass="grid lg:grid-cols-3 max-lg:divide-y max-lg:divide-line lg:divide-x lg:divide-line"
        footer={<Button type="submit" look="primary" disabled={isPending} className="min-w-20">Save</Button>}>
        <Section title="When to alert">
          {LIMITS.map(({ key, ...row }) => <SettingRow key={key} {...row} type="number" required value={draft[key]} onChange={value => change({ [key]: value })} />)}
        </Section>
        <Section title="Websites to watch">
          <LabelledField label="One address per line" hint="You get an alert when a website cannot be reached." rows={7} spellCheck={false} placeholder="https://" value={draft.sites} onChange={e => change({ sites: e.target.value })} />
        </Section>
        <Section title="Alerts by Telegram">
          <LabelledField label="Bot token" type="password" autoComplete="off" hint="Get it from @BotFather in Telegram." placeholder={hasToken ? 'Saved. Type to replace it' : ''} value={token} onChange={e => setToken(e.target.value)} />
          <LabelledField label="Chat ID" value={draft.telegramChatId} onChange={e => change({ telegramChatId: e.target.value })} />
          {hasToken && <div className="flex flex-wrap gap-2">
            <Button disabled={isPending} onClick={() => run(() => api('/settings/telegram-test', 'POST'), 'Test message sent')}>Send test message</Button>
            <Button disabled={isPending} onClick={deleteToken}>Delete token</Button>
          </div>}
        </Section>
      </Panel>
    </form>
  )
}

const Section = ({ title, children }: { title: string; children: ReactNode }) => (
  <section className="flex min-w-0 flex-col gap-3 p-4"><h3 className="text-small text-text-secondary">{title}</h3>{children}</section>
)
