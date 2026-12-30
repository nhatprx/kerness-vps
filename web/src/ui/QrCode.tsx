import { useMemo } from 'react'
import { qrCode } from './qr.ts'

/** Always black on white with a white edge, because many cameras read nothing else. */
export function QrCode({ text, label }: { text: string; label: string }) {
  const code = useMemo(() => qrCode(text), [text])
  const size = code.length + 8
  const path = code.flatMap((row, y) => row.flatMap((isBlack, x) => (isBlack ? [`M${x + 4} ${y + 4}h1v1h-1z`] : []))).join('')
  return (
    <svg role="img" aria-label={label} viewBox={`0 0 ${size} ${size}`} shapeRendering="crispEdges" className="size-44 shrink-0 rounded-control border border-line">
      <path d={`M0 0h${size}v${size}H0z`} fill="#fff" />
      <path d={path} fill="#000" />
    </svg>
  )
}
