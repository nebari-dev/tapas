import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Download, Link2 } from 'lucide-react'
import { useId, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { SearchSelect } from '../../components/SearchSelect'
import { problemText } from '../../lib/http'
import { useConnectAccount, useMyConnectors } from '../../lib/queries'
import { Field } from '../apps/LaunchFields'
import { ConnectorGrant } from '../approvals/JobConnectorsPlan'
import { cronText, whenUtc } from '../jobs/format'
import { ScheduleBuilder } from '../jobs/ScheduleBuilder'
import { fromCron, toCron, type Schedule } from '../jobs/schedule'
import { localZone, zoneChoices } from '../jobs/zones'
import { workflowsApi, type Access, type InstallBody, type WorkflowInput, type WorkflowVersion } from './api'
import { BundleFiles } from './BundleFiles'
import { useWorkflow, useWorkflowVersion } from './queries'

/** A card with a heading that names it as a region. */
function Part({ title, children }: { title: string; children: ReactNode }) {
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
function MissingAccounts({ access }: { access: Access }) {
  const mine = useMyConnectors().data
  const connect = useConnectAccount()
  if (!mine) return null
  const slugs = [...new Set(access.calls.map((c) => c.connector))]
  const missing = mine.filter((c) => slugs.includes(c.slug) && c.state !== 'connected')
  const unknown = slugs.filter((s) => !mine.some((c) => c.slug === s))
  if (missing.length === 0 && unknown.length === 0) return null
  return (
    <div className="stack">
      <p className="tight">Connect these accounts first, or its calls fail:</p>
      <ul className="plain stack" aria-label="Accounts to connect">
        {missing.map((c) => (
          <li key={c.id} className="row wrap">
            <span className="grow">{c.name}</span>
            <Button size="sm" icon={Link2} aria-label={`Connect ${c.name}`} disabled={connect.isPending} onClick={() => connect.mutate(c.id, { onSuccess: (url) => window.location.assign(url) })}>
              Connect
            </Button>
          </li>
        ))}
        {unknown.map((s) => (
          <li key={s}>
            <code>{s}</code> <span className="muted">is not a connector on this install. Ask an admin to add it.</span>
          </li>
        ))}
      </ul>
      {connect.isError && <span className="errmsg">{problemText(connect.error)}</span>}
    </div>
  )
}

const label = (i: WorkflowInput) => i.label || i.name

/** The installer's answers: each input's default to start with. */
function startingInputs(inputs: WorkflowInput[]): Record<string, string> {
  return Object.fromEntries(inputs.map((i) => [i.name, i.default ?? '']))
}

/** The install form: inputs and the installer's own schedule, then the install itself. */
function InstallForm({ id, version }: { id: string; version: WorkflowVersion }) {
  const spec = version.workflow
  const suggested = spec.triggers.find((t) => t.kind === 'schedule')?.schedule
  const [values, setValues] = useState(() => startingInputs(spec.inputs))
  const [checked, setChecked] = useState(false)
  const [scheduled, setScheduled] = useState(!!suggested)
  const [sched, setSched] = useState<Schedule>(() => fromCron(suggested?.cron ?? '0 9 * * 1'))
  const [zone, setZone] = useState(suggested?.timeZone ?? localZone())
  const zoneId = useId()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const install = useMutation({
    mutationFn: (body: InstallBody) => workflowsApi.install(id, body),
    onSuccess: ({ job, plan }) => {
      qc.setQueryData(['jobs', job.name], job)
      void qc.invalidateQueries({ queryKey: ['jobs'], exact: true })
      navigate(plan ? `/plans/${encodeURIComponent(plan.id)}` : `/jobs/${encodeURIComponent(job.name)}`)
    },
  })
  const missing = (i: WorkflowInput) => !!i.required && values[i.name].trim() === ''
  const submit = () => {
    setChecked(true)
    if (spec.inputs.some(missing)) return
    install.mutate({ version: version.version, inputs: values, ...(scheduled ? { schedule: { cron: toCron(sched), timeZone: zone } } : {}) })
  }
  return (
    <>
      <Part title="Inputs">
        {spec.inputs.length === 0 ? (
          <p className="muted tight">It takes no inputs.</p>
        ) : (
          spec.inputs.map((i) => (
            <Field
              key={i.name}
              label={label(i)}
              value={values[i.name]}
              onChange={(v) => setValues((old) => ({ ...old, [i.name]: v }))}
              hint={i.description ?? ''}
              error={checked && missing(i) ? 'Fill this in.' : undefined}
            />
          ))
        )}
      </Part>
      {spec.triggers.some((t) => t.kind === 'schedule') && (
        <Part title="When it runs">
          {suggested && (
            <p className="tight muted">
              The publisher runs it {cronText(suggested.cron).toLowerCase()} ({suggested.timeZone}). Pick your own; it starts paused until you resume it.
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
        <Button variant="primary" icon={Download} disabled={install.isPending} onClick={submit}>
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

/**
 * Before installing a colleague's workflow: every file it brings, the
 * connector calls it needs and the accounts to connect for them, the inputs
 * to fill in and the installer's own schedule. Installing makes a paused job
 * of the installer's and opens the plan for its connector calls.
 */
export function InstallWorkflow() {
  const { id = '' } = useParams()
  const workflow = useWorkflow(id)
  const w = workflow.data
  const version = useWorkflowVersion(id, w?.latest)
  const v = version.data
  const err = workflow.error ?? version.error
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/jobs">Workflows</Link> / <Link to="/workflows/shared">Shared</Link> / {w?.displayName ?? id}
      </nav>
      {err && <Banner tone="err" title={problemText(err)} />}
      {w && (
        <div className="page-top">
          <div>
            <h1>Install {w.displayName}</h1>
            {w.description && <p>{w.description}</p>}
            <p className="muted small">
              Version {w.latest}, published by {w.publisher} on {whenUtc(w.updatedAt)}.
            </p>
          </div>
        </div>
      )}
      {v && (
        <div className="stack section">
          <Banner tone="info" title="Your copy runs as you">
            With your account, your connected accounts and your model allowance, like any workflow of yours. Its code can read and change your home folder, so read its files first. Nothing of the publisher's comes
            with it: no secrets, variables, outputs or approved connector calls.
          </Banner>
          <Part title="Files">
            <p className="tight muted">
              Written to your home folder under <code>Workflows/{w?.name}/v{v.version}/</code>. Pinned to <code>{v.ref}</code>.
            </p>
            <BundleFiles files={v.files} />
          </Part>
          <Part title="Connector calls it needs">
            {v.workflow.access.calls.length === 0 ? (
              <p className="tight muted">It makes no connector calls.</p>
            ) : (
              <>
                <div className="jc">
                  <ConnectorGrant calls={v.workflow.access.calls} rules={v.workflow.access.rules} examples={v.workflow.access.examples} />
                </div>
                <p className="tight muted">You approve these calls after installing, as for any workflow of yours. Until then its calls fail.</p>
                <MissingAccounts access={v.workflow.access} />
              </>
            )}
          </Part>
          <InstallForm id={id} version={v} />
        </div>
      )}
    </>
  )
}
