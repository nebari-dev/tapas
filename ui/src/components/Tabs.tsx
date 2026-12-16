import { useId, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { PartIcon, type Part } from './Section'

interface TabItem {
  id: string
  label: string
  /** The tab's icon, before its name; hidden from screen readers. */
  icon?: Part
  panel: ReactNode
}

const tabId = (base: string, id: string) => `${base}-${id}-tab`
const panelId = (base: string, id: string) => `${base}-${id}-panel`

interface TabListProps {
  label: string
  tabs: Omit<TabItem, 'panel'>[]
  selected: string
  onSelect: (id: string) => void
  /** Ties the tabs to their TabPanel; from useId. */
  base: string
}

/** The row of tabs: arrow keys, Home and End move and select; only the selected tab is in the tab order. */
export function TabList({ label, tabs, selected, onSelect, base }: TabListProps) {
  const refs = useRef<Record<string, HTMLButtonElement | null>>({})

  const go = (i: number) => {
    const t = tabs[(i + tabs.length) % tabs.length]
    onSelect(t.id)
    refs.current[t.id]?.focus()
  }
  const onKeyDown = (e: KeyboardEvent, i: number) => {
    const to = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[e.key]
    if (to === undefined) return
    e.preventDefault()
    go(to)
  }

  return (
    <div role="tablist" aria-label={label} className="tablist">
      {tabs.map((t, i) => (
        <button
          key={t.id}
          ref={(el) => {
            refs.current[t.id] = el
          }}
          type="button"
          role="tab"
          id={tabId(base, t.id)}
          aria-selected={t.id === selected}
          aria-controls={panelId(base, t.id)}
          tabIndex={t.id === selected ? 0 : -1}
          className={t.id === selected ? 'on' : ''}
          onClick={() => onSelect(t.id)}
          onKeyDown={(e) => onKeyDown(e, i)}
        >
          {t.icon && <PartIcon part={t.icon} size={16} />}
          {t.label}
        </button>
      ))}
    </div>
  )
}

/** The selected tab's panel; `id` is its tab's. */
export function TabPanel({ base, id, children }: { base: string; id: string; children: ReactNode }) {
  return (
    <div role="tabpanel" id={panelId(base, id)} aria-labelledby={tabId(base, id)} tabIndex={0}>
      {children}
    </div>
  )
}

/** WAI-ARIA tabs that keep their own selection, with the panel right under the row. */
export function Tabs({ label, tabs }: { label: string; tabs: TabItem[] }) {
  const [selected, setSelected] = useState(tabs[0]?.id)
  const base = useId()
  const current = tabs.find((t) => t.id === selected) ?? tabs[0]
  return (
    <div className="tabs">
      <TabList label={label} tabs={tabs} selected={current.id} onSelect={setSelected} base={base} />
      <TabPanel key={current.id} base={base} id={current.id}>
        {current.panel}
      </TabPanel>
    </div>
  )
}
