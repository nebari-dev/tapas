import { ArrowLeft } from 'lucide-react'
import { Link, useParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { ApiError, problemText } from '../../lib/http'
import { visibleLines, visibleText } from '../../lib/visibleText'
import { SettingsPage, SettingsSection } from '../settings/SettingsPage'
import { useSkill } from './skillQueries'
import { SkillSwitch } from './Skills'
import { STATE_LABEL, where } from './skillState'

/** "20 Dec 2026". */
function day(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' }).format(d)
}

const KIND: Record<string, string> = {
  keep: 'Kept',
  add: 'Added',
  change: 'Changed',
  remove: 'Removed',
  restore: 'Restored',
}

/** Knowledge, one skill: its SKILL.md as plain text, never rendered, with its files and the versions the person confirmed. */
export function SkillPage() {
  const path = useParams()['*'] ?? ''
  const skill = useSkill(path)
  const s = skill.data
  const name = s ? visibleText(s.name) : path.split('/').pop() || path
  const state = s && STATE_LABEL[s.state]
  return (
    <SettingsPage
      label={name}
      intro={
        <Link className="textlink row" to="/knowledge/skills">
          <ArrowLeft size={14} aria-hidden="true" />
          All skills
        </Link>
      }
    >
      {skill.isError ? (
        <Banner tone={skill.error instanceof ApiError && skill.error.status === 404 ? 'info' : 'err'} title={problemText(skill.error)} />
      ) : skill.isPending || !s ? (
        <div className="muted">Loading</div>
      ) : (
        <>
          {state && <Banner tone="warn" title={`${state}. Read it before you use it.`} />}
          {s.problem && <Banner tone="warn" title={visibleText(s.problem)} />}
          <SettingsSection part="skills" title={name} sub={s.description ? visibleText(s.description) : undefined} actions={<SkillSwitch s={s} />}>
            <div className="stack-sm">
              <span className="muted small tok-prefix">{where(s)}</span>
              <pre className="skill-text" tabIndex={0} aria-label={`SKILL.md of ${name}`}>
                {visibleLines(s.text)}
              </pre>
            </div>
          </SettingsSection>
          {(s.files ?? []).length > 0 && (
            <SettingsSection part="code" title="Files">
              <Card>
                <ul className="tok-list" aria-label="Files">
                  {(s.files ?? []).map((f) => (
                    <li key={f.path} className="tok-row sec-row">
                      <span className="tok-name">{visibleText(f.path)}</span>
                      <span className="muted small">{f.size} bytes</span>
                    </li>
                  ))}
                </ul>
              </Card>
            </SettingsSection>
          )}
          {(s.history ?? []).length > 0 && (
            <SettingsSection part="history" title="Versions">
              <Card>
                <ul className="tok-list" aria-label="Versions">
                  {(s.history ?? []).map((v) => (
                    <li key={v.version} className="tok-row sec-row">
                      <span className="tok-title">
                        Version {v.version}: {KIND[v.kind] ?? v.kind}
                        {v.current && <span className="tok-scope">Current</span>}
                      </span>
                      <span className="muted small">{day(v.createdAt)}</span>
                    </li>
                  ))}
                </ul>
              </Card>
            </SettingsSection>
          )}
        </>
      )}
    </SettingsPage>
  )
}
