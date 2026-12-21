import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  cancelJobRun,
  createJob,
  deleteJob,
  getJob,
  getJobRunActivity,
  getJobRunAgent,
  getJobRunLog,
  listEngines,
  listJobs,
  pauseJob,
  previewSchedule,
  removeJobConnectors,
  resumeJob,
  runJob,
  setJobEnv,
  setJobSize,
  updateJob,
  type EnvVar,
  type JobBody,
  type RunActivity,
  type RunView,
} from '../../api'
import { useFollowedBody } from '../../lib/follow'
import { POLL_MS, SECRETS_KEY } from '../../lib/queries'
import type { SizeChoice } from '../../lib/sizes'

const keys = {
  jobs: ['jobs'] as const,
  job: (name: string) => ['jobs', name] as const,
  log: (name: string, run: string) => ['jobs', name, 'runs', run, 'log'] as const,
  activity: (name: string, run: string) => ['jobs', name, 'runs', run, 'activity'] as const,
  agent: (name: string, run: string) => ['jobs', name, 'runs', run, 'agent'] as const,
  engines: ['engines'] as const,
  preview: (cron: string, timeZone: string) => ['schedule-preview', cron, timeZone] as const,
}

export const isRunning = (run?: Pick<RunView, 'outcome'>): boolean => run?.outcome === 'Running'

export function useJobs() {
  return useQuery({
    queryKey: keys.jobs,
    queryFn: async () => (await listJobs({ throwOnError: true })).data.items ?? [],
    refetchInterval: (q) => (q.state.data?.some((j) => isRunning(j.lastRun)) ? POLL_MS : false),
  })
}

export function useJob(name: string) {
  return useQuery({
    queryKey: keys.job(name),
    queryFn: async () => (await getJob({ path: { name }, throwOnError: true })).data,
    refetchInterval: (q) => (q.state.data?.runs?.some(isRunning) ? POLL_MS : false),
  })
}

export function useEngines() {
  return useQuery({
    queryKey: keys.engines,
    queryFn: async () => (await listEngines({ throwOnError: true })).data.items ?? [],
  })
}

/** The next runs of a schedule as the cluster will run them; a 422 names the field at fault. */
export function useSchedulePreview(cron: string, timeZone: string) {
  return useQuery({
    queryKey: keys.preview(cron, timeZone),
    enabled: cron !== '' && timeZone !== '',
    retry: false,
    queryFn: async () => (await previewSchedule({ body: { cron, timeZone }, throwOnError: true })).data,
  })
}

/** A run's log, and whether it is the copy saved in the run folder (the run's pod is gone). */
interface RunLogText {
  text: string
  saved: boolean
}

/** A run's log: what it printed so far, or why it cannot be read. */
interface RunLogState {
  data?: RunLogText
  isPending: boolean
  error: Error | null
}

/**
 * The text of a run's log. While the run goes the server keeps the response
 * open and writes each line as it is printed, so the body is read as it
 * arrives (from the start of the log on each open); once the run ends the
 * whole log is read once more, so the last output is not lost.
 */
export function useRunLog(name: string, run: string, running: boolean): RunLogState {
  const live = useFollowedRunLog(name, run, running)
  const done = useQuery({
    queryKey: keys.log(name, run),
    enabled: !running,
    retry: false,
    queryFn: async (): Promise<RunLogText> => {
      const r = await getJobRunLog({ path: { name, run }, throwOnError: true })
      return { text: String(r.data ?? ''), saved: r.response.headers.get('X-Log-Source') === 'saved' }
    },
  })
  // Until the final read answers, the lines already followed stay on screen.
  if (running || (done.isPending && live !== undefined)) {
    return { data: live === undefined ? undefined : { text: live, saved: false }, isPending: live === undefined, error: null }
  }
  return { data: done.data, isPending: done.isPending, error: done.error }
}

/** The log of a running run as it is printed; undefined until its container has started. */
function useFollowedRunLog(name: string, run: string, running: boolean): string | undefined {
  // parseAs 'stream' makes the data the response body, which the generated type calls a string.
  const open = async (signal: AbortSignal) =>
    (await getJobRunLog({ path: { name, run }, parseAs: 'stream', signal, throwOnError: true })).data as unknown as ReadableStream<Uint8Array>
  return useFollowedBody(open, `${name}/${run}`, running, true)
}

/** A run's activity as the page keeps it: every step so far, and when they last changed. */
export interface Activity extends RunActivity {
  /** When a read last brought a step that was new or changed, in ms since the epoch. */
  changedAt: number
}

/**
 * What a run did so far, read again every POLL_MS while it goes. Each read
 * sends the cursor of the last, so it brings only the steps that came
 * since (or every step again when an earlier one changed); the steps
 * already read are kept.
 */
export function useRunActivity(name: string, run: string) {
  const qc = useQueryClient()
  return useQuery({
    queryKey: keys.activity(name, run),
    queryFn: async (): Promise<Activity> => {
      const prev = qc.getQueryData<Activity>(keys.activity(name, run))
      const got = (await getJobRunActivity({ path: { name, run }, query: prev ? { cursor: prev.cursor } : {}, throwOnError: true })).data
      const steps = got.reset ? (got.steps ?? []) : [...(prev?.steps ?? []), ...(got.steps ?? [])]
      const changed = !prev || got.reset || (got.steps ?? []).length > 0
      return { ...got, steps, changedAt: changed ? Date.now() : prev.changedAt }
    },
    refetchInterval: (q) => (q.state.data?.done ? false : POLL_MS),
  })
}

/** How often an agent step's conversation is read again while its run goes. */
const AGENT_POLL_MS = 5000

/** What a run's agent steps said and did, read again while the run goes. */
export function useRunAgent(name: string, run: string, running: boolean) {
  return useQuery({
    queryKey: keys.agent(name, run),
    queryFn: async () => (await getJobRunAgent({ path: { name, run }, throwOnError: true })).data.messages ?? [],
    refetchInterval: running ? AGENT_POLL_MS : false,
    retry: false,
  })
}

/** Create a job, or replace the one called `name`. */
export function useSaveJob(name?: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: JobBody) =>
      name ? (await updateJob({ path: { name }, body, throwOnError: true })).data : (await createJob({ body, throwOnError: true })).data,
    onSuccess: (job) => {
      qc.setQueryData(keys.job(job.name), job)
      void qc.invalidateQueries({ queryKey: keys.jobs, exact: true })
      // A new job may use secrets, which their list names.
      if (job.env?.some((e) => e.secret)) void qc.invalidateQueries({ queryKey: SECRETS_KEY, exact: true })
    },
  })
}

/** Set the environment variables the runs of the job called `name` get, from its next run on. */
export function useSetJobEnv(name: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (env: EnvVar[]) => (await setJobEnv({ path: { name }, body: { env }, throwOnError: true })).data,
    onSuccess: (job) => {
      qc.setQueryData(keys.job(name), job)
      void qc.invalidateQueries({ queryKey: SECRETS_KEY, exact: true })
    },
  })
}

/** Change the size the runs of the job called `name` get, from its next run on. */
export function useSetJobSize(name: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (choice: SizeChoice) => (await setJobSize({ path: { name }, body: choice, throwOnError: true })).data,
    onSuccess: (job) => qc.setQueryData(keys.job(name), job),
  })
}

/** Delete the job called `name`; a run going stops, and its run folders are kept. */
export function useDeleteJob(name: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      await deleteJob({ path: { name }, throwOnError: true })
    },
    onSuccess: () => {
      qc.removeQueries({ queryKey: keys.job(name) })
      void qc.invalidateQueries({ queryKey: keys.jobs, exact: true })
    },
  })
}

/** Take away the connector calls of the job called `name`; no plan is needed to remove access. */
export function useRemoveJobConnectors(name: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      await removeJobConnectors({ path: { name }, throwOnError: true })
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.jobs }),
  })
}

/** Start a run of the job called `name` (given when called, so a job just saved can be run); `parameters` override its saved inputs. */
export function useRunJob() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ name, parameters }: { name: string; parameters?: Record<string, string> }) =>
      (await runJob({ path: { name }, body: parameters ? { parameters } : {}, throwOnError: true })).data,
    onSettled: () => qc.invalidateQueries({ queryKey: keys.jobs }),
  })
}

/** Pause, resume and cancel: each answers with fresh state, so refetch the job and the list. */
export function useJobActions(name: string) {
  const qc = useQueryClient()
  const refresh = () => qc.invalidateQueries({ queryKey: keys.jobs })
  return {
    setPaused: useMutation({
      mutationFn: async (paused: boolean) =>
        (paused ? await pauseJob({ path: { name }, throwOnError: true }) : await resumeJob({ path: { name }, throwOnError: true })).data,
      onSuccess: (job) => {
        qc.setQueryData(keys.job(name), job)
        void refresh()
      },
    }),
    cancel: useMutation({
      mutationFn: async (run: string) => (await cancelJobRun({ path: { name, run }, throwOnError: true })).data,
      onSuccess: refresh,
    }),
  }
}
