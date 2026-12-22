import { Play } from 'lucide-react'
import { OpenAppLink } from './OpenAppLink'
import { Link } from 'react-router'
import type { Workspace } from '../../api'
import { problemText } from '../../lib/http'
import { useStartStop, useTemplateName } from '../../lib/queries'
import { heldStep, openLink, pillStatus, problemNote, stopNote } from './status'
import { Button } from '../../components/Button'
import { CardMark } from './CardThumb'
import { EmptyState } from '../../components/EmptyState'
import { StatusIcon } from '../../components/Pill'
import { Uptime } from './Uptime'
import { useNewAppPath } from '../chat/queries'
import { PromptLine } from './AgentPrompt'

/** The one thing a card offers: Open while the app runs, Start while it is stopped. Stop and Delete are on the app's page. */
function CardAction({ ws }: { ws: Workspace }) {
  const act = useStartStop(ws.name)
  const open = openLink(ws)
  // A restored app waits for an admin: it cannot start.
  if (heldStep(ws)) return null
  return (
    <>
      {open && (
        <OpenAppLink className="btn" href={open}>
          Open
        </OpenAppLink>
      )}
      {ws.phase === 'Stopped' && (
        <Button icon={Play} disabled={act.isPending} onClick={() => act.mutate('start')}>
          Start
        </Button>
      )}
      {act.isError && <span className="errmsg block">{problemText(act.error)}</span>}
    </>
  )
}

export function AppCard({ ws }: { ws: Workspace }) {
  const problem = problemNote(ws)
  const stopped = stopNote(ws) ?? heldStep(ws)?.title
  const template = useTemplateName(ws.template)
  return (
    <div className="card acard">
      <div className="acard-head">
        <CardMark kind={ws.kind} thumbnail={ws.thumbnail} />
        <div className="grow">
          {/* The name's link covers the whole card; the button sits above it. */}
          <Link to={`/apps/${encodeURIComponent(ws.name)}`} className="acard-link">
            <h3>{ws.displayName}</h3>
          </Link>
          <div className="acard-status">
            <StatusIcon status={pillStatus(ws.phase)} /> <Uptime ws={ws} />
          </div>
        </div>
      </div>
      {/* An agent app says what it was asked to build instead of its type. */}
      {ws.agentPrompt ? <PromptLine prompt={ws.agentPrompt} className="acard-sub" /> : <div className="acard-sub">{template}</div>}
      {problem ? (
        <span className={`wf-chip ${problem.tone}`}>{problem.title}</span>
      ) : (
        stopped && (
          <div className="acard-sub" title={stopped}>
            {stopped}
          </div>
        )
      )}
      <div className="acard-foot">
        <div className="acard-actions">
          <CardAction ws={ws} />
        </div>
      </div>
    </div>
  )
}

/** Shown on Apps when the user has no apps; onDiscover leads to the samples, when there are any. */
export function NoApps({ onDiscover }: { onDiscover?: () => void }) {
  const newApp = useNewAppPath()
  return (
    <EmptyState
      title="No apps yet"
      body="Start JupyterLab, VS Code or a Streamlit app in a few clicks. Apps you create show up here."
      action={{ label: 'Create your first app', to: newApp }}
      more={onDiscover && { label: 'Browse Discover', onClick: onDiscover }}
    />
  )
}
