/** Turns one thing on and off at once. `label` says which. */
export const Switch = ({ label, isOn, disabled, onChange }: { label: string; isOn: boolean; disabled?: boolean; onChange: (isOn: boolean) => void }) => (
  <button type="button" role="switch" aria-label={label} aria-checked={isOn} title={label} disabled={disabled} onClick={() => onChange(!isOn)}
    className={`relative h-5 w-9 shrink-0 rounded-full border transition-colors disabled:opacity-50 ${isOn ? 'border-transparent bg-success-mark' : 'border-field-line bg-track'}`}>
    <span aria-hidden className={`absolute top-1/2 left-0.5 size-3.5 -translate-y-1/2 rounded-full transition-transform ${isOn ? 'translate-x-4 bg-page' : 'bg-text-muted'}`} />
  </button>
)
