import type { ReactNode } from 'react'

export const Checkbox = ({ isChecked, onChange, children }: { isChecked: boolean; onChange: (isChecked: boolean) => void; children: ReactNode }) => (
  <label className="flex w-fit cursor-pointer items-start gap-2.5 text-text">
    <input type="checkbox" className="mt-0.5 size-4 shrink-0 accent-brand" checked={isChecked} onChange={e => onChange(e.target.checked)} />{children}
  </label>
)
