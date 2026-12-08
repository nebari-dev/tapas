import { useId, useState } from 'react'
import type { JobAgentBody, JobDetail, RunView } from '../../api'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { MoreToggle } from '../../components/More'
import { problemText } from '../../lib/http'
import { useSetJobAgent } from './queries'

/** The tokens a run may use when the job sets no cap (model.DefaultAgentMaxTokens). */
export const DEFAULT_MAX_TOKENS = 200000
/** A prompt longer than this many lines shows folded. */
const FOLD_LINES = 8

const count = (n: number) => n.toLocaleString('en-US')

/** A run's model requests and tokens against the job's cap, with a meter; a run stopped by the cap reads as an error. */
export function RunModelUsage({ run }: { run: RunView }) {
  const u = run.modelUsage
  if (!u) return null
  const used = u.tokensIn + u.tokensOut
  return (
    <span className="block run-usage">
      <span className={run.reason === 'AgentTokenCapReached' ? 'block small errmsg' : 'block small muted'}>
        {count(u.requests)} {u.requests === 1 ? 'request' : 'requests'}, {count(used)} of {count(u.maxTokens)} tokens
      </span>
      <meter className="usage-meter" aria-label="Tokens used" value={used} max={u.maxTokens} high={u.maxTokens * 0.9} />
    </span>
  )
}

function Prompt({ text }: { text: string }) {
  const [open, setOpen] = useState(false)
  const lines = text.split('\n')
  const long = lines.length > FOLD_LINES
  return (
    <>
      <pre className="agent-prompt" aria-label="Prompt">
        {long && !open ? `${lines.slice(0, FOLD_LINES).join('\n')}\n...` : text}
      </pre>
      {long && (
        <MoreToggle open={open} onToggle={() => setOpen(!open)}>
          {open ? 'Show less of the prompt' : 'Show the whole prompt'}
        </MoreToggle>
      )}
    </>
  )
}

/** What the editor holds: the fields as typed. */
interface Draft {
  prompt: string
  folder: string
  skills: string
  maxTokens: string
}

const draftOf = (a: JobAgentBody): Draft => ({
  prompt: a.prompt,
  folder: a.folder ?? '',
  skills: (a.skills ?? []).join('\n'),
  maxTokens: a.maxTokens ? String(a.maxTokens) : '',
})

/** The block as the API takes it: a skill per line, a blank cap the default (0). */
const bodyOf = (d: Draft): JobAgentBody => ({
  prompt: d.prompt,
  folder: d.folder.trim(),
  skills: d.skills
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean),
  maxTokens: Number(d.maxTokens) || 0,
})

function AgentEditor({ draft, onChange }: { draft: Draft; onChange: (d: Draft) => void }) {
  const id = useId()
  const set = (k: keyof Draft) => (e: { target: { value: string } }) => onChange({ ...draft, [k]: e.target.value })
  return (
    <>
      <div className="field">
        <label htmlFor={`${id}-prompt`}>Prompt</label>
        <textarea id={`${id}-prompt`} className="input" rows={6} value={draft.prompt} onChange={set('prompt')} />
      </div>
      <div className="field">
        <label htmlFor={`${id}-folder`}>Folder</label>
        <input id={`${id}-folder`} className="input mono" placeholder="Home folder" value={draft.folder} onChange={set('folder')} />
      </div>
      <div className="field">
        <label htmlFor={`${id}-skills`}>Skills</label>
        <textarea id={`${id}-skills`} className="input mono" rows={3} placeholder="One file per line" value={draft.skills} onChange={set('skills')} />
      </div>
      <div className="field">
        <label htmlFor={`${id}-cap`}>Token cap</label>
        <input id={`${id}-cap`} className="input" type="number" min={0} placeholder={`${count(DEFAULT_MAX_TOKENS)} (the default)`} value={draft.maxTokens} onChange={set('maxTokens')} />
      </div>
      <p className="tight muted small">Folder and skills are relative to your home folder. The next run gets the change.</p>
    </>
  )
}

/** What a job's coding agent is asked on every run, where it works and with what, and behind Change the editor. */
export function JobAgent({ job }: { job: JobDetail }) {
  const save = useSetJobAgent(job.name)
  const [draft, setDraft] = useState<Draft | null>(null)
  const titleId = useId()
  const a = job.agent
  if (!a) return null
  const skills = a.skills ?? []
  const changed = draft !== null && JSON.stringify(bodyOf(draft)) !== JSON.stringify(bodyOf(draftOf(a)))
  return (
    <Card className="pad">
      <section aria-labelledby={titleId}>
        <div className="label" id={titleId}>
          Agent
        </div>
        {draft === null ? (
          <>
            <Prompt text={a.prompt} />
            <dl className="kv">
              <dt>Folder</dt>
              <dd className={a.folder ? 'mono' : undefined}>{a.folder || 'Home folder'}</dd>
              <dt>Skills</dt>
              <dd>
                {skills.length === 0 ? (
                  'None'
                ) : (
                  <ul className="agent-skills" aria-label="Skills">
                    {skills.map((s) => (
                      <li key={s} className="mono small">
                        {s}
                      </li>
                    ))}
                  </ul>
                )}
              </dd>
              <dt>Token cap</dt>
              <dd>{a.maxTokens ? `${count(a.maxTokens)} tokens per run` : `${count(DEFAULT_MAX_TOKENS)} tokens per run (the default)`}</dd>
            </dl>
          </>
        ) : (
          <div className="stack">
            <AgentEditor draft={draft} onChange={setDraft} />
            {save.isError && <span className="errmsg">{problemText(save.error)}</span>}
            <div className="row">
              <Button size="sm" variant="primary" disabled={save.isPending || !changed} onClick={() => save.mutate(bodyOf(draft), { onSuccess: () => setDraft(null) })}>
                Save agent
              </Button>
              <Button
                size="sm"
                onClick={() => {
                  save.reset()
                  setDraft(null)
                }}
              >
                Cancel
              </Button>
            </div>
          </div>
        )}
        {draft === null && (
          <div className="grant-change">
            <Button size="sm" onClick={() => setDraft(draftOf(a))}>
              Change agent
            </Button>
          </div>
        )}
      </section>
    </Card>
  )
}
