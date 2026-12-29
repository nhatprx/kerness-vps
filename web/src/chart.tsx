import { useEffect, useRef, useState } from 'react'
import type { HistoryPoint, HistoryRange } from '../../server/types.ts'

export interface Series { key: Exclude<keyof HistoryPoint, 'ts'>; label: string; color: 'blue' | 'orange' }
interface Props { title: string; points: HistoryPoint[]; series: Series[]; range: HistoryRange; max?: number; format: (v: number) => string }

const H = 190, TOP = 10, BOTTOM = 24, LEFT = 62, RIGHT = 10

function niceMax(v: number): number {
  // Byte rates read best on 1024-based steps.
  let unit = 1
  while (v / unit >= 1024) unit *= 1024
  const n = Math.max(v / unit, 0.001)
  const mag = 10 ** Math.floor(Math.log10(n))
  return ([1, 2, 4, 5, 10].find(s => s * mag >= n) ?? 10) * mag * unit
}

export function LineChart({ title, points, series, range, max, format }: Props) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(480)
  const [hover, setHover] = useState<number | null>(null)
  useEffect(() => {
    const ro = new ResizeObserver(([e]) => setWidth(Math.max(240, e!.contentRect.width)))
    ro.observe(box.current!)
    return () => ro.disconnect()
  }, [])

  const top = max ?? niceMax(Math.max(1024, ...points.flatMap(p => series.map(s => p[s.key] ?? 0))))
  const x = (i: number) => LEFT + (points.length > 1 ? i / (points.length - 1) : 0) * (width - LEFT - RIGHT)
  const y = (v: number) => TOP + (1 - Math.min(v, top) / top) * (H - TOP - BOTTOM)
  const path = (s: Series) => {
    let d = '', pen = false
    points.forEach((p, i) => {
      const v = p[s.key]
      if (v === null) { pen = false; return }
      d += `${pen ? 'L' : 'M'}${x(i).toFixed(1)},${y(v).toFixed(1)}`
      pen = true
    })
    return d
  }
  const time = (ts: number, full = false) => new Date(ts).toLocaleString('vi-VN',
    range === '7d' && !full ? { day: '2-digit', month: '2-digit' } : { ...(range !== '1h' && full && { day: '2-digit', month: '2-digit' }), hour: '2-digit', minute: '2-digit' })
  const ticks = points.length > 1 ? [0, 1, 2, 3].map(k => Math.round((k / 3) * (points.length - 1))) : []
  const at = hover === null ? null : points[Math.min(hover, points.length - 1)] ?? null
  const move = (clientX: number) => {
    const r = box.current!.getBoundingClientRect()
    const i = Math.round(((clientX - r.left - LEFT) / (width - LEFT - RIGHT)) * (points.length - 1))
    setHover(Math.min(points.length - 1, Math.max(0, i)))
  }
  const empty = !points.some(p => series.some(s => p[s.key] !== null))

  return (
    <section className="chart">
      <header><h3>{title}</h3>
        {series.length > 1 && <ul className="legend">{series.map(s => <li key={s.key}><i className={`line ${s.color}`} />{s.label}</li>)}</ul>}</header>
      <div ref={box} className="plot" tabIndex={0} role="group" aria-label={`Biểu đồ ${title}. Dùng phím trái, phải để xem từng thời điểm.`}
        onPointerMove={e => move(e.clientX)} onPointerDown={e => move(e.clientX)} onPointerLeave={() => setHover(null)} onBlur={() => setHover(null)}
        onKeyDown={e => {
          const step = e.key === 'ArrowLeft' ? -1 : e.key === 'ArrowRight' ? 1 : 0
          if (step) { e.preventDefault(); setHover(h => Math.min(points.length - 1, Math.max(0, (h ?? points.length - 1) + step))) }
        }}>
        <svg width={width} height={H} aria-hidden="true">
          {[0, 0.25, 0.5, 0.75, 1].map(f => <g key={f}>
            <line className="grid" x1={LEFT} x2={width - RIGHT} y1={y(f * top)} y2={y(f * top)} />
            {f % 0.5 === 0 && <text x={LEFT - 8} y={y(f * top) + 4} textAnchor="end">{format(f * top)}</text>}
          </g>)}
          {ticks.map((i, k) => <text key={k} x={x(i)} y={H - 5} textAnchor={k === 0 ? 'start' : k === 3 ? 'end' : 'middle'}>{time(points[i]!.ts)}</text>)}
          {series.map(s => <path key={s.key} className={`series ${s.color}`} d={path(s)} />)}
          {at && <>
            <line className="cross" x1={x(points.indexOf(at))} x2={x(points.indexOf(at))} y1={TOP} y2={H - BOTTOM} />
            {series.map(s => at[s.key] !== null && <circle key={s.key} className={`dot ${s.color}`} r={4} cx={x(points.indexOf(at))} cy={y(at[s.key]!)} />)}
          </>}
        </svg>
        {empty && <p className="empty">Chưa có dữ liệu trong khoảng này</p>}
        {at && <div className="tip" aria-live="polite" style={x(points.indexOf(at)) > width / 2 ? { right: width - x(points.indexOf(at)) + 10 } : { left: x(points.indexOf(at)) + 10 }}>
          <small>{time(at.ts, true)}</small>
          {series.map(s => <div key={s.key}><i className={`line ${s.color}`} /><strong>{at[s.key] === null ? '–' : format(at[s.key]!)}</strong> {s.label}</div>)}
        </div>}
      </div>
    </section>
  )
}
