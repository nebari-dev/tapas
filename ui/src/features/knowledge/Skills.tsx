import { Undo2 } from 'lucide-react'
import { Link } from 'react-router'
import type { SkillView } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { Switch } from '../../components/Switch'
import { problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import { SettingsPage, SettingsSection } from '../settings/SettingsPage'
import { useSetSkillOff, useSkillChange, useSkills } from './skillQueries'
import { STATE_LABEL, where } from './skillState'

const HINT = 'Ask the chat to write one, or put a folder with a SKILL.md in ~/.pi/agent/skills.'

/** Turn one skill off or on, from the list or its page. */
export function SkillSwitch({ s }: { s: SkillView }) {
  const set = useSetSkillOff(s.path)
  return (
    <>
      <Switch label={s.off ? 'Off' : 'On'} name={`Use ${visibleText(s.name)}`} checked={!s.off} disabled={set.isPending} onChange={(on) => set.mutate(!on)} />
      {set.isError && <Banner tone="err" title={problemText(set.error)} />}
    </>
  )
}

function SkillRow({ s }: { s: SkillView }) {
  const state = STATE_LABEL[s.state]
  return (
    <li className="tok-row sec-row">
      <div className="tok-main">
        <span className="tok-title">
          <Link className="textlink tok-name" to={`/knowledge/skills/${s.path}`}>
            {visibleText(s.name)}
          </Link>
          {state && <span className="tok-scope">{state}</span>}
        </span>
        {s.description && <span className="muted small">{visibleText(s.description)}</span>}
        <span className="muted small tok-prefix">{where(s)}</span>
        {s.problem && <span className="small">{visibleText(s.problem)}</span>}
      </div>
      <div className="tok-act sec-act row">
        <SkillSwitch s={s} />
      </div>
    </li>
  )
}

/** A skill whose folder is gone, with the button that puts its last version back. */
function RemovedRow({ s }: { s: SkillView }) {
  const restore = useSkillChange(s.path, 'restore')
  const name = visibleText(s.name)
  return (
    <li className="tok-row sec-row">
      <div className="tok-main">
        <span className="tok-title">
          <span className="tok-name">{name}</span>
          {s.state === 'missing' && <span className="tok-scope">{STATE_LABEL.missing}</span>}
        </span>
        <span className="muted small tok-prefix">{where(s)}</span>
        {restore.isError && <span className="errmsg">{problemText(restore.error)}</span>}
      </div>
      <div className="tok-act sec-act row">
        <Button size="sm" icon={Undo2} aria-label={`Put back ${name}`} disabled={restore.isPending} onClick={() => restore.mutate(s.version)}>
          <span className="tok-act-label">Put back</span>
        </Button>
      </div>
    </li>
  )
}

/** Knowledge, Skills: the skills the chat's agent finds in the person's home, each of which they can open and turn off. */
export function Skills() {
  const skills = useSkills()
  const list = skills.data?.skills ?? []
  const removed = skills.data?.removed ?? []
  return (
    <SettingsPage
      label="Skills"
      intro={
        <>
          Instructions the chat reads when a task calls for them. A skill you turn off is not offered to the chat from your next message.
          One marked not confirmed was written without your approval.
        </>
      }
    >
      {skills.isError ? (
        <Banner tone="err" title={problemText(skills.error)} />
      ) : skills.isPending ? (
        <div className="muted">Loading</div>
      ) : (
        <>
          {list.length === 0 ? (
            <EmptyState title="No skills yet." body={HINT} />
          ) : (
            <Card>
              <ul className="tok-list" aria-label="Skills">
                {list.map((s) => (
                  <SkillRow key={s.path} s={s} />
                ))}
              </ul>
            </Card>
          )}
          {removed.length > 0 && (
            <SettingsSection part="restore" title="Removed" sub="Put one back as it was when you last confirmed it. Links in it do not come back.">
              <Card>
                <ul className="tok-list" aria-label="Removed skills">
                  {removed.map((s) => (
                    <RemovedRow key={s.path} s={s} />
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
