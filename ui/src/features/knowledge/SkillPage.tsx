import { ArrowLeft, Check, Eye, RotateCcw, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import type { SkillDetail, SkillVersionView } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { InlineConfirm, useAsking } from '../../components/InlineConfirm'
import { ApiError, problemText } from '../../lib/http'
import { visibleLines, visibleText } from '../../lib/visibleText'
import { SettingsPage, SettingsSection } from '../settings/SettingsPage'
import { useSkill, useSkillChange, useSkillVersion } from './skillQueries'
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

/** One version's SKILL.md, read when the person opens it. */
function VersionText({ path, version }: { path: string; version: number }) {
  const q = useSkillVersion(path, version)
  if (q.isPending) return <p className="muted small">Reading…</p>
  if (q.isError) return <span className="errmsg">{problemText(q.error)}</span>
  return (
    <pre className="skill-text" tabIndex={0} aria-label={`SKILL.md of version ${version}`}>
      {visibleLines(q.data?.text ?? '')}
    </pre>
  )
}

/** A version the person confirmed: read its text, or go back to it. */
function VersionRow({ path, v }: { path: string; v: SkillVersionView }) {
  const [reading, setReading] = useState(false)
  const restore = useSkillChange(path, 'restore')
  const { asking, trigger, ask, cancel } = useAsking()
  return (
    <li className="tok-row sec-row">
      <span className="tok-title">
        Version {v.version}: {KIND[v.kind] ?? v.kind}
        {v.current && <span className="tok-scope">Current</span>}
      </span>
      <span className="muted small">{day(v.createdAt)}</span>
      <div className="tok-act sec-act row">
        <Button size="sm" variant="ghost" icon={Eye} aria-label={`Read version ${v.version}`} aria-expanded={reading} onClick={() => setReading(!reading)}>
          <span className="tok-act-label">Read</span>
        </Button>
        {!v.current && !asking && (
          <Button ref={trigger} size="sm" variant="ghost" icon={RotateCcw} aria-label={`Go back to version ${v.version}`} onClick={ask}>
            <span className="tok-act-label">Go back</span>
          </Button>
        )}
      </div>
      {reading && (
        <div className="sec-row-full">
          <VersionText path={path} version={v.version} />
        </div>
      )}
      {asking && (
        <InlineConfirm
          title={`Go back to version ${v.version}?`}
          body="Only the files that differ are written or deleted; the rest of the folder, links included, stays as it is. The version you leave stays in the list."
          confirm="Go back"
          icon={RotateCcw}
          busy={restore.isPending}
          error={restore.isError ? restore.error : undefined}
          onConfirm={() => restore.mutate(v.version, { onSuccess: cancel })}
          onCancel={() => {
            restore.reset()
            cancel()
          }}
        />
      )}
    </li>
  )
}

/** Keep the skill as it is, or remove it; a removed skill can be put back from the list. */
function SkillActions({ s, name }: { s: SkillDetail; name: string }) {
  const keep = useSkillChange(s.path, 'keep')
  const remove = useSkillChange(s.path, 'remove')
  const navigate = useNavigate()
  const { asking, trigger, ask, cancel } = useAsking()
  return (
    <div className="stack-sm">
      <div className="row">
        {(s.state === 'new' || s.state === 'changed') && (
          <Button size="sm" icon={Check} disabled={keep.isPending} onClick={() => keep.mutate(undefined)}>
            Keep as it is
          </Button>
        )}
        {!asking && (
          <Button ref={trigger} size="sm" variant="ghost" icon={Trash2} onClick={ask}>
            Remove
          </Button>
        )}
      </div>
      {keep.isError && <Banner tone="err" title={problemText(keep.error)} />}
      {asking && (
        <InlineConfirm
          title={`Remove ${name}?`}
          body="Its folder is deleted. Put it back from the list of skills: its files come back, scripts that could run still can, but links in it do not come back."
          confirm="Remove"
          icon={Trash2}
          danger
          busy={remove.isPending}
          error={remove.isError ? remove.error : undefined}
          onConfirm={() => remove.mutate(undefined, { onSuccess: () => navigate('/knowledge/skills') })}
          onCancel={() => {
            remove.reset()
            cancel()
          }}
        />
      )}
    </div>
  )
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
          {state && <Banner tone="warn" title={`${state}. Read it, then keep it as it is or remove it.`} />}
          {s.problem && <Banner tone="warn" title={visibleText(s.problem)} />}
          <SettingsSection part="skills" title={name} sub={s.description ? visibleText(s.description) : undefined} actions={<SkillSwitch s={s} />}>
            <div className="stack-sm">
              <span className="muted small tok-prefix">{where(s)}</span>
              <SkillActions s={s} name={name} />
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
                    <VersionRow key={v.version} path={s.path} v={v} />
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
