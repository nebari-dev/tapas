import { useId, type ReactNode } from 'react'

/** A titled group of cards; count says how many a search found. */
export function CardGroup({ title, count, children }: { title: string; count?: number; children: ReactNode }) {
  const id = useId()
  return (
    <section className="wf-group" aria-labelledby={id}>
      <h2 id={id}>
        {title}
        {count !== undefined && <span className="wf-count">{count}</span>}
      </h2>
      {children}
    </section>
  )
}
