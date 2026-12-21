import { Search, X } from 'lucide-react'
import { useRef } from 'react'

/** A page's search field: label names it and is its placeholder; the clear button shows while there is text and hands focus back. */
export function SearchBox({ label, value, onChange }: { label: string; value: string; onChange: (value: string) => void }) {
  const field = useRef<HTMLInputElement>(null)
  return (
    <div className="wf-search">
      <Search size={14} aria-hidden="true" />
      <input ref={field} type="search" aria-label={label} placeholder={label} value={value} onChange={(e) => onChange(e.target.value)} />
      {value && (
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
