import { DatabaseSync } from 'node:sqlite'
import type { EventRow, HistoryPoint, HistoryRange, Settings } from './types.ts'

const RANGES: Record<HistoryRange, { span: number; bucket: number }> = {
  '1h': { span: 3_600_000, bucket: 30_000 },
  '24h': { span: 86_400_000, bucket: 600_000 },
  '7d': { span: 604_800_000, bucket: 3_600_000 },
}
const DEFAULTS: Settings = { cpuPercent: 90, memPercent: 90, diskPercent: 85, sustainMinutes: 5, telegramChatId: '', sites: [] }
type Num = number | null

export class Db {
  private db: DatabaseSync

  constructor(path: string) {
    this.db = new DatabaseSync(path)
    this.db.exec(`
      PRAGMA journal_mode = WAL;
      CREATE TABLE IF NOT EXISTS metrics (ts INTEGER PRIMARY KEY, cpu REAL, mem REAL, disk REAL, rx REAL, tx REAL, host_cpu REAL, host_mem REAL);
      CREATE TABLE IF NOT EXISTS events (id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, kind TEXT NOT NULL, message TEXT NOT NULL, ok INTEGER NOT NULL);
      CREATE TABLE IF NOT EXISTS kv (key TEXT PRIMARY KEY, value TEXT NOT NULL);
    `)
  }

  addMetrics(p: HistoryPoint): void {
    this.db.prepare('INSERT OR REPLACE INTO metrics VALUES (?,?,?,?,?,?,?,?)')
      .run(p.ts, p.cpu, p.mem, p.disk, p.rx, p.tx, p.hostCpu, p.hostMem)
  }

  history(range: HistoryRange, now = Date.now()): HistoryPoint[] {
    const { span, bucket } = RANGES[range]
    const rows = this.db.prepare(`
      SELECT (ts / ${bucket}) * ${bucket} AS t, AVG(cpu) cpu, AVG(mem) mem, AVG(disk) disk, AVG(rx) rx, AVG(tx) tx, AVG(host_cpu) hostCpu, AVG(host_mem) hostMem
      FROM metrics WHERE ts >= ? GROUP BY t ORDER BY t`).all(now - span)
    const byTime = new Map(rows.map(r => [r.t as number, r]))
    // Emit empty buckets as nulls so the charts show downtime as a gap.
    const out: HistoryPoint[] = []
    for (let t = Math.floor((now - span) / bucket) * bucket; t <= now - bucket; t += bucket) {
      const r = byTime.get(t)
      out.push({
        ts: t, cpu: (r?.cpu ?? null) as Num, mem: (r?.mem ?? null) as Num, disk: (r?.disk ?? null) as Num,
        rx: (r?.rx ?? null) as Num, tx: (r?.tx ?? null) as Num, hostCpu: (r?.hostCpu ?? null) as Num, hostMem: (r?.hostMem ?? null) as Num,
      })
    }
    return out
  }

  addEvent(kind: EventRow['kind'], message: string, ok: boolean): EventRow {
    const ts = Date.now()
    const { lastInsertRowid } = this.db.prepare('INSERT INTO events (ts, kind, message, ok) VALUES (?,?,?,?)').run(ts, kind, message, ok ? 1 : 0)
    return { id: Number(lastInsertRowid), ts, kind, message, ok }
  }

  events(limit = 200): EventRow[] {
    return this.db.prepare('SELECT * FROM events ORDER BY id DESC LIMIT ?').all(limit)
      .map(r => ({ id: r.id as number, ts: r.ts as number, kind: r.kind as EventRow['kind'], message: r.message as string, ok: !!r.ok }))
  }

  prune(now = Date.now()): void {
    this.db.prepare('DELETE FROM metrics WHERE ts < ?').run(now - 8 * 86_400_000)
    this.db.prepare('DELETE FROM events WHERE ts < ?').run(now - 90 * 86_400_000)
  }

  get(key: string): string | null {
    return (this.db.prepare('SELECT value FROM kv WHERE key = ?').get(key)?.value as string | undefined) ?? null
  }
  set(key: string, value: string | null): void {
    if (value === null) this.db.prepare('DELETE FROM kv WHERE key = ?').run(key)
    else this.db.prepare('INSERT OR REPLACE INTO kv VALUES (?,?)').run(key, value)
  }

  settings(): Settings { return { ...DEFAULTS, ...JSON.parse(this.get('settings') ?? '{}') } }
  saveSettings(s: Settings): void { this.set('settings', JSON.stringify(s)) }
  close(): void { this.db.close() }
}
