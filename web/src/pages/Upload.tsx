import { useEffect, useRef, useState } from 'react'
import { api, ApiError, bytes } from '../lib.ts'
import { Checkbox } from '../ui/Checkbox.tsx'
import { Meter } from '../ui/Figures.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'

/** The server takes at most 32 MB at once, and Cloudflare 100 MB. */
export const PART = 32 * 1024 ** 2
/** How often a part is sent again while the connection is lost, and how long to wait before that, in milliseconds. */
const TRIES = 10
const WAIT = 3000

const randomId = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), one => one.toString(16).padStart(2, '0')).join('')
/** Whether the VPS has not answered. VPS Connect and Cloudflare say so with a page of their own, which has no reason of ours. */
export const isLost = (e: unknown) => e instanceof ApiError && (e.status === 0 || (e.status >= 500 && e.body.error === undefined))

interface Where { project: string; folder: string; isReplace: boolean; isStopped: () => boolean }

/** Sends a file in parts. The first one is empty and asks whether it can go there. A part that is sent twice counts once. */
async function upload(file: File, { project, folder, isReplace, isStopped }: Where, onProgress: (sent: number) => void) {
  const shared = { path: `${folder}/${file.name}`, id: randomId(), ...(isReplace && { replace: 'true' }) }
  const send = async (offset: number, part: Blob, isLast: boolean) => {
    const query = new URLSearchParams({ ...shared, offset: String(offset), ...(isLast && { last: 'true' }) })
    for (let tries = 1; ; tries++) {
      try { return await api(`/projects/${project}/files?${query}`, 'PUT', part) } catch (e) {
        if (!isLost(e) || tries >= TRIES || isStopped()) throw e
      }
      await new Promise(resolve => setTimeout(resolve, WAIT))
    }
  }
  await send(0, new Blob(), false)
  for (let offset = 0; ;) {
    if (isStopped()) return
    const part = file.slice(offset, offset + PART)
    const end = offset + part.size
    await send(offset, part, end >= file.size)
    onProgress(end)
    if (end >= file.size) return
    offset = end
  }
}

/** Puts files of this device into a project. */
export function UploadModal({ project, onClose }: { project: string; onClose: () => void }) {
  const [folder, setFolder] = useState('/root')
  const [files, setFiles] = useState<File[]>([])
  const [isReplace, setIsReplace] = useState(false)
  /** Bytes of each file that have arrived. */
  const [sent, setSent] = useState<Record<number, number>>({})
  const isStopped = useRef(false)
  useEffect(() => { isStopped.current = false; return () => { isStopped.current = true } }, [])
  const toast = useToast()
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const total = files.reduce((sum, { size }) => sum + size, 0)
  const isDone = (i: number) => sent[i] === files[i]?.size
  const submit = async () => {
    const place = folder.trim().replace(/\/+/g, '/').replace(/(?!^)\/$/, '')
    if (!place.startsWith('/')) return toast('The folder starts with /, for example /root', true)
    const ok = await run(async () => {
      for (const [i, file] of files.entries()) {
        if (isDone(i)) continue // before an error
        setSent(old => ({ ...old, [i]: 0 }))
        await upload(file, { project, folder: place === '/' ? '' : place, isReplace, isStopped: () => isStopped.current }, bytes => setSent(old => ({ ...old, [i]: bytes })))
        if (isStopped.current) return
      }
    })
    if (!ok || isStopped.current) return
    toast(`${files.length === 1 ? files[0]!.name : `${files.length} files`} uploaded to ${place}`)
    close()
  }
  return (
    <Modal title={`Upload files to ${project}`} size="medium" submitLabel="Upload" isPending={isPending || files.length === 0} onSubmit={submit} onClose={onClose}>
      <LabelledField label="Files" hint="One or more. Pack a folder into a ZIP file first." type="file" multiple disabled={isPending} className="[&_input]:h-auto [&_input]:py-1.5"
        onChange={e => { setFiles([...e.target.files ?? []]); setSent({}) }} />
      <LabelledField label="Folder in the instance" hint="It is made if it is not there. The terminal starts in /root." required autoComplete="off" autoCapitalize="none" spellCheck={false} disabled={isPending}
        value={folder} onChange={e => { setFolder(e.target.value); setSent({}) }} />
      <Checkbox isChecked={isReplace} onChange={setIsReplace}>Replace files that are there already</Checkbox>
      {files.length > 0 && <ul aria-label="Chosen files" className="divide-y divide-line rounded-frame border border-line">
        {files.map(({ name, size }, i) => (
          <li key={i} className="flex flex-col gap-1.5 px-3 py-2">
            <span className="flex justify-between gap-3"><span className="min-w-0 truncate text-text">{name}</span>
              <span className="shrink-0 tabular-nums">{isDone(i) ? 'Done' : sent[i] === undefined ? bytes(size) : `${bytes(sent[i])} / ${bytes(size)}`}</span></span>
            {sent[i] !== undefined && <Meter label={name} percent={size > 0 ? (sent[i] / size) * 100 : 100} />}
          </li>
        ))}
      </ul>}
      <p>{isPending ? 'Keep this window open until it is done. If the connection is lost for a moment, it goes on by itself.' : `${files.length > 0 ? `${bytes(total)} in all. ` : ''}The files belong to whom the folder belongs to.`}</p>
    </Modal>
  )
}
