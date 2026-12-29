import { useEffect, useState, type ReactNode } from 'react'
import { api } from '../lib.ts'
import type { Settings, SettingsView } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { SettingRow } from '../ui/SettingRow.tsx'
import { useAction } from '../ui/useAction.ts'

const LIMITS = [
  { key: 'cpuPercent', label: 'CPU vượt', unit: '%', min: 10, max: 100 },
  { key: 'memPercent', label: 'RAM vượt', unit: '%', min: 10, max: 100 },
  { key: 'diskPercent', label: 'Ổ đĩa vượt', unit: '%', min: 10, max: 100 },
  { key: 'sustainMinutes', label: 'CPU, RAM cao kéo dài', unit: 'phút', min: 1, max: 60, hint: 'Cao trong chốc lát là bình thường nên không báo.' },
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

export function SettingsPage() {
  const [draft, setDraft] = useState<Draft | null>(null)
  const [hasToken, setHasToken] = useState(false)
  const [token, setToken] = useState('')
  const [error, setError] = useState<string | null>(null)
  const { isPending, run } = useAction()
  const apply = (view: SettingsView) => { setDraft(draftOf(view)); setHasToken(view.hasTelegramToken); setToken('') }
  useEffect(() => { api<SettingsView>('/settings').then(apply, (e: Error) => setError(e.message)) }, [])
  if (!draft) return <Loading error={error} />

  const change = (part: Partial<Draft>) => setDraft({ ...draft, ...part })
  // Without `telegramToken` the server keeps the stored one, and null removes it.
  const save = (telegramToken?: string | null) => run(async () => apply(await api<SettingsView>('/settings', 'PUT', { ...settingsOf(draft), telegramToken })))
  return (
    <form onSubmit={e => { e.preventDefault(); void save(token.trim() || undefined) }}>
      <Panel title="Cảnh báo" bodyClass="grid lg:grid-cols-3 max-lg:divide-y max-lg:divide-line lg:divide-x lg:divide-line"
        footer={<Button type="submit" look="primary" disabled={isPending} className="min-w-20">Lưu</Button>}>
        <Section title="Khi nào thì báo">
          {LIMITS.map(({ key, ...row }) => <SettingRow key={key} {...row} type="number" required value={draft[key]} onChange={value => change({ [key]: value })} />)}
        </Section>
        <Section title="Web cần theo dõi">
          <LabelledField label="Mỗi dòng một địa chỉ" hint="Bạn được báo khi một web không truy cập được." rows={7} spellCheck={false} placeholder="https://" value={draft.sites} onChange={e => change({ sites: e.target.value })} />
        </Section>
        <Section title="Báo qua Telegram">
          <LabelledField label="Bot token" type="password" autoComplete="off" hint="Lấy từ @BotFather trong Telegram." placeholder={hasToken ? 'Đã lưu, nhập để thay' : ''} value={token} onChange={e => setToken(e.target.value)} />
          <LabelledField label="Chat ID" value={draft.telegramChatId} onChange={e => change({ telegramChatId: e.target.value })} />
          {hasToken && <div className="flex flex-wrap gap-2">
            <Button disabled={isPending} onClick={() => run(() => api('/settings/telegram-test', 'POST'), 'Đã gửi tin nhắn thử')}>Gửi tin nhắn thử</Button>
            <Button disabled={isPending} onClick={() => save(null)}>Xóa token</Button>
          </div>}
        </Section>
      </Panel>
    </form>
  )
}

const Section = ({ title, children }: { title: string; children: ReactNode }) => (
  <section className="flex min-w-0 flex-col gap-3 p-4"><h3 className="text-small text-text-secondary">{title}</h3>{children}</section>
)
