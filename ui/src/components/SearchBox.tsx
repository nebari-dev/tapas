import { Search, X } from 'lucide-react'
import { useRef } from 'react'

/** A page's search field: label names it and is its placeholder; the clear button shows while there is text and hands focus back. Disabled, it shows but takes no text. */
export function SearchBox({ label, value, onChange, disabled }: { label: string; value: string; onChange: (value: string) => void; disabled?: boolean }) {
  const field = useRef<HTMLInputElement>(null)
  return (
    <div className={disabled ? 'wf-search disabled' : 'wf-search'}>
      <Search size={14} aria-hidden="true" />
      <input ref={field} type="search" aria-label={label} placeholder={label} value={value} disabled={disabled} onChange={(e) => onChange(e.target.value)} />
      {value && !disabled && (
        <button
          type="button"
          aria-label="Clear search"
          onClick={() => {
            onChange('')
            field.current?.focus()
          }}
        >
          <X size={14} aria-hidden="true" />
        </button>
      )}
    </div>
  )
}
