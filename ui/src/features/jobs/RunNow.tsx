import { Play } from 'lucide-react'
import { useState } from 'react'
import type { JobDetail } from '../../api'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { list, type VersionDetail, type WorkflowInput } from '../workflows/api'
import { InputFields, startingInputs } from '../workflows/InputFields'
import { useWorkflowVersion } from '../workflows/queries'
import type { useRunNow } from './firstRun'

// The inputs the answer trigger fills, kept from people while the copy's workflow has not loaded.
const ANSWER_INPUTS = ['key', 'answer', 'status']

/**
 * The parameters a person gives each run: all of the job's but those its
 * trigger fills, each described as the workflow it is a copy of describes it.
 */
export function runInputs(job: JobDetail, spec?: VersionDetail['workflow']): WorkflowInput[] {
  const filled = spec ? list(spec.triggerInputs) : job.installed ? ANSWER_INPUTS : []
  return list(job.parameters)
    .filter((p) => !filled.includes(p.name))
    .map((p) => ({ name: p.name, type: p.type, default: p.default ?? '', description: list(spec?.inputs).find((i) => i.name === p.name)?.description }))
}

/** Run now: a job that takes inputs asks for this run's values first, starting from its defaults; one that takes none runs at once. */
export function RunNow({ job, run }: { job: JobDetail; run: ReturnType<typeof useRunNow> }) {
  const version = useWorkflowVersion(job.installed?.workflow ?? '', job.installed?.version)
  const inputs = runInputs(job, version.data?.workflow)
  const [values, setValues] = useState<Record<string, string> | null>(null)
  const ask = () => {
    run.reset()
    setValues(startingInputs(inputs))
  }
  return (
    <>
      <Button variant="primary" icon={Play} disabled={run.isPending} onClick={() => (inputs.length === 0 ? run.start(job.name) : ask())}>
        Run now
      </Button>
      {values && (
        <Confirm
          title={`Run ${job.displayName}`}
          body="These values are for this run only; the next run starts from the defaults again."
          details={<InputFields inputs={inputs} values={values} onChange={setValues} checked={false} />}
          confirm="Run"
          icon={Play}
          busy={run.isPending}
          error={run.error}
          onConfirm={() => run.start(job.name, { parameters: values })}
          onCancel={() => setValues(null)}
        />
      )}
    </>
  )
}
