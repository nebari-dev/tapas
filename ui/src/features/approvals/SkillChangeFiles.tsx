import type { Change } from '../../api'
import { visibleLines, visibleText } from '../../lib/visibleText'

/** The prefix of each file a skill-change plan shows (internal/gateway/skills, FilePrefix). */
const FILE = 'file:'

/** What became of one file: its words, and which of before and after it has. */
function fate(c: Change): string {
  if (!c.from) return 'New file'
  if (!c.to) return 'Deleted'
  return c.from === c.to ? 'As it is' : 'Changed'
}

/**
 * Each file a skill-change plan writes or deletes, before and after, as
 * plain text: a skill's text is never rendered, and hidden characters show
 * as escapes.
 */
export function SkillChangeFiles({ changes }: { changes: Change[] }) {
  const files = changes.filter((c) => c.field.startsWith(FILE))
  if (files.length === 0) return null
  return (
    <div className="stack-sm">
      {files.map((c) => {
        const path = visibleText(c.field.slice(FILE.length))
        return (
          <section key={c.field} className="skill-file" aria-label={path}>
            <div className="row">
              <code>{path}</code>
              <span className="tok-scope">{fate(c)}</span>
            </div>
            {c.from && c.from !== c.to && <span className="muted small">Before</span>}
            {c.from && c.from !== c.to && (
              <pre className="skill-text" tabIndex={0} aria-label={`${path} before`}>
                {visibleLines(c.from)}
              </pre>
            )}
            {c.to && c.from !== c.to && <span className="muted small">After</span>}
            {c.to && (
              <pre className="skill-text" tabIndex={0} aria-label={`${path} after`}>
                {visibleLines(c.to)}
              </pre>
            )}
          </section>
        )
      })}
    </div>
  )
}
