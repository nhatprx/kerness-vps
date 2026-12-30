import { useEffect, useMemo } from 'react'
import { buttonClass } from './Button.tsx'
import { Modal } from './Modal.tsx'

interface Props { title: string; text: string; file: string; fileName: string; onClose: () => void }

/** Offers a key file that the server shows only once. */
export function KeyFileModal({ title, text, file, fileName, onClose }: Props) {
  const url = useMemo(() => URL.createObjectURL(new Blob([file], { type: 'text/plain' })), [file])
  useEffect(() => () => URL.revokeObjectURL(url), [url])
  return (
    <Modal title={title} onClose={onClose} footer={<a className={buttonClass('primary')} href={url} download={fileName}>Download {fileName}</a>}>
      <p className="whitespace-pre-line wrap-anywhere">{text}</p>
    </Modal>
  )
}
