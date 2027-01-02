import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Download, Link2 } from 'lucide-react'
import { useId, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { SearchSelect } from '../../components/SearchSelect'
import { problemText } from '../../lib/http'
import { useConnectAccount, useMyConnectors } from '../../lib/queries'
import { hasWorkingAccount } from '../../lib/sharedAccount'
import { visibleText } from '../../lib/visibleText'
import { ConnectorGrant } from '../approvals/JobConnectorsPlan'
import { cronText, whenUtc } from '../jobs/format'
import { ScheduleBuilder } from '../jobs/ScheduleBuilder'
import { fromCron, toCron, type Schedule } from '../jobs/schedule'
import { localZone, zoneChoices } from '../jobs/zones'
import { grantOf, list, shortRevision, suggestedSchedule, workflowsApi, type AccessView, type FileView, type InstallInputBody, type VersionDetail } from './api'
import { BundleFiles } from './BundleFiles'
import { InputFields, missingAny, startingInputs } from './InputFields'
import { useWorkflow, useWorkflowVersion } from './queries'

/** A card with a heading that names it as a region. */
export function Part({ title, children }: { title: string; children: ReactNode }) {
  const id = useId()
  return (
    <Card className="pad stack" role="region" aria-labelledby={id}>
      <h2 className="label" id={id}>
        {title}
      </h2>
      {children}
    </Card>
  )
}

/** The connector slugs a version calls that the person has not connected (or must connect again). */
export function MissingAccounts({ access }: { access: AccessView }) {
  const mine = useMyConnectors().data
  const connect = useConnectAccount()
  if (!mine) return null
  const slugs = [...new Set(list(access.calls).map((c) => c.connector))]
  const missing = mine.filter((c) => slugs.includes(c.slug) && (c.using ? !hasWorkingAccount(c) : c.state !== 'connected'))
  const unknown = slugs.filter((s) => !mine.some((c) => c.slug === s))
  if (missing.length === 0 && unknown.length === 0) return null
  return (
    <div className="stack">
      <p className="tight">Connect these accounts first, or its calls fail:</p>
      <ul className="plain stack" aria-label="Accounts to connect">
        {missing.map((c) => (
          <li key={c.id} className="row wrap">
            <span className="grow">{visibleText(c.name)}</span>
            <Button size="sm" icon={Link2} aria-label={`Connect ${c.name}`} disabled={connect.isPending} onClick={() => connect.mutate(c.id, { onSuccess: (url) => window.location.assign(url) })}>
              Connect
            </Button>
          </li>
        ))}
        {unknown.map((s) => (
          <li key={s}>
            <code>{visibleText(s)}</code> <span className="muted">is not a connector on this install. Ask an admin to add it.</span>
          </li>
        ))}
      </ul>
      {connect.isError && <span className="errmsg">{problemText(connect.error)}</span>}
    </div>
  )
}

/** The install form: inputs and the installer's own schedule, then the install itself. blocked keeps Install off. */
function InstallForm({ id, version, blocked }: { id: string; version: VersionDetail; blocked: boolean }) {
  const spec = version.workflow
  // The inputs its trigger fills (key, answer, status) are never asked for.
  const inputs = list(spec.inputs).filter((i) => !list(spec.triggerInputs).includes(i.name))
  const suggested = suggestedSchedule(spec.triggers)
  const [values, setValues] = useState(() => startingInputs(inputs))
  const [checked, setChecked] = useState(false)
  const [scheduled, setScheduled] = useState(!!suggested)
  const [sched, setSched] = useState<Schedule>(() => fromCron(suggested?.cron ?? '0 9 * * 1'))
  const [zone, setZone] = useState(suggested?.timeZone ?? localZone())
  const zoneId = useId()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const install = useMutation({
    mutationFn: (body: InstallInputBody) => workflowsApi.install(id, body),
    onSuccess: ({ job }) => {
      qc.setQueryData(['jobs', job.name], job)
      void qc.invalidateQueries({ queryKey: ['jobs'], exact: true })
      navigate(`/jobs/${encodeURIComponent(job.name)}`)
    },
  })
  const submit = () => {
    setChecked(true)
    if (missingAny(inputs, values)) return
    // With no schedule the copy runs only when its owner asks.
    install.mutate({ version: version.version, inputs: values, ...(scheduled ? { schedule: { cron: toCron(sched), timeZone: zone } } : {}) })
  }
  return (
    <>
      <Part title="Inputs">
        {inputs.length === 0 ? <p className="muted tight">It takes no inputs.</p> : <InputFields inputs={inputs} values={values} onChange={setValues} checked={checked} />}
      </Part>
      {list(spec.triggers).some((t) => t.kind === 'schedule') && (
        <Part title="When it runs">
          {suggested && (
            <p className="tight muted">
              The publisher's schedule: {visibleText(cronText(suggested.cron))} ({visibleText(suggested.timeZone)}). Pick your own; it starts paused until you resume it.
            </p>
          )}
          <label className="row">
            <input type="checkbox" checked={scheduled} onChange={(e) => setScheduled(e.target.checked)} />
            On a schedule
          </label>
          {scheduled && (
            <div className="schedule">
              <ScheduleBuilder value={sched} onChange={setSched} onCronBlur={() => {}} />
              <div className="field">
                <SearchSelect id={zoneId} label="Time zone" options={zoneChoices(zone)} value={zone} onChange={setZone} />
              </div>
            </div>
          )}
        </Part>
      )}
      <div className="row wrap">
        <Button variant="primary" icon={Download} disabled={install.isPending || blocked} onClick={submit}>
          {`Install version ${version.version}`}
        </Button>
        <Link className="btn ghost" to="/workflows/shared">
          Cancel
        </Link>
        {install.isError && <span className="errmsg">{problemText(install.error)}</span>}
      </div>
    </>
  )
}

/** The files the page cannot show the text of, and the person's word that they install (or import) them unread. */
export function Unreadable({
  files,
  accepted,
  onAccept,
  author = 'the publisher',
  consent = 'I trust the publisher and install it with files I could not read here',
}: {
  files: FileView[]
  accepted: boolean
  onAccept: (v: boolean) => void
  author?: string
  consent?: string
}) {
  if (files.length === 0) return null
  return (
    <Banner tone="warn" title={`${files.length === 1 ? '1 file' : `${files.length} files`} of this version cannot be shown here`}>
      Not text, or too large to show: {files.map((f) => visibleText(f.path)).join(', ')}. They run or are read as {author} made them.
      <label className="row">
        <input type="checkbox" checked={accepted} onChange={(e) => onAccept(e.target.checked)} />
        {consent}
      </label>
    </Banner>
  )
}

/**
 * Before installing a colleague's workflow: every file it brings, the
 * connector calls it needs and the accounts to connect for them, the inputs
 * to fill in and the installer's own schedule. Installing makes a paused job
 * of the installer's, which makes no connector calls until a plan for them
 * is approved.
 *
 * The version is the one the link named (?version=), else the newest when the
 * page first loaded: a version published while the page is open never
 * replaces the one being read, and the install names that version.
 */
export function InstallWorkflow() {
  const { id = '' } = useParams()
  const [params] = useSearchParams()
  const workflow = useWorkflow(id)
  const w = workflow.data
  const asked = Number(params.get('version'))
  const [pinned, setPinned] = useState<number | undefined>(Number.isInteger(asked) && asked > 0 ? asked : undefined)
  if (pinned === undefined && w) setPinned(w.latest)
  const version = useWorkflowVersion(id, pinned)
  const v = version.data
  const [accepted, setAccepted] = useState(false)
  const err = workflow.error ?? version.error
  const unreadable = list(v?.files).filter((f) => f.text === undefined)
  const summary = v && list(w?.versions).find((x) => x.version === v.version)
  const grant = grantOf(v?.workflow.access ?? { calls: [], rules: [] })
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/jobs">Workflows</Link> / <Link to="/workflows/shared">Shared</Link> / {w ? visibleText(w.name) : id}
      </nav>
      {err && <Banner tone="err" title={problemText(err)} />}
      {w && (
        <div className="page-top">
          <div>
            <h1>Install {visibleText(w.name)}</h1>
            {w.description && <p>{visibleText(w.description)}</p>}
            {v && (
              <p className="muted small">
                {w.source ? (
                  <>
                    Version {v.version}, imported by {visibleText(w.publisher)} on {whenUtc(v.publishedAt)} from <code>{visibleText(w.source.url)}</code>
                    {w.source.path && <> ({visibleText(w.source.path)})</>}
                    {v.sourceRevision && (
                      <>
                        {' '}
                        at {w.source.kind === 'git' ? 'commit' : 'digest'} <code>{shortRevision(v.sourceRevision)}</code>
                      </>
                    )}
                    .
                  </>
                ) : (
                  <>
                    Version {v.version}, published by {visibleText(w.publisher)} on {whenUtc(v.publishedAt)}.
                  </>
                )}
                {w.latest > v.version && ` Version ${w.latest} is the newest.`}
                {summary?.changes && ` What changed: ${visibleText(summary.changes)}`}
              </p>
            )}
          </div>
        </div>
      )}
      {v && w && (
        <div className="stack section">
          <Banner tone="info" title="Your copy runs as you">
            With your account, your connected accounts and your model allowance, like any workflow of yours. Its code can read and change your home folder, so read its files first. Nothing of the publisher's comes
            with it: no secrets, variables, outputs or approved connector calls.
          </Banner>
          <Part title="Files">
            <p className="tight muted">
              Written to your home folder under <code>Workflows/{visibleText(w.name)}/v{v.version}/</code>. Pinned to <code>{visibleText(v.ref)}</code>.
            </p>
            <BundleFiles files={list(v.files)} />
            <Unreadable files={unreadable} accepted={accepted} onAccept={setAccepted} />
          </Part>
          <Part title="Connector calls it needs">
            {grant.calls.length === 0 ? (
              <p className="tight muted">It makes no connector calls.</p>
            ) : (
              <>
                <div className="jc">
                  <ConnectorGrant calls={grant.calls} rules={grant.rules} examples={grant.examples} />
                </div>
                <p className="tight muted">Your copy makes none of these calls until a plan for them is approved, as for any workflow of yours.</p>
                <MissingAccounts access={v.workflow.access} />
              </>
            )}
          </Part>
          <Part title="Who it asks">
            {v.workflow.access.askPeople ? (
              <p className="tight">
                It asks people on this platform questions in your name: they see your name and the workflow's on their Activity page, and their answers come back to it. Installing it agrees to that.
              </p>
            ) : (
              <p className="tight muted">It asks only you, if anyone.</p>
            )}
          </Part>
          <Part title="Model">
            {v.workflow.model ? (
              <p className="tight">Its runs use your AI model, as your chat does, and what they use counts towards your AI spending. Installing it agrees to that.</p>
            ) : (
              <p className="tight muted">Its runs use no model.</p>
            )}
          </Part>
          <InstallForm key={v.digest} id={id} version={v} blocked={unreadable.length > 0 && !accepted} />
        </div>
      )}
    </>
  )
}
